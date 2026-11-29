/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! asyncio.Event between threads: set, clear, and a wait bounded in time.

use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Condvar, Mutex};
use std::time::{Duration, Instant};

/// Set by the conformance replay: a wait for a change returns at once, as if its time had passed (the recorded calls say how many
/// times the waiting capacity looked again, whatever the time it waited).
pub static NO_WAIT: AtomicBool = AtomicBool::new(false);

pub fn no_wait() -> bool {
    NO_WAIT.load(Ordering::Relaxed)
}

/// The time the replay pretends has passed: the sum of the pauses it skipped, in microseconds.
static VIRTUAL_US: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);

/// thread::sleep; while replaying, the pause only moves the virtual clock.
pub fn sleep(seconds: f64) {
    if no_wait() {
        VIRTUAL_US.fetch_add((seconds.max(0.0) * 1e6) as u64, Ordering::Relaxed);
    } else {
        std::thread::sleep(Duration::from_secs_f64(seconds.max(0.0)));
    }
}

/// time.monotonic(): seconds on a clock that never goes back (the virtual one while replaying).
pub fn monotonic() -> f64 {
    static START: std::sync::OnceLock<Instant> = std::sync::OnceLock::new();
    if no_wait() {
        return VIRTUAL_US.load(Ordering::Relaxed) as f64 / 1e6;
    }
    START.get_or_init(Instant::now).elapsed().as_secs_f64() + 1.0
}

#[derive(Default)]
pub struct Event {
    flag: Mutex<bool>,
    changed: Condvar,
}

impl Event {
    pub fn new() -> Arc<Event> {
        Arc::new(Event::default())
    }

    pub fn set(&self) {
        *self.flag.lock().unwrap_or_else(|e| e.into_inner()) = true;
        self.changed.notify_all();
    }

    pub fn clear(&self) {
        *self.flag.lock().unwrap_or_else(|e| e.into_inner()) = false;
    }

    pub fn is_set(&self) -> bool {
        *self.flag.lock().unwrap_or_else(|e| e.into_inner())
    }

    /// Wait until set or until the timeout; returns whether it was set.
    pub fn wait(&self, timeout_s: f64) -> bool {
        if no_wait() {
            if !self.is_set() {
                VIRTUAL_US.fetch_add((timeout_s.max(0.0) * 1e6) as u64, Ordering::Relaxed);
            }
            return self.is_set();
        }
        let deadline = Instant::now() + Duration::from_secs_f64(timeout_s.max(0.0));
        let mut flag = self.flag.lock().unwrap_or_else(|e| e.into_inner());
        while !*flag {
            let now = Instant::now();
            if now >= deadline {
                return false;
            }
            flag = self.changed.wait_timeout(flag, deadline - now).unwrap_or_else(|e| e.into_inner()).0;
        }
        true
    }
}
