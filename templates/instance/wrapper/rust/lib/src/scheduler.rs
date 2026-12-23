/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The bounded execution of the wrapper (Wrapper.md §14): at most `BRIQUE_MAX_CONCURRENCY` works hold an execution slot at once,
//! at most `BRIQUE_QUEUE_LIMIT` more wait for one, and the work that asks to be ordered runs after the earlier work of its key.
//! A work gives its slot back while it waits for the answer to a call it made, so that capacities waiting for each other can
//! never use up every slot.
//!
//! Threads follow the work that runs, not the work accepted (Wrapper.md §14, as Go and Python, whose waiting work costs nothing):
//! an accepted work waits in a queue without a thread, and gets one from a pool when it takes a slot. A thread that finished its
//! work takes the next one; at most `BRIQUE_MAX_CONCURRENCY` threads stay idle, and an idle thread ends after a while. A work
//! that waits for a call keeps its thread, so the threads alive are the works running or waiting for a call. When no thread can
//! be created for a work being accepted, the work is refused (`busy`) and the wrapper goes on.

use std::collections::{HashMap, VecDeque};
use std::panic::{catch_unwind, AssertUnwindSafe};
use std::sync::{Arc, Condvar, Mutex, MutexGuard};
use std::time::Duration;

use crate::locks::{CriticalSection, KeyedLocks};

type Work = Box<dyn FnOnce(Arc<Lease>) + Send>;

/// A job for a thread of the pool.
pub type Job = Box<dyn FnOnce() + Send>;

/// How long an idle thread of the pool waits for a job before it ends.
const IDLE_THREAD_LIMIT: Duration = Duration::from_secs(30);

/// An accepted work.
struct Queued {
    id: u64,
    key: String,
    ordered: bool,
    work: Work,
}

struct State {
    /// Accepted and not finished: queued, running, or waiting for a call.
    pending: usize,
    /// Holding a slot.
    active: usize,
    accepting: bool,
    /// Accepted works free to start, in arrival order, waiting for a slot.
    ready: VecDeque<Queued>,
    /// The keys whose ordered work is queued or running, with the ordered works that wait for it, in arrival order.
    chains: HashMap<String, VecDeque<Queued>>,
    /// Works waiting to take their slot back after a call: they go before the queue, being already under way.
    resuming: usize,
    refused: u64,
    next_id: u64,
}

/// The threads that run the works and the background jobs.
struct Pool {
    state: Mutex<PoolState>,
    job_ready: Condvar,
    keep_idle: usize,
}

#[derive(Default)]
struct PoolState {
    jobs: VecDeque<Job>,
    idle: usize,
    threads: usize,
    /// For a test: thread creation fails, as when the system has no more threads to give.
    #[cfg(test)]
    refuse_threads: bool,
    /// For a test: the threads created since the start.
    #[cfg(test)]
    created: usize,
}

impl Pool {
    fn lock(&self) -> MutexGuard<'_, PoolState> {
        self.state.lock().unwrap_or_else(|poisoned| poisoned.into_inner())
    }

    /// Runs `job` on an idle thread, or on a new one. Gives the job back when no thread is idle and none can be created.
    fn run(self: &Arc<Self>, job: Job) -> Result<(), Job> {
        let mut state = self.lock();
        if state.idle > state.jobs.len() {
            state.jobs.push_back(job);
            self.job_ready.notify_one();
            return Ok(());
        }
        #[cfg(test)]
        if state.refuse_threads {
            return Err(job);
        }
        state.threads += 1;
        drop(state);
        // The job is handed over through a slot, so that it comes back when the thread cannot be created.
        let slot = Arc::new(Mutex::new(Some(job)));
        let (pool, first) = (self.clone(), slot.clone());
        let spawned = std::thread::Builder::new().name("brique-work".into()).spawn(move || {
            let first = first.lock().unwrap_or_else(|poisoned| poisoned.into_inner()).take();
            pool.work(first);
        });
        if spawned.is_ok() {
            #[cfg(test)]
            {
                self.lock().created += 1;
            }
            return Ok(());
        }
        self.lock().threads -= 1;
        let job = slot.lock().unwrap_or_else(|poisoned| poisoned.into_inner()).take();
        job.map_or(Ok(()), Err)
    }

    /// The life of a thread: its first job, then the next ones, until it has been idle for long or enough threads are idle.
    fn work(&self, first: Option<Job>) {
        let mut job = first;
        loop {
            if let Some(job) = job.take() {
                // A job owns its own logging and answers; a panic must not end the thread with the pool counting it.
                let _ = catch_unwind(AssertUnwindSafe(job));
            }
            let mut state = self.lock();
            if let Some(next) = state.jobs.pop_front() {
                job = Some(next);
                continue;
            }
            if state.idle >= self.keep_idle {
                state.threads -= 1;
                return;
            }
            state.idle += 1;
            let (mut state, timeout) =
                self.job_ready.wait_timeout(state, IDLE_THREAD_LIMIT).unwrap_or_else(|poisoned| poisoned.into_inner());
            state.idle -= 1;
            match state.jobs.pop_front() {
                Some(next) => job = Some(next),
                None if timeout.timed_out() => {
                    state.threads -= 1;
                    return;
                }
                None => {}
            }
        }
    }
}

struct Shared {
    max_concurrency: usize,
    queue_limit: usize,
    state: Mutex<State>,
    critical: KeyedLocks,
    slot_freed: Condvar,
    idle: Condvar,
    pool: Arc<Pool>,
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
    /// Works refused because the queue was full or no thread could be created, since the start.
    pub refused: u64,
    pub ordered_chains: usize,
    pub locks: usize,
    pub accepting: bool,
    /// The threads of the pool alive: the works running or waiting for a call, the background jobs, and the idle threads.
    pub threads: usize,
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
                    ready: VecDeque::new(),
                    chains: HashMap::new(),
                    resuming: 0,
                    refused: 0,
                    next_id: 0,
                }),
                critical: KeyedLocks::default(),
                slot_freed: Condvar::new(),
                idle: Condvar::new(),
                pool: Arc::new(Pool { state: Mutex::new(PoolState::default()), job_ready: Condvar::new(), keep_idle: max_concurrency }),
            }),
        })
    }

    fn state(&self) -> MutexGuard<'_, State> {
        self.shared.state.lock().unwrap_or_else(|poisoned| poisoned.into_inner())
    }

    /// Queues `work`. When `ordered`, it runs after the work already queued under the same key; otherwise it only waits for a
    /// free slot. False when the queue is full, the scheduler is closed, or no thread can be created to start it now: the work
    /// is refused before it runs, and the caller answers `busy`.
    pub(crate) fn submit(&self, key: &str, ordered: bool, work: Work) -> bool {
        let id = {
            let mut state = self.state();
            if !state.accepting || state.pending >= self.shared.max_concurrency + self.shared.queue_limit {
                state.refused += 1;
                return false;
            }
            state.pending += 1;
            state.next_id += 1;
            let id = state.next_id;
            let queued = Queued { id, key: key.to_string(), ordered, work };
            if ordered {
                if let Some(chain) = state.chains.get_mut(key) {
                    chain.push_back(queued); // after the earlier work of its key
                    return true;
                }
                state.chains.insert(key.to_string(), VecDeque::new());
            }
            state.ready.push_back(queued);
            id
        };
        if self.dispatch() {
            return true;
        }
        // No thread could be created: the work is refused if it is still waiting, as when the queue is full.
        let mut state = self.state();
        let Some(index) = state.ready.iter().position(|queued| queued.id == id) else {
            return true;
        };
        let queued = state.ready.remove(index).expect("the position was just found");
        state.pending -= 1;
        state.refused += 1;
        if queued.ordered {
            self.advance_chain(&mut state, &queued.key);
        }
        if state.pending == 0 {
            self.shared.idle.notify_all();
        }
        false
    }

    /// Runs `job` beside the works, on a thread of the pool, without an execution slot: a background job of hosted code (a wake,
    /// an awaited call) that would otherwise take a thread of its own. Gives the job back when no thread is idle and none can be
    /// created; the caller then answers as for a busy wrapper.
    pub fn spawn(&self, job: Job) -> Result<(), Job> {
        self.shared.pool.run(job)
    }

    /// Starts the ready works the free slots allow, each on a thread of the pool. False when a thread could not be created: the
    /// work stays first in the queue, for the next thread that frees.
    fn dispatch(&self) -> bool {
        loop {
            let queued = {
                let mut state = self.state();
                if state.active >= self.shared.max_concurrency || state.resuming > 0 {
                    return true;
                }
                let Some(queued) = state.ready.pop_front() else {
                    return true;
                };
                state.active += 1;
                queued
            };
            let slot = Arc::new(Mutex::new(Some(queued)));
            let (scheduler, taken) = (self.clone(), slot.clone());
            let job: Job = Box::new(move || {
                if let Some(queued) = taken.lock().unwrap_or_else(|poisoned| poisoned.into_inner()).take() {
                    scheduler.run(queued);
                }
            });
            if self.shared.pool.run(job).is_err() {
                let back = slot.lock().unwrap_or_else(|poisoned| poisoned.into_inner()).take();
                let mut state = self.state();
                state.active -= 1;
                if let Some(back) = back {
                    state.ready.push_front(back);
                }
                self.shared.slot_freed.notify_all();
                return false;
            }
        }
    }

    /// Runs one work on the thread of the pool that took it; its slot is already counted. The thread then takes the next ready
    /// work itself, while a slot is free: a new thread is only for a slot that no ending work gives to its own thread.
    fn run(&self, queued: Queued) {
        let mut next = Some(queued);
        while let Some(Queued { key, ordered, work, .. }) = next.take() {
            let lease = Arc::new(Lease { scheduler: self.clone(), state: Mutex::new(LeaseState { holding: true, ..LeaseState::default() }) });
            // Runtime work owns detailed logging and answers its own panics; this keeps the chain alive.
            let _ = catch_unwind(AssertUnwindSafe(|| work(lease.clone())));
            let held = lease.end();
            next = self.complete(&key, ordered, held);
        }
    }

    /// The next ordered work of `key` becomes ready; the key is free when none waits.
    fn advance_chain(&self, state: &mut State, key: &str) {
        match state.chains.get_mut(key).and_then(VecDeque::pop_front) {
            Some(next) => state.ready.push_back(next),
            None => {
                state.chains.remove(key);
            }
        }
    }

    /// The work of `key` is over (`held`: it still had its slot): the next ready work for this thread, if a slot allows it.
    fn complete(&self, key: &str, ordered: bool, held: bool) -> Option<Queued> {
        let taken = {
            let mut state = self.state();
            if held {
                state.active -= 1;
                self.shared.slot_freed.notify_all();
            }
            state.pending -= 1;
            if ordered {
                self.advance_chain(&mut state, key);
            }
            if state.pending == 0 {
                self.shared.idle.notify_all();
            }
            if state.active < self.shared.max_concurrency && state.resuming == 0 {
                let taken = state.ready.pop_front();
                if taken.is_some() {
                    state.active += 1;
                }
                taken
            } else {
                None
            }
        };
        self.dispatch();
        taken
    }

    fn acquire_slot(&self) {
        let more = {
            let mut state = self.state();
            state.resuming += 1;
            while state.active >= self.shared.max_concurrency {
                state = self.shared.slot_freed.wait(state).unwrap_or_else(|poisoned| poisoned.into_inner());
            }
            state.active += 1;
            state.resuming -= 1;
            state.resuming == 0 && state.active < self.shared.max_concurrency && !state.ready.is_empty()
        };
        if more {
            self.dispatch();
        }
    }

    fn release_slot(&self) {
        let start_queued = {
            let mut state = self.state();
            state.active -= 1;
            self.shared.slot_freed.notify_all();
            state.resuming == 0
        };
        if start_queued {
            self.dispatch();
        }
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
        self.shared.critical.critical(keys, || lease.map(|lease| lease.yield_slot()))
    }

    /// A snapshot of the scheduler; it changes nothing.
    pub fn stats(&self) -> SchedulerStats {
        let threads = self.shared.pool.lock().threads;
        let state = self.state();
        SchedulerStats {
            max_concurrency: self.shared.max_concurrency,
            queue_limit: self.shared.queue_limit,
            free_slots: self.shared.max_concurrency.saturating_sub(state.active),
            active: state.active,
            pending: state.pending,
            queued: state.pending.saturating_sub(state.active),
            refused: state.refused,
            ordered_chains: state.chains.len(),
            locks: self.shared.critical.len(),
            accepting: state.accepting,
            threads,
        }
    }

    /// For a test: whether creating a thread fails.
    #[cfg(test)]
    pub(crate) fn refuse_threads(&self, refuse: bool) {
        self.shared.pool.lock().refuse_threads = refuse;
    }

    #[cfg(test)]
    pub(crate) fn threads_created(&self) -> usize {
        self.shared.pool.lock().created
    }

    #[cfg(test)]
    pub(crate) fn idle_threads(&self) -> usize {
        self.shared.pool.lock().idle
    }
}

/// The execution slot one work holds, and how many of its calls wait for an answer.
pub(crate) struct Lease {
    scheduler: Scheduler,
    state: Mutex<LeaseState>,
}

#[derive(Default)]
struct LeaseState {
    holding: bool,
    waiting: usize,
    /// The work is over and its slot is back: a thread it started that is still alive owns no slot.
    ended: bool,
}

impl Lease {
    fn lock(&self) -> MutexGuard<'_, LeaseState> {
        self.state.lock().unwrap_or_else(|poisoned| poisoned.into_inner())
    }

    /// Gives the slot back until the guard is dropped, which takes it back, in turn. Several calls waiting together release the
    /// slot once. A thread that outlives its work shares a lease that has already given its slot back: its guard does nothing.
    pub fn yield_slot(self: &Arc<Self>) -> YieldGuard {
        let mut state = self.lock();
        if state.ended {
            return YieldGuard::none();
        }
        state.waiting += 1;
        if state.waiting == 1 && state.holding {
            state.holding = false;
            self.scheduler.release_slot();
        }
        YieldGuard { lease: Some(self.clone()) }
    }

    fn resume(&self) {
        {
            let mut state = self.lock();
            state.waiting -= 1;
            if state.waiting > 0 || state.holding || state.ended {
                return;
            }
        }
        // The slot is taken without holding the lease, so that the work can end meanwhile; it is given back at once when nobody
        // needs it any more: the work ended while this waited (nobody would give it back), or another call took it or started
        // waiting again.
        self.scheduler.acquire_slot();
        let mut state = self.lock();
        if state.ended || state.holding || state.waiting > 0 {
            self.scheduler.release_slot();
            return;
        }
        state.holding = true;
    }

    /// The work is over: true when it still held its slot, which the scheduler then takes back.
    fn end(&self) -> bool {
        let mut state = self.lock();
        state.ended = true;
        std::mem::take(&mut state.holding)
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
