/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! asyncio.Event between threads: set, clear, and a wait bounded in time.

use std::sync::{Arc, Condvar, Mutex};
use std::time::{Duration, Instant};

/// Pause the current thread for a bounded duration.
pub fn sleep(seconds: f64) {
    std::thread::sleep(Duration::from_secs_f64(seconds.max(0.0)));
}

/// Seconds on a clock that never goes back.
pub fn monotonic() -> f64 {
    static START: std::sync::OnceLock<Instant> = std::sync::OnceLock::new();
    START.get_or_init(Instant::now).elapsed().as_secs_f64() + 1.0
}

#[derive(Default)]
pub struct Event {
    state: Mutex<(bool, u64)>,
    changed: Condvar,
}

impl Event {
    pub fn new() -> Arc<Event> {
        Arc::new(Event::default())
    }

    pub fn set(&self) {
        let mut state = self.state.lock().unwrap_or_else(|e| e.into_inner());
        state.0 = true;
        state.1 = state.1.wrapping_add(1);
        self.changed.notify_all();
    }

    pub fn clear(&self) {
        self.state.lock().unwrap_or_else(|e| e.into_inner()).0 = false;
    }

    /// Wait until set or until the timeout; returns whether it was set.
    pub fn wait(&self, timeout_s: f64) -> bool {
        let deadline = Instant::now() + Duration::from_secs_f64(timeout_s.max(0.0));
        let mut state = self.state.lock().unwrap_or_else(|e| e.into_inner());
        let generation = state.1;
        // A waiter clearing the flag must not hide a notification from other waiters.
        while !state.0 && state.1 == generation {
            let now = Instant::now();
            if now >= deadline {
                return false;
            }
            state = self.changed.wait_timeout(state, deadline - now).unwrap_or_else(|e| e.into_inner()).0;
        }
        true
    }
}
