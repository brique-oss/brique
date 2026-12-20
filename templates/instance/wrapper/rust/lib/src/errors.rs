/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::fmt;

/// The error a handler or an outbound call returns. Any error converts into it with `?`.
pub type Error = Box<dyn std::error::Error + Send + Sync + 'static>;

/// Whether an error is a refused connection to the engine: the wrapper was started while its context was not
/// listening, and exits quietly. The kind of the error is read, never its words (review X3-10).
pub fn is_connection_refused(err: &Error) -> bool {
    err.downcast_ref::<std::io::Error>().is_some_and(|io| io.kind() == std::io::ErrorKind::ConnectionRefused)
}

/// What a capacity handler returns: the payload of the response, or an error.
pub type HandlerResult = Result<serde_json::Value, Error>;

/// An error whose code, message and reason are sent as they are to the caller. Any other error a handler returns is answered with
/// a generic `internal` failure carrying an `error_id`, its text kept in the wrapper log.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct PublicError {
    pub code: String,
    pub message: String,
    pub reason: String,
}

impl PublicError {
    pub fn new(code: impl Into<String>, message: impl Into<String>, reason: impl Into<String>) -> Self {
        PublicError { code: code.into(), message: message.into(), reason: reason.into() }
    }
}

impl fmt::Display for PublicError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.message)
    }
}

impl std::error::Error for PublicError {}

/// An awaited outbound intention got no final response within its inactivity budget. It is never asked again by the runtime:
/// the callee may have run it.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Timeout {
    pub intention_id: String,
}

impl fmt::Display for Timeout {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "outbound intention timeout: {}", self.intention_id)
    }
}

impl std::error::Error for Timeout {}

pub(crate) fn public(code: &str, message: &str, reason: &str) -> Error {
    Box::new(PublicError::new(code, message, reason))
}
