/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The Brique message envelope as it travels between the engine and a wrapper.

use serde::{Deserialize, Deserializer, Serialize};
use serde_json::{Map, Value};

/// A null or missing field reads as the default value, as in the other runtimes.
fn null_default<'de, D, T>(deserializer: D) -> Result<T, D::Error>
where
    D: Deserializer<'de>,
    T: Default + Deserialize<'de>,
{
    Ok(Option::<T>::deserialize(deserializer)?.unwrap_or_default())
}

/// An object field that is not an object reads as empty.
fn lenient_map<'de, D: Deserializer<'de>>(deserializer: D) -> Result<Map<String, Value>, D::Error> {
    Ok(match Value::deserialize(deserializer)? {
        Value::Object(map) => map,
        _ => Map::new(),
    })
}

/// An error object that is not an object reads as absent.
fn lenient_error<'de, D: Deserializer<'de>>(deserializer: D) -> Result<Option<ResponseError>, D::Error> {
    Ok(match Value::deserialize(deserializer)? {
        Value::Object(map) => Some(ResponseError::from_map(&map)),
        _ => None,
    })
}

/// Identifies a context, capability and type endpoint.
#[derive(Clone, Debug, Default, PartialEq, Eq, Hash, Serialize, Deserialize)]
pub struct Address {
    #[serde(default, deserialize_with = "null_default")]
    pub context: String,
    #[serde(default, deserialize_with = "null_default")]
    pub cap: String,
    #[serde(rename = "type", default, deserialize_with = "null_default")]
    pub r#type: String,
}

impl Address {
    pub fn new(context: impl Into<String>, cap: impl Into<String>, r#type: impl Into<String>) -> Self {
        Address { context: context.into(), cap: cap.into(), r#type: r#type.into() }
    }

    /// The address of a user capacity.
    pub fn user(context: impl Into<String>, cap: impl Into<String>) -> Self {
        Address::new(context, cap, crate::TYPE_USER)
    }
}

/// Root and parent intention identifiers.
#[derive(Clone, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct Correlation {
    #[serde(default, deserialize_with = "null_default")]
    pub root_intention_id: String,
    #[serde(default, deserialize_with = "null_default")]
    pub parent_intention_id: String,
}

/// The inner intention payload.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct Intention {
    #[serde(default, deserialize_with = "null_default")]
    pub intention_id: String,
    #[serde(default, deserialize_with = "null_default")]
    pub await_response: bool,
    #[serde(default, deserialize_with = "null_default")]
    pub to: Address,
    #[serde(default, deserialize_with = "null_default")]
    pub from: Address,
    #[serde(default, deserialize_with = "lenient_map", skip_serializing_if = "Map::is_empty")]
    pub identity: Map<String, Value>,
    #[serde(default, deserialize_with = "lenient_map", skip_serializing_if = "Map::is_empty")]
    pub params: Map<String, Value>,
    #[serde(default, deserialize_with = "null_default", skip_serializing_if = "Vec::is_empty")]
    pub matters: Vec<Value>,
    #[serde(default, deserialize_with = "null_default")]
    pub correlation: Correlation,
}

/// The error object of a response.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct ResponseError {
    #[serde(default, deserialize_with = "null_default")]
    pub origin: String,
    #[serde(default, deserialize_with = "null_default")]
    pub code: String,
    #[serde(default, deserialize_with = "null_default")]
    pub message: String,
    #[serde(default, deserialize_with = "lenient_map", skip_serializing_if = "Map::is_empty")]
    pub details: Map<String, Value>,
}

impl ResponseError {
    fn from_map(map: &Map<String, Value>) -> Self {
        let text = |key: &str| map.get(key).and_then(Value::as_str).unwrap_or_default().to_string();
        ResponseError {
            origin: text("origin"),
            code: text("code"),
            message: text("message"),
            details: map.get("details").and_then(Value::as_object).cloned().unwrap_or_default(),
        }
    }
}

/// The inner response payload.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct Response {
    #[serde(default, deserialize_with = "null_default")]
    pub intention_id: String,
    #[serde(default, deserialize_with = "null_default")]
    pub to: Address,
    #[serde(default, deserialize_with = "null_default")]
    pub from: Address,
    #[serde(default, deserialize_with = "lenient_map", skip_serializing_if = "Map::is_empty")]
    pub identity: Map<String, Value>,
    #[serde(default, deserialize_with = "null_default")]
    pub status: String,
    #[serde(default, deserialize_with = "lenient_map", skip_serializing_if = "Map::is_empty")]
    pub payload: Map<String, Value>,
    #[serde(default, deserialize_with = "lenient_error", skip_serializing_if = "Option::is_none")]
    pub error: Option<ResponseError>,
}

/// The top-level Brique message envelope.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct Envelope {
    #[serde(default, deserialize_with = "null_default")]
    pub kind: String,
    #[serde(default, deserialize_with = "null_default")]
    pub ts: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub intention: Option<Intention>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub response: Option<Response>,
}

impl Envelope {
    pub fn intention(intention: Intention) -> Self {
        Envelope { kind: crate::KIND_INTENTION.into(), ts: crate::ids::utc_now(), intention: Some(intention), response: None }
    }

    pub fn response(response: Response) -> Self {
        Envelope { kind: crate::KIND_RESPONSE.into(), ts: crate::ids::utc_now(), intention: None, response: Some(response) }
    }
}
