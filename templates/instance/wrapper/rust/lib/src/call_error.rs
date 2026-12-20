/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The errors of a call, typed by what a caller reacts to (Wrapper.md §14.1.2, vectors/errors.json). The reason decides first, the
//! code when the reason says nothing known.

use std::fmt;

use serde_json::{Map, Value};

/// What a caller does about an error.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ErrorKind {
    /// The callee refused the call before running it because it is busy: nothing was done. The runtime already asked again; this
    /// is what is left when it stayed busy.
    Busy,
    /// The Matter changed since it was read: read it again.
    RevisionMismatch,
    /// The journal has more lines than `expected_line_count` (it is also a revision mismatch).
    LineCountMismatch,
    /// The connection of the callee dropped under an awaited call: the outcome is unknown, never ask again blindly.
    ConnectionLost,
    NotFound,
    Other,
}

impl ErrorKind {
    pub fn as_str(self) -> &'static str {
        match self {
            ErrorKind::Busy => "busy",
            ErrorKind::RevisionMismatch => "revision_mismatch",
            ErrorKind::LineCountMismatch => "line_count_mismatch",
            ErrorKind::ConnectionLost => "connection_lost",
            ErrorKind::NotFound => "not_found",
            ErrorKind::Other => "other",
        }
    }
}

/// The error response of a call: the code, the message and the details the callee gave.
#[derive(Clone, Debug, PartialEq)]
pub struct CallError {
    pub code: String,
    pub message: String,
    pub details: Map<String, Value>,
}

impl CallError {
    /// An error a capacity answers on purpose: it reaches the caller with this code, message and details (put the `reason` in
    /// the details).
    pub fn new(code: impl Into<String>, message: impl Into<String>, details: Map<String, Value>) -> Self {
        CallError { code: code.into(), message: message.into(), details }
    }

    /// The `CallError` of the error object of an engine response; a missing field has its default.
    pub fn from_value(object: &Value) -> Self {
        let mut failure = CallError { code: "internal".into(), message: "engine error".into(), details: Map::new() };
        let Some(record) = object.as_object() else {
            return failure;
        };
        if let Some(code) = record.get("code").and_then(Value::as_str).filter(|code| !code.is_empty()) {
            failure.code = code.into();
        }
        if let Some(message) = record.get("message").and_then(Value::as_str).filter(|message| !message.is_empty()) {
            failure.message = message.into();
        }
        if let Some(details) = record.get("details").and_then(Value::as_object) {
            failure.details = details.clone();
        }
        failure
    }

    /// `details.reason`, "" when there is none.
    pub fn reason(&self) -> &str {
        self.details.get("reason").and_then(Value::as_str).unwrap_or("")
    }

    pub fn kind(&self) -> ErrorKind {
        match self.reason() {
            "busy" | "loop busy" => return ErrorKind::Busy,
            "line_count_mismatch" => return ErrorKind::LineCountMismatch,
            "revision_mismatch" | "revision not coherent" => return ErrorKind::RevisionMismatch,
            "connection_lost" => return ErrorKind::ConnectionLost,
            _ => {}
        }
        if self.code == "not_found" {
            ErrorKind::NotFound
        } else {
            ErrorKind::Other
        }
    }

    /// True when the call may have been executed: asking again blindly could do it twice. The reason connection_lost says
    /// so, and so does details.outcome "unknown" set by the engine (review X3-01).
    pub fn outcome_unknown(&self) -> bool {
        self.kind() == ErrorKind::ConnectionLost || self.details.get("outcome").and_then(Value::as_str) == Some("unknown")
    }

    pub fn is_busy(&self) -> bool {
        self.kind() == ErrorKind::Busy
    }
}

impl fmt::Display for CallError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.message)
    }
}

impl std::error::Error for CallError {}

fn kind_of(err: &(dyn std::error::Error + 'static)) -> Option<ErrorKind> {
    err.downcast_ref::<CallError>().map(CallError::kind)
}

/// The Matter changed since it was read (a line count mismatch is one too).
pub fn is_revision_mismatch(err: &(dyn std::error::Error + 'static)) -> bool {
    matches!(kind_of(err), Some(ErrorKind::RevisionMismatch | ErrorKind::LineCountMismatch))
}

/// The journal has more lines than `expected_line_count`.
pub fn is_line_count_mismatch(err: &(dyn std::error::Error + 'static)) -> bool {
    kind_of(err) == Some(ErrorKind::LineCountMismatch)
}

/// The callee refused the call before running it because it is busy, and stayed so after the attempts.
pub fn is_busy(err: &(dyn std::error::Error + 'static)) -> bool {
    kind_of(err) == Some(ErrorKind::Busy)
}

/// A guarded update lost the race on every attempt (code conflict, reason concurrency_failure).
pub fn is_concurrency_exhausted(err: &(dyn std::error::Error + 'static)) -> bool {
    err.downcast_ref::<CallError>().is_some_and(|e| e.code == "conflict" && e.reason() == "concurrency_failure")
}

/// The Matter or the capacity does not exist.
pub fn is_not_found(err: &(dyn std::error::Error + 'static)) -> bool {
    kind_of(err) == Some(ErrorKind::NotFound)
}

/// The call may have been executed.
pub fn is_outcome_unknown(err: &(dyn std::error::Error + 'static)) -> bool {
    kind_of(err) == Some(ErrorKind::ConnectionLost)
}
