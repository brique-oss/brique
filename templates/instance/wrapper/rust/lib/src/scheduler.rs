/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The bounded execution of the wrapper (Wrapper.md §14): at most `BRIQUE_MAX_CONCURRENCY` works hold an execution slot at once,
//! at most `BRIQUE_QUEUE_LIMIT` more wait for one, and the work that asks to be ordered runs after the earlier work of its key.
//! A work gives its slot back while it waits for the answer to a call it made, so that capacities waiting for each other can
//! never use up every slot.

use std::collections::{BTreeSet, HashMap};
use std::panic::{catch_unwind, AssertUnwindSafe};
use std::sync::{Arc, Condvar, Mutex, MutexGuard};

#[derive(Default)]
struct Signal {
    done: Mutex<bool>,
    changed: Condvar,
}

impl Signal {
    fn wait(&self) {
        let mut done = self.done.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
        while !*done {
            done = self.changed.wait(done).unwrap_or_else(|poisoned| poisoned.into_inner());
        }
    }

    fn set(&self) {
        *self.done.lock().unwrap_or_else(|poisoned| poisoned.into_inner()) = true;
        self.changed.notify_all();
    }
}

/// The lock of one key of a critical section.
#[derive(Default)]
struct KeyLock {
    taken: Mutex<bool>,
    released: Condvar,
}

impl KeyLock {
    fn try_take(&self) -> bool {
        let mut taken = self.taken.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
        !std::mem::replace(&mut *taken, true)
    }

    fn take(&self) {
        let mut taken = self.taken.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
        while *taken {
            taken = self.released.wait(taken).unwrap_or_else(|poisoned| poisoned.into_inner());
        }
        *taken = true;
    }

    fn release(&self) {
        *self.taken.lock().unwrap_or_else(|poisoned| poisoned.into_inner()) = false;
        self.released.notify_one();
    }
}

struct State {
    pending: usize,
    active: usize,
    accepting: bool,
    tails: HashMap<String, Arc<Signal>>,
    /// The lock of each key and the number of threads that hold it or wait for it.
    critical: HashMap<String, (Arc<KeyLock>, usize)>,
    refused: u64,
}

struct Shared {
    max_concurrency: usize,
    queue_limit: usize,
    state: Mutex<State>,
    slot_freed: Condvar,
    idle: Condvar,
}

/// The bounded execution of the wrapper.
#[derive(Clone)]
pub struct Scheduler {
    shared: Arc<Shared>,
}

/// A snapshot of the execution slots, for a diagnostic or a metric.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct SchedulerStats {
    pub max_concurrency: usize,
    pub queue_limit: usize,
    pub free_slots: usize,
    pub active: usize,
    pub pending: usize,
    pub queued: usize,
    /// Works refused because the queue was full, since the start.
    pub refused: u64,
    pub ordered_chains: usize,
    pub locks: usize,
    pub accepting: bool,
}

impl Scheduler {
    pub fn new(max_concurrency: usize, queue_limit: usize) -> Result<Scheduler, crate::Error> {
        if max_concurrency < 1 || queue_limit < 1 {
            return Err(crate::errors::public("invalid", "scheduler limits must be positive", "invalid_configuration"));
        }
        Ok(Scheduler {
            shared: Arc::new(Shared {
                max_concurrency,
                queue_limit,
                state: Mutex::new(State {
                    pending: 0,
                    active: 0,
                    accepting: true,
                    tails: HashMap::new(),
                    critical: HashMap::new(),
                    refused: 0,
                }),
                slot_freed: Condvar::new(),
                idle: Condvar::new(),
            }),
        })
    }

    fn state(&self) -> MutexGuard<'_, State> {
        self.shared.state.lock().unwrap_or_else(|poisoned| poisoned.into_inner())
    }

    /// Queues `work`. When `ordered`, it runs after the work already queued under the same key; otherwise it only waits for a
    /// free slot. False when the queue is full or the scheduler is closed: the work is refused before it runs.
    pub(crate) fn submit(&self, key: &str, ordered: bool, work: Box<dyn FnOnce(Arc<Lease>) + Send>) -> bool {
        let (previous, done) = {
            let mut state = self.state();
            if !state.accepting || state.pending >= self.shared.max_concurrency + self.shared.queue_limit {
                state.refused += 1;
                return false;
            }
            let done = Arc::new(Signal::default());
            let previous = if ordered { state.tails.insert(key.to_string(), done.clone()) } else { None };
            state.pending += 1;
            (previous, done)
        };
        let scheduler = self.clone();
        let key_owned = key.to_string();
        let thread_done = done.clone();
        let spawned = std::thread::Builder::new().name("brique-work".into()).spawn(move || {
            if let Some(previous) = previous {
                previous.wait();
            }
            scheduler.acquire_slot();
            let lease = Arc::new(Lease { scheduler: scheduler.clone(), state: Mutex::new((true, 0)) });
            // Runtime work owns detailed logging and answers its own panics; this keeps the chain alive.
            let _ = catch_unwind(AssertUnwindSafe(|| work(lease.clone())));
            lease.finish();
            scheduler.finish(&key_owned, ordered, &thread_done);
        });
        if spawned.is_err() {
            self.finish(key, ordered, &done);
            return false;
        }
        true
    }

    fn finish(&self, key: &str, ordered: bool, done: &Arc<Signal>) {
        let mut state = self.state();
        state.pending -= 1;
        if ordered && state.tails.get(key).is_some_and(|tail| Arc::ptr_eq(tail, done)) {
            state.tails.remove(key);
        }
        done.set();
        if state.pending == 0 {
            self.shared.idle.notify_all();
        }
    }

    fn acquire_slot(&self) {
        let mut state = self.state();
        while state.active >= self.shared.max_concurrency {
            state = self.shared.slot_freed.wait(state).unwrap_or_else(|poisoned| poisoned.into_inner());
        }
        state.active += 1;
    }

    fn release_slot(&self) {
        self.state().active -= 1;
        self.shared.slot_freed.notify_one();
    }

    /// Works waiting for a slot.
    pub fn queued(&self) -> usize {
        let state = self.state();
        state.pending.saturating_sub(state.active)
    }

    /// Refuses new work and waits for the work already accepted.
    pub(crate) fn close(&self) {
        let mut state = self.state();
        state.accepting = false;
        while state.pending > 0 {
            state = self.shared.idle.wait(state).unwrap_or_else(|poisoned| poisoned.into_inner());
        }
    }

    /// Holds the lock of every key until the returned section is dropped: a short "read, compute, guarded write" on shared
    /// state. The keys are taken in sorted order, so two sections that name the same keys in a different order cannot wait for
    /// each other. A wait for a taken lock gives the execution slot of `lease` back. A lock is local to this process and
    /// reduces conflicts; the guard on the write stays the guarantee. Do not hold it across a long wait.
    pub(crate) fn critical(&self, lease: Option<&Arc<Lease>>, keys: &[&str]) -> CriticalSection {
        let ordered: BTreeSet<String> = keys.iter().map(|key| key.to_string()).collect();
        let mut held = Vec::with_capacity(ordered.len());
        for key in ordered {
            let lock = {
                let mut state = self.state();
                let entry = state.critical.entry(key.clone()).or_insert_with(|| (Arc::new(KeyLock::default()), 0));
                entry.1 += 1;
                entry.0.clone()
            };
            if !lock.try_take() {
                let _resume = lease.map(|lease| lease.yield_slot());
                lock.take();
            }
            held.push((key, lock));
        }
        CriticalSection { scheduler: self.clone(), held }
    }

    /// A snapshot of the scheduler; it changes nothing.
    pub fn stats(&self) -> SchedulerStats {
        let state = self.state();
        SchedulerStats {
            max_concurrency: self.shared.max_concurrency,
            queue_limit: self.shared.queue_limit,
            free_slots: self.shared.max_concurrency.saturating_sub(state.active),
            active: state.active,
            pending: state.pending,
            queued: state.pending.saturating_sub(state.active),
            refused: state.refused,
            ordered_chains: state.tails.len(),
            locks: state.critical.len(),
            accepting: state.accepting,
        }
    }
}

/// The execution slot one work holds, and how many of its calls wait for an answer.
pub(crate) struct Lease {
    scheduler: Scheduler,
    /// (holding the slot, calls waiting)
    state: Mutex<(bool, usize)>,
}

impl Lease {
    fn lock(&self) -> MutexGuard<'_, (bool, usize)> {
        self.state.lock().unwrap_or_else(|poisoned| poisoned.into_inner())
    }

    /// Gives the slot back until the guard is dropped, which takes it back, in turn. Several calls waiting together release the
    /// slot once.
    pub fn yield_slot(self: &Arc<Self>) -> YieldGuard {
        let mut state = self.lock();
        state.1 += 1;
        if state.1 == 1 && state.0 {
            state.0 = false;
            self.scheduler.release_slot();
        }
        YieldGuard { lease: Some(self.clone()) }
    }

    fn resume(&self) {
        let mut state = self.lock();
        state.1 -= 1;
        if state.1 == 0 && !state.0 {
            self.scheduler.acquire_slot();
            state.0 = true;
        }
    }

    fn finish(&self) {
        let mut state = self.lock();
        if state.0 {
            state.0 = false;
            self.scheduler.release_slot();
        }
    }
}

/// The execution slot given back while a call waits for something; dropping it takes the slot back.
#[must_use = "the slot is taken back when the guard is dropped"]
pub struct YieldGuard {
    lease: Option<Arc<Lease>>,
}

impl YieldGuard {
    pub(crate) fn none() -> YieldGuard {
        YieldGuard { lease: None }
    }
}

impl Drop for YieldGuard {
    fn drop(&mut self) {
        if let Some(lease) = self.lease.take() {
            lease.resume();
        }
    }
}

/// The locks of a critical section, released in reverse order when it is dropped.
#[must_use = "the locks are released when the section is dropped"]
pub struct CriticalSection {
    scheduler: Scheduler,
    held: Vec<(String, Arc<KeyLock>)>,
}

impl Drop for CriticalSection {
    fn drop(&mut self) {
        while let Some((key, lock)) = self.held.pop() {
            lock.release();
            let mut state = self.scheduler.state();
            if let Some(entry) = state.critical.get_mut(&key) {
                entry.1 -= 1;
                if entry.1 == 0 && Arc::ptr_eq(&entry.0, &lock) {
                    state.critical.remove(&key);
                }
            }
        }
    }
}
