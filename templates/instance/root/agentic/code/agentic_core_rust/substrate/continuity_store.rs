/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The continuity: a Matter (the journal) for persistence, duplicated in an in-memory object for performance (substrate/
//! continuity_store.py). The journal is the only source of truth: the object is rebuilt from it when absent and kept up to date by every
//! write (write-through, under the lock of the continuity). A stale object is caught by the expected_line_count guard of the next
//! append, then completed from the tail of the journal.

use std::collections::{HashMap, HashSet};
use std::sync::{Arc, Mutex, MutexGuard, OnceLock};

use brique_wrapper::{json, Map, Value};

use super::errors::{concurrency, consistency, not_found, Res};
use super::ids::{matter_ids, new_id, now};
use super::kinds::{has, RETAINED_KINDS, THREAD_KINDS};
use super::locks::critical;
use super::port::Port;
use super::py;
use super::schemas::validate_value;
use super::{conversation, inference_window, settings};

fn max_objects() -> usize {
    static V: OnceLock<i64> = OnceLock::new();
    let _ = *V.get_or_init(|| {
        settings::int("MAX_OBJECTS", 512, 1, "continuities kept in memory by one wrapper; the least recently used goes first, archived ones included")
    });
    settings::tuned_int("continuity_store.MAX_OBJECTS", *V.get().unwrap_or(&512)) as usize
}

fn chunk_lines() -> i64 {
    static V: OnceLock<i64> = OnceLock::new();
    let v = *V.get_or_init(|| settings::int("CHUNK_LINES", 200, 1, "lines read per matter.read while (re)building the object"));
    settings::tuned_int("continuity_store.CHUNK_LINES", v)
}

fn max_attempts() -> i64 {
    static V: OnceLock<i64> = OnceLock::new();
    let _ = *V.get_or_init(|| {
        settings::int("STORE_MAX_ATTEMPTS", 12, 1, "attempts of a journal append that keeps finding the journal moved on, before it fails")
    });
    settings::tuned_int("continuity_store.MAX_ATTEMPTS", *V.get().unwrap_or(&12))
}

/// What the line costs the conversation, in characters: the text it says to the model (zero for a line the conversation does not say).
pub fn size_of(message: &Value) -> usize {
    conversation::message_of(message).map(|said| py::len(said.get("content").and_then(Value::as_str).unwrap_or(""))).unwrap_or(0)
}

/// The in-memory continuity of one cid, built from the journal.
#[derive(Clone, Debug, Default)]
pub struct Continuity {
    pub cid: String,
    /// lines of the journal this object reflects
    pub line_count: i64,
    /// message id -> (seq, kind), for every line
    pub index: HashMap<String, (i64, String)>,
    /// message id -> message, for RETAINED_KINDS
    pub retained: HashMap<String, Value>,
    /// retained ids in seq order
    pub order: Vec<String>,
    thread: Vec<Value>,
    /// ids of the capacity intentions already in the thread
    pub intention_ids: HashSet<String>,
    /// retained id -> size in the conversation
    pub sizes: HashMap<String, usize>,
    /// intention ids a wait group expected
    pub expected_refs: HashSet<String>,
    /// last inference_measured content
    pub measure: Option<Value>,
    /// last line a memory perception took into account (its through_seq)
    pub memory_seq: i64,
}

fn int_field(content: &Value, key: &str) -> i64 {
    match content.get(key) {
        Some(v) if py::truthy(Some(v)) => py::int_of(v).unwrap_or(0),
        _ => 0,
    }
}

impl Continuity {
    pub fn new(cid: &str) -> Continuity {
        Continuity { cid: cid.into(), ..Default::default() }
    }

    pub fn apply(&mut self, message: &Value) -> Res<()> {
        let seq = message.get("seq").cloned().unwrap_or(Value::Null);
        if seq.as_i64() != Some(self.line_count + 1) {
            return Err(consistency(
                "the journal and the in-memory continuity disagree on a line number",
                crate::details! {"continuity_id": self.cid, "expected_seq": self.line_count + 1, "seq": seq},
            ));
        }
        let mid = py::str_of(super::states::field(message, "id")?);
        let kind = py::str_of(super::states::field(message, "kind")?);
        self.line_count = seq.as_i64().unwrap_or(0);
        self.index.insert(mid.clone(), (self.line_count, kind.clone()));
        let content = message.get("content");
        if has(RETAINED_KINDS, Some(&kind)) {
            self.retained.insert(mid.clone(), message.clone());
            self.order.push(mid.clone());
            self.sizes.insert(mid.clone(), size_of(message));
            if has(THREAD_KINDS, Some(&kind)) {
                self.thread.push(message.clone());
                if let Some(c @ Value::Object(_)) = content {
                    if kind == "memory_evocation" {
                        self.memory_seq = self.memory_seq.max(int_field(c, "through_seq"));
                    }
                    if kind == "capacity_intention" {
                        if let Some(id) = c.get("id") {
                            self.intention_ids.insert(py::str_of(id));
                        }
                    }
                }
            }
        } else if let (true, Some(c @ Value::Object(_))) = (kind == "event", content) {
            match c.get("event").and_then(Value::as_str) {
                Some("wait_group_created") => {
                    for item in py::list(py::obj(c.get("wait_group")).get("expected")) {
                        if item.get("type").and_then(Value::as_str) == Some("intention") && py::truthy(item.get("ref")) {
                            self.expected_refs.insert(py::str_of(&item["ref"]));
                        }
                    }
                }
                Some("inference_measured") => self.measure = Some(c.clone()),
                Some("memory_perceived") => self.memory_seq = self.memory_seq.max(int_field(c, "through_seq")),
                _ => {}
            }
        }
        Ok(())
    }

    pub fn has(&self, message_id: &str) -> bool {
        self.index.contains_key(message_id)
    }

    pub fn seq_of(&self, message_id: &str) -> Option<i64> {
        self.index.get(message_id).map(|(seq, _)| *seq)
    }

    pub fn kind_of(&self, message_id: &str) -> Option<String> {
        self.index.get(message_id).map(|(_, kind)| kind.clone())
    }

    /// The full message when its kind is retained; None for a follow-up line that is only indexed.
    pub fn message(&self, message_id: &str) -> Option<Value> {
        self.retained.get(message_id).cloned()
    }

    /// The continuity proper: the thread of the LLM, in seq order.
    pub fn thread(&self) -> &[Value] {
        &self.thread
    }

    /// Every retained line (thread and control), in seq order.
    pub fn messages(&self) -> Vec<Value> {
        self.order.iter().filter_map(|i| self.retained.get(i).cloned()).collect()
    }
}

pub type Shared = Arc<Mutex<Continuity>>;

#[derive(Default)]
struct Home {
    objects: HashMap<String, Shared>,
    /// least recently used first
    order: Vec<String>,
    loading: HashMap<String, Arc<Mutex<()>>>,
}

static HOME: Mutex<Option<Home>> = Mutex::new(None);

fn home() -> MutexGuard<'static, Option<Home>> {
    HOME.lock().unwrap_or_else(|e| e.into_inner())
}

fn with_home<T>(f: impl FnOnce(&mut Home) -> T) -> T {
    f(home().get_or_insert_with(Home::default))
}

fn touch(home: &mut Home, cid: &str) {
    home.order.retain(|c| c != cid);
    home.order.push(cid.into());
}

pub fn lock(obj: &Shared) -> MutexGuard<'_, Continuity> {
    obj.lock().unwrap_or_else(|e| e.into_inner())
}

fn read_all(port: &dyn Port, journal_id: &str, start: i64, mut obj: Option<&mut Continuity>) -> Res<Vec<Value>> {
    let (_, total) = port.matter_stat(journal_id)?;
    let mut out = Vec::new();
    let mut offset = start;
    while offset < total {
        let view = port.matter_read_lines(journal_id, offset, chunk_lines())?;
        if view.lines.is_empty() {
            break;
        }
        for message in &view.lines {
            if let Some(obj) = obj.as_deref_mut() {
                obj.apply(message)?;
            }
            out.push(message.clone());
        }
        offset += view.lines.len() as i64;
    }
    Ok(out)
}

fn build(port: &dyn Port, cid: &str) -> Res<Continuity> {
    let mut obj = Continuity::new(cid);
    match read_all(port, &matter_ids(cid)?.journal, 0, Some(&mut obj)) {
        Err(fault) if fault.is("NotFound") => {
            Err(not_found("the continuity journal does not exist", crate::details! {"continuity_id": cid}))
        }
        Err(fault) => Err(fault),
        Ok(_) => Ok(obj),
    }
}

/// The in-memory continuity, rebuilt from the journal when absent.
pub fn get(port: &dyn Port, cid: &str) -> Res<Shared> {
    let loading = with_home(|h| {
        if let Some(obj) = h.objects.get(cid).cloned() {
            touch(h, cid);
            return Err(obj);
        }
        Ok(h.loading.entry(cid.into()).or_default().clone())
    });
    let loading = match loading {
        Err(obj) => return Ok(obj),
        Ok(loading) => loading,
    };
    // one build of a cid at a time: the others wait for it and take what it built
    let _building = loading.lock().unwrap_or_else(|e| e.into_inner());
    if let Some(obj) = with_home(|h| h.objects.get(cid).cloned()) {
        with_home(|h| touch(h, cid));
        return Ok(obj);
    }
    let built = build(port, cid);
    with_home(|h| {
        if h.loading.get(cid).is_some_and(|l| Arc::ptr_eq(l, &loading)) {
            h.loading.remove(cid);
        }
    });
    let obj = built?;
    Ok(with_home(|h| {
        let kept = h.objects.entry(cid.into()).or_insert_with(|| Arc::new(Mutex::new(obj))).clone();
        touch(h, cid);
        while h.objects.len() > max_objects() {
            let oldest = h.order.remove(0);
            h.objects.remove(&oldest);
        }
        kept
    }))
}

/// Evict the object (the continuity was deleted, or its object must be rebuilt).
pub fn forget(cid: &str) {
    with_home(|h| {
        h.objects.remove(cid);
        h.order.retain(|c| c != cid);
        h.loading.remove(cid);
    });
}

/// Complete the object with the lines it has not seen yet (a stale object found by a refused append).
pub fn refresh(port: &dyn Port, cid: &str) -> Res<Shared> {
    let obj = get(port, cid)?;
    {
        let mut guard = lock(&obj);
        let start = guard.line_count;
        read_all(port, &matter_ids(cid)?.journal, start, Some(&mut guard))?;
    }
    Ok(obj)
}

/// The lines of the journal written after line `seq`, read from it.
pub fn lines_after(port: &dyn Port, cid: &str, seq: i64) -> Res<Vec<Value>> {
    read_all(port, &matter_ids(cid)?.journal, seq.max(0), None)
}

/// Every line of the journal, read from it.
pub fn all_messages(port: &dyn Port, cid: &str) -> Res<Vec<Value>> {
    read_all(port, &matter_ids(cid)?.journal, 0, None)
}

/// Append lines to the journal in ONE atomic commit guarded by expected_line_count, then update the object. Each entry: kind and
/// content, optionally id, from, to, correlation, created_at. An entry whose id is already in the journal is not appended again: the
/// existing message is returned. On a refused guard the object is completed from the tail of the journal and the lines recomputed.
pub fn append(port: &dyn Port, cid: &str, wanted: &[Value]) -> Res<Vec<Value>> {
    let journal_id = matter_ids(cid)?.journal;
    if inference_window::closed_for(cid) {
        // waits while an inference holds the window; BEFORE the lock, the holder needs it to write
        let _slot = port.yielding();
        inference_window::door(cid);
    }
    let yielding = || port.yielding();
    let _lock = critical(&[cid], Some(&yielding));
    let attempts = max_attempts();
    for _ in 0..attempts {
        let obj = get(port, cid)?;
        let (fresh, result, line_count) = {
            let o = lock(&obj);
            let mut fresh: Vec<Value> = Vec::new();
            let mut result = Vec::new();
            let mut seen: HashMap<String, Value> = HashMap::new();
            for entry in wanted {
                let mid = match entry.get("id") {
                    Some(v) if py::truthy(Some(v)) => py::str_of(v),
                    _ => new_id("evt"),
                };
                if o.has(&mid) {
                    result.push(o.message(&mid).unwrap_or_else(|| json!({"id": mid, "seq": o.seq_of(&mid), "kind": o.index[&mid].1})));
                    continue;
                }
                if let Some(already) = seen.get(&mid) {
                    result.push(already.clone());
                    continue;
                }
                let or_default = |key: &str, default: Value| -> Value {
                    match entry.get(key) {
                        Some(v) if py::truthy(Some(v)) => v.clone(),
                        _ => default,
                    }
                };
                let stored = json!({
                    "id": mid,
                    "seq": o.line_count + fresh.len() as i64 + 1,
                    "from": or_default("from", json!(format!("continuity:{cid}"))),
                    "to": or_default("to", json!(format!("continuity:{cid}"))),
                    "kind": super::states::field(entry, "kind")?,
                    "content": super::states::field(entry, "content")?,
                    "created_at": match entry.get("created_at") { Some(v) if py::truthy(Some(v)) => v.clone(), _ => json!(now()) },
                    "correlation": or_default("correlation", json!({})),
                });
                validate_value("message", &stored)?;
                fresh.push(stored.clone());
                seen.insert(mid, stored.clone());
                result.push(stored);
            }
            (fresh, result, o.line_count)
        };
        if fresh.is_empty() {
            return Ok(result);
        }
        match port.matter_append_lines(&journal_id, &fresh, line_count) {
            Err(fault) if fault.is("LineCountMismatch") => {
                refresh(port, cid)?;
                continue;
            }
            Err(fault) => return Err(fault),
            Ok(_) => {}
        }
        let mut o = lock(&obj);
        for message in &fresh {
            o.apply(message)?;
        }
        return Ok(result);
    }
    Err(concurrency(
        format!("journal append conflicts on {journal_id} exhausted {attempts} attempts"),
        crate::details! {"matter_id": journal_id, "attempts": attempts},
    ))
}

/// The continuities kept in memory: id -> lines of the journal each reflects, the least recently used first (what the corpus records).
pub fn snapshot() -> Map<String, Value> {
    with_home(|h| h.order.iter().filter_map(|c| h.objects.get(c).map(|o| (c.clone(), json!(lock(o).line_count)))).collect())
}

/// Keep only the objects the corpus says the process held (the replay of a run starts with the recorded cache).
pub fn retain(cids: &Map<String, Value>) {
    with_home(|h| {
        h.objects.retain(|c, _| cids.contains_key(c));
        let kept: Vec<String> = h.order.iter().filter(|c| h.objects.contains_key(*c)).cloned().collect();
        h.order = kept;
    });
}

/// Put in memory the continuity of these journal lines (the replay of the corpus: a continuity a test built itself).
pub fn seed(cid: &str, lines: &[Value]) {
    let mut obj = Continuity::new(cid);
    for line in lines {
        let _ = obj.apply(line);
    }
    with_home(|h| {
        h.objects.insert(cid.into(), Arc::new(Mutex::new(obj)));
        touch(h, cid);
    });
}

pub fn reset() {
    *home() = None;
}
