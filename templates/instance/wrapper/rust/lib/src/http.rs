/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The data plane of Matter leases: a one-shot HTTP or HTTPS transfer of a substance, authorized by the token of the lease.

use std::io::Read;
use std::time::Duration;

use serde_json::{Map, Value};

use crate::Error;

/// A transfer through a lease. The runtime uses HTTP(S); the tests give one of their own.
pub(crate) trait LeaseHttp: Send + Sync {
    /// Uploads `data` and returns the JSON object the engine answers (the committed revision).
    fn put(&self, url: &str, data: &[u8], timeout: Duration) -> Result<Map<String, Value>, Error>;
    /// Downloads at most `limit` bytes.
    fn get(&self, url: &str, limit: usize, timeout: Duration) -> Result<Vec<u8>, Error>;
}

/// The status of a refused transfer, so that a caller can tell a stale lease (409) from another failure.
#[derive(Debug)]
pub(crate) struct HttpStatus {
    pub status: u16,
    pub what: &'static str,
}

impl std::fmt::Display for HttpStatus {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "Matter {} HTTP {}", self.what, self.status)
    }
}

impl std::error::Error for HttpStatus {}

pub(crate) struct Ureq;

/// A lease URL carries a one-shot token: straight to the engine, never through a proxy of the environment (vector V13).
fn agent(timeout: Duration) -> ureq::Agent {
    ureq::AgentBuilder::new().timeout(timeout).try_proxy_from_env(false).build()
}

fn refused(err: ureq::Error, what: &'static str) -> Error {
    match err {
        ureq::Error::Status(status, _) => Box::new(HttpStatus { status, what }),
        // the URL carries the token of the lease: never repeat it
        ureq::Error::Transport(transport) => format!("Matter {what} failed: {}", transport.kind()).into(),
    }
}

impl LeaseHttp for Ureq {
    fn put(&self, url: &str, data: &[u8], timeout: Duration) -> Result<Map<String, Value>, Error> {
        let response = agent(timeout).put(url).send_bytes(data).map_err(|err| refused(err, "upload"))?;
        let mut body = Vec::new();
        response.into_reader().take(1 << 20).read_to_end(&mut body)?;
        match serde_json::from_slice(&body)? {
            Value::Object(map) => Ok(map),
            _ => Err("Matter upload answered no object".into()),
        }
    }

    fn get(&self, url: &str, limit: usize, timeout: Duration) -> Result<Vec<u8>, Error> {
        let response = agent(timeout).get(url).call().map_err(|err| refused(err, "download"))?;
        let mut body = Vec::new();
        response.into_reader().take(limit as u64 + 1).read_to_end(&mut body)?;
        Ok(body)
    }
}

/// The URL of a lease: `base_url` + `path` + `?tok=<token>`.
pub(crate) fn lease_url(handle: &Map<String, Value>) -> String {
    let text = |key: &str| handle.get(key).and_then(Value::as_str).unwrap_or("").trim().to_string();
    format!("{}{}?tok={}", text("base_url").trim_end_matches('/'), text("path"), query_escape(&text("tok")))
}

/// Escapes a query value as Go's `url.QueryEscape` does.
fn query_escape(value: &str) -> String {
    value
        .bytes()
        .map(|byte| match byte {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => (byte as char).to_string(),
            b' ' => "+".to_string(),
            other => format!("%{other:02X}"),
        })
        .collect()
}
