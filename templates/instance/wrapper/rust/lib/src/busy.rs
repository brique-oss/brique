/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! A callee that is busy refuses BEFORE running the call (the Matter loop of the engine, the pending-work queue of a wrapper):
//! asking again is safe. A call that timed out is never asked again, it may have run. Wrapper.md §14.1.1, vectors/busy_retry.json.

use std::time::Duration;

use crate::settings;

#[cfg(test)]
pub(crate) fn is_busy_response(response: &crate::Response) -> bool {
    response.status == crate::STATUS_ERROR
        && response.error.as_ref().is_some_and(|error| {
            crate::CallError { code: error.code.clone(), message: String::new(), details: error.details.clone() }.is_busy()
        })
}

/// Attempts in all (the first included) of a call refused busy.
pub(crate) fn busy_attempts() -> u32 {
    settings::setting_int("BRIQUE_BUSY_ATTEMPTS").clamp(1, i64::from(u32::MAX)) as u32
}

/// The pause after the refusal of attempt number `attempt` (0 for the first); `random` is a number in [0, 1).
pub(crate) fn busy_pause_with(attempt: u32, random: f64, base_ms: i64, cap_ms: i64) -> Duration {
    let ms = (cap_ms as f64).min(base_ms as f64 * 2f64.powi(attempt.min(30) as i32));
    Duration::from_secs_f64((ms * (0.5 + random)).max(0.0) / 1000.0)
}

pub(crate) fn random_pause(attempt: u32) -> Duration {
    busy_pause_with(
        attempt,
        crate::ids::random_unit(),
        settings::setting_int("BRIQUE_BUSY_BASE_MS"),
        settings::setting_int("BRIQUE_BUSY_CAP_MS"),
    )
}
