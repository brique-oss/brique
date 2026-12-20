/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! One transient failure of a provider is not a failure of the inference. An inference is a read: asking again costs only the
//! tokens of the failed attempt. A rate limit (429), an overloaded provider (529), a server error (5xx), a request timeout
//! (408) or a broken connection is asked again, waiting longer each time (the Retry-After of the provider when it gives one).
//! Any other answer is returned at once: a refusal (400, 401, 403...) will not change by waiting.

use std::time::{Duration, Instant};

use brique_wrapper::{Error, Value};

pub const RETRIABLE_STATUS: [u16; 7] = [408, 429, 500, 502, 503, 504, 529];
pub const ATTEMPTS: u32 = 3;
pub const BASE_DELAY_S: f64 = 1.0;
pub const MAX_DELAY_S: f64 = 20.0;

/// The answer of a provider: its status, its Retry-After and its body.
pub struct Answer {
    pub status: u16,
    pub retry_after: Option<String>,
    pub body: String,
}

/// A connection that broke before any answer (asked again like a retriable status).
#[derive(Debug)]
pub struct Transport(pub String);

impl std::fmt::Display for Transport {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "provider connection failed: {}", self.0)
    }
}

impl std::error::Error for Transport {}

/// Posts a JSON body; the runtime uses HTTPS, the tests a provider of their own.
pub trait Poster {
    fn post(&self, url: &str, headers: &[(&str, String)], body: &Value) -> Result<Answer, Transport>;
}

/// How long to wait before the next attempt (attempt counts from 0).
pub fn delay_s(attempt: u32, retry_after: Option<&str>) -> f64 {
    if let Some(value) = retry_after.and_then(|text| text.trim().parse::<f64>().ok()) {
        return value.min(MAX_DELAY_S);
    }
    (BASE_DELAY_S * 2f64.powi(attempt as i32)).min(MAX_DELAY_S)
}

/// The answer of the last attempt: the caller reads its status. A broken connection that persists is an error.
pub fn post_with_retry(
    poster: &dyn Poster,
    url: &str,
    headers: &[(&str, String)],
    body: &Value,
    attempts: u32,
    sleep: &mut dyn FnMut(f64),
) -> Result<Answer, Error> {
    for attempt in 0..attempts {
        let last = attempt + 1 == attempts;
        match poster.post(url, headers, body) {
            Err(broken) if last => return Err(Box::new(broken)),
            Err(_) => sleep(delay_s(attempt, None)),
            Ok(answer) if RETRIABLE_STATUS.contains(&answer.status) && !last => {
                sleep(delay_s(attempt, answer.retry_after.as_deref()))
            }
            Ok(answer) => return Ok(answer),
        }
    }
    Err("unreachable".into())
}

/// The providers over HTTPS.
/// Every attempt ends by `deadline`: the whole exchange, attempts included, is bounded. A proxy of the environment given to
/// this wrapper (`HTTPS_PROXY`, `HTTP_PROXY`, `ALL_PROXY`, by `run.inherit_env`) is followed, as in Python (X4-14); the
/// certificate bundle of `SSL_CERT_FILE` replaces the system's roots (rustls-native-certs).
pub struct Https {
    pub deadline: Instant,
}

impl Https {
    /// The time left before the deadline, None once it has passed.
    pub fn remaining(&self) -> Option<Duration> {
        self.deadline.checked_duration_since(Instant::now()).filter(|left| !left.is_zero())
    }
}

impl Poster for Https {
    fn post(&self, url: &str, headers: &[(&str, String)], body: &Value) -> Result<Answer, Transport> {
        let left = self.remaining().ok_or_else(|| Transport("timed out".into()))?;
        let agent = ureq::AgentBuilder::new()
            .redirects(0)
            .timeout(left)
            .try_proxy_from_env(true)
            .build();
        let mut request = agent.post(url);
        for (name, value) in headers {
            request = request.set(name, value);
        }
        let text = serde_json::to_string(body).map_err(|err| Transport(err.to_string()))?;
        let response = match request.send_string(&text) {
            Ok(response) => response,
            Err(ureq::Error::Status(_, response)) => response,
            Err(ureq::Error::Transport(transport)) => return Err(Transport(transport.kind().to_string())),
        };
        let status = response.status();
        let retry_after = response.header("retry-after").map(str::to_string);
        let body = response.into_string().map_err(|err| Transport(err.to_string()))?;
        Ok(Answer { status, retry_after, body })
    }
}

/// Waits for real.
pub fn sleep_s(seconds: f64) {
    std::thread::sleep(Duration::from_secs_f64(seconds.max(0.0)));
}
