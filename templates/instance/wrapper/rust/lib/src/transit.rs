/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Address-driven parameter transit (Wrapper.md §17.3): a value travels inline, as a wrapper-local `@object`, as a
//! shared-filesystem `@file`, or as a transient `@matter` uploaded through the HTTP data plane. Hosted code gives ordinary
//! values and an address; the runtime picks the form, and resolves it on the receiving side. A semantic Matter is different: a
//! [`MatterRef`] travels in `intention.matters` and is never read implicitly.

use std::collections::HashMap;
use std::fmt;
use std::path::{Component, Path, PathBuf};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use serde::{Deserialize, Serialize};
use serde_json::{json, Map, Value};

use crate::http::{lease_url, LeaseHttp, Ureq};
use crate::scheduler::Lease;
use crate::{
    settings, Address, Correlation, Error, Intention, Outbound, OutboundParams, Runtime, TYPE_EXECUTION, TYPE_MATTER, TYPE_USER,
};

/// The largest serialized value that travels inline. Fixed, not configurable for now.
pub const TRANSIT_INLINE_LIMIT: usize = 64 * 1024;

/// A semantic Matter: durable state, never read or deleted implicitly. Its JSON form is the wire form shared by every wrapper
/// language, in `intention.matters` and in a returned payload: `{"context","id"[,"mode"]}`.
#[derive(Clone, Debug, Default, PartialEq, Eq, Hash, Serialize, Deserialize)]
pub struct MatterRef {
    pub context: String,
    pub id: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub mode: String,
}

impl MatterRef {
    pub fn new(context: impl Into<String>, id: impl Into<String>) -> MatterRef {
        MatterRef { context: context.into(), id: id.into(), mode: String::new() }
    }

    pub fn with_mode(mut self, mode: impl Into<String>) -> MatterRef {
        self.mode = mode.into();
        self
    }

    /// The wire form, for a returned payload.
    pub fn to_value(&self) -> Value {
        let mut out = Map::new();
        out.insert("context".into(), json!(self.context));
        out.insert("id".into(), json!(self.id));
        if !self.mode.is_empty() {
            out.insert("mode".into(), json!(self.mode));
        }
        Value::Object(out)
    }

    /// A reference from its three wire fields: context and id non-empty strings (surrounding whitespace ignored), mode a
    /// string when present.
    pub(crate) fn from_fields(entry: &Map<String, Value>) -> Option<MatterRef> {
        let context = entry.get("context")?.as_str()?.trim();
        let id = entry.get("id")?.as_str()?.trim();
        let mode = match entry.get("mode") {
            None | Some(Value::Null) => "",
            Some(Value::String(mode)) => mode.trim(),
            Some(_) => return None,
        };
        if context.is_empty() || id.is_empty() {
            return None;
        }
        Some(MatterRef { context: context.into(), id: id.into(), mode: mode.into() })
    }

    /// The exact wire form: an object whose only fields are context, id and mode. Any other field makes it business data.
    pub(crate) fn exact(value: &Value) -> Option<MatterRef> {
        let object = value.as_object()?;
        if object.keys().any(|key| key != "context" && key != "id" && key != "mode") {
            return None;
        }
        MatterRef::from_fields(object)
    }
}

impl From<MatterRef> for Value {
    fn from(reference: MatterRef) -> Value {
        reference.to_value()
    }
}

/// A typed transit failure. `reason` is one of `not_found`, `type_mismatch`, `wrong_wrapper`, `unreadable`, `invalid_reference`,
/// `unsupported` (the reasons of every runtime, vectors/failures.json).
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct TransitError {
    pub reason: String,
    pub message: String,
}

impl TransitError {
    pub(crate) fn new(reason: &str, message: impl Into<String>) -> TransitError {
        TransitError { reason: reason.into(), message: message.into() }
    }

    /// The code a transit failure is answered with: `not_found` when its reason is `not_found`, `invalid` otherwise
    /// (Wrapper.md §14, "Failures").
    pub fn code(&self) -> &'static str {
        if self.reason == "not_found" {
            "not_found"
        } else {
            "invalid"
        }
    }
}

impl fmt::Display for TransitError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.message)
    }
}

impl std::error::Error for TransitError {}

/// A value hosted code hands to the transit: JSON, or bytes (which JSON cannot hold).
#[derive(Clone, Debug, PartialEq)]
pub enum TransitValue {
    Json(Value),
    Bytes(Vec<u8>),
}

impl From<Value> for TransitValue {
    fn from(value: Value) -> Self {
        TransitValue::Json(value)
    }
}

impl From<Vec<u8>> for TransitValue {
    fn from(bytes: Vec<u8>) -> Self {
        TransitValue::Bytes(bytes)
    }
}

/// One argument of [`crate::Params::call`]: a value emitted from the destination address, or semantic Matters sent in
/// `intention.matters` under the argument's name.
#[derive(Clone, Debug, PartialEq)]
pub enum Arg {
    Value(Value),
    Bytes(Vec<u8>),
    Matter(MatterRef),
    /// Several Matters under one name, in this order.
    Matters(Vec<MatterRef>),
}

impl From<Value> for Arg {
    fn from(value: Value) -> Self {
        Arg::Value(value)
    }
}
impl From<&str> for Arg {
    fn from(value: &str) -> Self {
        Arg::Value(Value::String(value.into()))
    }
}
impl From<String> for Arg {
    fn from(value: String) -> Self {
        Arg::Value(Value::String(value))
    }
}
impl From<Vec<u8>> for Arg {
    fn from(bytes: Vec<u8>) -> Self {
        Arg::Bytes(bytes)
    }
}
impl From<MatterRef> for Arg {
    fn from(reference: MatterRef) -> Self {
        Arg::Matter(reference)
    }
}
impl From<Vec<MatterRef>> for Arg {
    fn from(references: Vec<MatterRef>) -> Self {
        Arg::Matters(references)
    }
}

/// The arguments of a call, by name.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct Args(pub Vec<(String, Arg)>);

impl Args {
    pub fn new() -> Args {
        Args::default()
    }

    pub fn arg(mut self, name: impl Into<String>, value: impl Into<Arg>) -> Args {
        self.0.push((name.into(), value.into()));
        self
    }
}

/// Every field of a JSON object is a value argument; anything else gives no argument.
impl From<Value> for Args {
    fn from(value: Value) -> Args {
        match value {
            Value::Object(map) => map.into(),
            _ => Args::default(),
        }
    }
}

impl From<Map<String, Value>> for Args {
    fn from(map: Map<String, Value>) -> Args {
        Args(map.into_iter().map(|(name, value)| (name, Arg::Value(value))).collect())
    }
}

/// The call a transit operation belongs to: its children keep its delegation and correlation and give its slot back.
#[derive(Clone, Default)]
pub(crate) struct CallScope {
    pub intention: Option<Arc<Intention>>,
    pub delegation: String,
    pub lease: Option<Arc<Lease>>,
}

impl CallScope {
    /// The origin of a child of this call: the capacity being served, and the correlation of its children.
    pub fn origin(&self, runtime: &Runtime) -> (Address, Correlation) {
        let Some(intention) = &self.intention else {
            return (Address::new("", "", TYPE_EXECUTION), Correlation::default());
        };
        let root = if intention.correlation.root_intention_id.is_empty() {
            intention.intention_id.clone()
        } else {
            intention.correlation.root_intention_id.clone()
        };
        (
            Address::new(
                crate::router::relative_context(runtime, &intention.to.context),
                intention.to.cap.clone(),
                TYPE_EXECUTION,
            ),
            Correlation { root_intention_id: root, parent_intention_id: intention.intention_id.clone() },
        )
    }

    fn outbound(&self, runtime: &Runtime) -> Outbound {
        match &self.intention {
            Some(intention) => Outbound::scoped(runtime.clone(), intention.clone(), self.delegation.clone(), self.lease.clone()),
            None => Outbound::unscoped(runtime.clone()),
        }
    }
}

type MatterInvoke = Arc<dyn Fn(&str, &str, Map<String, Value>) -> Result<Map<String, Value>, Error> + Send + Sync>;

/// Selects and resolves the carrier of a parameter from its address.
pub(crate) struct TransitService {
    directory: PathBuf,
    allowed: PathBuf,
    max_bytes: usize,
    ttl: Duration,
    next_file_sweep: Mutex<Instant>,
    objects: Mutex<HashMap<String, TransitValue>>,
    http: Mutex<Arc<dyn LeaseHttp>>,
    matter_invoke: Mutex<Option<MatterInvoke>>,
}

fn lexical_clean(path: &Path) -> PathBuf {
    let mut out = PathBuf::new();
    for component in path.components() {
        match component {
            Component::ParentDir => {
                out.pop();
            }
            Component::CurDir => {}
            other => out.push(other.as_os_str()),
        }
    }
    out
}

fn text(value: Option<&Value>) -> String {
    value.and_then(Value::as_str).unwrap_or("").trim().to_string()
}

fn integer(value: Option<&Value>) -> i64 {
    match value {
        Some(Value::Number(number)) => number.as_i64().or_else(|| number.as_f64().map(|f| f as i64)).unwrap_or(0),
        _ => 0,
    }
}

fn exact_keys(object: &Map<String, Value>, keys: &[&str]) -> bool {
    object.keys().all(|key| keys.contains(&key.as_str()))
}

fn is_transient_matter_ref(object: &Map<String, Value>) -> bool {
    !text(object.get("@matter")).is_empty()
        && object.get("consume") == Some(&Value::Bool(true))
        && exact_keys(object, &["@matter", "context", "owner", "format", "consume", "revision", "size"])
}

/// An exact transit reference (`@file`, `@object` or transient `@matter`); an object with any other member is business data.
pub(crate) fn is_transit_ref(value: &Value) -> bool {
    let Some(object) = value.as_object() else {
        return false;
    };
    if object.get("@file").is_some_and(Value::is_string) && exact_keys(object, &["@file", "format"]) {
        return true;
    }
    if object.get("@object").is_some_and(Value::is_string) && exact_keys(object, &["@object", "wrapper", "type"]) {
        return true;
    }
    is_transient_matter_ref(object)
}

/// `object`, `file` or `matter` for a transit reference.
#[cfg(test)]
pub(crate) fn ref_kind(value: &Value) -> Option<&'static str> {
    if !is_transit_ref(value) {
        return None;
    }
    let object = value.as_object()?;
    Some(if object.contains_key("@object") {
        "object"
    } else if object.contains_key("@file") {
        "file"
    } else {
        "matter"
    })
}

fn decode(data: Vec<u8>, format: &str) -> Result<TransitValue, Error> {
    let unreadable = |detail: String| -> Error {
        Box::new(TransitError::new("unreadable", format!("cannot decode transit file as {format}: {detail}")))
    };
    match format {
        "bytes" => Ok(TransitValue::Bytes(data)),
        "text" => Ok(TransitValue::Json(Value::String(String::from_utf8(data).map_err(|_| unreadable("not UTF-8".into()))?))),
        "json" => {
            let text = std::str::from_utf8(&data).map_err(|_| unreadable("not UTF-8".into()))?;
            Ok(TransitValue::Json(serde_json::from_str(text).map_err(|err| unreadable(err.to_string()))?))
        }
        other => Err(Box::new(TransitError::new("invalid_reference", format!("unknown transit format {other:?}")))),
    }
}

/// The context of a destination: an absolute context keeps one leading slash; `@ext_<peer>:/path` is `/path` there.
fn destination_context(raw: &str) -> String {
    if !raw.trim().starts_with("@ext_") {
        return if raw.starts_with('/') { format!("/{}", raw.trim_matches('/')) } else { raw.trim_matches('/').to_string() };
    }
    match raw.split_once(':') {
        Some((_, path)) if !path.trim().is_empty() => format!("/{}", path.trim_matches('/')),
        _ => "/root".into(),
    }
}

impl TransitService {
    pub fn new(ctx_dir: &Path, ctx_id: &str, wrapper_name: &str) -> Result<TransitService, Error> {
        let max_bytes = settings::strict_setting("BRIQUE_TRANSIT_MAX_BYTES")? as usize;
        let ttl = Duration::from_secs(settings::strict_setting("BRIQUE_TRANSIT_TTL_SECONDS")? as u64);
        // Other runtimes exchange canonical paths. The engine's trusted context directory
        // can include a system alias such as /var on macOS.
        #[cfg(unix)]
        let canonical_context = std::fs::canonicalize(ctx_dir)?;
        #[cfg(unix)]
        let ctx_dir = canonical_context.as_path();
        // the instance context tree: one directory up per level of the boundary context below the root
        let mut allowed = ctx_dir.to_path_buf();
        for _ in ctx_id.trim_matches('/').split('/').filter(|part| !part.is_empty()).skip(1) {
            allowed.pop();
        }
        let directory = ctx_dir.join("tmp").join(format!("wrapper_{wrapper_name}")).join("transit");
        std::fs::create_dir_all(&directory)?;
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let _ = std::fs::set_permissions(&directory, std::fs::Permissions::from_mode(0o700));
        }
        let service = TransitService {
            directory,
            allowed: lexical_clean(&allowed),
            max_bytes,
            ttl,
            next_file_sweep: Mutex::new(Instant::now() + file_sweep_interval(ttl)),
            objects: Mutex::new(HashMap::new()),
            http: Mutex::new(Arc::new(Ureq)),
            matter_invoke: Mutex::new(None),
        };
        service.sweep_files();
        Ok(service)
    }

    #[cfg(test)]
    pub fn set_http(&self, http: Arc<dyn LeaseHttp>) {
        *self.http.lock().unwrap() = http;
    }

    #[cfg(test)]
    pub fn set_matter_invoke(&self, invoke: MatterInvoke) {
        *self.matter_invoke.lock().unwrap() = Some(invoke);
    }

    #[cfg(test)]
    pub fn directory(&self) -> &Path {
        &self.directory
    }

    #[cfg(test)]
    pub fn objects_left(&self) -> usize {
        self.objects.lock().unwrap().len()
    }

    #[cfg(test)]
    pub fn post_object(&self, id: &str, value: TransitValue) {
        self.objects.lock().unwrap().insert(id.into(), value);
    }

    pub(crate) fn lease_http(&self) -> Arc<dyn LeaseHttp> {
        self.http()
    }

    fn http(&self) -> Arc<dyn LeaseHttp> {
        self.http.lock().unwrap_or_else(|poisoned| poisoned.into_inner()).clone()
    }

    /// A target is local when it is a user capacity bound in this wrapper; an `@ext_` address and anything outside the wrapper
    /// root never are.
    pub fn same_wrapper(&self, runtime: &Runtime, target: &Address) -> bool {
        if target.r#type != TYPE_USER || target.context.trim().starts_with("@ext_") {
            return false;
        }
        let mut rel = target.context.trim_matches('/').to_string();
        if target.context.starts_with('/') {
            let base = runtime.ctx_id().trim_matches('/');
            if rel == base {
                rel = String::new();
            } else if let Some(rest) = rel.strip_prefix(&format!("{base}/")) {
                rel = rest.to_string();
            } else {
                return false;
            }
        }
        runtime.registry().capacity(&rel, &target.cap).is_some()
    }

    /// The transport representation of `value` for `target`. A list is the one case where the runtime looks inside a value,
    /// one level deep.
    pub fn emit(&self, runtime: &Runtime, value: TransitValue, target: &Address, scope: &CallScope) -> Result<Value, Error> {
        self.emit_for_delivery(runtime, value, target, scope, true)
    }

    pub(crate) fn emit_for_delivery(
        &self,
        runtime: &Runtime,
        value: TransitValue,
        target: &Address,
        scope: &CallScope,
        allow_object: bool,
    ) -> Result<Value, Error> {
        let use_object = allow_object && self.same_wrapper(runtime, target);
        self.emit_one(runtime, value, target, scope, use_object, false)
    }

    fn emit_one(
        &self,
        runtime: &Runtime,
        value: TransitValue,
        target: &Address,
        scope: &CallScope,
        use_object: bool,
        element: bool,
    ) -> Result<Value, Error> {
        if let TransitValue::Json(json) = &value {
            match json {
                Value::Null | Value::Bool(_) | Value::Number(_) => return Ok(value_of(value)),
                Value::String(text) if text.len() <= TRANSIT_INLINE_LIMIT => return Ok(value_of(value)),
                other if is_transit_ref(other) => return Ok(value_of(value)),
                _ => {}
            }
        }
        if use_object {
            let id = format!("obj_{}", crate::ids::new_id());
            self.objects.lock().unwrap_or_else(|poisoned| poisoned.into_inner()).insert(id.clone(), value);
            return Ok(json!({ "@object": id, "wrapper": runtime.wrapper_name(), "type": "" }));
        }
        if let TransitValue::Json(Value::Array(items)) = &value {
            if !items.is_empty() && !element {
                if let Some(walked) = self.emit_list(runtime, items, target, scope)? {
                    return Ok(walked);
                }
            }
        }
        let (format, data) = match &value {
            TransitValue::Bytes(bytes) => ("bytes", bytes.clone()),
            TransitValue::Json(Value::String(text)) => ("text", text.clone().into_bytes()),
            TransitValue::Json(json) => ("json", serde_json::to_vec(json).map_err(|err| format!("encode transit value: {err}"))?),
        };
        if format == "json" && data.len() <= TRANSIT_INLINE_LIMIT {
            return Ok(value_of(value));
        }
        if target.context.trim().starts_with("@ext_") || data.len() > self.max_bytes {
            return self.create_matter(runtime, data, format, target, scope);
        }
        self.write_file(data, format)
    }

    /// Walks a list too large to stay inline as a whole: each element takes the form its own size and nature call for. An
    /// element is decided as a whole. The result is used only if it is small enough to travel inline; otherwise what was
    /// posted is released and `None` is returned: the whole list travels as one large value.
    fn emit_list(&self, runtime: &Runtime, items: &[Value], target: &Address, scope: &CallScope) -> Result<Option<Value>, Error> {
        if serde_json::to_vec(items)?.len() <= TRANSIT_INLINE_LIMIT {
            return Ok(None);
        }
        let mut emitted = Vec::with_capacity(items.len());
        let mut posted = Vec::new();
        for item in items {
            match self.emit_one(runtime, TransitValue::Json(item.clone()), target, scope, false, true) {
                Ok(out) => {
                    if is_transit_ref(&out) && !is_transit_ref(item) {
                        posted.push(out.clone());
                    }
                    emitted.push(out);
                }
                Err(err) => {
                    self.release_all(runtime, &posted, scope);
                    return Err(err);
                }
            }
        }
        if serde_json::to_vec(&emitted)?.len() <= TRANSIT_INLINE_LIMIT {
            return Ok(Some(Value::Array(emitted)));
        }
        self.release_all(runtime, &posted, scope);
        Ok(None)
    }

    pub fn write_file(&self, data: Vec<u8>, format: &str) -> Result<Value, Error> {
        if data.len() > self.max_bytes {
            return Err(Box::new(TransitError::new(
                "unsupported",
                format!("transit payload is {} bytes, limit is {}; use a Matter", data.len(), self.max_bytes),
            )));
        }
        let now = Instant::now();
        let sweep = {
            let mut next = self.next_file_sweep.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
            if now >= *next {
                *next = now + file_sweep_interval(self.ttl);
                true
            } else {
                false
            }
        };
        if sweep {
            self.sweep_files();
        }
        let path = self.directory.join(format!("transit_{}.bin", crate::ids::new_id()));
        let partial = path.with_extension("bin.tmp");
        // readable by its owner only from its creation (0600), as in every runtime
        let written = crate::files::create_private(&partial).and_then(|mut file| std::io::Write::write_all(&mut file, &data));
        if let Err(err) = written {
            let _ = std::fs::remove_file(&partial);
            return Err(err.into());
        }
        if let Err(err) = std::fs::rename(&partial, &path) {
            let _ = std::fs::remove_file(&partial);
            return Err(err.into());
        }
        Ok(json!({ "@file": path.to_string_lossy(), "format": format }))
    }

    /// Accepts only a transit file: an absolute path `<tree>/.../tmp/wrapper_<name>/transit/transit_<id>` inside the instance
    /// context tree, with no symbolic link from the tree down to the file. The receiver deletes what it reads and what it
    /// releases, so anything else is refused, as in every runtime (vectors/failures.json).
    fn checked_path(&self, path: &str) -> Result<PathBuf, TransitError> {
        let supplied = Path::new(path);
        if !supplied.is_absolute() {
            return Err(TransitError::new("invalid_reference", "an @file reference must be an absolute path"));
        }
        let clean = lexical_clean(supplied);
        let name = |path: Option<&Path>| path.and_then(Path::file_name).map(|name| name.to_string_lossy().into_owned()).unwrap_or_default();
        let dir = clean.parent();
        let work = dir.and_then(Path::parent);
        if name(dir) != "transit"
            || !name(work).starts_with("wrapper_")
            || name(work.and_then(Path::parent)) != "tmp"
            || !name(Some(&clean)).starts_with("transit_")
        {
            return Err(TransitError::new("invalid_reference", "an @file reference must point to a transit file"));
        }
        let Ok(rel) = clean.strip_prefix(&self.allowed) else {
            return Err(TransitError::new("invalid_reference", "an @file reference must stay inside the instance context tree"));
        };
        let mut current = self.allowed.clone();
        for part in rel.components() {
            current.push(part.as_os_str());
            match std::fs::symlink_metadata(&current) {
                Ok(info) if info.file_type().is_symlink() => {
                    return Err(TransitError::new("invalid_reference", "an @file reference must not contain a symbolic link"));
                }
                Ok(_) => {}
                Err(_) => break, // what does not exist cannot be a link; reading it says not_found
            }
        }
        Ok(clean)
    }

    /// Reads a checked transit file within the configured file limit.
    fn read_file(&self, path: &Path) -> Result<Vec<u8>, TransitError> {
        let too_large = |size: u64| {
            TransitError::new("unsupported", format!("transit file is {size} bytes, limit is {}; use a Matter", self.max_bytes))
        };
        let file_name = path.file_name().map(|name| name.to_string_lossy().into_owned()).unwrap_or_default();
        if let Ok(info) = std::fs::metadata(path) {
            if info.len() > self.max_bytes as u64 {
                return Err(too_large(info.len()));
            }
        }
        let data = std::fs::read(path).map_err(|err| {
            if err.kind() == std::io::ErrorKind::NotFound {
                TransitError::new("not_found", format!("transit file {file_name:?} does not exist (already consumed?)"))
            } else {
                TransitError::new("unreadable", format!("cannot read transit file {file_name:?}"))
            }
        })?;
        if data.len() as u64 > self.max_bytes as u64 {
            return Err(too_large(data.len() as u64));
        }
        Ok(data)
    }

    /// Resolves a raw parameter: a transit reference is consumed once, anything else is itself.
    pub fn resolve(&self, runtime: &Runtime, raw: &Value, scope: &CallScope) -> Result<TransitValue, Error> {
        let Some(object) = raw.as_object() else {
            return Ok(TransitValue::Json(raw.clone()));
        };
        if let Some(id) = object.get("@object").and_then(Value::as_str) {
            if exact_keys(object, &["@object", "wrapper", "type"]) {
                let owner = text(object.get("wrapper"));
                if owner != runtime.wrapper_name() {
                    return Err(Box::new(TransitError::new(
                        "wrong_wrapper",
                        format!("object reference belongs to wrapper {owner:?}, not {:?}", runtime.wrapper_name()),
                    )));
                }
                let taken = self.objects.lock().unwrap_or_else(|poisoned| poisoned.into_inner()).remove(id);
                return taken.ok_or_else(|| -> Error {
                    Box::new(TransitError::new("not_found", format!("object {id:?} is not posted (already taken or never posted)")))
                });
            }
        }
        if let Some(path) = object.get("@file").and_then(Value::as_str) {
            if exact_keys(object, &["@file", "format"]) {
                let clean = self.checked_path(path)?;
                let data = self.read_file(&clean)?;
                let value = decode(data, &text(object.get("format")))?;
                std::fs::remove_file(&clean)?;
                return Ok(value);
            }
        }
        if is_transient_matter_ref(object) {
            return self.consume_matter(runtime, object, scope);
        }
        Ok(TransitValue::Json(raw.clone()))
    }

    pub(crate) fn matter_call(
        &self,
        runtime: &Runtime,
        context: &str,
        cap: &str,
        params: Map<String, Value>,
        scope: &CallScope,
    ) -> Result<Map<String, Value>, Error> {
        let invoke = self.matter_invoke.lock().unwrap_or_else(|poisoned| poisoned.into_inner()).clone();
        if let Some(invoke) = invoke {
            return invoke(context, cap, params);
        }
        let (from, correlation) = scope.origin(runtime);
        scope.outbound(runtime).emit_and_wait(OutboundParams {
            to_context: context.into(),
            to_cap: cap.into(),
            to_type: TYPE_MATTER.into(),
            from_context: from.context,
            from_cap: from.cap,
            params,
            correlation,
            ..OutboundParams::default()
        })
    }

    fn delete_matter(
        &self,
        runtime: &Runtime,
        context: &str,
        id: &str,
        revision: i64,
        size: Option<usize>,
        scope: &CallScope,
    ) -> Result<(), Error> {
        let mut params = Map::new();
        params.insert("matter_id".into(), json!(id));
        params.insert("expected_revision".into(), json!(revision));
        if let Some(size) = size {
            params.insert("expected_byte_size".into(), json!(size));
        }
        self.matter_call(runtime, context, "matter.delete", params, scope).map(|_| ())
    }

    /// A transient Matter created in the destination context, uploaded through the HTTP lease, deleted by its consumer (or
    /// at its expiry when nobody consumed it).
    fn create_matter(
        &self,
        runtime: &Runtime,
        data: Vec<u8>,
        format: &str,
        target: &Address,
        scope: &CallScope,
    ) -> Result<Value, Error> {
        let expires = SystemTime::now().duration_since(UNIX_EPOCH).map(|d| d.as_secs()).unwrap_or(0) + self.ttl.as_secs();
        let descriptor = json!({
            "brique": {"kind": "matter", "substance_mode": "brique", "substance_type": "binary", "substance_framing": "bytes",
                       "transient": true, "transient_expires_at": expires},
            "objective": {}, "functional": {}, "subjective": {},
        });
        let mut params = Map::new();
        params.insert("matter".into(), descriptor);
        let created = self.matter_call(runtime, &target.context, "matter.create", params, scope)?;
        let id = text(created.get("matter_id"));
        let mut revision = integer(created.get("revision"));
        if id.is_empty() || revision < 1 {
            return Err("matter.create returned incomplete identity".into());
        }
        let mut params = Map::new();
        params.insert("matter_id".into(), json!(id));
        params.insert("expected_revision".into(), json!(revision));
        params.insert("http_data".into(), json!(true));
        let opened = match self.matter_call(runtime, &target.context, "matter.write", params, scope) {
            Ok(opened) => opened,
            Err(err) => {
                let _ = self.delete_matter(runtime, &target.context, &id, revision, None, scope);
                return Err(err);
            }
        };
        let Some(handle) = opened.get("http_data").and_then(Value::as_object) else {
            return Err("matter.write returned no upload lease".into());
        };
        let committed = match self.http().put(&lease_url(handle), &data, Duration::from_secs(300)) {
            Ok(committed) => committed,
            Err(err) => {
                let _ = self.delete_matter(runtime, &target.context, &id, revision, None, scope);
                return Err(err);
            }
        };
        revision = integer(committed.get("revision"));
        if revision < 1 {
            return Err("matter upload returned no revision".into());
        }
        let size = data.len();
        if !self.ttl.is_zero() {
            // what nobody consumed goes at its expiry, outside the call that created it
            let (runtime, owner, matter, ttl) = (runtime.clone(), target.context.clone(), id.clone(), self.ttl);
            let _ = std::thread::Builder::new().name("brique-transit-expiry".into()).stack_size(64 * 1024).spawn(move || {
                std::thread::sleep(ttl);
                if let Some(transit) = runtime.shared.transit.get() {
                    let _ = transit.delete_matter(&runtime, &owner, &matter, revision, Some(size), &CallScope::default());
                }
            });
        }
        Ok(json!({
            "@matter": id, "context": destination_context(&target.context), "owner": target.context,
            "format": format, "consume": true, "revision": revision, "size": size,
        }))
    }

    fn consume_matter(
        &self,
        runtime: &Runtime,
        reference: &Map<String, Value>,
        scope: &CallScope,
    ) -> Result<TransitValue, Error> {
        let (context, id) = (text(reference.get("context")), text(reference.get("@matter")));
        let (revision, size) = (integer(reference.get("revision")), integer(reference.get("size")).max(0) as usize);
        let mut params = Map::new();
        params.insert("matter_id".into(), json!(id));
        params.insert("read_mode".into(), json!("brique|data"));
        let payload = self.matter_call(runtime, &context, "matter.read", params, scope)?;
        let brique = payload.get("brique").and_then(Value::as_object);
        if !brique.is_some_and(|brique| {
            brique.get("transient") == Some(&Value::Bool(true)) && integer(brique.get("revision")) == revision
        }) {
            return Err("Matter is not the expected transient carrier".into());
        }
        let data_info = payload.get("data").and_then(Value::as_object).ok_or("matter.read returned no data")?;
        let data = self.read_matter_data(data_info, size)?;
        if data.len() != size {
            return Err("transient Matter size mismatch".into());
        }
        // a read or decoding failure never deletes the carrier
        let value = decode(data, &text(reference.get("format")))?;
        self.delete_matter(runtime, &context, &id, revision, Some(size), scope)?;
        Ok(value)
    }

    pub(crate) fn read_matter_data(&self, data: &Map<String, Value>, size: usize) -> Result<Vec<u8>, Error> {
        match text(data.get("kind")).as_str() {
            "inline" => {
                let raw = data.get("bytes").and_then(Value::as_str).unwrap_or("");
                if text(data.get("encoding")) == "base64" {
                    crate::ids::base64_decode(raw).map_err(Into::into)
                } else {
                    Ok(raw.as_bytes().to_vec())
                }
            }
            "http" => {
                let handle = data.get("http").and_then(Value::as_object).ok_or("missing download lease")?;
                self.http().get(&lease_url(handle), size, Duration::from_secs(300))
            }
            _ => Err("unsupported Matter data kind".into()),
        }
    }

    /// Releases a transit reference. `received` is true for one this wrapper received (an unconsumed parameter, or a reference
    /// in the result of one of its calls): a transient Matter is then checked before it is deleted.
    pub fn release(&self, runtime: &Runtime, value: &Value, received: bool, scope: &CallScope) -> Result<(), Error> {
        let Some(object) = value.as_object() else {
            return Ok(());
        };
        if let Some(id) = object.get("@object").and_then(Value::as_str) {
            self.objects.lock().unwrap_or_else(|poisoned| poisoned.into_inner()).remove(id);
            return Ok(());
        }
        if let Some(path) = object.get("@file").and_then(Value::as_str) {
            // only a transit file is deleted: a reference that does not point to one is left alone, as when it is read
            if let Ok(clean) = self.checked_path(path) {
                let _ = std::fs::remove_file(clean);
            }
            return Ok(());
        }
        if !is_transient_matter_ref(object) {
            return Ok(());
        }
        let id = text(object.get("@matter"));
        let revision = integer(object.get("revision"));
        let context = text(object.get(if received { "context" } else { "owner" }));
        if received {
            let mut params = Map::new();
            params.insert("matter_id".into(), json!(id));
            params.insert("read_mode".into(), json!("brique"));
            let Ok(payload) = self.matter_call(runtime, &context, "matter.read", params, scope) else {
                return Ok(());
            };
            let brique = payload.get("brique").and_then(Value::as_object);
            if !brique.is_some_and(|brique| {
                brique.get("transient") == Some(&Value::Bool(true)) && integer(brique.get("revision")) == revision
            }) {
                return Ok(());
            }
        }
        let size = integer(object.get("size")).max(0) as usize;
        self.delete_matter(runtime, &context, &id, revision, Some(size), scope)
    }

    pub fn release_all(&self, runtime: &Runtime, values: &[Value], scope: &CallScope) {
        for value in values {
            let _ = self.release(runtime, value, false, scope);
        }
    }

    /// Delete expired files left by calls with no consumer.
    fn sweep_files(&self) {
        let Ok(entries) = std::fs::read_dir(&self.directory) else {
            return;
        };
        let cutoff = SystemTime::now().checked_sub(self.ttl).unwrap_or(UNIX_EPOCH);
        for entry in entries.flatten() {
            let name = entry.file_name();
            if !name.to_string_lossy().starts_with("transit_") {
                continue;
            }
            if let Ok(metadata) = entry.metadata() {
                if metadata.is_file() && metadata.modified().is_ok_and(|modified| modified < cutoff) {
                    let _ = std::fs::remove_file(entry.path());
                }
            }
        }
    }
}

fn file_sweep_interval(ttl: Duration) -> Duration {
    (ttl / 4).clamp(Duration::from_secs(1), Duration::from_secs(60))
}

/// The JSON of a value that stays inline (bytes never do).
fn value_of(value: TransitValue) -> Value {
    match value {
        TransitValue::Json(json) => json,
        TransitValue::Bytes(bytes) => Value::Array(bytes.into_iter().map(Value::from).collect()),
    }
}

/// The entries of `intention.matters` for a Matter argument: the argument's name as `repr`, the order of a list kept.
pub(crate) fn matter_entries(name: &str, references: &[MatterRef]) -> Result<Vec<Value>, Error> {
    references
        .iter()
        .map(|reference| {
            let mut fields = Map::new();
            fields.insert("context".into(), json!(reference.context));
            fields.insert("id".into(), json!(reference.id));
            fields.insert("mode".into(), json!(reference.mode));
            let checked = MatterRef::from_fields(&fields)
                .ok_or_else(|| TransitError::new("invalid_reference", format!("matter parameter '{name}' is incomplete")))?;
            let mut entry = Map::new();
            entry.insert("context".into(), json!(checked.context));
            entry.insert("id".into(), json!(checked.id));
            entry.insert("repr".into(), json!(name));
            if !checked.mode.is_empty() {
                entry.insert("mode".into(), json!(checked.mode));
            }
            Ok(Value::Object(entry))
        })
        .collect()
}
