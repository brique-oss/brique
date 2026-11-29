/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The inference window of a continuity (substrate/inference_window.py).
//!
//! An inference is a contiguous unit of the journal: from the reading of its input to the writing of its decision, no other line is
//! written in the continuity and no other inference runs for it. The window is process-local, deliberately not durable, and guards only
//! the door of the journal (continuity_store::append); it is waited for BEFORE the critical-section lock (the holder needs the lock to
//! write its decision).
//!
//! Who writes while the window is closed: its holder; the loop of the run of the continuity (an identity of the thread that runs it, not
//! inherited by the work it starts elsewhere); nobody else: they wait, in arrival order. A user request that arrives while a run is
//! working opens the window in the operation that writes it and then reserves it for the run, until the loop absorbs the request or the
//! reservation expires.

use std::any::Any;
use std::cell::RefCell;
use std::collections::{HashMap, HashSet, VecDeque};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Condvar, Mutex, OnceLock};
use std::time::{Duration, Instant};

pub fn reservation_ttl_s() -> f64 {
    static TTL: OnceLock<f64> = OnceLock::new();
    let value = *TTL.get_or_init(|| {
        super::settings::float("RESERVATION_TTL_S", 30.0, 0.0, "how long a reservation waits for the loop before the request becomes a normal message")
    });
    super::settings::tuned("inference_window.RESERVATION_TTL_S", value)
}

#[derive(Clone, Debug, PartialEq)]
enum Role {
    Holder(u64),
    Loop,
}

thread_local! {
    /// (continuity_id, role) of the current thread.
    static WRITER: RefCell<Option<(String, Role)>> = const { RefCell::new(None) };
}

#[derive(Clone, Copy, PartialEq)]
enum Kind {
    Write,
    Hold,
}

struct Waiter {
    kind: Kind,
    ticket: u64,
    token: Option<u64>,
    is_loop: bool,
}

struct Window {
    holder: Option<u64>,
    queue: VecDeque<Waiter>,
    reserved: Option<(HashSet<String>, Instant)>,
    stamp: u64,
}

#[derive(Default)]
struct Windows {
    windows: HashMap<String, Window>,
    granted: HashSet<u64>,
}

static STATE: Mutex<Option<Windows>> = Mutex::new(None);
static CHANGED: Condvar = Condvar::new();
static TOKENS: AtomicU64 = AtomicU64::new(1);

fn lock() -> std::sync::MutexGuard<'static, Option<Windows>> {
    STATE.lock().unwrap_or_else(|e| e.into_inner())
}

fn windows(guard: &mut Option<Windows>) -> &mut Windows {
    guard.get_or_insert_with(Windows::default)
}

fn new_window() -> Window {
    Window { holder: None, queue: VecDeque::new(), reserved: None, stamp: 0 }
}

fn expire_reservation(window: &mut Window) {
    if window.reserved.as_ref().is_some_and(|(_, expiry)| *expiry <= Instant::now()) {
        window.reserved = None;
    }
}

/// Who may go on now: in arrival order while nothing is reserved; under a reservation only the LOOP of the run, served first.
fn next_waiter(window: &Window) -> Option<usize> {
    if window.reserved.is_none() {
        return if window.queue.is_empty() { None } else { Some(0) };
    }
    window.queue.iter().position(|w| w.is_loop)
}

fn advance(state: &mut Windows, cid: &str) {
    let Some(window) = state.windows.get_mut(cid) else { return };
    expire_reservation(window);
    while window.holder.is_none() {
        let Some(index) = next_waiter(window) else { break };
        let Some(waiter) = window.queue.remove(index) else { break };
        if waiter.kind == Kind::Write {
            state.granted.insert(waiter.ticket); // a writer passes the door and does not hold the window
            continue;
        }
        window.holder = waiter.token;
        state.granted.insert(waiter.ticket);
        break;
    }
    if window.holder.is_none() && window.reserved.is_none() && window.queue.is_empty() {
        state.windows.remove(cid);
    }
    CHANGED.notify_all();
}

fn role(cid: &str) -> Option<Role> {
    WRITER.with(|w| w.borrow().as_ref().filter(|(c, _)| c == cid).map(|(_, r)| r.clone()))
}

fn closed_in(state: &mut Windows, cid: &str) -> bool {
    let Some(window) = state.windows.get_mut(cid) else { return false };
    if let Some(role) = role(cid) {
        if role == Role::Loop || matches!(role, Role::Holder(token) if Some(token) == window.holder) {
            return false;
        }
    }
    expire_reservation(window);
    window.holder.is_some() || window.reserved.is_some() || !window.queue.is_empty()
}

/// Would a write by the current thread have to wait?
pub fn closed_for(cid: &str) -> bool {
    closed_in(windows(&mut lock()), cid)
}

fn wait_granted(mut guard: std::sync::MutexGuard<'static, Option<Windows>>, ticket: u64) {
    if super::event::no_wait() {
        // the replay runs one thing at a time: what it waits for would never come; the recorded calls say what followed
        let state = windows(&mut guard);
        state.granted.remove(&ticket);
        for window in state.windows.values_mut() {
            window.queue.retain(|w| w.ticket != ticket);
        }
        return;
    }
    loop {
        if windows(&mut guard).granted.remove(&ticket) {
            return;
        }
        guard = CHANGED.wait_timeout(guard, Duration::from_millis(200)).unwrap_or_else(|e| e.into_inner()).0;
        // a reservation that expired lets the queue go on
        let state = windows(&mut guard);
        let cids: Vec<String> = state.windows.keys().cloned().collect();
        for cid in cids {
            advance(state, &cid);
        }
    }
}

/// The door of the journal: returns when the current thread may write.
pub fn door(cid: &str) {
    let mut guard = lock();
    let state = windows(&mut guard);
    if !closed_in(state, cid) || !state.windows.contains_key(cid) {
        return;
    }
    let ticket = TOKENS.fetch_add(1, Ordering::Relaxed);
    state.windows.get_mut(cid).map(|w| w.queue.push_back(Waiter { kind: Kind::Write, ticket, token: None, is_loop: false }));
    advance(state, cid);
    wait_granted(guard, ticket);
}

/// What `hold` gives its holder: the window is released when it is dropped.
pub struct Hold {
    cid: String,
    token: u64,
    reserve_ids: HashSet<String>,
    previous: Option<(String, Role)>,
}

impl Hold {
    /// At exit, reserve the window for the run that will absorb these requests.
    pub fn reserve<I: IntoIterator<Item = String>>(&mut self, message_ids: I) {
        self.reserve_ids.extend(message_ids);
    }
}

impl Drop for Hold {
    fn drop(&mut self) {
        let previous = self.previous.take();
        WRITER.with(|w| *w.borrow_mut() = previous);
        let mut guard = lock();
        let state = windows(&mut guard);
        let window = state.windows.entry(self.cid.clone()).or_insert_with(new_window);
        if window.holder == Some(self.token) {
            window.holder = None;
        }
        if !self.reserve_ids.is_empty() {
            let ttl = reservation_ttl_s();
            window.reserved = Some((std::mem::take(&mut self.reserve_ids), Instant::now() + Duration::from_secs_f64(ttl)));
            window.stamp += 1;
            let (cid, stamp) = (self.cid.clone(), window.stamp);
            std::thread::spawn(move || {
                std::thread::sleep(Duration::from_secs_f64(ttl));
                let mut guard = lock();
                let state = windows(&mut guard);
                if let Some(window) = state.windows.get_mut(&cid) {
                    if window.stamp == stamp && window.reserved.is_some() {
                        window.reserved = None;
                        advance(state, &cid);
                    }
                }
            });
        }
        advance(state, &self.cid);
    }
}

/// Hold the window of the continuity for one inference (or for the write of a request), FIFO with the other writers. `adopt` names
/// messages whose reservation this holder takes over: it is then served at once. `yielding` is the port's: the wait for the turn gives
/// back the execution slot of the wrapper.
pub fn hold(cid: &str, adopt: &[String], yielding: Option<&dyn Fn() -> Box<dyn Any>>) -> Hold {
    let token = TOKENS.fetch_add(1, Ordering::Relaxed);
    let is_loop = role(cid) == Some(Role::Loop);
    let mut guard = lock();
    let state = windows(&mut guard);
    let window = state.windows.entry(cid.to_string()).or_insert_with(new_window);
    expire_reservation(window);
    if let Some((reserved, expiry)) = &window.reserved {
        if adopt.iter().any(|a| reserved.contains(a)) {
            let rest: HashSet<String> = reserved.iter().filter(|r| !adopt.contains(r)).cloned().collect();
            window.reserved = if rest.is_empty() { None } else { Some((rest, *expiry)) };
        }
    }
    if window.holder.is_none() && (is_loop || (window.reserved.is_none() && window.queue.is_empty())) {
        window.holder = Some(token);
        drop(guard);
    } else {
        let ticket = TOKENS.fetch_add(1, Ordering::Relaxed);
        window.queue.push_back(Waiter { kind: Kind::Hold, ticket, token: Some(token), is_loop });
        advance(state, cid);
        if state.granted.remove(&ticket) {
            drop(guard);
        } else {
            let slot = yielding.map(|y| y());
            wait_granted(guard, ticket);
            drop(slot);
        }
    }
    let previous = WRITER.with(|w| w.borrow_mut().replace((cid.to_string(), Role::Holder(token))));
    Hold { cid: cid.into(), token, reserve_ids: HashSet::new(), previous }
}

/// The identity of the loop of a run, restored by `leave_loop`.
pub struct LoopRole(Option<(String, Role)>);

/// The current thread is the loop of the run of the continuity: the reservation does not close the door to it.
pub fn enter_loop(cid: &str) -> LoopRole {
    LoopRole(WRITER.with(|w| w.borrow_mut().replace((cid.to_string(), Role::Loop))))
}

pub fn leave_loop(previous: LoopRole) {
    WRITER.with(|w| *w.borrow_mut() = previous.0);
}

/// Work started by the loop is an outside writer: it does not take the identity of the loop.
pub fn forget_role() {
    WRITER.with(|w| *w.borrow_mut() = None);
}

/// The run ended, or the continuity is suspended or deleted: no reservation outlives it.
pub fn clear(cid: &str) {
    let mut guard = lock();
    let state = windows(&mut guard);
    if let Some(window) = state.windows.get_mut(cid) {
        window.reserved = None;
        advance(state, cid);
    }
}

pub fn reserved_ids(cid: &str) -> HashSet<String> {
    let mut guard = lock();
    let state = windows(&mut guard);
    let Some(window) = state.windows.get_mut(cid) else { return HashSet::new() };
    expire_reservation(window);
    window.reserved.as_ref().map(|(ids, _)| ids.clone()).unwrap_or_default()
}

/// Replace the reservations (the replay of the corpus starts each run with the recorded ones): cid -> message ids.
pub fn replace_reservations(reservations: &brique_wrapper::Map<String, brique_wrapper::Value>) {
    let mut guard = lock();
    let state = windows(&mut guard);
    state.windows.clear();
    state.granted.clear();
    for (cid, ids) in reservations {
        let ids: HashSet<String> = ids.as_array().into_iter().flatten().filter_map(|v| v.as_str().map(String::from)).collect();
        let mut window = new_window();
        window.reserved = Some((ids, Instant::now() + Duration::from_secs_f64(reservation_ttl_s())));
        state.windows.insert(cid.clone(), window);
    }
}

pub fn reset() {
    *lock() = None;
    forget_role();
}
