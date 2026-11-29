/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Reads, writes and subscriptions of the Matters the wrapper owns (`substance_mode=wrapper`, Wrapper.md §10).

use std::collections::HashMap;
use std::sync::Mutex;

use serde_json::{json, Map, Value};

use crate::errors::public;
use crate::registry::normalize_context;
use crate::{Address, Error, Outbound, OutboundParams, Runtime, MODE_WRAPPER, TYPE_MATTER};

#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct Subscription {
    pub id: String,
    pub matter_id: String,
    pub context: String,
    pub target: Address,
    pub owner: Address,
}

#[derive(Default)]
pub(crate) struct MatterManager {
    subscriptions: Mutex<HashMap<String, Subscription>>,
}

impl MatterManager {
    fn lock(&self) -> std::sync::MutexGuard<'_, HashMap<String, Subscription>> {
        self.subscriptions.lock().unwrap_or_else(|poisoned| poisoned.into_inner())
    }

    pub fn read(&self, runtime: &Runtime, context: &str, name: &str) -> Result<Map<String, Value>, Error> {
        let binding = runtime
            .registry()
            .matter(context, name)
            .ok_or_else(|| public("not_found", &format!("unknown wrapper matter {name}"), "unknown_matter"))?;
        let value = {
            let _guard = binding.lock.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
            let read = binding.read.as_ref().ok_or_else(|| format!("matter {name:?} is not readable"))?;
            read()?
        };
        let raw = match value {
            Value::String(text) => text.into_bytes(),
            other => serde_json::to_vec(&other)?,
        };
        let mut out = Map::new();
        out.insert("kind".into(), json!("inline"));
        out.insert("bytes".into(), json!(crate::ids::base64_encode(&raw)));
        out.insert("size".into(), json!(raw.len()));
        Ok(out)
    }

    pub fn write(
        &self,
        runtime: &Runtime,
        context: &str,
        name: &str,
        value: Value,
        outbound: &Outbound,
    ) -> Result<Map<String, Value>, Error> {
        let binding = runtime
            .registry()
            .matter(context, name)
            .ok_or_else(|| public("not_found", &format!("unknown wrapper matter {name}"), "unknown_matter"))?;
        {
            let _guard = binding.lock.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
            let write = binding.write.as_ref().ok_or_else(|| format!("matter {name:?} is not writable"))?;
            write(value.clone())?;
        }
        // the write is committed before anyone is notified
        let notified = if binding.notify_on_write { self.notify(context, name, &value, outbound) } else { 0 };
        let mut out = Map::new();
        out.insert("ok".into(), json!(true));
        out.insert("matter_id".into(), json!(name));
        out.insert("substance_mode".into(), json!(MODE_WRAPPER));
        out.insert("notified".into(), json!(notified));
        Ok(out)
    }

    /// Subscribing again with the same identifier and the same terms is accepted; other terms are refused.
    pub fn add(&self, subscription: Subscription) -> Result<(), Error> {
        let mut subscriptions = self.lock();
        match subscriptions.get(&subscription.id) {
            Some(existing) if *existing == subscription => Ok(()),
            Some(_) => Err(public("refused", "subscription identifier is already in use", "duplicate_sub_id")),
            None => {
                subscriptions.insert(subscription.id.clone(), subscription);
                Ok(())
            }
        }
    }

    /// Only the caller that subscribed may unsubscribe.
    pub fn remove(&self, id: &str, owner: &Address) -> Result<bool, Error> {
        let mut subscriptions = self.lock();
        match subscriptions.get(id) {
            None => Ok(false),
            Some(existing) if existing.owner != *owner => {
                Err(public("refused", "subscription belongs to another caller", "subscription_owner_mismatch"))
            }
            Some(_) => {
                subscriptions.remove(id);
                Ok(true)
            }
        }
    }

    fn notify(&self, context: &str, name: &str, value: &Value, outbound: &Outbound) -> usize {
        let context = normalize_context(context);
        let targets: Vec<Subscription> = self
            .lock()
            .values()
            .filter(|subscription| subscription.matter_id == name && normalize_context(&subscription.context) == context)
            .cloned()
            .collect();
        let mut notified = 0;
        for subscription in targets {
            let mut params = Map::new();
            params.insert("event".into(), json!("matter_written"));
            params.insert("op".into(), json!("write"));
            params.insert("matter_id".into(), json!(name));
            params.insert("substance_mode".into(), json!(MODE_WRAPPER));
            params.insert("value".into(), value.clone());
            let sent = outbound.emit_intention(OutboundParams {
                to_context: subscription.target.context,
                to_cap: subscription.target.cap,
                to_type: subscription.target.r#type,
                from_context: context.clone(),
                from_cap: "matter_event".into(),
                from_type: TYPE_MATTER.into(),
                params,
                ..OutboundParams::default()
            });
            // a failed delivery to one subscriber does not stop the others
            if sent.is_ok() {
                notified += 1;
            }
        }
        notified
    }
}

/// The value to write, from the params of a `matter.write` intention.
pub(crate) fn write_value(params: &Map<String, Value>) -> Result<Value, Error> {
    if let Some(value) = params.get("value").or_else(|| params.get("data")) {
        return Ok(value.clone());
    }
    if let Some(payload) = params.get("payload").and_then(Value::as_object) {
        if let Some(value) = payload.get("value") {
            return Ok(value.clone());
        }
        if payload.get("kind").and_then(Value::as_str) == Some("inline") {
            if let Some(encoded) = payload.get("bytes").and_then(Value::as_str).filter(|encoded| !encoded.is_empty()) {
                let bytes = crate::ids::base64_decode(encoded).map_err(|err| format!("invalid inline payload: {err}"))?;
                // JSON text is given as its value, other text as a string
                return match serde_json::from_slice(&bytes) {
                    Ok(value) => Ok(value),
                    Err(_) => String::from_utf8(bytes).map(Value::String).map_err(|_| "inline payload is not text".into()),
                };
            }
        }
    }
    Err("no writable value found in params".into())
}
