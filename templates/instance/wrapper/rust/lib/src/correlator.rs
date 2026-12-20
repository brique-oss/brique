/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Outbound intentions waiting for their response.

use std::collections::HashMap;
use std::sync::mpsc::{channel, Receiver, RecvTimeoutError, Sender};
use std::sync::Mutex;
use std::time::{Duration, Instant};

use crate::{Response, ResponseError, STATUS_ERROR, STATUS_RUNNING};

#[derive(Default)]
pub(crate) struct Correlator {
    pending: Mutex<HashMap<String, Sender<Response>>>,
    /// The reason of `cancel_all`, set under the `pending` lock: once the waits were cancelled, a new wait could never
    /// be answered and fails at once (as in the Python, Go and C++ libraries).
    closed: std::sync::OnceLock<String>,
}

impl Correlator {
    fn lock(&self) -> std::sync::MutexGuard<'_, HashMap<String, Sender<Response>>> {
        self.pending.lock().unwrap_or_else(|poisoned| poisoned.into_inner())
    }

    /// The reason the waits were cancelled, once they were.
    pub fn closed(&self) -> Option<&str> {
        self.closed.get().map(String::as_str)
    }

    pub fn register(&self, intention_id: &str) -> Result<Receiver<Response>, String> {
        let mut pending = self.lock();
        if let Some(reason) = self.closed.get() {
            return Err(format!("wrapper shutdown: {reason}"));
        }
        if pending.contains_key(intention_id) {
            return Err(format!("duplicate pending intention id {intention_id:?}"));
        }
        let (sender, receiver) = channel();
        pending.insert(intention_id.to_string(), sender);
        Ok(receiver)
    }

    /// Delivers a response to its waiting caller; a `running` one keeps the wait open. False when nobody waits for it.
    pub fn resolve(&self, response: Response) -> bool {
        let sender = {
            let mut pending = self.lock();
            if response.status == STATUS_RUNNING {
                pending.get(&response.intention_id).cloned()
            } else {
                pending.remove(&response.intention_id)
            }
        };
        match sender {
            Some(sender) => {
                let _ = sender.send(response);
                true
            }
            None => false,
        }
    }

    pub fn unregister(&self, intention_id: &str) {
        self.lock().remove(intention_id);
    }

    /// Fails every pending wait: called when the wrapper stops.
    pub fn cancel_all(&self, reason: &str) {
        let pending = {
            let mut guard = self.lock();
            let _ = self.closed.set(reason.to_string());
            std::mem::take(&mut *guard)
        };
        for (intention_id, sender) in pending {
            let _ = sender.send(cancelled(intention_id, reason));
        }
    }
}

/// The response a cancelled wait receives.
pub(crate) fn cancelled(intention_id: String, reason: &str) -> Response {
    Response {
        intention_id,
        status: STATUS_ERROR.into(),
        error: Some(ResponseError {
            code: "cancelled".into(),
            message: format!("wrapper shutdown: {reason}"),
            ..ResponseError::default()
        }),
        ..Response::default()
    }
}

/// Waits for the final response. A `running` one is a heartbeat: it renews the inactivity budget and is reported to
/// `on_running` (its count from one, the time since the wait began). `None` when the budget ran out or the wait was dropped.
pub(crate) fn await_final(
    receiver: &Receiver<Response>,
    timeout: Option<Duration>,
    on_running: Option<&(dyn Fn(u32, Duration) + Send + Sync)>,
) -> Option<Response> {
    let started = Instant::now();
    let mut count = 0;
    loop {
        let next = match timeout {
            Some(timeout) => receiver.recv_timeout(timeout),
            None => receiver.recv().map_err(|_| RecvTimeoutError::Disconnected),
        };
        match next {
            Ok(response) if response.status == STATUS_RUNNING => {
                count += 1;
                if let Some(callback) = on_running {
                    callback(count, started.elapsed());
                }
            }
            Ok(response) => return Some(response),
            Err(_) => return None,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_wait_registered_after_cancel_all_fails_at_once() {
        let correlator = Correlator::default();
        let pending = correlator.register("first").unwrap();
        correlator.cancel_all("stopped");
        let response = pending.recv_timeout(Duration::from_secs(1)).unwrap();
        assert_eq!(response.error.unwrap().code, "cancelled");
        assert_eq!(correlator.closed(), Some("stopped"));
        assert!(correlator.register("late").is_err());
    }
}
