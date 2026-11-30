/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The errors of agentic_core (substrate/errors.py): a class, a code, a reason, a message and details. The class is the name the
//! Python implementation gives it, and a class is also each of its ancestors (`isinstance`).
//!
//! A failure that is not an AgenticError (Python raises ValueError, KeyError, a timeout...) has no code: it reaches the caller as the
//! generic failure of the wrapper runtime.

use std::fmt;

use brique_wrapper::{Map, Value};

#[derive(Clone, Debug, PartialEq)]
pub struct Fault {
    pub class: String,
    /// None for a failure that is not an AgenticError.
    pub code: Option<String>,
    pub reason: String,
    pub message: String,
    pub details: Map<String, Value>,
}

pub type Res<T> = Result<T, Fault>;

/// (class, parent, code, reason) of every class of agentic_core.
const CLASSES: &[(&str, &str, &str, &str)] = &[
    ("AgenticError", "", "internal", "agentic_failure"),
    ("InvalidRequest", "AgenticError", "invalid", "invalid_request"),
    ("NotFound", "AgenticError", "not_found", "not_found"),
    ("Refused", "AgenticError", "refused", "refused"),
    ("MessageParked", "Refused", "refused", "message_parked"),
    ("WaitTimeout", "Refused", "refused", "timeout"),
    ("RequestCancelled", "Refused", "refused", "cancelled"),
    ("RequestClosed", "Refused", "refused", "closed"),
    ("AlreadyAnswered", "Refused", "refused", "already_answered"),
    ("ConfigurationError", "AgenticError", "configuration", "pilot_configuration"),
    ("ConsistencyError", "AgenticError", "conflict", "consistency_failure"),
    ("IdentityConflict", "ConsistencyError", "conflict", "identity_conflict"),
    ("ConcurrencyError", "AgenticError", "conflict", "concurrency_failure"),
    ("RevisionMismatch", "AgenticError", "refused", "revision_mismatch"),
    ("LineCountMismatch", "RevisionMismatch", "refused", "line_count_mismatch"),
    ("BusyError", "AgenticError", "unavailable", "busy"),
    ("EngineError", "AgenticError", "internal", "engine_error"),
];

/// The classes an engine error comes back as, by its reason (BY_REASON of errors.py).
const BY_REASON: &[&str] = &[
    "InvalidRequest", "NotFound", "Refused", "ConsistencyError", "IdentityConflict", "ConcurrencyError", "MessageParked", "WaitTimeout",
    "RequestCancelled", "RequestClosed", "AlreadyAnswered",
];

fn class_entry(class: &str) -> Option<&'static (&'static str, &'static str, &'static str, &'static str)> {
    CLASSES.iter().find(|c| c.0 == class)
}

impl Fault {
    /// An AgenticError of a class, with its code and reason.
    pub fn new(class: &str, message: impl Into<String>, details: Map<String, Value>) -> Fault {
        let (_, _, code, reason) = class_entry(class).copied().unwrap_or(("AgenticError", "", "internal", "agentic_failure"));
        Fault { class: class.into(), code: Some(code.into()), reason: reason.into(), message: message.into(), details }
    }

    /// EngineError(code, reason, message, details).
    pub fn engine(code: &str, reason: &str, message: impl Into<String>, details: Map<String, Value>) -> Fault {
        Fault {
            class: "EngineError".into(),
            code: Some(if code.is_empty() { "internal".into() } else { code.into() }),
            reason: if reason.is_empty() { "engine_error".into() } else { reason.into() },
            message: message.into(),
            details,
        }
    }

    /// A failure that is not an AgenticError: `kind` is the name of the Python exception.
    pub fn other(kind: &str, message: impl Into<String>) -> Fault {
        Fault { class: kind.into(), code: None, reason: String::new(), message: message.into(), details: Map::new() }
    }

    /// ValueError, KeyError...: an unexpected failure of the code.
    pub fn bug(message: impl Into<String>) -> Fault {
        Fault::other("ValueError", message)
    }

    pub fn is_agentic(&self) -> bool {
        self.code.is_some()
    }

    /// `isinstance(self, class)`.
    pub fn is(&self, class: &str) -> bool {
        let mut current = self.class.as_str();
        loop {
            if current == class {
                return true;
            }
            match class_entry(current) {
                Some((_, parent, _, _)) if !parent.is_empty() => current = parent,
                _ => return false,
            }
        }
    }

    pub fn code(&self) -> &str {
        self.code.as_deref().unwrap_or("internal")
    }

    /// `str(exc)` of Python.
    pub fn text(&self) -> String {
        match &self.code {
            Some(code) => format!("{code}/{}: {}", self.reason, self.message),
            None => self.message.clone(),
        }
    }

    /// {code, message, details} of an engine error object.
    pub fn error_object(&self) -> Value {
        let mut out = Map::new();
        out.insert("code".into(), Value::from(self.code()));
        out.insert("message".into(), Value::from(self.message.clone()));
        out.insert("details".into(), Value::Object(self.details.clone()));
        Value::Object(out)
    }

    pub fn with_details(mut self, details: Map<String, Value>) -> Fault {
        self.details = details;
        self
    }
}

impl fmt::Display for Fault {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.text())
    }
}

impl std::error::Error for Fault {}

macro_rules! constructor {
    ($name:ident, $class:literal) => {
        pub fn $name(message: impl Into<String>, details: Map<String, Value>) -> Fault {
            Fault::new($class, message, details)
        }
    };
}

constructor!(invalid, "InvalidRequest");
constructor!(not_found, "NotFound");
constructor!(refused, "Refused");
constructor!(message_parked, "MessageParked");
constructor!(wait_timeout, "WaitTimeout");
constructor!(request_cancelled, "RequestCancelled");
constructor!(request_closed, "RequestClosed");
constructor!(already_answered, "AlreadyAnswered");
constructor!(consistency, "ConsistencyError");
constructor!(identity_conflict, "IdentityConflict");
constructor!(concurrency, "ConcurrencyError");
constructor!(revision_mismatch, "RevisionMismatch");
constructor!(line_count_mismatch, "LineCountMismatch");
constructor!(busy, "BusyError");
constructor!(agentic, "AgenticError");

/// Map the error object of an engine response to the most specific error (from_engine_error).
pub fn from_engine_error(error: &Value) -> Fault {
    let empty = Map::new();
    let error = error.as_object().unwrap_or(&empty);
    let code = text_or(error.get("code"), "internal");
    let message = text_or(error.get("message"), "engine error");
    let details = match error.get("details") {
        Some(Value::Object(d)) => d.clone(),
        _ => Map::new(),
    };
    let reason = match details.get("reason") {
        Some(Value::String(s)) => s.clone(),
        Some(Value::Null) | None => String::new(),
        Some(other) => super::py::str_of(other),
    };
    match reason.as_str() {
        "busy" | "loop busy" => return busy(message, details),
        "line_count_mismatch" => return line_count_mismatch(message, details),
        "revision_mismatch" | "revision not coherent" => return revision_mismatch(message, details),
        _ => {}
    }
    if let Some(class) = BY_REASON.iter().find(|c| class_entry(c).is_some_and(|e| e.3 == reason)) {
        return Fault::new(class, message, details);
    }
    if code == "not_found" {
        return not_found(message, details);
    }
    Fault::engine(&code, &reason, message, details)
}

/// `str(error.get(key, "") or default)`.
fn text_or(value: Option<&Value>, default: &str) -> String {
    if super::py::truthy(value) {
        super::py::str_of(value.unwrap_or(&Value::Null))
    } else {
        default.into()
    }
}

/// `{"key": value, ...}` for details.
#[macro_export]
macro_rules! details {
    () => { ::brique_wrapper::Map::new() };
    ($($key:literal : $value:expr),+ $(,)?) => {{
        let mut map = ::brique_wrapper::Map::new();
        $( map.insert($key.to_string(), ::brique_wrapper::json!($value)); )+
        map
    }};
}
