/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The semantic Matter client of a wrapper (Wrapper.md §14.1.5): read, write, append and guarded update of the Matters of a
//! context, from inside a running capacity. A substance is served inline or through a one-shot HTTP lease, a write is guarded by
//! `expected_revision`, an append to a journal by `expected_line_count`, and a read-compute-write that lost a race starts again.
//! The rules are shared by every runtime and fixed by vectors/matter_client.json.

use std::time::Duration;

use serde_json::{json, Map, Value};

use crate::http::HttpStatus;
use crate::transit::CallScope;
use crate::{settings, CallError, Error, Runtime};

/// The biggest block `matter.append` takes inline (the engine takes 256 KiB); a bigger one goes through its HTTP lease.
pub const INLINE_APPEND_MAX: usize = 240 * 1024;

/// The parsed substance of a Matter (a JSON object) with its descriptor and revision.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct MatterView {
    pub id: String,
    pub content: Map<String, Value>,
    pub descriptor: Map<String, Value>,
    pub brique: Map<String, Value>,
    pub revision: i64,
}

/// A range of lines of a line-framed (JSON Lines) Matter, each line parsed, with the committed dimensions.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct LinesView {
    pub lines: Vec<Map<String, Value>>,
    pub total_lines: i64,
    pub revision: i64,
    pub offset: i64,
}

/// The error of a guarded update that lost the race on every one of its `BRIQUE_CAS_ATTEMPTS` attempts, as in every runtime: a
/// [`CallError`] with code `conflict`, reason `concurrency_failure` and details `what` and `attempts` (see `is_concurrency_exhausted`). A
/// handler that returns it answers its caller with that typed error.
fn concurrency_exhausted(matter_id: &str, attempts: i64) -> Error {
    let mut details = Map::new();
    details.insert("reason".into(), json!("concurrency_failure"));
    details.insert("what".into(), json!(matter_id));
    details.insert("attempts".into(), json!(attempts));
    Box::new(CallError::new("conflict", format!("revision conflicts on {matter_id} exhausted {attempts} attempts"), details))
}

fn consistency(message: &str, cause: &str, extra: &[(&str, Value)]) -> Error {
    let mut details = Map::new();
    details.insert("reason".into(), json!("consistency_failure"));
    details.insert("cause".into(), json!(cause));
    for (key, value) in extra {
        details.insert((*key).into(), value.clone());
    }
    Box::new(CallError { code: "conflict".into(), message: message.into(), details })
}

/// The revision of a Matter from its `brique` part: a number, or its decimal string; 0 when there is none.
pub(crate) fn revision_of(brique: &Value) -> i64 {
    match brique.get("revision") {
        Some(Value::Number(number)) => number.as_i64().or_else(|| number.as_f64().map(|f| f as i64)).unwrap_or(0),
        Some(Value::String(text)) => text.trim().parse().unwrap_or(0),
        _ => 0,
    }
}

#[derive(Debug, PartialEq, Eq)]
pub(crate) enum Substance {
    Inline(String),
    Lease(String),
}

/// The URL of a lease. The engine nests it under `data.http`, its descriptor documents the fields flat: both are accepted.
pub(crate) fn matter_lease_url(handle: &Value) -> Result<String, Error> {
    let handle = handle.get("http").filter(|nested| nested.is_object()).unwrap_or(handle);
    let text = |key: &str| handle.get(key).and_then(Value::as_str).unwrap_or("").to_string();
    let (base, path, token) = (text("base_url"), text("path"), text("tok"));
    if base.is_empty() || path.is_empty() || token.is_empty() {
        return Err(consistency("the Matter lease is malformed", "malformed_lease", &[]));
    }
    let mut handle = Map::new();
    handle.insert("base_url".into(), json!(base));
    handle.insert("path".into(), json!(path));
    handle.insert("tok".into(), json!(token));
    Ok(crate::http::lease_url(&handle))
}

pub(crate) fn classify_substance(data: &Value) -> Result<Substance, Error> {
    let Some(record) = data.as_object() else {
        return Err(consistency("the Matter has no readable substance", "no_substance", &[]));
    };
    if record.get("kind").and_then(Value::as_str) == Some("http") {
        return matter_lease_url(data).map(Substance::Lease);
    }
    match record.get("bytes") {
        Some(Value::String(text)) => Ok(Substance::Inline(text.clone())),
        _ => Err(consistency("the Matter substance is not text", "not_text", &[])),
    }
}

/// The lines of a journal: one JSON object per line, blank lines skipped.
pub(crate) fn parse_lines(text: &Value) -> Result<Vec<Map<String, Value>>, Error> {
    let raw = match text {
        Value::Null => return Ok(Vec::new()),
        Value::String(raw) => raw,
        _ => return Err(consistency("the journal substance is not text", "not_text", &[])),
    };
    let mut out = Vec::new();
    for line in raw.split('\n').filter(|line| !line.trim().is_empty()) {
        match serde_json::from_str::<Value>(line) {
            Ok(Value::Object(record)) => out.push(record),
            Ok(_) => return Err(consistency("a journal line is not a JSON object", "invalid_line", &[])),
            Err(_) => return Err(consistency("a journal line is not valid JSON", "invalid_line", &[])),
        }
    }
    Ok(out)
}

/// The block appended to a journal: one compact JSON document per line (keys in their order, no escaping of `<`, `>`, `&` or
/// of non-ASCII), each ending with LF.
pub(crate) fn dump_lines(lines: &[Map<String, Value>]) -> Result<String, Error> {
    let mut out = String::new();
    for line in lines {
        out.push_str(&serde_json::to_string(line)?);
        out.push('\n');
    }
    Ok(out)
}

/// Run a guarded operation until it succeeds or exhausts its attempts. A step
/// returns `Ok(None)` on a revision conflict. Other errors leave the loop immediately.
pub fn retry_on_conflict<T, E>(
    attempts: i64,
    mut step: impl FnMut() -> Result<Option<T>, E>,
    mut pause: impl FnMut(u32),
) -> Result<Option<T>, E> {
    for attempt in 0..attempts.max(1) {
        if let Some(result) = step()? {
            return Ok(Some(result));
        }
        pause(attempt.min(u32::MAX as i64) as u32);
    }
    Ok(None)
}

/// Random backoff for a lost revision race. The bound doubles on each attempt up to the cap.
pub fn guarded_write_pause(attempt: u32, random: f64, base_ms: i64, cap_ms: i64) -> Duration {
    let bound = cap_ms.min(base_ms.saturating_mul(1i64 << attempt.min(30))) as f64;
    Duration::from_secs_f64((random * bound).max(0.0) / 1000.0)
}

/// The parameters of `matter.write`. A revision is a nanosecond timestamp (above 2^53): its decimal string is exact whatever the
/// JSON number handling of the engine's caller. `None` writes without a guard.
pub(crate) fn write_params(matter_id: &str, data: &str, expected_revision: Option<i64>) -> Map<String, Value> {
    let mut params = Map::new();
    params.insert("matter_id".into(), json!(matter_id));
    params.insert("data".into(), json!(data));
    if let Some(revision) = expected_revision {
        params.insert("expected_revision".into(), json!(revision.to_string()));
    }
    params
}

fn parse_content(matter_id: &str, text: &str) -> Result<Map<String, Value>, Error> {
    if text.trim().is_empty() {
        return Err(consistency("the Matter substance is empty", "empty", &[("matter_id", json!(matter_id))]));
    }
    match serde_json::from_str::<Value>(text) {
        Ok(Value::Object(content)) => Ok(content),
        Ok(_) => Err(consistency("the Matter substance is not a JSON object", "not_object", &[("matter_id", json!(matter_id))])),
        Err(_) => Err(consistency("the Matter substance is not valid JSON", "invalid_json", &[("matter_id", json!(matter_id))])),
    }
}

fn object(value: Option<&Value>) -> Map<String, Value> {
    value.and_then(Value::as_object).cloned().unwrap_or_default()
}

fn unstable(matter_id: &str) -> Error {
    consistency("the substance kept changing while it was being fetched", "unstable", &[("matter_id", json!(matter_id))])
}

/// Reads and writes the Matters of one context, from inside a running capacity: its calls are children of the intention being
/// served. Errors are the typed ones of [`CallError`] (`is_revision_mismatch`, `is_line_count_mismatch`, `is_not_found`...).
#[derive(Clone)]
pub struct MatterClient {
    runtime: Runtime,
    scope: CallScope,
    context: String,
}

impl MatterClient {
    pub(crate) fn new(runtime: Runtime, scope: CallScope, context: String) -> MatterClient {
        MatterClient { runtime, scope, context }
    }

    /// The client of the Matters of `context` for work of the wrapper itself, outside the call it serves (a task that outlives the call,
    /// as Python's `MatterClient(runtime, context, from_cap=..., from_context=...)`): its calls carry the capacity `from_cap` of
    /// `from_context` (relative to the wrapper root) as their origin, and the wrapper's own authority, never a delegation.
    pub fn own(runtime: &Runtime, context: &str, from_context: &str, from_cap: &str) -> MatterClient {
        let origin =
            crate::Intention { to: crate::Address::new(from_context, from_cap, crate::TYPE_EXECUTION), ..Default::default() };
        MatterClient::new(
            runtime.clone(),
            CallScope { intention: Some(std::sync::Arc::new(origin)), ..Default::default() },
            context.into(),
        )
    }

    /// The same client for the Matters of another context.
    pub fn in_context(&self, context: &str) -> MatterClient {
        MatterClient { runtime: self.runtime.clone(), scope: self.scope.clone(), context: context.into() }
    }

    /// The context whose Matters this client reads and writes.
    pub fn context(&self) -> &str {
        &self.context
    }

    fn call(&self, cap: &str, params: Value) -> Result<Map<String, Value>, Error> {
        let params = params.as_object().cloned().unwrap_or_default();
        self.runtime.transit()?.matter_call(&self.runtime, &self.context, cap, params, &self.scope)
    }

    fn lease_timeout() -> Duration {
        Duration::from_millis(settings::setting_int("BRIQUE_LEASE_TIMEOUT_MS").max(1) as u64)
    }

    fn retries() -> i64 {
        settings::setting_int("BRIQUE_LEASE_RETRIES").max(1)
    }

    /// The text of a substance; `None` when its lease went stale (the Matter changed meanwhile: read it again).
    fn text(&self, data: &Value) -> Result<Option<String>, Error> {
        let url = match classify_substance(data)? {
            Substance::Inline(text) => return Ok(Some(text)),
            Substance::Lease(url) => url,
        };
        let http = self.runtime.transit()?.lease_http();
        match http.get(&url, usize::MAX - 1, Self::lease_timeout()) {
            Ok(body) => {
                String::from_utf8(body).map(Some).map_err(|_| consistency("the Matter substance is not text", "not_text", &[]))
            }
            Err(err) => match err.downcast_ref::<HttpStatus>() {
                Some(status) if status.status == 409 => Ok(None),
                Some(status) => Err(consistency(
                    &format!("the substance lease was refused (HTTP {})", status.status),
                    "lease_refused",
                    &[("status", json!(status.status))],
                )),
                None => Err(consistency(&format!("the substance lease could not be fetched: {err}"), "lease_unreachable", &[])),
            },
        }
    }

    fn view(&self, matter_id: &str, payload: &Map<String, Value>) -> Result<Option<MatterView>, Error> {
        let Some(text) = self.text(payload.get("data").unwrap_or(&Value::Null))? else {
            return Ok(None);
        };
        let brique = object(payload.get("brique"));
        Ok(Some(MatterView {
            id: matter_id.into(),
            content: parse_content(matter_id, &text)?,
            descriptor: object(payload.get("functional")),
            revision: revision_of(&Value::Object(brique.clone())),
            brique,
        }))
    }

    /// The parsed substance (a JSON object) with its revision: inline up to 256 KiB, through a one-shot HTTP lease beyond. A
    /// stale lease is read again, `BRIQUE_LEASE_RETRIES` times at most.
    pub fn read(&self, matter_id: &str) -> Result<MatterView, Error> {
        for _ in 0..Self::retries() {
            let payload = self.call("matter.read", json!({"matter_id": matter_id, "read_mode": "functional|data|brique"}))?;
            if let Some(view) = self.view(matter_id, &payload)? {
                return Ok(view);
            }
        }
        Err(unstable(matter_id))
    }

    /// The substance exactly as the text it is, nothing parsed.
    pub fn read_text(&self, matter_id: &str) -> Result<String, Error> {
        for _ in 0..Self::retries() {
            let payload = self.call("matter.read", json!({"matter_id": matter_id, "read_mode": "data"}))?;
            if let Some(text) = self.text(payload.get("data").unwrap_or(&Value::Null))? {
                return Ok(text);
            }
        }
        Err(unstable(matter_id))
    }

    /// Several Matters in ONE engine request, in the order given. A missing Matter is a `not_found` error, like `read`.
    pub fn read_many(&self, matter_ids: &[&str]) -> Result<Vec<MatterView>, Error> {
        let payload = self.call("matter.read_batch", json!({"matter_ids": matter_ids, "read_mode": "functional|data|brique"}))?;
        let items = payload.get("result").and_then(Value::as_array).cloned().unwrap_or_default();
        if items.len() != matter_ids.len() {
            return Err(consistency("the batch read answered another number of Matters than asked", "batch_size", &[]));
        }
        let mut views = Vec::with_capacity(items.len());
        for (item, matter_id) in items.iter().zip(matter_ids) {
            let item = object(Some(item));
            if item.get("ok").and_then(Value::as_bool) != Some(true) {
                return Err(Box::new(CallError::from_value(item.get("error").unwrap_or(&Value::Null))));
            }
            match self.view(matter_id, &item)? {
                Some(view) => views.push(view),
                None => views.push(self.read(matter_id)?), // a stale lease: read that Matter again
            }
        }
        Ok(views)
    }

    /// Whether the Matter exists.
    pub fn exists(&self, matter_id: &str) -> Result<bool, Error> {
        let payload = self.call("matter.exists", json!({"matter_id": matter_id}))?;
        Ok(payload.get("exist").and_then(Value::as_bool).unwrap_or(false))
    }

    /// The objective part of the meaning of a Matter (its name, its type), without reading its substance.
    pub fn objective(&self, matter_id: &str) -> Result<Map<String, Value>, Error> {
        let payload = self.call("matter.read", json!({"matter_id": matter_id, "read_mode": "meaning"}))?;
        Ok(object(payload.get("meaning").and_then(|meaning| meaning.get("objective"))))
    }

    /// Makes a Matter and returns its revision. With no content it is created with no substance (a journal: line-framed, empty).
    pub fn create(&self, matter_id: &str, descriptor: Value, content: Option<&Map<String, Value>>) -> Result<i64, Error> {
        let mut params = json!({"matter_id": matter_id, "matter": descriptor});
        if let Some(content) = content {
            params["payload"] = json!(serde_json::to_string_pretty(content)?);
        }
        let payload = self.call("matter.create", params)?;
        Ok(revision_of(&Value::Object(payload)))
    }

    /// One atomic write of the whole content, guarded by `expected_revision` (a revision mismatch when the Matter moved on);
    /// `None` for no guard. Returns the new revision.
    pub fn write(&self, matter_id: &str, content: &Map<String, Value>, expected_revision: Option<i64>) -> Result<i64, Error> {
        let data = serde_json::to_string_pretty(content)?;
        let payload = self.call("matter.write", Value::Object(write_params(matter_id, &data, expected_revision)))?;
        Ok(revision_of(&Value::Object(payload)))
    }

    /// Removes the Matter.
    pub fn delete(&self, matter_id: &str) -> Result<(), Error> {
        self.call("matter.delete", json!({"matter_id": matter_id})).map(|_| ())
    }

    /// The revision and the total of lines of a line-framed Matter, without reading its substance.
    pub fn stat(&self, matter_id: &str) -> Result<(i64, i64), Error> {
        let payload = self.call("matter.stat", json!({"matter_id": matter_id}))?;
        Ok((revision_of(&Value::Object(payload.clone())), payload.get("total_lines").and_then(Value::as_i64).unwrap_or(0)))
    }

    /// A range of lines (`offset` is 0-based): inline up to 256 KiB, through a one-shot HTTP lease beyond.
    pub fn read_lines(&self, matter_id: &str, offset: i64, length: i64) -> Result<LinesView, Error> {
        let params = json!({"matter_id": matter_id, "read_mode": "data|brique", "data_range": {"unit": "lines", "offset": offset, "length": length}});
        for _ in 0..Self::retries() {
            let payload = self.call("matter.read", params.clone())?;
            let data = payload.get("data").cloned().unwrap_or(Value::Null);
            let Some(text) = self.text(&data)? else {
                continue;
            };
            let lines = parse_lines(&Value::String(text))?;
            let brique = payload.get("brique").cloned().unwrap_or(Value::Null);
            let total =
                data.get("total_lines").or_else(|| brique.get("substance_line_count")).and_then(Value::as_i64).unwrap_or(0);
            return Ok(LinesView { lines, total_lines: total, revision: revision_of(&brique), offset });
        }
        Err(unstable(matter_id))
    }

    /// Appends a block of lines in one atomic commit, guarded by `expected_line_count`, and returns the new total of lines (a
    /// line count mismatch when the journal moved on). A block above [`INLINE_APPEND_MAX`] goes through the engine's HTTP lease.
    pub fn append_lines(&self, matter_id: &str, lines: &[Map<String, Value>], expected_line_count: i64) -> Result<i64, Error> {
        let text = dump_lines(lines)?;
        let appended = expected_line_count + lines.len() as i64;
        if text.len() <= INLINE_APPEND_MAX {
            let payload = self.call(
                "matter.append",
                json!({"matter_id": matter_id, "expected_line_count": expected_line_count, "data": text}),
            )?;
            return Ok(payload.get("total_lines").and_then(Value::as_i64).unwrap_or(appended));
        }
        let payload = self.call(
            "matter.append",
            json!({"matter_id": matter_id, "expected_line_count": expected_line_count, "http_data": true}),
        )?;
        let url = matter_lease_url(payload.get("http_data").unwrap_or(&Value::Null))?;
        let http = self.runtime.transit()?.lease_http();
        match http.put(&url, text.as_bytes(), Self::lease_timeout()) {
            Ok(_) => Ok(appended),
            Err(err) => Err(match err.downcast_ref::<HttpStatus>() {
                Some(status) if status.status == 409 => Box::new(CallError {
                    code: "refused".into(),
                    message: "the journal moved on while the append lease was in use".into(),
                    details: json!({"reason": "line_count_mismatch"}).as_object().cloned().unwrap_or_default(),
                }),
                Some(status) => consistency(
                    &format!("the append lease was refused (HTTP {})", status.status),
                    "lease_refused",
                    &[("status", json!(status.status))],
                ),
                None => consistency(&format!("the append lease could not be used: {err}"), "lease_unreachable", &[]),
            }),
        }
    }

    /// Reads, recomputes and writes guarded by `expected_revision`, and starts again after a short random pause when another
    /// writer got there first. `compute` gets the content and returns the new content (`None` when there is nothing to write:
    /// the update is already done) with a result. After `BRIQUE_CAS_ATTEMPTS` lost races the error is a
    /// typed conflict `is_concurrency_exhausted` recognizes. Run it inside `params.critical(..)` when the writers of this process should take turns.
    pub fn update<T>(
        &self,
        matter_id: &str,
        mut compute: impl FnMut(&Map<String, Value>) -> Result<(Option<Map<String, Value>>, T), Error>,
    ) -> Result<T, Error> {
        let attempts = settings::setting_int("BRIQUE_CAS_ATTEMPTS").max(1);
        let step = || {
            let view = self.read(matter_id)?;
            let (next, result) = compute(&view.content)?;
            let Some(next) = next else {
                return Ok(Some(result));
            };
            match self.write(matter_id, &next, Some(view.revision)) {
                Ok(_) => Ok(Some(result)),
                Err(err) if crate::is_revision_mismatch(err.as_ref()) => Ok(None),
                Err(err) => Err(err),
            }
        };
        retry_on_conflict(attempts, step, |attempt| {
            std::thread::sleep(guarded_write_pause(
                attempt,
                crate::ids::random_unit(),
                settings::setting_int("BRIQUE_CAS_PAUSE_BASE_MS"),
                settings::setting_int("BRIQUE_CAS_PAUSE_CAP_MS"),
            ));
        })?
        .ok_or_else(|| concurrency_exhausted(matter_id, attempts))
    }
}
