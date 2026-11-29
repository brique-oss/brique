/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! A capacity whose work takes long enough that its caller might otherwise time out says it is still working: an intermediate
//! response with status `running`, correlated by the intention_id of the call (Wrapper.md §9.1). The capacity still returns its
//! result normally at the end: that is the final response.

use std::sync::mpsc::{channel, RecvTimeoutError, Sender};
use std::thread::JoinHandle;
use std::time::Duration;

use crate::{settings, Error};

pub(crate) fn heartbeat_period() -> Duration {
    Duration::from_millis(settings::setting_int("BRIQUE_HEARTBEAT_MS").max(1) as u64)
}

/// A heartbeat of `running` responses; it ends when the guard is dropped, which waits for the heartbeat thread.
#[must_use = "the heartbeat stops when the guard is dropped"]
pub struct Keepalive {
    stop: Option<Sender<()>>,
    thread: Option<JoinHandle<()>>,
}

/// Calls `notify` now and then every `period`, until the guard is dropped.
pub(crate) fn keepalive(notify: impl Fn() -> Result<(), Error> + Send + 'static, period: Duration) -> Keepalive {
    let _ = notify();
    let (stop, stopped) = channel::<()>();
    let thread = std::thread::Builder::new()
        .name("brique-keepalive".into())
        .spawn(move || loop {
            match stopped.recv_timeout(period) {
                Err(RecvTimeoutError::Timeout) => {
                    let _ = notify();
                }
                _ => return,
            }
        })
        .ok();
    Keepalive { stop: Some(stop), thread }
}

impl Drop for Keepalive {
    fn drop(&mut self) {
        drop(self.stop.take());
        if let Some(thread) = self.thread.take() {
            let _ = thread.join();
        }
    }
}
