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
}

impl Correlator {
    fn lock(&self) -> std::sync::MutexGuard<'_, HashMap<String, Sender<Response>>> {
        self.pending.lock().unwrap_or_else(|poisoned| poisoned.into_inner())
    }

    pub fn register(&self, intention_id: &str) -> Result<Receiver<Response>, String> {
        let mut pending = self.lock();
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
        let pending = std::mem::take(&mut *self.lock());
        for (intention_id, sender) in pending {
            let _ = sender.send(Response {
                intention_id,
                status: STATUS_ERROR.into(),
                error: Some(ResponseError {
                    code: "cancelled".into(),
                    message: format!("wrapper shutdown: {reason}"),
                    ..ResponseError::default()
                }),
                ..Response::default()
            });
        }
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
