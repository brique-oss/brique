/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! pilot.activate: the run of a continuity (code/agentic_core_python/pilot_activate.py). It takes the continuity, treats its messages one
//! chain at a time (inference, validation, effects), waits for what its decisions await, and gives the continuity back idle.

use std::collections::{HashMap, HashSet};
use std::sync::{Mutex, OnceLock};

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::cas::update;
use crate::substrate::controls::{apply_at_safe_point, parse_control, set_intention, DELETED};
use crate::substrate::conversation::conversation;
use crate::substrate::port::SharedPort;
use crate::substrate::remote;
use crate::substrate::disposition;
use crate::substrate::errors::{agentic, consistency, invalid, refused, Fault, Res};
use crate::substrate::families::family_of;
use crate::substrate::ids::{check_continuity_id, matter_ids, new_id, new_run_id, MatterIds, CONTEXT};
use crate::substrate::journal::{append_trace, measure_line, trace, usage_detail};
use crate::substrate::kinds::EFFECT_KINDS;
use crate::substrate::locks::critical;
use crate::substrate::policy::{context_refusal, policy_of, refusal, Policy};
use crate::substrate::port::Port;
use crate::substrate::pressure::{estimate_tokens, pressure};
use crate::substrate::schemas::{decode_provider_output, extract_json, provider_schema, validate_value};
use crate::substrate::states::{entries, find_entry};
use crate::substrate::{continuity_store, event, evocation, inference_window, liveness, mcp, memory, pilot_ref, py, requirement, settings};

pub const CAP: &str = "pilot.activate";
/// hard stop against a runaway cognitive loop
const MAX_CYCLES: usize = 10_000;
/// a pilot that asks this many times in a row for what its policy refuses fails its treatment
const MAX_REFUSALS: i64 = 3;

fn float_setting(name: &str, default: f64, minimum: f64, what: &str, cell: &'static OnceLock<f64>) -> f64 {
    let value = *cell.get_or_init(|| settings::float(name, default, minimum, what));
    settings::tuned(&format!("pilot_activate.{name}"), value)
}

fn int_setting(name: &str, default: i64, minimum: i64, what: &str, cell: &'static OnceLock<i64>) -> i64 {
    let value = *cell.get_or_init(|| settings::int(name, default, minimum, what));
    settings::tuned_int(&format!("pilot_activate.{name}"), value)
}

fn poll_s() -> f64 {
    static V: OnceLock<f64> = OnceLock::new();
    float_setting("POLL_S", 5.0, 0.05, "safety net while waiting: liveness.notify wakes the run first, re-reading the Matters each second would buy nothing", &V)
}

fn await_timeout_s() -> f64 {
    static V: OnceLock<f64> = OnceLock::new();
    float_setting("AWAIT_TIMEOUT_S", 600.0, 1.0, "bound of an awaited intention's Response", &V)
}

fn wait_timeout_default_s() -> f64 {
    static V: OnceLock<f64> = OnceLock::new();
    float_setting("WAIT_TIMEOUT_S", 3600.0, 1.0, "how long a wait group waits for answers that never come; limits.wait_timeout_s lowers or raises it", &V)
}

fn delivery_attempts() -> i64 {
    static V: OnceLock<i64> = OnceLock::new();
    int_setting("DELIVERY_ATTEMPTS", 3, 1, "a Response that mailbox.send does not take is offered again this many times", &V)
}

fn delivery_backoff_s() -> f64 {
    static V: OnceLock<f64> = OnceLock::new();
    float_setting("DELIVERY_BACKOFF_S", 0.2, 0.0, "pause before a Response that mailbox.send did not take is offered again (doubled at each attempt)", &V)
}

fn max_chain_steps() -> i64 {
    static V: OnceLock<i64> = OnceLock::new();
    int_setting("MAX_CHAIN_STEPS", 50, 1, "inferences allowed in the chain of ONE message (projection / failure resumptions included)", &V)
}

/// (continuity_id, intention_id) of awaited invocations alive in THIS process.
static INFLIGHT: Mutex<Option<HashSet<(String, String)>>> = Mutex::new(None);

fn inflight<T>(f: impl FnOnce(&mut HashSet<(String, String)>) -> T) -> T {
    f(INFLIGHT.lock().unwrap_or_else(|e| e.into_inner()).get_or_insert_with(HashSet::new))
}

pub fn reset() {
    inflight(|s| s.clear());
}

/// Recoverable failures of a treatment: an AgenticError or a timeout (asyncio.TimeoutError).
fn recoverable(f: &Fault) -> bool {
    f.is_agentic() || f.class == "TimeoutError"
}

fn status_of(v: &Value) -> Option<&str> {
    v.get("status").and_then(Value::as_str)
}

fn groups_of(rt: &Value) -> Vec<Value> {
    py::list(rt.get("active_wait_groups"))
}

/// Inferences allowed for ONE message: the pilot may lower the default ceiling, never raise it.
fn chain_limit(pilot: &Value) -> i64 {
    match py::obj(pilot.get("limits")).get("max_inferences_per_message") {
        Some(v) if py::is_int(Some(v)) && v.as_i64().unwrap_or(0) > 0 => v.as_i64().unwrap_or(0).min(max_chain_steps()),
        _ => max_chain_steps(),
    }
}

pub struct Ctx<'a> {
    port: &'a dyn Port,
    cid: String,
    ids: MatterIds,
    pilot: Value,
    run_id: Option<String>,
    /// the identifier a delegating parent knows
    lineage_id: String,
    measured_tokens: Option<i64>,
    measured_estimated: bool,
    measured_detail: Map<String, Value>,
    /// why the provider stopped on its last answer
    last_finish: Option<String>,
    /// set when a Capacity, not a pilot_definition, decides
    capacity_ref: Option<Value>,
    compaction_failed: bool,
    /// outputs refused by the policy in a row, in the chain of the current message
    refusals: i64,
    /// the pilot_ref this run decides with
    pilot_ref: Value,
    /// user messages absorbed by the chain in progress, claimed until its end
    absorbed: Vec<Value>,
    /// the MCP tools offered to this run, pinned for the run
    mcp_projection: Option<Value>,
    /// the output of the last inference when the model called native tools
    last_tool_output: Option<Value>,
    /// the cognitive vocabulary of the world, collected once per effective activation and stable for all of it (never persisted):
    /// an object (possibly empty), or None when it could not be read (then the reason)
    cognitive_vocabulary: Option<Value>,
    cognitive_unavailable: Option<String>,
    /// the message of the failure, for the journal
    cognitive_message: Option<String>,
    /// with remote instances: connected and not_connected of the collection
    cognitive_instances: Option<(Vec<String>, Map<String, Value>)>,
    /// the explicit initial disposition of a pilot_definition with prompt_matters, composed once per effective activation and after
    /// set_pilot (None: the legacy disposition); or the configuration failure that stops the first treatment before any inference
    disposition: Option<String>,
    disposition_error: Option<Fault>,
}

impl Ctx<'_> {
    fn run(&self) -> Value {
        self.run_id.clone().map(Value::from).unwrap_or(Value::Null)
    }

    fn call(&self, cap: &str, params: Value) -> Res<Map<String, Value>> {
        self.port.call(&format!("{CONTEXT}/{cap}"), &params)
    }
}

// =============================================================================
/// A wake answers at once; any other activation may last as long as the run it drives or waits for, so it acknowledges itself as
/// long-running before its single final answer.
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    port.own_authority_when_self_called(); // a run that agentic_core started itself acts with its own principal
    if params.get("wake") == Some(&Value::Bool(true)) {
        return run_inner(port, params);
    }
    let _keepalive = port.keepalive();
    run_inner(port, params)
}

fn run_inner(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let ids = matter_ids(&cid)?;
    // --- #resolve_state / #resolve_pilot ----------------------------------------------
    let resolved = (|| -> Res<Value> {
        let views = port.matter_read_many(&[ids.continuity.clone(), ids.mailbox.clone(), ids.runtime.clone()])?;
        continuity_store::get(port, &cid)?;
        Ok(views[0].content.clone())
    })();
    let continuity = match resolved {
        Err(f) if f.is("NotFound") => return Err(consistency("continuity, journal, mailbox or runtime is missing", f.details)),
        other => other?,
    };
    let (pilot, capacity_ref) = resolve_pilot(port, &continuity)?;
    let mut ctx = Ctx {
        port,
        cid: cid.clone(),
        ids,
        pilot,
        run_id: None,
        lineage_id: if py::truthy(continuity.get("lineage_id")) { py::str_of(&continuity["lineage_id"]) } else { cid.clone() },
        measured_tokens: None,
        measured_estimated: false,
        measured_detail: Map::new(),
        last_finish: None,
        capacity_ref,
        compaction_failed: false,
        refusals: 0,
        pilot_ref: crate::substrate::states::field(&continuity, "pilot_ref")?.clone(),
        absorbed: Vec::new(),
        mcp_projection: None,
        last_tool_output: None,
        cognitive_vocabulary: None,
        cognitive_unavailable: None,
        cognitive_message: None,
        cognitive_instances: None,
        disposition: None,
        disposition_error: None,
    };
    if status_of(&continuity) == Some("archived") {
        // read-only history: nothing is ever activated on it
        return Ok(obj(json!({"continuity_id": cid, "run_id": null, "status": "archived", "current_message_id": null})));
    }
    // --- #ownership: an activation waits for the live run that owns the continuity to end; a wake never waits ------------
    let wake = params.get("wake") == Some(&Value::Bool(true));
    let deadline = event::monotonic() + await_timeout_s();
    let acquired = loop {
        let (acquired, runtime_state) = acquire(&mut ctx)?;
        if let Some(mode) = acquired {
            break mode;
        }
        if wake || !matches!(status_of(&runtime_state), Some("running" | "waiting")) || event::monotonic() >= deadline {
            return Ok(result(&cid, &runtime_state));
        }
        liveness::wait_change(&cid, poll_s());
    };
    let run_id = ctx.run_id.clone().unwrap_or_default();
    liveness::mark_live(&cid, &run_id);
    let role = inference_window::enter_loop(&cid); // the writes of this loop pass a window reserved for it
    // #cognitive_vocabulary: after the acquisition, before the activity, once
    // #compose_disposition: once per effective activation, kept for all of it
    let collected =
        if ctx.capacity_ref.is_none() { collect_cognitive_vocabulary(&mut ctx).and_then(|_| compose_disposition(&mut ctx)) } else { Ok(()) }; // for a pilot_definition only
    let driven = collected.and_then(|_| drive(&mut ctx, acquired == "recovered"));
    inference_window::leave_loop(role);
    inference_window::clear(&cid); // no reservation outlives the run: its requests become normal messages
    liveness::drop_live(&cid, ctx.run_id.as_deref().unwrap_or(""));
    let status = match driven {
        Err(f) if f.is("NotFound") => "deleted".to_string(), // the continuity vanished under the run (continuity.delete)
        other => other?,
    };
    Ok(obj(json!({"continuity_id": cid, "run_id": ctx.run(), "status": status, "current_message_id": null})))
}

const VOCABULARY_QUERY: &str = "/root/vocabulary.query";
const COGNITIVE_HEADER: &str = "## Cognitive vocabulary\n";

/// The cognitive vocabulary of the world: one vocabulary.query on the branch objective.cognition, made by the runtime, never by the
/// model. An absent branch is an empty vocabulary; any other failure leaves it unknown, said to the journal and to the model. Only a
/// pilot_definition receives it: a Capacity pilot is a deterministic workflow, whose cognitive activity is a sub-continuity of its own.
fn collect_cognitive_vocabulary(ctx: &mut Ctx) -> Res<()> {
    let instances = if ctx.capacity_ref.is_none() { remote::addresses(Some(&ctx.pilot)) } else { Vec::new() };
    if !instances.is_empty() {
        // remote_instances: one merged vocabulary over every instance, with who answered
        let params = json!({"axis": "objective", "path": "cognition"});
        let mut all = vec![remote::LOCAL.to_string()];
        all.extend(instances);
        let answers = remote::ask_all(ctx.port, VOCABULARY_QUERY, &params, "reflexive", &all, remote::timeout_of(Some(&ctx.pilot)), None);
        let response = remote::discovery_response(VOCABULARY_QUERY, &params, &answers);
        let (connected, not_connected) = remote::connection(&answers);
        ctx.cognitive_instances = Some((connected, not_connected.clone()));
        if status_of(&response) == Some("ok") {
            ctx.cognitive_vocabulary = Some(response["payload"]["vocabulary"].clone());
            return Ok(());
        }
        ctx.cognitive_unavailable = Some("unavailable".into());
        ctx.cognitive_message = Some(py::str_of(&response["error"]["message"]));
        trace(ctx.port, &ctx.cid, "event", json!({"event": "cognitive_vocabulary_unavailable", "reason": ctx.cognitive_unavailable,
            "message": ctx.cognitive_message, "not_connected": not_connected}))?;
        return Ok(());
    }
    match ctx.port.call_capacity(VOCABULARY_QUERY, &json!({"axis": "objective", "path": "cognition"}), "reflexive", None) {
        Ok(out) => {
            ctx.cognitive_vocabulary = Some(out.get("vocabulary").filter(|v| v.is_object()).cloned().unwrap_or(json!({})));
            return Ok(());
        }
        // the branch does not exist: to a wrapper the engine says every absence the same way, without its reason (a refusal is unauthorized)
        Err(f) if f.is("NotFound") => {
            ctx.cognitive_vocabulary = Some(json!({}));
            return Ok(());
        }
        Err(f) if f.is_agentic() => {
            ctx.cognitive_unavailable = Some(f.reason.clone());
            ctx.cognitive_message = Some(f.message.clone());
        }
        Err(f) => return Err(f),
    }
    trace(ctx.port, &ctx.cid, "event", json!({"event": "cognitive_vocabulary_unavailable", "reason": ctx.cognitive_unavailable, "message": ctx.cognitive_message}))?;
    Ok(())
}

/// The part of the system text that gives the cognitive vocabulary, serialized with sorted keys; an unknown one is said unknown.
pub fn cognitive_section(vocabulary: Option<&Value>, unavailable: Option<&str>, instances: Option<&(Vec<String>, Map<String, Value>)>) -> Option<String> {
    if let (Some(v), Some((connected, not_connected))) = (vocabulary, instances) {
        let mut lines = vec![format!("Semantic paths and values present under objective.cognition, merged over the instances: {}.", connected.join(", "))];
        if !not_connected.is_empty() {
            let items: Vec<String> = not_connected.iter().map(|(i, r)| format!("{i} ({})", py::str_of(r))).collect();
            lines.push(format!("Not connected: {}.", items.join(", ")));
        }
        return Some(format!("{COGNITIVE_HEADER}{}\n{}", lines.join("\n"), py::dumps(v, py::Dumps { sort_keys: true, ensure_ascii: false, compact: false })));
    }
    if let Some(v) = vocabulary {
        return Some(format!("{COGNITIVE_HEADER}Semantic paths and values present under objective.cognition:\n{}",
            py::dumps(v, py::Dumps { sort_keys: true, ensure_ascii: false, compact: false })));
    }
    unavailable.map(|u| format!("{COGNITIVE_HEADER}The paths under objective.cognition could not be read for this activation ({u}): they are unknown, not absent."))
}

fn cognitive_of(ctx: &Ctx) -> Option<String> {
    cognitive_section(ctx.cognitive_vocabulary.as_ref(), ctx.cognitive_unavailable.as_deref(), ctx.cognitive_instances.as_ref())
}

/// (pilot_definition content, Capacity reference) of what decides for the continuity now.
fn resolve_pilot(port: &dyn Port, continuity: &Value) -> Res<(Value, Option<Value>)> {
    let reference = crate::substrate::states::field(continuity, "pilot_ref")?;
    if pilot_ref::is_capacity(reference) {
        return Ok((json!({}), Some(reference.clone()))); // a Capacity pilot has no pilot_definition: its plan carries prompts, models and limits
    }
    let matter_id = py::str_of(crate::substrate::states::field(reference, "matter_id")?);
    match port.matter_read(&matter_id, reference.get("context").and_then(Value::as_str)) {
        Ok(view) => Ok((view.content, None)),
        Err(f) if f.is("NotFound") => Err(consistency("pilot_definition referenced by pilot_ref does not exist", Map::new())),
        Err(f) => Err(f),
    }
}

/// A control (set_pilot) changed who decides: the next inference of this very run is the new pilot's.
fn reload_pilot(ctx: &mut Ctx) -> Res<()> {
    let continuity = ctx.port.matter_read(&ctx.ids.continuity, None)?.content;
    let reference = crate::substrate::states::field(&continuity, "pilot_ref")?.clone();
    if reference != ctx.pilot_ref {
        let (pilot, capacity_ref) = resolve_pilot(ctx.port, &continuity)?;
        ctx.pilot = pilot;
        ctx.capacity_ref = capacity_ref;
        ctx.pilot_ref = reference;
        if ctx.capacity_ref.is_none() && ctx.cognitive_vocabulary.is_none() && ctx.cognitive_unavailable.is_none() {
            collect_cognitive_vocabulary(ctx)?; // a Capacity pilot gave way to a pilot_definition: its first collection of the activation
        }
        compose_disposition(ctx)?; // the disposition of the new pilot, never the previous one's
    }
    Ok(())
}

/// #compose_disposition: the explicit disposition of a pilot_definition with prompt_matters, or nothing (legacy, Capacity pilot). A
/// failure is kept, not raised: it fails the first treatment of the activation before any inference, and is never read as a deletion.
fn compose_disposition(ctx: &mut Ctx) -> Res<()> {
    ctx.disposition = None;
    ctx.disposition_error = None;
    if ctx.capacity_ref.is_some() {
        return Ok(());
    }
    match disposition::compose(ctx.port, &ctx.pilot) {
        Ok(composed) => ctx.disposition = composed,
        Err(f) if f.is("ConfigurationError") => ctx.disposition_error = Some(f),
        Err(f) => return Err(f),
    }
    Ok(())
}

fn result(cid: &str, rt: &Value) -> Map<String, Value> {
    obj(json!({"continuity_id": cid, "run_id": rt.get("run_id"), "status": rt.get("status"), "current_message_id": rt.get("current_message_id")}))
}

/// idle -> running with a new run_id, in one guarded runtime write. A runtime that says running/waiting for a run that is not alive in
/// this process is an orphan: it is taken over by a new run_id.
fn acquire(ctx: &mut Ctx) -> Res<(Option<String>, Value)> {
    let here = ctx.port.wrapper_name();
    let new = new_run_id(&here);
    let cid = ctx.cid.clone();
    // runs of another wrapper, and what it answered of them
    let mut asked: HashMap<String, bool> = HashMap::new();
    loop {
        let outcome = {
            let yielding = || ctx.port.yielding();
            let _lock = critical(&[cid.as_str()], Some(&yielding));
            let mode: Option<(String, Option<String>)> = crate::substrate::cas::update_matter(ctx.port, &ctx.ids.runtime, None, Some("runtime"), None, &mut |mut f: Value| {
                let state = py::str_of(crate::substrate::states::field(&f, "status")?);
                if state == "idle" {
                    f["status"] = json!("running");
                    f["run_id"] = json!(new);
                    let recovered = py::truthy(f.get("current_message_id")) || py::truthy(f.get("active_wait_groups"));
                    let mode = if recovered { "recovered" } else { "fresh" };
                    return Ok((Some(f), Some((mode.to_string(), None))));
                }
                let run_id = f.get("run_id").and_then(Value::as_str).map(String::from);
                if (state == "running" || state == "waiting") && !liveness::is_live(&cid, run_id.as_deref()) {
                    let owner = liveness::owner_of(run_id.as_deref());
                    let key = run_id.clone().unwrap_or_default();
                    if !owner.is_empty() && !here.is_empty() && owner != here && !asked.contains_key(&key) {
                        return Ok((None, Some(("ask".to_string(), Some(key))))); // held by another wrapper: asked outside the lock
                    }
                    if !asked.get(&key).copied().unwrap_or(false) {
                        f["status"] = json!("running");
                        f["run_id"] = json!(new);
                        return Ok((Some(f), Some(("recovered".to_string(), None))));
                    }
                }
                Ok((None, None)) // suspended, or a live run already owns the continuity
            })?;
            match mode {
                None => return Ok((None, ctx.port.matter_read(&ctx.ids.runtime, None)?.content)),
                Some((mode, None)) => {
                    ctx.run_id = Some(new.clone());
                    liveness::mark_live(&cid, &new); // inside the lock: a concurrent activation sees it alive
                    return Ok((Some(mode), json!({})));
                }
                Some((_, Some(run_id))) => run_id,
            }
        };
        let alive = liveness::is_alive(ctx.port, &cid, Some(&outcome)); // never a call while the lock is held
        asked.insert(outcome, alive);
    }
}

// =============================================================================
fn drive(ctx: &mut Ctx, recovered: bool) -> Res<String> {
    let mut stimulus: Option<Value> = None;
    let mut steps: HashMap<String, i64> = HashMap::new();
    let mut max_steps = chain_limit(&ctx.pilot);
    if recovered {
        stimulus = recover(ctx)?;
    }
    for _ in 0..MAX_CYCLES {
        // --- #safe_point_controls ---------------------------------------------------
        let verdict = controls(ctx)?;
        if verdict == "deleted" || verdict == "suspended" {
            return Ok(verdict);
        }
        if verdict == "changed" {
            reload_pilot(ctx)?;
            max_steps = chain_limit(&ctx.pilot);
        }
        let rt = ctx.port.matter_read(&ctx.ids.runtime, None)?.content;
        if rt.get("run_id") != Some(&ctx.run()) {
            return Ok(py::str_of(crate::substrate::states::field(&rt, "status")?)); // ownership was lost
        }
        let groups = groups_of(&rt);
        // --- #compact: at the safe point (no message in progress, no wait group), when the context is too full
        if rt.get("current_message_id").map_or(true, Value::is_null)
            && groups.is_empty()
            && !ctx.compaction_failed
            && compaction_required(ctx)?
            && compact(ctx)? == "archived"
        {
            return Ok("archived".into());
        }
        // --- #select_work: satisfied wait groups first, then the chain in progress, then new work
        let group = groups.iter().find(|g| status_of(g) == Some("satisfied")).cloned();
        let mut message_id = rt.get("current_message_id").cloned().unwrap_or(Value::Null);
        // --- #absorb: a user message that arrived while a chain is in progress joins that chain (a pilot_definition only)
        let mut absorbed_now: Vec<Value> = Vec::new();
        if !message_id.is_null() && ctx.capacity_ref.is_none() && !mcp::tool_turn_open(&groups) {
            absorbed_now = absorb(ctx)?;
            if !absorbed_now.is_empty() {
                steps.remove(&py::str_of(&message_id)); // a new demand renews the allowance of inferences of the chain
            }
        }
        if message_id.is_null() {
            let got = ctx.call("mailbox.read", json!({"continuity_id": ctx.cid, "run_id": ctx.run(), "priority": "normal"}))?;
            message_id = got.get("message_id").cloned().unwrap_or(Value::Null);
            if message_id.is_null() {
                let outcome = settle(ctx)?;
                if outcome == "continue" {
                    continue;
                }
                return Ok(outcome);
            }
            set_current_message(ctx, &message_id)?;
        }
        if let Some(g) = &group {
            stimulus = Some(wait_result(g));
        } else if stimulus.is_none() && absorbed_now.is_empty() && groups.iter().any(|g| status_of(g) == Some("waiting")) {
            if wait_for_resumption(ctx)? == "lost" {
                return Ok("waiting".into());
            }
            continue;
        }
        let key = py::str_of(&message_id);
        let count = steps.entry(key.clone()).or_insert(0);
        *count += 1;
        let attempt = if *count > max_steps {
            Err(agentic(format!("the cognitive chain of message {key} exceeded {max_steps} inferences"), Map::new()))
        } else {
            chain_step(ctx, &message_id, stimulus.clone(), group.clone(), &absorbed_now)
        };
        let done = match attempt {
            Ok(done) => done,
            Err(f) if recoverable(&f) => {
                if f.is("NotFound") && !ctx.port.matter_exists(&ctx.ids.continuity, None)? {
                    return Err(f); // the continuity vanished under the run: continuity.delete
                }
                let outcome = fail(ctx, &message_id, &f)?; // anything else is a failure of the treatment
                if outcome == "retry" || outcome == "parked" {
                    steps.remove(&key); // each attempt has its own bound of inferences
                    continue;
                }
                return Ok(outcome);
            }
            Err(f) => return Err(f),
        };
        stimulus = done.get("stimulus").cloned().filter(|s| !s.is_null());
        match done.get("state").and_then(Value::as_str) {
            Some("waiting") => {
                if wait_for_resumption(ctx)? == "lost" {
                    return Ok("waiting".into());
                }
            }
            Some("complete") => {
                complete(ctx, &message_id)?;
                stimulus = None;
            }
            Some("archived") => {
                set_current_message(ctx, &Value::Null)?;
                publish_idle(ctx)?;
                return Ok("archived".into());
            }
            _ => {}
        }
    }
    Err(agentic("cognitive loop exceeded its cycle bound", Map::new()))
}

// -----------------------------------------------------------------------------
/// Claim the user messages that wait while a chain is in progress, in arrival order. They are not made the current message.
fn absorb(ctx: &mut Ctx) -> Res<Vec<Value>> {
    let mut got = Vec::new();
    loop {
        let read = ctx.call("mailbox.read", json!({"continuity_id": ctx.cid, "run_id": ctx.run(), "priority": "normal", "kind": "user"}))?;
        let message_id = read.get("message_id").cloned().unwrap_or(Value::Null);
        if message_id.is_null() {
            return Ok(got);
        }
        got.push(message_id.clone());
        ctx.absorbed.push(message_id);
    }
}

fn claimed_by_me(ctx: &Ctx, message_id: &Value) -> Res<bool> {
    let mailbox = ctx.port.matter_read(&ctx.ids.mailbox, None)?.content;
    let entry = find_entry(&entries(&mailbox)?, &py::str_of(message_id));
    Ok(entry.is_some_and(|e| status_of(&e) == Some("claimed") && e.get("claimed_by") == Some(&ctx.run())))
}

/// The chain does not end normally (failure, succession): the absorbed messages go back in the queue, to be taken again.
fn release_absorbed(ctx: &mut Ctx) -> Res<()> {
    for message_id in ctx.absorbed.clone() {
        if claimed_by_me(ctx, &message_id)? {
            ctx.call("mailbox.release", json!({"continuity_id": ctx.cid, "message_id": message_id, "run_id": ctx.run()}))?;
        }
    }
    ctx.absorbed.clear();
    Ok(())
}

/// Is a user message waiting in the queue? The entries do not carry the kind of their message: it is read in the journal.
fn user_waiting(ctx: &Ctx, mailbox_state: &Value) -> Res<bool> {
    let pending: Vec<String> = entries(mailbox_state)?
        .iter()
        .filter(|e| status_of(e) == Some("pending") && e.get("priority").and_then(Value::as_str) == Some("normal"))
        .map(|e| py::str_of(e.get("message_id").unwrap_or(&Value::Null)))
        .collect();
    if pending.is_empty() {
        return Ok(false);
    }
    let journal = continuity_store::get(ctx.port, &ctx.cid)?;
    let j = continuity_store::lock(&journal);
    Ok(pending.iter().any(|m| j.kind_of(m).as_deref() == Some("user")))
}

/// Claim, apply and acknowledge pending controls one at a time, in seq order, until none remains.
fn controls(ctx: &mut Ctx) -> Res<String> {
    let mut applied = false;
    loop {
        let got = ctx.call("mailbox.read", json!({"continuity_id": ctx.cid, "run_id": ctx.run(), "priority": "control"}))?;
        let message_id = got.get("message_id").cloned().unwrap_or(Value::Null);
        if message_id.is_null() {
            return Ok(if applied { "changed" } else { "none" }.into());
        }
        let message = {
            let journal = continuity_store::get(ctx.port, &ctx.cid)?;
            let m = continuity_store::lock(&journal).message(&py::str_of(&message_id));
            m.ok_or_else(|| Fault::other("TypeError", "'NoneType' object is not subscriptable"))?
        };
        let (action, content) = parse_control(message.get("content"))?;
        let verdict = apply_at_safe_point(ctx.port, &ctx.cid, &ctx.ids, ctx.run_id.as_deref().unwrap_or(""), &action, &content)?;
        if verdict == DELETED {
            return Ok("deleted".into()); // terminal: the mailbox disappeared with the continuity, no ack
        }
        ctx.call("mailbox.ack", json!({"continuity_id": ctx.cid, "message_id": message_id, "run_id": ctx.run()}))?;
        applied = true;
        if action == "suspend" {
            return Ok("suspended".into());
        }
    }
}

fn set_current_message(ctx: &Ctx, message_id: &Value) -> Res<()> {
    let run = ctx.run();
    update(ctx.port, &ctx.ids.runtime, &ctx.cid, "runtime", |mut f| {
        if f.get("run_id") != Some(&run) {
            return Err(refused("the run no longer owns the continuity", Map::new()));
        }
        if f.get("current_message_id").unwrap_or(&Value::Null) == message_id {
            return Ok((None, ()));
        }
        f["current_message_id"] = message_id.clone();
        Ok((Some(f), ()))
    })
}

fn complete(ctx: &mut Ctx, message_id: &Value) -> Res<()> {
    ctx.refusals = 0;
    ctx.call("mailbox.ack", json!({"continuity_id": ctx.cid, "message_id": message_id, "run_id": ctx.run()}))?;
    for absorbed in ctx.absorbed.clone() {
        // the messages the chain absorbed end with it
        match ctx.call("mailbox.ack", json!({"continuity_id": ctx.cid, "message_id": absorbed, "run_id": ctx.run()})) {
            Err(f) if f.is("NotFound") || f.is("Refused") => {}
            other => {
                other?;
            }
        }
    }
    ctx.absorbed.clear();
    set_current_message(ctx, &Value::Null)
}

/// The current treatment fails explicitly: error recorded, claim released with one more attempt (effects are never rolled back).
fn fail(ctx: &mut Ctx, message_id: &Value, exc: &Fault) -> Res<String> {
    ctx.refusals = 0;
    release_absorbed(ctx)?;
    trace(ctx.port, &ctx.cid, "error", json!({"event": "treatment_failed", "message_id": message_id, "error": exc.text()}))?;
    let mut released = Map::new();
    if claimed_by_me(ctx, message_id)? {
        released = ctx.call("mailbox.release", json!({"continuity_id": ctx.cid, "message_id": message_id, "run_id": ctx.run(), "failed": true}))?;
    }
    set_current_message(ctx, &Value::Null)?;
    if py::truthy(released.get("parked")) {
        trace(ctx.port, &ctx.cid, "error", json!({"event": "message_parked", "message_id": message_id, "attempts": released.get("attempts")}))?;
        abandon_wait_groups(ctx, message_id)?;
        return Ok("parked".into());
    }
    if py::truthy(released.get("attempts")) {
        return Ok("retry".into()); // counted and back in the queue: the run keeps its ownership and goes on
    }
    publish_idle(ctx)?;
    Ok("idle".into())
}

/// The message is parked: the groups of its chain are closed with it, and the answers they captured are acknowledged.
fn abandon_wait_groups(ctx: &Ctx, message_id: &Value) -> Res<()> {
    let groups = groups_of(&ctx.port.matter_read(&ctx.ids.runtime, None)?.content);
    if groups.is_empty() {
        return Ok(());
    }
    let ids: Vec<Value> = groups.iter().map(|g| g.get("id").cloned().unwrap_or(Value::Null)).collect();
    trace(ctx.port, &ctx.cid, "event", json!({"event": "wait_groups_abandoned", "message_id": message_id, "wait_group_ids": ids}))?;
    for group in &groups {
        complete_group(ctx, &group["id"], &py::list(group.get("received")))?;
    }
    Ok(())
}

fn publish_idle(ctx: &Ctx) -> Res<bool> {
    let run = ctx.run();
    update(ctx.port, &ctx.ids.runtime, &ctx.cid, "runtime", |mut f| {
        if f.get("run_id") != Some(&run) {
            return Ok((None, false));
        }
        f["status"] = json!("idle");
        f["run_id"] = Value::Null;
        f["current_message_id"] = Value::Null;
        Ok((Some(f), true))
    })
}

/// Release-and-recheck: publish idle (guarded), then re-read; re-acquire if work appeared meanwhile.
fn settle(ctx: &mut Ctx) -> Res<String> {
    if !publish_idle(ctx)? {
        return Ok("idle".into());
    }
    liveness::drop_live(&ctx.cid, ctx.run_id.as_deref().unwrap_or(""));
    // one request for both, read in this order (mailbox, then runtime): an entry that lands after the mailbox read finds the runtime idle
    let views = ctx.port.matter_read_many(&[ctx.ids.mailbox.clone(), ctx.ids.runtime.clone()])?;
    let (mbx, rt) = (&views[0].content, &views[1].content);
    let journal = continuity_store::get(ctx.port, &ctx.cid)?;
    let pending = {
        let j = continuity_store::lock(&journal);
        entries(mbx)?.iter().any(|e| status_of(e) == Some("pending") && j.has(e.get("message_id").and_then(Value::as_str).unwrap_or("")))
    };
    if status_of(rt) == Some("idle") && pending {
        ctx.run_id = None;
        if acquire(ctx)?.0.is_some() {
            liveness::mark_live(&ctx.cid, ctx.run_id.as_deref().unwrap_or(""));
            return Ok("continue".into());
        }
    }
    Ok("idle".into())
}

/// The run is waiting: runtime.status = waiting, and the same run resumes when a group is satisfied.
fn wait_for_resumption(ctx: &mut Ctx) -> Res<String> {
    let run = ctx.run();
    let state = update(ctx.port, &ctx.ids.runtime, &ctx.cid, "runtime", |mut f| {
        if f.get("run_id") != Some(&run) {
            return Ok((None, "lost"));
        }
        if groups_of(&f).iter().any(|g| status_of(g) == Some("satisfied")) {
            return Ok((None, "go"));
        }
        match status_of(&f) {
            Some("waiting") => return Ok((None, "waiting")),
            Some("running") => {}
            _ => return Ok((None, "lost")),
        }
        f["status"] = json!("waiting");
        Ok((Some(f), "waiting"))
    })?;
    if state == "lost" {
        return Ok("lost".into());
    }
    let mut waiting_since = event::monotonic();
    if state == "go" {
        return Ok("go".into());
    }
    loop {
        let rt = ctx.port.matter_read(&ctx.ids.runtime, None)?.content;
        if rt.get("run_id") != Some(&ctx.run()) {
            return Ok("lost".into());
        }
        let groups = groups_of(&rt);
        if groups.iter().any(|g| status_of(g) == Some("satisfied")) {
            return Ok("go".into());
        }
        let mbx = ctx.port.matter_read(&ctx.ids.mailbox, None)?.content;
        if entries(&mbx)?.iter().any(|e| status_of(e) == Some("pending") && e.get("priority").and_then(Value::as_str) == Some("control")) {
            return Ok("go".into()); // a control reached a safe point (the waiting state is one)
        }
        if ctx.capacity_ref.is_none() && !mcp::tool_turn_open(&groups) && user_waiting(ctx, &mbx)? {
            return Ok("go".into()); // a user message joins the chain in progress
        }
        if event::monotonic() - waiting_since >= wait_timeout_s(ctx) {
            expire_waits(ctx, &groups)?; // the answers that did not come become error answers: the wait ends
            waiting_since = event::monotonic();
            continue;
        }
        liveness::wait_change(&ctx.cid, poll_s());
    }
}

fn wait_timeout_s(ctx: &Ctx) -> f64 {
    let source = ctx.capacity_ref.as_ref().unwrap_or(&ctx.pilot);
    match py::obj(source.get("limits")).get("wait_timeout_s") {
        Some(v) if v.is_number() && v.as_f64().unwrap_or(0.0) > 0.0 => v.as_f64().unwrap_or(0.0),
        _ => wait_timeout_default_s(),
    }
}

/// Every answer a waiting group still expects becomes an error answer (timeout), delivered like any other through mailbox.send.
fn expire_waits(ctx: &Ctx, groups: &[Value]) -> Res<()> {
    for group in groups {
        if status_of(group) != Some("waiting") {
            continue;
        }
        let received: Vec<Value> = py::list(group.get("received")).iter().map(|r| r.get("expected_ref").cloned().unwrap_or(Value::Null)).collect();
        for item in py::list(group.get("expected")) {
            let r = item.get("ref").cloned().unwrap_or(Value::Null);
            if received.contains(&r) {
                continue;
            }
            let error = json!({"origin": "agentic_core", "code": "timeout", "message": "no answer came within the wait delay: the state of what was expected is unknown"});
            let rs = py::str_of(&r);
            let message = if item.get("type").and_then(Value::as_str) == Some("intention") {
                json!({"id": format!("timeout_{}_{rs}", ctx.cid), "from": "agentic_core", "to": ctx.cid, "kind": "capacity_response",
                    "content": {"response": {"status": "error", "error": error}, "unresolved": true}, "correlation": {"intention_id": r}})
            } else {
                json!({"id": format!("timeout_{}_{rs}", ctx.cid), "from": format!("timeout:{rs}"), "to": ctx.cid, "kind": "continuity",
                    "content": {"outcome": "error", "unresolved": true, "error": error}, "correlation": py::obj(item.get("correlation"))})
            };
            match ctx.call("mailbox.send", json!({"continuity_id": ctx.cid, "message": message})) {
                Err(f) if f.is("Refused") || f.is("ConsistencyError") => {} // already delivered, or the real answer came first
                other => {
                    other?;
                }
            }
        }
    }
    Ok(())
}

// =============================================================================
/// Takeover of an interrupted run: claims move to the new run, nothing already emitted is replayed.
fn recover(ctx: &mut Ctx) -> Res<Option<Value>> {
    let rt = ctx.port.matter_read(&ctx.ids.runtime, None)?.content;
    let message_id = rt.get("current_message_id").cloned().unwrap_or(Value::Null);
    let run = ctx.run();
    let still_open = update(ctx.port, &ctx.ids.mailbox, &ctx.cid, "mailbox", |mut f| {
        // one run per continuity: any claim held by another run_id belongs to a dead run
        let (mut changed, mut open) = (false, false);
        for entry in crate::substrate::states::entries_mut(&mut f)?.iter_mut() {
            if status_of(entry) == Some("claimed") && entry.get("claimed_by") != Some(&run) {
                if entry.get("priority").and_then(Value::as_str) == Some("normal") && entry.get("message_id") != Some(&message_id) {
                    entry["status"] = json!("pending"); // claimed, never started or absorbed by the chain: back in the queue
                    if let Some(o) = entry.as_object_mut() {
                        o.shift_remove("claimed_by");
                    }
                } else {
                    entry["claimed_by"] = run.clone();
                }
                changed = true;
            }
            if entry.get("message_id") == Some(&message_id) {
                open = true;
            }
        }
        Ok((if changed { Some(f) } else { None }, open))
    })?;
    if message_id.is_null() {
        return Ok(None);
    }
    if !still_open {
        set_current_message(ctx, &Value::Null)?;
        return Ok(None);
    }
    let groups = groups_of(&rt);
    if groups.is_empty() && chain_ended(ctx, &message_id)? {
        // the dead run wrote the last message of the chain and died before acknowledging: nothing is left to answer
        trace(ctx.port, &ctx.cid, "event", json!({"event": "run_recovered", "message_id": message_id, "already_answered": true}))?;
        ctx.call("mailbox.ack", json!({"continuity_id": ctx.cid, "message_id": message_id, "run_id": ctx.run()}))?;
        set_current_message(ctx, &Value::Null)?;
        return Ok(None);
    }
    trace(ctx.port, &ctx.cid, "event", json!({"event": "run_recovered", "message_id": message_id}))?;
    if groups.iter().any(|g| matches!(status_of(g), Some("waiting" | "satisfied"))) {
        resolve_lost_awaits(ctx, &groups)?;
        return Ok(None); // the durable wait state drives the resumption
    }
    Ok(Some(json!({"kind": "recovery", "run_id": ctx.run(), "message_id": message_id, "emitted": emitted_for(ctx, &message_id)?,
        "note": "The previous run was interrupted. Emitted intentions are never replayed; decide from the actual state."})))
}

/// Did the chain of this message end? Its last message (ends_chain) is in the journal, after the message, with the message as its cause.
fn chain_ended(ctx: &Ctx, message_id: &Value) -> Res<bool> {
    let journal = continuity_store::get(ctx.port, &ctx.cid)?;
    let seq = continuity_store::lock(&journal).seq_of(&py::str_of(message_id));
    let Some(seq) = seq.filter(|s| *s != 0) else { return Ok(false) };
    for line in continuity_store::lines_after(ctx.port, &ctx.cid, seq)? {
        let content = line.get("content");
        if line.get("kind").and_then(Value::as_str) == Some("pilot")
            && content.and_then(|c| c.get("ends_chain")) == Some(&Value::Bool(true))
            && py::obj(line.get("correlation")).get("causation_id") == Some(message_id)
        {
            return Ok(true);
        }
    }
    Ok(false)
}

/// What the journal knows of the chain of this message: each intention emitted since it, whether an answer was expected, whether one came.
fn emitted_for(ctx: &Ctx, message_id: &Value) -> Res<Vec<Value>> {
    let journal = continuity_store::get(ctx.port, &ctx.cid)?;
    let thread = continuity_store::lock(&journal).thread().to_vec();
    let seq = |m: &Value| m.get("seq").and_then(Value::as_f64).unwrap_or(0.0);
    let since = thread.iter().find(|m| m.get("id") == Some(message_id)).map(seq).unwrap_or(0.0);
    let answered: Vec<Value> = thread
        .iter()
        .filter(|m| m.get("kind").and_then(Value::as_str) == Some("capacity_response"))
        .map(|m| py::obj(m.get("correlation")).get("intention_id").cloned().unwrap_or(Value::Null))
        .collect();
    Ok(thread
        .iter()
        .filter(|m| m.get("kind").and_then(Value::as_str) == Some("capacity_intention") && seq(m) > since && m.get("content").is_some_and(Value::is_object))
        .map(|m| {
            let id = m["content"].get("id").cloned().unwrap_or(Value::Null);
            json!({"id": id, "await_response": m["content"].get("await_response"), "answered": answered.contains(&id)})
        })
        .collect())
}

/// An awaited invocation whose process is gone can never deliver its Response: the uncertainty is made explicit as an error Response.
fn resolve_lost_awaits(ctx: &Ctx, groups: &[Value]) -> Res<()> {
    for group in groups {
        if status_of(group) != Some("waiting") {
            continue;
        }
        let received: Vec<Value> = py::list(group.get("received")).iter().map(|r| r.get("expected_ref").cloned().unwrap_or(Value::Null)).collect();
        for item in py::list(group.get("expected")) {
            let r = item.get("ref").cloned().unwrap_or(Value::Null);
            if item.get("type").and_then(Value::as_str) != Some("intention") || received.contains(&r) {
                continue;
            }
            let rs = py::str_of(&r);
            if inflight(|s| s.contains(&(ctx.cid.clone(), rs.clone()))) {
                continue; // still alive in this process: its Response will arrive
            }
            if rs.starts_with("mcp_") {
                if let Some(known) = mcp_status_answer(ctx.port, &rs) {
                    // the gateway holds the terminal state of the call: that is its answer
                    let message = build_response_message(&ctx.cid, &json!({"id": r, "target_capacity": mcp::CALL_CAPACITY}), &known);
                    deliver_ignoring(ctx.port, &ctx.cid, &message)?;
                    continue;
                }
            }
            let response = json!({"status": "error", "error": {"origin": "agentic_core", "code": "unresolved",
                "message": "the state of this intention is unknown: its invocation was interrupted and is never replayed"}});
            let mut message = build_response_message(&ctx.cid, &json!({"id": r, "target_capacity": "unknown"}), &response);
            message["content"]["unresolved"] = json!(true);
            deliver_ignoring(ctx.port, &ctx.cid, &message)?;
        }
    }
    Ok(())
}

/// mailbox.send of a message, a refusal or a contradiction meaning it is already there.
fn deliver_ignoring(port: &dyn Port, cid: &str, message: &Value) -> Res<()> {
    match port.call(&format!("{CONTEXT}/mailbox.send"), &json!({"continuity_id": cid, "message": message})) {
        Err(f) if f.is("Refused") || f.is("ConsistencyError") => Ok(()), // already delivered, or the real answer came first under the same id
        other => other.map(|_| ()),
    }
}

/// What the resumed cognition is told: that the wait ended and how many answers it holds.
fn wait_result(group: &Value) -> Value {
    let received = py::list(group.get("received"));
    let no_success = group.get("condition").and_then(Value::as_str) == Some("first_success")
        && !received.is_empty()
        && received.iter().all(|r| r.get("outcome").and_then(Value::as_str) == Some("error"));
    json!({"kind": "active_wait_result", "wait_group_id": group.get("id"), "outcome": if no_success { "no_success" } else { "satisfied" },
        "received": received.len(), "expected": py::list(group.get("expected")).len()})
}

// =============================================================================
const COMPACTION_GUIDE: &str = "The context of this continuity is too full to go on. Write the synthesis that will be the first message of its successor.\n\
Answer with exactly one JSON object whose only used field is succession: { summary }.\n\
The summary must carry what is needed to continue without the history: the founding intention, what was decided and done,\n\
the facts and identifiers still relevant, what is waiting or pending, and what remains to do. Do not address the user.\n\
The runtime appends to your summary an exact ledger of the calls made (capacities, parameters, outcomes, identifiers of what was produced): do not copy it.\n\
Write what the ledger cannot say: where the work stands, what was decided and why, what is waiting and what remains to do.";

/// The size of the context of the last inference is a follow-up fact: an event line of the journal, not a state of runtime.
fn record_context_tokens(ctx: &Ctx, message_id: &Value) -> Res<()> {
    let Some(tokens) = ctx.measured_tokens else { return Ok(()) };
    let journal = continuity_store::get(ctx.port, &ctx.cid)?;
    let last = continuity_store::lock(&journal).measure.clone();
    if let Some(last) = last {
        if last.get("input_tokens") == Some(&json!(tokens)) && last.get("message_id").unwrap_or(&Value::Null) == message_id {
            return Ok(());
        }
    }
    let detail = ctx.measured_detail.clone();
    continuity_store::append(ctx.port, &ctx.cid, &[measure_line(message_id.as_str(), tokens, ctx.measured_estimated, Some(&detail))])?;
    Ok(())
}

/// The last measured size of the context, read from the in-memory continuity.
fn last_tokens(ctx: &Ctx) -> Res<Option<i64>> {
    let journal = continuity_store::get(ctx.port, &ctx.cid)?;
    let last = continuity_store::lock(&journal).measure.clone();
    Ok(last.and_then(|l| l.get("input_tokens").and_then(Value::as_i64)))
}

fn compaction_required(ctx: &Ctx) -> Res<bool> {
    let level = pressure(&ctx.pilot, last_tokens(ctx)?);
    if !level.is_some_and(|l| l["level"] == "required") {
        return Ok(false);
    }
    let mbx = ctx.port.matter_read(&ctx.ids.mailbox, None)?.content;
    Ok(entries(&mbx)?.iter().any(|e| status_of(e) == Some("pending") && e.get("priority").and_then(Value::as_str) == Some("normal")))
}

/// Inference of compaction at the safe point, then succession. Best effort: a failure leaves the continuity as it is.
fn compact(ctx: &mut Ctx) -> Res<String> {
    let continuity = ctx.port.matter_read(&ctx.ids.continuity, None)?.content;
    let view = Value::Object(project(ctx, &json!({}), "merge", &Value::Null)?);
    let tools = ctx.mcp_projection.as_ref().map(|p| py::list(p.get("tools"))).filter(|t| !t.is_empty());
    if let Some(f) = &ctx.disposition_error {
        // no compaction with a disposition that cannot be composed: never the legacy frame instead
        trace(ctx.port, &ctx.cid, "error", json!({"event": "compaction_failed", "error": f.text()}))?;
        ctx.compaction_failed = true;
        return Ok("failed".into());
    }
    let attempt = (|| -> Res<()> {
        let journal = continuity_store::get(ctx.port, &ctx.cid)?;
        prepare_model(ctx, &journal)?;
        let request = build_request(
            &ctx.pilot,
            &continuity,
            &view,
            None,
            Some(&json!({"kind": "compaction", "instruction": COMPACTION_GUIDE})),
            None,
            &[],
            tools.as_deref(),
            if tools.is_some() { Some("none") } else { None },
            None,
            cognitive_of(ctx).as_deref(),
            ctx.disposition.as_deref(),
        )?;
        let answer = infer(ctx, &request)?;
        let summary = if answer.is_object() { py::obj(answer.get("succession")).get("summary").cloned() } else { None };
        if !summary.as_ref().is_some_and(|s| (s.is_string() || s.is_object()) && py::truthy(Some(s))) {
            return Err(invalid("the compaction inference returned no summary", Map::new()));
        }
        release_absorbed(ctx)?;
        ctx.call("continuity.succeed", json!({"continuity_id": ctx.cid, "summary": summary, "run_id": ctx.run()}))?;
        Ok(())
    })();
    match attempt {
        Err(f) if recoverable(&f) => {
            trace(ctx.port, &ctx.cid, "error", json!({"event": "compaction_failed", "error": f.text()}))?;
            ctx.compaction_failed = true; // not asked again by this run
            return Ok("failed".into());
        }
        other => other?,
    }
    publish_idle(ctx)?;
    Ok("archived".into())
}

/// The pilot decided to continue in a new continuity. The message in progress goes with it, so the successor answers it.
fn decide_succession(ctx: &mut Ctx, succession: &Value) -> Res<Value> {
    let rt = ctx.port.matter_read(&ctx.ids.runtime, None)?.content;
    if !groups_of(&rt).is_empty() {
        let result = json!({"succeeded": [], "failed": "succession", "error": "a continuity with an active wait group cannot succeed", "remaining": []});
        let mut content = obj(json!({"event": "execution_error"}));
        content.extend(obj(result.clone()));
        trace(ctx.port, &ctx.cid, "error", Value::Object(content))?;
        let mut stimulus = obj(result);
        stimulus.insert("kind".into(), json!("execution_result"));
        return Ok(json!({"state": "again", "stimulus": stimulus}));
    }
    release_absorbed(ctx)?;
    let current = rt.get("current_message_id").cloned().unwrap_or(Value::Null);
    if !current.is_null() && claimed_by_me(ctx, &current)? {
        ctx.call("mailbox.release", json!({"continuity_id": ctx.cid, "message_id": current, "run_id": ctx.run()}))?;
    }
    ctx.call("continuity.succeed", json!({"continuity_id": ctx.cid, "summary": succession.get("summary"), "run_id": ctx.run()}))?;
    Ok(json!({"state": "archived", "stimulus": null}))
}

/// One inference of the chain of the current message, and the application of its decision.
fn chain_step(ctx: &mut Ctx, message_id: &Value, stimulus: Option<Value>, group: Option<Value>, absorbed: &[Value]) -> Res<Value> {
    let continuity = ctx.port.matter_read(&ctx.ids.continuity, None)?.content;
    let journal = continuity_store::get(ctx.port, &ctx.cid)?;
    let current = continuity_store::lock(&journal).message(&py::str_of(message_id));
    if ctx.capacity_ref.is_some() {
        return capacity_step(ctx, &continuity, current.as_ref(), stimulus.as_ref(), group.as_ref());
    }
    if let Some(f) = &ctx.disposition_error {
        return Err(f.clone()); // an explicit disposition that cannot be composed: no inference, the treatment fails (prompt_composition)
    }
    prepare_model(ctx, &journal)?;
    // --- #cognition: projection, context, inference, validation (one correction at most), inside the inference window -------
    let tools = mcp_tools(ctx)?; // outside the window: the gateway may take seconds to list a server
    let dynamic_asked = stimulus.as_ref().is_some_and(|s| s.get("kind").and_then(Value::as_str) == Some("projection") && py::truthy(s.get("projection_view")));
    let perceived = if dynamic_asked { None } else { perceive_memories(ctx)? }; // outside the window too: it searches and reads
    let mut adopt = vec![py::str_of(message_id)];
    adopt.extend(absorbed.iter().map(py::str_of));
    let (output, turn) = {
        let port = ctx.port;
        let yielding = || port.yielding();
        let _window = inference_window::hold(&ctx.cid, &adopt, Some(&yielding));
        record_perception(ctx, perceived.as_ref())?; // before the projection, so the evocation is the last line of the view
        let dynamic = stimulus
            .as_ref()
            .filter(|s| s.get("kind").and_then(Value::as_str) == Some("projection"))
            .and_then(|s| s.get("projection_view").cloned())
            .filter(|v| py::truthy(Some(v)));
        let view = match dynamic {
            Some(v) => v,
            None => Value::Object(project(ctx, &json!({}), "merge", &Value::Null)?),
        };
        let unavailable = ctx.mcp_projection.as_ref().map(|p| py::list(p.get("unavailable"))).filter(|u| !u.is_empty());
        let request = build_request(
            &ctx.pilot,
            &continuity,
            &view,
            current.as_ref(),
            stimulus.as_ref(),
            None,
            absorbed,
            tools.as_deref(),
            None,
            unavailable.as_deref(),
            cognitive_of(ctx).as_deref(),
            ctx.disposition.as_deref(),
        )?;
        let used = used_intention_ids(ctx)?;
        let (output, said) = infer_valid(ctx, &request, &used)?;
        if output == json!(mcp::TOOL_TURN) {
            record_context_tokens(ctx, message_id)?;
            let turn = record_tool_turn(ctx, message_id, &said)?;
            (output, Some(turn))
        } else {
            let output = declare_families(&ctx.pilot, output);
            record_context_tokens(ctx, message_id)?;
            record_decision(ctx, message_id, &said)?;
            (output, None)
        }
    };
    // the active_wait_result was consumed by this inference: its group completes before the decision applies
    if let Some(g) = &group {
        complete_group(ctx, &g["id"], &py::list(g.get("received")))?;
    }
    // --- #apply_decision ------------------------------------------------------------------
    match turn {
        Some(turn) => apply_mcp(ctx, &turn),
        None => apply(ctx, &output),
    }
}

/// The encounters since the previous perception, and the memories they evoke. None when the pilot has no automatic evocation or the new
/// lines record no encounter; {"failed": reason} when the perception failed (its encounters stay for the next one).
fn perceive_memories(ctx: &Ctx) -> Res<Option<Value>> {
    let Some(config) = evocation::settings(&ctx.pilot) else { return Ok(None) };
    let journal = continuity_store::get(ctx.port, &ctx.cid)?;
    let (through, lines, thread) = {
        let j = continuity_store::lock(&journal);
        let lines: Vec<Value> = j.thread().iter().filter(|m| m.get("seq").and_then(Value::as_i64).unwrap_or(0) > j.memory_seq).cloned().collect();
        (j.line_count, lines, j.thread().to_vec())
    };
    match evocation::perceive(ctx.port, &config, &lines, &thread, through) {
        Err(f) if f.is_agentic() => Ok(Some(json!({"failed": f.reason, "message": f.message}))),
        other => other,
    }
}

/// One memory_evocation line when memories were evoked, else an event that keeps the point reached; a failure is an event.
fn record_perception(ctx: &Ctx, perceived: Option<&Value>) -> Res<()> {
    let Some(perceived) = perceived else { return Ok(()) };
    if perceived.get("failed").is_some() {
        trace(ctx.port, &ctx.cid, "event", json!({"event": "memory_perception_failed", "reason": perceived["failed"], "message": perceived["message"]}))?;
    } else if py::truthy(perceived.get("memories")) {
        append_trace(ctx.port, &ctx.cid, "memory_evocation", perceived.clone(), None, None, None, Some("agentic_core"))?;
    } else {
        trace(ctx.port, &ctx.cid, "event", json!({"event": "memory_perceived", "through_seq": perceived["through_seq"]}))?;
    }
    Ok(())
}

/// The decision of a Capacity pilot: its plan runs in the engine, each prompt goes through pilot.infer. Its output is validated and
/// applied exactly as a pilot_definition's, without a correction inference: an invalid output is a defect of the plan.
fn capacity_step(ctx: &mut Ctx, _continuity: &Value, current: Option<&Value>, stimulus: Option<&Value>, group: Option<&Value>) -> Res<Value> {
    let reference = ctx.capacity_ref.clone().unwrap_or(Value::Null);
    let mut params = obj(json!({"continuity_id": ctx.cid, "run_id": ctx.run(), "message": current, "max_inferences": pilot_ref::max_inferences(&reference)}));
    let level = pressure(&json!({"limits": reference.get("limits")}), last_tokens(ctx)?);
    if let Some(level) = level.filter(|l| l["level"] != "none") {
        params.insert("context_pressure".into(), level);
    }
    if let Some(stimulus) = stimulus {
        let mut shown: Map<String, Value> = py::obj(Some(stimulus)).into_iter().filter(|(k, _)| k != "projection_view").collect();
        if let Some(view) = stimulus.get("projection_view").filter(|v| !v.is_null()) {
            shown.insert("projection".into(), view.clone());
        }
        params.insert("stimulus".into(), Value::Object(shown));
    }
    let target = format!("{}/{}", py::str_of(&reference["context"]), py::str_of(&reference["capacity"]));
    let output = match ctx.port.call_capacity(&target, &Value::Object(params), "user", Some(pilot_ref::timeout_s(&reference))) {
        Err(f) if f.is("NotFound") => {
            return Err(consistency(
                format!(
                    "the Capacity pilot referenced by pilot_ref, or an element its call names, does not exist or may not be used: {}",
                    f.message
                ),
                crate::details! {"pilot_ref": reference},
            ));
        }
        other => other?,
    };
    let output = decode_provider_output("pilot_output", &Value::Object(output))?;
    let used = used_intention_ids(ctx)?;
    let output = match validate_output(&normalize_output(&json!({}), &output, &used, None), &used, &[]) {
        Err(f) if f.is("InvalidRequest") => {
            let errors = f.details.get("errors").cloned().unwrap_or(json!([f.message]));
            trace(ctx.port, &ctx.cid, "error", json!({"event": "pilot_output_invalid", "errors": errors}))?;
            return Err(f);
        }
        other => other?,
    };
    if let Some(g) = group {
        complete_group(ctx, &g["id"], &py::list(g.get("received")))?;
    }
    apply(ctx, &output)
}

fn project(ctx: &Ctx, projection: &Value, mode: &str, budget: &Value) -> Res<Map<String, Value>> {
    let mut projection = py::obj(Some(projection));
    if ctx.capacity_ref.is_none() {
        // a pilot_definition sends decisions, which already say their effects: those lines are neither sent nor counted
        let mut kinds: Vec<String> = py::list(projection.get("exclude_kinds")).iter().map(py::str_of).collect();
        kinds.extend(EFFECT_KINDS.iter().map(|k| k.to_string()));
        kinds.sort();
        kinds.dedup();
        projection.insert("exclude_kinds".into(), json!(kinds));
    }
    let mut params = obj(json!({"continuity_id": ctx.cid, "projection": projection, "mode": mode}));
    if !budget.is_null() {
        params.insert("budget".into(), budget.clone());
    }
    if py::truthy(ctx.pilot.get("default_projection")) {
        params.insert("default_projection".into(), ctx.pilot["default_projection"].clone());
    }
    ctx.call("continuity.project", Value::Object(params))
}

fn prepare_model(ctx: &mut Ctx, journal: &continuity_store::Shared) -> Res<()> {
    if ctx.pilot.get("model").is_some_and(|model| !model.is_null()) {
        return Ok(());
    }
    let recorded = continuity_store::lock(journal).thread().iter().rev().find_map(|line| {
        let content = &line["content"];
        if line["kind"] != "completion" || !matches!(content["step"].as_str(), Some("decision" | mcp::TOOL_TURN)) {
            return None;
        }
        let (provider, model) = line["from"].as_str()?.strip_prefix("model:")?.split_once('/')?;
        if provider.is_empty() || model.is_empty() {
            return None;
        }
        Some(json!({"provider": provider, "model": model, "effort": content["inference_effort"],
                    "protocol": content["inference_protocol"]}))
    });
    ctx.pilot["model"] = match recorded {
        Some(route) => route,
        None => Value::Object(ctx.port.call("/root/llm/infer.resolve", &json!({}))?),
    };
    Ok(())
}

fn model_of(pilot: &Value) -> (Value, Value) {
    match pilot.get("model") {
        Some(Value::Object(m)) => (m.get("provider").cloned().unwrap_or(Value::Null), m.get("model").cloned().unwrap_or(Value::Null)),
        Some(Value::String(s)) if s.contains('/') => {
            let (provider, name) = s.split_once('/').unwrap_or((s, ""));
            (json!(provider), json!(name))
        }
        Some(Value::String(s)) => (Value::Null, json!(s)),
        _ => (Value::Null, Value::Null),
    }
}

const OUTPUT_GUIDE: &str = "Reply with one JSON object matching the schema. {unused}At least one field must be used.\n\
- intentions: capacities to invoke (target_capacity, parameters, await_response). await_response true: the Response comes back \
to you through a wait_group; false: fire and forget.\n\
- wait_group: only to wait. It waits for all the intentions of this same output with await_response true; list expected only to wait for a \
delegated continuity (type continuity, ref = its id). condition: all | any | first_success | n_of_m (with n), over what it waits for.\n\
- messages: to, kind, content (text, or JSON as text). kind user or pilot is recorded in the history; continuity delivers to another continuity (to = its id).\n\
- A message sent with intentions whose Response you await never states their result: you know it only when the Response comes back.\n\
- Free values (parameters, content, intention_update) are JSON written as text, or a plain string.\n\
- projection_request: ask for another view of the history; alone. projection and correlation are JSON text.\n\
- intention_update: your new current intention. succession: continue in a new continuity from your summary; alone.";

/// Anthropic limits union-typed parameters, so it gets optional properties; the other providers the strict nullable form.
fn schema_style(pilot: &Value) -> &'static str {
    let (provider, _) = model_of(pilot);
    let parameters = py::obj(pilot.get("parameters"));
    let protocol = pilot["model"].get("protocol");
    let upstream = parameters.get("upstream_provider").filter(|u| py::truthy(Some(u)))
        .or_else(|| protocol.filter(|u| py::truthy(Some(u)))).cloned().unwrap_or(provider);
    if upstream == "anthropic" {
        "optional"
    } else {
        "nullable"
    }
}

fn output_guide(style: &str) -> String {
    let unused = if style == "optional" { "Omit every field you do not use. " } else { "Use null for every field you do not use. " };
    OUTPUT_GUIDE.replace("{unused}", unused)
}

fn plain_dumps(value: &Value) -> String {
    py::dumps(value, py::Dumps { sort_keys: false, ensure_ascii: false, compact: false })
}

/// The request is the conversation: the stable system text, the journal as messages with their roles, then what is new.
#[allow(clippy::too_many_arguments)]
fn build_request(
    pilot: &Value,
    continuity: &Value,
    view: &Value,
    current: Option<&Value>,
    stimulus: Option<&Value>,
    correction: Option<&Value>,
    user_messages: &[Value],
    tools: Option<&[Value]>,
    tool_choice: Option<&str>,
    mcp_unavailable: Option<&[Value]>,
    cognitive: Option<&str>,
    disposition: Option<&str>,
) -> Res<Value> {
    let (provider, model) = model_of(pilot);
    let projection = py::obj(Some(view.get("projection").unwrap_or(view)));
    let (frame, history) = conversation(&projection, EFFECT_KINDS); // the cognitive frame opens the system text, once
    // the legacy disposition is the pinned framework then the prompt; an explicit one (prompt_matters) takes the place of both
    let mut system = match disposition {
        Some(d) => vec![d.to_string()],
        None => {
            let mut s = frame;
            s.push(py::str_of(pilot.get("prompt").unwrap_or(&json!(""))));
            s
        }
    };
    let rules = py::list(pilot.get("rules"));
    if !rules.is_empty() {
        system.push(format!("Rules:\n{}", rules.iter().map(|r| format!("- {}", py::str_of(r))).collect::<Vec<_>>().join("\n")));
    }
    let style = schema_style(pilot);
    system.push(output_guide(style));
    if mcp::section(pilot).is_some_and(|s| py::truthy(s.get("servers"))) {
        system.push(mcp::REMOTE_RULE.into());
    }
    if memory::section(pilot).is_some() {
        system.push(memory::RULE.into());
    }
    let capacities: Vec<Value> = memory::known_capacities(pilot)
        .iter()
        .map(|c| json!({"ref": c.get("ref"), "target_type": py::or(c.get("target_type"), json!("user")), "description": c.get("description")}))
        .collect();
    if !capacities.is_empty() {
        system.push(format!("Available capacities (target_capacity = ref):\n{}", plain_dumps(&json!(capacities))));
    }
    if let Some(section) = remote::section(Some(pilot)) {
        system.push(section);
    }
    let policy = policy_of(pilot, None);
    if !policy.forbidden.is_empty() || !policy.forbidden_contexts.is_empty() {
        let mut items = policy.forbidden.clone();
        items.extend(policy.forbidden_contexts.iter().map(|c| format!("anything in {c}")));
        system.push(format!("Never invoke (refused before any effect): {}", items.join(", ")));
    }
    if !policy.allowed.is_empty() || !policy.allowed_contexts.is_empty() {
        let mut items = policy.allowed.clone();
        items.extend(policy.allowed_contexts.iter().map(|c| format!("anything in {c}")));
        system.push(format!("You may invoke only: {} (and read.capacity / read.meaning to read a contract)", items.join(", ")));
    }
    let initial = crate::substrate::states::field(continuity, "initial_intention")?;
    system.push(format!("Initial intention:\n{}", py::dumps(initial, py::Dumps { sort_keys: true, ensure_ascii: false, compact: false })));
    if let Some(cognitive) = cognitive {
        system.push(cognitive.to_string()); // stable for the whole activation: still in the cached prefix
    }
    // the current message is in the history when the projection holds it: the news then only designates it
    let messages_shown = py::list(projection.get("messages"));
    let shown_ids: Vec<Value> = messages_shown.iter().map(|m| m.get("id").cloned().unwrap_or(Value::Null)).collect();
    let designated = match current {
        Some(c) if py::truthy(Some(c)) && shown_ids.contains(c.get("id").unwrap_or(&Value::Null)) => {
            Value::Object(["id", "kind", "from"].iter().filter_map(|k| c.get(*k).map(|v| (k.to_string(), v.clone()))).collect())
        }
        Some(c) => c.clone(),
        None => Value::Null,
    };
    let mut news = obj(json!({"continuity_id": crate::substrate::states::field(continuity, "id")?,
        "current_intention": crate::substrate::states::field(continuity, "current_intention")?, "current_message": designated}));
    if let Some(stimulus) = stimulus {
        news.insert("active_stimulus".into(), Value::Object(py::obj(Some(stimulus)).into_iter().filter(|(k, _)| k != "projection_view").collect()));
    }
    if let Some(unavailable) = mcp_unavailable.filter(|u| !u.is_empty()) {
        news.insert(
            "mcp_unavailable".into(),
            json!(unavailable.iter().map(|u| json!({"server": u.get("server"), "reason": u.get("reason")})).collect::<Vec<_>>()),
        );
    }
    if !user_messages.is_empty() {
        let block = json!({"message_ids": user_messages});
        validate_value("user_message", &block)?;
        news.insert("user_message".into(), block);
    }
    let mut history = history;
    if let Some(Value::Object(last)) = history.last_mut() {
        last.insert("cache".into(), json!(true)); // the end of the history: the provider reads the cache up to here next time
    }
    let mut messages = vec![json!({"role": "system", "content": system.join("\n\n"), "cache": true})];
    messages.extend(history);
    messages.push(json!({"role": "user", "content": plain_dumps(&Value::Object(news))}));
    if let Some(correction) = correction {
        messages.push(json!({"role": "user", "content": plain_dumps(&json!({"validation_error": correction}))}));
    }
    let current_id = current.and_then(|c| c.get("id")).cloned().unwrap_or(Value::Null);
    let mut request = obj(json!({
        "provider": provider, "model": model, "messages": messages,
        "metadata": {"continuity_id": continuity.get("id"), "message_id": current_id, "current_message": current,
            "projection_ids": shown_ids, "projection_definition": projection.get("definition")},
        "parameters": py::or(pilot.get("parameters"), json!({})),
        "requirements": {"provider": provider, "model": model},
        "output": {"format": "json_schema", "schema": remote::output_schema(provider_schema("pilot_output", 0, style)?, Some(pilot))},
    }));
    if let Some(effort) = pilot["model"].get("effort").filter(|value| py::truthy(Some(value))) {
        request.get_mut("requirements").unwrap()["reasoning"] = effort.clone();
    }
    if let Some(tools) = tools.filter(|t| !t.is_empty()) {
        request.insert("tools".into(), json!(tools));
        if let Some(choice) = tool_choice {
            request.insert("tool_choice".into(), json!(choice));
        }
    }
    Ok(Value::Object(request))
}

/// The context window the pilot is given (limits.context_tokens of its pilot_ref), when there is one.
fn window_of(ctx: &Ctx) -> Option<i64> {
    let sources = [Some(&ctx.pilot_ref), ctx.capacity_ref.as_ref(), Some(&ctx.pilot)];
    sources.into_iter().flatten().find_map(|s| {
        py::obj(s.get("limits")).get("context_tokens").filter(|v| py::is_int(Some(v)) && v.as_i64().unwrap_or(0) > 0).and_then(Value::as_i64)
    })
}

/// #extract_pilot_output: the structured answer of the provider, back to the canonical pilot_output.
fn infer(ctx: &mut Ctx, request: &Value) -> Res<Value> {
    let payload = ctx.port.call("/root/llm/infer", &json!({"request": request, "provider": request.get("provider")}))?;
    let response = py::or(payload.get("response"), json!({}));
    let usage = py::or(response.get("usage"), json!({}));
    let reported = usage.get("input_tokens").cloned();
    // the provider reports the exact size of the context it received; an estimation stands in until it does
    ctx.measured_estimated = !(reported.as_ref().is_some_and(|r| py::is_int(Some(r)) && r.as_i64().unwrap_or(0) > 0));
    let measured = if py::truthy(request.get("tools")) { json!([request["messages"], request["tools"]]) } else { request["messages"].clone() };
    ctx.measured_tokens = Some(if ctx.measured_estimated { estimate_tokens(&measured) } else { reported.and_then(|r| r.as_i64()).unwrap_or(0) });
    ctx.last_finish = response.get("finish_reason").and_then(Value::as_str).map(String::from);
    ctx.measured_detail = if ctx.measured_estimated { Map::new() } else { usage_detail(&usage, Some(&response), window_of(ctx)) };
    let output = py::or(response.get("output"), json!({}));
    ctx.last_tool_output = if py::truthy(output.get("tool_calls")) { Some(output.clone()) } else { None };
    let mut content = output.get("content").cloned().unwrap_or(Value::Null);
    if let Value::String(text) = &content {
        content = extract_json(text);
    }
    if content.is_object() {
        content = decode_provider_output("pilot_output", &content)?;
    }
    Ok(content)
}

fn used_intention_ids(ctx: &Ctx) -> Res<HashSet<String>> {
    let journal = continuity_store::get(ctx.port, &ctx.cid)?;
    let ids = continuity_store::lock(&journal).intention_ids.clone();
    Ok(ids)
}

const SUCCESSION_EXCLUSIVE: &[&str] = &["intentions", "wait_group", "messages", "projection_request"];

fn summary_ok(summary: Option<&Value>) -> bool {
    summary.is_some_and(|s| (s.is_string() || s.is_object()) && py::truthy(Some(s)))
}

/// A succession stands alone: with a summary the rest is set aside, without one the succession is set aside.
fn succession_alone(output: &Map<String, Value>, repairs: &mut Option<&mut Vec<Value>>) -> Map<String, Value> {
    let succession = output.get("succession").filter(|s| !s.is_null());
    let others: Vec<&str> = SUCCESSION_EXCLUSIVE.iter().copied().filter(|k| py::truthy(output.get(*k))).collect();
    let Some(succession) = succession.filter(|_| !others.is_empty()) else { return output.clone() };
    let mut out: Map<String, Value> =
        output.iter().filter(|(k, _)| !SUCCESSION_EXCLUSIVE.contains(&k.as_str()) && k.as_str() != "succession").map(|(k, v)| (k.clone(), v.clone())).collect();
    if summary_ok(succession.get("summary")) {
        out.insert("succession".into(), succession.clone());
        if let Some(r) = repairs.as_deref_mut() {
            r.push(json!({"kind": "succession_alone", "kept": "succession", "dropped": others}));
        }
    } else {
        for key in &others {
            out.insert(key.to_string(), output[*key].clone());
        }
        if let Some(r) = repairs.as_deref_mut() {
            r.push(json!({"kind": "succession_alone", "kept": "work", "dropped": ["succession"]}));
        }
    }
    out
}

fn launch_waits(params: &Value) -> bool {
    let has_message = params.get("message").is_some_and(|m| !m.is_null());
    match params.get("wait") {
        Some(Value::Bool(w)) => *w && has_message,
        _ => py::truthy(params.get("parent_id")) && has_message,
    }
}

fn known_families(pilot: &Value) -> Map<String, Value> {
    let mut known = Map::new();
    for c in memory::known_capacities(pilot) {
        known.insert(py::str_of(c.get("ref").unwrap_or(&Value::Null)), py::or(c.get("target_type"), json!("user")));
    }
    known
}

/// What is mechanical is the code's, not the model's: identifiers and families are written here. Each repair is appended to `repairs`.
fn normalize_output(pilot: &Value, output: &Value, used_ids: &HashSet<String>, mut repairs: Option<&mut Vec<Value>>) -> Value {
    let Value::Object(output) = output else { return output.clone() };
    let mut out = succession_alone(output, &mut repairs);
    if !out.get("intentions").is_some_and(Value::is_array) {
        if let Some(Value::Object(group)) = out.get("wait_group") {
            if !py::truthy(group.get("expected")) {
                out.shift_remove("wait_group");
                if let Some(r) = repairs.as_deref_mut() {
                    r.push(json!({"kind": "empty_wait_group_dropped"}));
                }
            }
        }
        return Value::Object(out);
    }
    let mut taken: HashSet<String> = used_ids.clone();
    let mut renamed: HashMap<String, String> = HashMap::new();
    let mut intentions = out["intentions"].as_array().cloned().unwrap_or_default();
    for intention in intentions.iter_mut() {
        // first the identifiers the model wrote: a taken one is renamed
        let Some(original) = intention.get("id").and_then(Value::as_str).filter(|i| !i.trim().is_empty()).map(String::from) else { continue };
        if !intention.is_object() {
            continue;
        }
        if taken.contains(&original) {
            let mut suffix = 2;
            while taken.contains(&format!("{original}_{suffix}")) {
                suffix += 1;
            }
            let new = format!("{original}_{suffix}");
            intention["id"] = json!(new);
            renamed.entry(original.clone()).or_insert(new.clone());
            if let Some(r) = repairs.as_deref_mut() {
                r.push(json!({"kind": "id_renamed", "from": original, "to": new}));
            }
        }
        taken.insert(py::str_of(&intention["id"]));
    }
    let mut counter = 0;
    for intention in intentions.iter_mut() {
        // then the missing ones, in what is left
        if intention.is_object() && !intention.get("id").and_then(Value::as_str).is_some_and(|i| !i.trim().is_empty()) {
            counter += 1;
            while taken.contains(&format!("i{counter}")) {
                counter += 1;
            }
            intention["id"] = json!(format!("i{counter}"));
            taken.insert(format!("i{counter}"));
        }
    }
    if let Some(Value::Object(group)) = out.get("wait_group").cloned() {
        if let Some(Value::Array(expected)) = group.get("expected") {
            let ids: Vec<Value> = intentions.iter().filter(|i| i.is_object()).map(|i| i.get("id").cloned().unwrap_or(Value::Null)).collect();
            // A pilot launched with a task answers its launch with its result: waiting for "its continuity" is waiting for that intention.
            let mut launches: Vec<(Value, usize)> = Vec::new();
            for (index, i) in intentions.iter().enumerate() {
                let is_launch = i.is_object()
                    && py::str_of(i.get("target_capacity").unwrap_or(&json!(""))).ends_with("/pilot.launch")
                    && i.get("parameters").is_some_and(Value::is_object)
                    && launch_waits(&i["parameters"]);
                if is_launch {
                    let key = i["parameters"].get("continuity_id").cloned().unwrap_or(Value::Null);
                    match launches.iter_mut().find(|(k, _)| *k == key) {
                        Some(entry) => entry.1 = index,
                        None => launches.push((key, index)),
                    }
                }
            }
            let mut kept = Vec::new();
            for item in expected {
                if item.is_object() && item.get("type").and_then(Value::as_str) == Some("continuity") {
                    if let Some((_, index)) = launches.iter().find(|(k, _)| Some(k) == item.get("ref")) {
                        if let Some(r) = repairs.as_deref_mut() {
                            r.push(json!({"kind": "continuity_wait_is_the_launch", "continuity": item["ref"], "intention": intentions[*index].get("id")}));
                        }
                        intentions[*index]["await_response"] = json!(true); // its answer is what the group waits for
                        continue;
                    }
                }
                let mut item = item.clone();
                let intention_item = match item.get("type") {
                    None => true,
                    Some(t) => t.as_str() == Some("intention"),
                };
                if item.is_object() && intention_item {
                    let original = item.get("ref").cloned().unwrap_or(Value::Null);
                    let r = original.as_str().and_then(|o| renamed.get(o)).map(|n| json!(n)).unwrap_or(original.clone());
                    if !ids.contains(&r) {
                        if let Some(rep) = repairs.as_deref_mut() {
                            rep.push(json!({"kind": "expected_dropped", "ref": original}));
                        }
                        continue; // it designates no intention of this output
                    }
                    item["ref"] = r;
                }
                kept.push(item);
            }
            let any_awaited = intentions.iter().any(|i| i.is_object() && i.get("await_response") == Some(&Value::Bool(true)));
            if kept.is_empty() && !any_awaited {
                out.shift_remove("wait_group"); // nothing to wait for: a wait group over nothing is no wait at all
                if let Some(r) = repairs.as_deref_mut() {
                    r.push(json!({"kind": "empty_wait_group_dropped"}));
                }
            } else if let Some(Value::Object(g)) = out.get_mut("wait_group") {
                g.insert("expected".into(), Value::Array(kept));
            }
        }
    }
    let known = known_families(pilot);
    for intention in intentions.iter_mut() {
        if let Some(target) = intention.get("target_capacity").and_then(Value::as_str).map(String::from) {
            if let Some(certain) = family_of(&target, &known) {
                let written = intention.get("target_type").cloned().filter(|w| !w.is_null());
                if let (Some(r), Some(w)) = (repairs.as_deref_mut(), &written) {
                    if *w != json!(certain) {
                        r.push(json!({"kind": "family_corrected", "capacity": target, "wrote": w, "set": certain}));
                    }
                }
                intention["target_type"] = json!(certain);
            }
        }
        if intention.is_object() && !py::truthy(intention.get("target_type")) {
            intention["target_type"] = json!("user"); // a capacity the code does not know is the architect's: user
        }
    }
    out.insert("intentions".into(), Value::Array(intentions));
    Value::Object(out)
}

/// An intention aimed at a capacity that the pilot_definition lists is routed with the family the definition declares.
fn declare_families(pilot: &Value, mut output: Value) -> Value {
    let families = known_families(pilot);
    if let Some(Value::Array(intentions)) = output.get_mut("intentions") {
        for intention in intentions.iter_mut() {
            if let Some(family) = intention.get("target_capacity").and_then(Value::as_str).and_then(|t| families.get(t)).cloned() {
                intention["target_type"] = family;
            }
        }
    }
    output
}

/// Complete validation before any effect. Returns the normalized output or an InvalidRequest.
fn validate_output(output: &Value, used: &HashSet<String>, instances: &[String]) -> Res<Value> {
    let Value::Object(out) = output else { return Err(invalid("the pilot output is not a structured object", Map::new())) };
    let mut out = out.clone();
    if out.is_empty() {
        return Err(invalid(
            "an empty pilot output is invalid: answer with at least one message to the person, for example \
             {\"messages\": [{\"to\": \"user:1\", \"kind\": \"user\", \"content\": \"<what you say>\"}]}, or with an intention, or a succession",
            Map::new(),
        ));
    }
    let mut errors: Vec<String> = Vec::new();
    let intentions = py::list(Some(&py::or(out.get("intentions"), json!([]))));
    let mut by_id: Vec<(Value, Value)> = Vec::new();
    for it in intentions.iter().filter(|i| i.is_object()) {
        let id = it.get("id").cloned().unwrap_or(Value::Null);
        if by_id.iter().any(|(k, _)| *k == id) {
            errors.push(format!("duplicate intention id {}", py::repr_of(&id)));
        }
        if id.as_str().is_some_and(|i| used.contains(i)) {
            errors.push(format!("intention id {} was already used in this continuity; choose a new id", py::repr_of(&id)));
        }
        match by_id.iter_mut().find(|(k, _)| *k == id) {
            Some(entry) => entry.1 = it.clone(),
            None => by_id.push((id, it.clone())),
        }
    }
    let has = |k: &str, out: &Map<String, Value>| py::truthy(out.get(k));
    if has("projection_request", &out) && (!intentions.is_empty() || has("wait_group", &out) || has("messages", &out)) {
        errors.push("projection_request is exclusive with intentions, wait_group and messages".into());
    }
    if let Some(succession) = out.get("succession").filter(|s| !s.is_null()) {
        if !summary_ok(succession.get("summary")) {
            errors.push("succession needs a non-empty summary".into());
        }
        if !intentions.is_empty() || has("wait_group", &out) || has("messages", &out) || has("projection_request", &out) {
            errors.push("succession is exclusive with intentions, wait_group, messages and projection_request".into());
        }
    }
    if let Some(Value::Object(group)) = out.get_mut("wait_group") {
        let fresh = new_id("wg"); // Python's setdefault computes its default whatever the key holds
        group.entry("id").or_insert(json!(fresh));
        group.entry("received").or_insert(json!([]));
        group.entry("status").or_insert(json!("waiting"));
        if !py::truthy(group.get("expected")) {
            // by default a wait group waits for what the same output awaits
            let defaults: Vec<Value> = intentions
                .iter()
                .filter(|it| it.is_object() && it.get("await_response") == Some(&Value::Bool(true)))
                .map(|it| json!({"type": "intention", "ref": it["id"]}))
                .collect();
            group.insert("expected".into(), Value::Array(defaults));
        }
        let expected_len = py::list(group.get("expected")).len() as i64;
        if group.get("condition").and_then(Value::as_str) == Some("n_of_m") {
            match group.get("n") {
                Some(n) if py::is_int(Some(n)) => {
                    if n.as_i64().unwrap_or(0) > expected_len {
                        errors.push("n exceeds the number of expected items".into());
                    }
                }
                _ => errors.push("n_of_m needs an integer n".into()),
            }
        }
        if !py::truthy(group.get("expected")) {
            errors.push("a wait_group needs at least one expected item".into());
        }
        if let Some(Value::Array(items)) = group.get_mut("expected") {
            for item in items.iter_mut() {
                let Value::Object(item) = item else { continue };
                let r = item.get("ref").cloned().unwrap_or(Value::Null);
                match item.get("type").and_then(Value::as_str) {
                    Some("intention") => {
                        match by_id.iter().find(|(k, _)| *k == r) {
                            None => errors.push(format!("expected intention {} is absent from the same output", py::repr_of(&r))),
                            Some((_, target)) if target.get("await_response") != Some(&Value::Bool(true)) => {
                                errors.push(format!("expected intention {} has await_response false", py::repr_of(&r)))
                            }
                            _ => {}
                        }
                        item.entry("correlation").or_insert(json!({"intention_id": r}));
                    }
                    Some("continuity") if !py::truthy(item.get("correlation")) => {
                        item.insert("correlation".into(), json!({"continuity_id": r})); // a delegated continuity answers under its lineage id
                    }
                    _ if !py::truthy(item.get("correlation")) => errors.push(format!("expected {} needs a correlation", py::repr_of(&r))),
                    _ => {}
                }
            }
        }
    }
    for it in intentions.iter().filter(|i| i.is_object()) {
        let id = py::repr_of(it.get("id").unwrap_or(&Value::Null));
        if !it.get("await_response").is_some_and(Value::is_boolean) {
            errors.push(format!("intention {id}: await_response must be a boolean"));
        }
        if !py::str_of(it.get("target_capacity").unwrap_or(&json!(""))).starts_with('/') {
            errors.push(format!("intention {id}: target_capacity must be an absolute reference"));
        }
        if let Some(wrong) = remote::instance_error(it, instances) {
            errors.push(format!("intention {id}: {wrong}")); // a Capacity pilot (no instances): local only
        }
        let family = it.get("target_type").cloned().unwrap_or(json!("user"));
        if !family.as_str().is_some_and(|f| ["user", "matter", "reflexive", "execution", "control"].contains(&f)) {
            errors.push(format!("intention {id}: unknown target_type"));
        }
    }
    let out = Value::Object(out);
    match validate_value("pilot_output", &out) {
        Err(f) if f.is("InvalidRequest") => match f.details.get("errors") {
            Some(Value::Array(e)) => errors.extend(e.iter().map(py::str_of)),
            _ => errors.push(f.message.clone()),
        },
        other => other?,
    }
    if !errors.is_empty() {
        let shown: Vec<String> = errors.iter().take(8).cloned().collect();
        return Err(invalid(format!("invalid pilot output: {}", shown.join("; ")), crate::details! {"errors": errors}));
    }
    Ok(out)
}

/// The decision of the pilot, as it wrote it, is a line of the journal before any of its effects.
fn record_decision(ctx: &Ctx, message_id: &Value, said: &Value) -> Res<()> {
    let (provider, model) = model_of(&ctx.pilot);
    let correlation = if py::truthy(Some(message_id)) { json!({"causation_id": message_id}) } else { json!({}) };
    let mut content = json!({"step": "decision", "output": said});
    if let Some(effort) = ctx.pilot["model"].get("effort").filter(|value| py::truthy(Some(value))) {
        content["inference_effort"] = effort.clone();
    }
    if let Some(protocol) = ctx.pilot["model"].get("protocol").filter(|value| py::truthy(Some(value))) {
        content["inference_protocol"] = protocol.clone();
    }
    continuity_store::append(ctx.port, &ctx.cid, &[json!({
        "kind": "completion", "id": new_id("decision"), "content": content,
        "from": format!("model:{}/{}", py::str_of(&provider), py::str_of(&model)), "to": format!("continuity:{}", ctx.cid), "correlation": correlation})])?;
    Ok(())
}

/// What the code had to write or correct is a fact of the journal.
fn trace_repairs(ctx: &Ctx, repairs: &[Value]) -> Res<()> {
    if !repairs.is_empty() {
        trace(ctx.port, &ctx.cid, "event", json!({"event": "output_repaired", "repairs": repairs}))?;
    }
    Ok(())
}

/// The invalid output as the model wrote it (bounded) and why the provider stopped.
fn what_the_model_wrote(ctx: &Ctx, output: &Value) -> Map<String, Value> {
    let text = match output {
        Value::String(s) => s.clone(),
        other => plain_dumps(other),
    };
    let mut out = obj(json!({"output": py::head(&text, 2000)}));
    if let Some(finish) = ctx.last_finish.as_ref().filter(|f| !f.is_empty()) {
        out.insert("finish_reason".into(), json!(finish));
    }
    out
}

/// (the validated output, the output as the model wrote it with its free values decoded).
fn infer_valid(ctx: &mut Ctx, request: &Value, used: &HashSet<String>) -> Res<(Value, Value)> {
    let mut repairs = Vec::new();
    let answer = infer(ctx, request)?;
    let first = normalize_output(&ctx.pilot, &answer, used, Some(&mut repairs));
    if let Some(tool_output) = ctx.last_tool_output.clone() {
        return Ok((json!(mcp::TOOL_TURN), tool_output)); // the model called tools: never validated as a pilot_output
    }
    trace_repairs(ctx, &repairs)?;
    let error = match validate_output(&first, used, &remote::addresses(Some(&ctx.pilot))) {
        Ok(valid) => return Ok((valid, first)),
        Err(f) if f.is("InvalidRequest") => f,
        Err(f) => return Err(f),
    };
    let errors = error.details.get("errors").cloned().unwrap_or(json!([error.message]));
    let mut content = obj(json!({"event": "validation_error", "errors": errors}));
    content.extend(what_the_model_wrote(ctx, &first));
    trace(ctx.port, &ctx.cid, "error", Value::Object(content))?;
    let mut corrected = request.clone();
    let said = match &first {
        Value::String(s) => s.clone(),
        other => plain_dumps(other),
    };
    if let Some(Value::Array(messages)) = corrected.get_mut("messages") {
        messages.push(json!({"role": "assistant", "content": said}));
        messages.push(json!({"role": "user", "content": plain_dumps(&json!({"validation_error": errors}))}));
    }
    let mut repairs = Vec::new();
    let answer = infer(ctx, &corrected)?;
    let second = normalize_output(&ctx.pilot, &answer, used, Some(&mut repairs));
    if let Some(tool_output) = ctx.last_tool_output.clone() {
        return Ok((json!(mcp::TOOL_TURN), tool_output));
    }
    trace_repairs(ctx, &repairs)?;
    match validate_output(&second, used, &remote::addresses(Some(&ctx.pilot))) {
        Ok(valid) => Ok((valid, second)),
        Err(f) if f.is("InvalidRequest") => {
            Err(invalid(format!("the pilot output stays invalid after its single correction: {}", f.message), f.details))
        }
        Err(f) => Err(f),
    }
}

// =============================================================================
/// A pilot_ref read as a reference the policy can judge: <context>/<capacity> or <context>/<matter_id>.
fn pilot_reference(reference: Option<&Value>) -> Option<String> {
    let reference = reference.filter(|r| r.is_object())?;
    let context = reference.get("context").and_then(Value::as_str)?;
    let name = if pilot_ref::is_capacity(reference) { reference.get("capacity") } else { reference.get("matter_id") };
    let name = name.and_then(Value::as_str).filter(|n| !n.is_empty())?;
    Some(format!("{}/{name}", context.trim_end_matches('/')))
}

/// Why the policy refuses an intention: its target, and for a launch the pilot it names too.
fn refusal_of(intention: &Value, policy: &Policy) -> Option<String> {
    if remote::is_remote(&remote::instance_of(intention)) {
        return None; // another instance decides its intentions: the policy of the pilot applies to local intentions only
    }
    let target = intention.get("target_capacity").cloned().unwrap_or(Value::Null);
    if target.as_str().is_some_and(|t| t.starts_with(mcp::PROTECTED_PREFIX)) {
        return Some("the MCP namespace is reached through native tools only, never by an intention".into());
    }
    let why = refusal(policy, &target);
    let params = py::obj(intention.get("parameters"));
    let written = if target == memory::MEMORIZE { Some("memory") } else if target == requirement::EMIT { Some("requirement") } else { None };
    if let (None, Some(written)) = (&why, written) {
        // a memory or a Requirement is written in the Context it names: the policy applies to it too
        if let Some(Value::Object(candidate)) = params.get("candidate") {
            if let Some(place) = candidate.get("context").filter(|w| !w.is_null()) {
                return context_refusal(place, &policy.allowed_contexts, &policy.forbidden_contexts)
                    .map(|reason| format!("the {written} would be written in {}: {reason}", py::str_of(place)));
            }
        }
    }
    if why.is_some() || !target.as_str().is_some_and(|t| t.ends_with("/pilot.launch")) {
        return why;
    }
    let reference = pilot_reference(params.get("pilot_ref"))?; // malformed: pilot.launch refuses it before any effect
    refusal(policy, &json!(reference)).map(|reason| format!("the pilot to launch {reference}: {reason}"))
}

fn stimulus_of(result: &Value) -> Value {
    let mut stimulus = obj(result.clone());
    stimulus.insert("kind".into(), json!("execution_result"));
    Value::Object(stimulus)
}

fn execution_error(ctx: &Ctx, result: &Value) -> Res<()> {
    let mut content = obj(json!({"event": "execution_error"}));
    content.extend(obj(result.clone()));
    trace(ctx.port, &ctx.cid, "error", Value::Object(content))?;
    Ok(())
}

/// Order: intention_update, projection_request, wait_group, intentions, messages.
fn apply(ctx: &mut Ctx, output: &Value) -> Res<Value> {
    let mut succeeded: Vec<String> = Vec::new();
    // --- #check_policy: the whole output is refused, with no effect at all, when one intention addresses what the pilot may not ---------
    let policy = policy_of(&ctx.pilot, ctx.capacity_ref.as_ref());
    let asked: Vec<Value> = py::list(output.get("intentions")).into_iter().filter(Value::is_object).collect();
    let refused_ones: Vec<(Value, String)> = asked.iter().filter_map(|i| refusal_of(i, &policy).map(|why| (i.clone(), why))).collect();
    let message_count = py::list(output.get("messages")).len();
    if !refused_ones.is_empty() {
        let failed_id = refused_ones[0].0.get("id").cloned().unwrap_or(Value::Null);
        let detail: Vec<String> = refused_ones
            .iter()
            .map(|(i, why)| format!("intention:{} {} ({why})", py::str_of(&i["id"]), py::str_of(i.get("target_capacity").unwrap_or(&Value::Null))))
            .collect();
        let mut remaining: Vec<String> = asked.iter().filter(|i| i.get("id") != Some(&failed_id)).map(|i| format!("intention:{}", py::str_of(&i["id"]))).collect();
        remaining.extend((0..message_count).map(|n| format!("message:{n}")));
        let result = json!({"succeeded": [], "failed": format!("intention:{}", py::str_of(&failed_id)),
            "error": format!("refused by the pilot policy before any effect: {}", detail.join("; ")), "remaining": remaining});
        validate_value("execution_result", &result)?;
        let mut content = obj(json!({"event": "intentions_refused"}));
        content.extend(obj(result.clone()));
        trace(ctx.port, &ctx.cid, "error", Value::Object(content))?;
        ctx.refusals += 1;
        if ctx.refusals >= settings::tuned_int("pilot_activate.MAX_REFUSALS", MAX_REFUSALS) {
            return Err(agentic(format!("the pilot asked {} times in a row for what its policy refuses", ctx.refusals), Map::new()));
        }
        return Ok(json!({"state": "again", "stimulus": stimulus_of(&result)}));
    }
    ctx.refusals = 0;

    if let Some(update) = output.get("intention_update").filter(|u| !u.is_null()) {
        set_intention(ctx.port, &ctx.cid, &ctx.ids, update)?;
        trace(ctx.port, &ctx.cid, "event", json!({"event": "intention_update", "intention": update}))?;
        succeeded.push("intention_update".into());
    }
    if let Some(succession) = output.get("succession").filter(|s| py::truthy(Some(s))) {
        return decide_succession(ctx, succession);
    }
    if let Some(request) = output.get("projection_request").filter(|r| py::truthy(Some(r))) {
        trace(ctx.port, &ctx.cid, "projection", json!({"event": "projection_request", "request": request}))?;
        let mode = request.get("mode").cloned().unwrap_or(json!("merge"));
        let view = project(ctx, crate::substrate::states::field(request, "projection")?, &py::str_of(&mode), request.get("budget").unwrap_or(&Value::Null))?;
        let selected = crate::substrate::states::field(&Value::Object(view.clone()), "selected_message_ids")?.clone();
        let omitted = crate::substrate::states::field(&Value::Object(view.clone()), "omitted_count")?.clone();
        trace(ctx.port, &ctx.cid, "projection", json!({"event": "projection_result", "selected_message_ids": selected, "omitted_count": omitted}))?;
        return Ok(json!({"state": "again", "stimulus": {"kind": "projection", "projection_view": view, "selected_message_ids": selected}}));
    }
    let group = output.get("wait_group").filter(|g| py::truthy(Some(g))).cloned();
    if let Some(g) = &group {
        create_wait_group(ctx, g)?;
        succeeded.push(format!("wait_group:{}", py::str_of(&g["id"])));
    }
    let intentions = py::list(output.get("intentions"));
    for (index, intention) in intentions.iter().enumerate() {
        match emit(ctx, intention) {
            Ok(()) => succeeded.push(format!("intention:{}", py::str_of(&intention["id"]))),
            Err(f) => {
                // an effect failed: stop, keep earlier effects, hand the real state back to cognition
                let mut remaining: Vec<String> = intentions[index + 1..].iter().map(|i| format!("intention:{}", py::str_of(&i["id"]))).collect();
                remaining.extend((0..message_count).map(|n| format!("message:{n}")));
                let result = json!({"succeeded": succeeded, "failed": format!("intention:{}", py::str_of(&intention["id"])), "error": f.text(), "remaining": remaining});
                validate_value("execution_result", &result)?;
                if let Some(g) = &group {
                    complete_group(ctx, &g["id"], &[])?; // the failed decision's wait is void: cognition re-decides
                }
                execution_error(ctx, &result)?;
                return Ok(json!({"state": "again", "stimulus": stimulus_of(&result)}));
            }
        }
    }
    let messages = py::list(output.get("messages"));
    let rt_before = ctx.port.matter_read(&ctx.ids.runtime, None)?.content;
    let final_step =
        intentions.is_empty() && group.is_none() && !groups_of(&rt_before).iter().any(|g| matches!(status_of(g), Some("waiting" | "satisfied")));
    let current_message_id = rt_before.get("current_message_id").cloned().unwrap_or(Value::Null);
    for (index, message) in messages.iter().enumerate() {
        match send_message(ctx, message, &current_message_id, final_step && index == messages.len() - 1) {
            Ok(()) => succeeded.push(format!("message:{index}")),
            Err(f) => {
                let remaining: Vec<String> = (index + 1..messages.len()).map(|n| format!("message:{n}")).collect();
                let result = json!({"succeeded": succeeded, "failed": format!("message:{index}"), "error": f.text(), "remaining": remaining});
                execution_error(ctx, &result)?;
                if let Some(g) = &group {
                    complete_group(ctx, &g["id"], &[])?;
                }
                return Ok(json!({"state": "again", "stimulus": stimulus_of(&result)}));
            }
        }
    }
    let rt = ctx.port.matter_read(&ctx.ids.runtime, None)?.content;
    if groups_of(&rt).iter().any(|g| matches!(status_of(g), Some("waiting" | "satisfied"))) {
        return Ok(json!({"state": "waiting", "stimulus": null}));
    }
    Ok(json!({"state": "complete", "stimulus": null}))
}

/// Materialized BEFORE any awaited intention is invoked, so no Response can precede its wait.
fn create_wait_group(ctx: &Ctx, group: &Value) -> Res<()> {
    let run = ctx.run();
    update(ctx.port, &ctx.ids.runtime, &ctx.cid, "runtime", |mut f| {
        if f.get("run_id") != Some(&run) {
            return Err(refused("the run no longer owns the continuity", Map::new()));
        }
        let groups = f.get_mut("active_wait_groups").and_then(Value::as_array_mut).ok_or_else(|| Fault::other("KeyError", "'active_wait_groups'"))?;
        if groups.iter().any(|g| g.get("id") == group.get("id")) {
            return Ok((None, ()));
        }
        groups.push(group.clone());
        Ok((Some(f), ()))
    })?;
    trace(ctx.port, &ctx.cid, "event", json!({"event": "wait_group_created", "wait_group": group}))?;
    Ok(())
}

fn complete_group(ctx: &Ctx, group_id: &Value, consume: &[Value]) -> Res<()> {
    for item in consume {
        // the captured results were consumed by the resumed inference
        match ctx.call("mailbox.ack", json!({"continuity_id": ctx.cid, "message_id": item.get("message_id"), "run_id": ctx.run()})) {
            Err(f) if f.is("NotFound") || f.is("Refused") => {} // already acknowledged
            other => {
                other?;
            }
        }
    }
    update(ctx.port, &ctx.ids.runtime, &ctx.cid, "runtime", |mut f| {
        let groups = groups_of(&f);
        let remaining: Vec<Value> = groups.iter().filter(|g| g.get("id") != Some(group_id)).cloned().collect();
        if remaining.len() == groups.len() {
            return Ok((None, ()));
        }
        f["active_wait_groups"] = Value::Array(remaining);
        Ok((Some(f), ()))
    })?;
    trace(ctx.port, &ctx.cid, "event", json!({"event": "wait_group_completed", "wait_group_id": group_id}))?;
    Ok(())
}

fn emit(ctx: &Ctx, intention: &Value) -> Res<()> {
    let to_type = py::str_of(&py::or(intention.get("target_type"), json!("user")));
    let target = py::str_of(&py::or(intention.get("target_capacity"), json!("")));
    let params = py::obj(intention.get("parameters"));
    if py::truthy(intention.get("await_response"))
        && target.ends_with("/pilot.activate")
        && params.get("continuity_id").and_then(Value::as_str) == Some(ctx.cid.as_str())
        && !py::truthy(params.get("wake"))
    {
        return Err(invalid("a continuity cannot wait for its own activation", Map::new())); // it would wait for the run that is asking
    }
    let id = crate::substrate::states::field(intention, "id")?.clone();
    let target_capacity = crate::substrate::states::field(intention, "target_capacity")?.clone();
    let await_response = crate::substrate::states::field(intention, "await_response")?.clone();
    let journal_parameters = match intention.as_object().and_then(|o| o.get("journal_parameters")) {
        Some(p) => p.clone(),
        None => intention.get("parameters").cloned().unwrap_or(Value::Null),
    };
    let instance = remote::instance_of(intention);
    let dispatch = remote::dispatch_ref(&py::str_of(&target_capacity), &instance);
    let mut line = json!({"id": id, "target_capacity": target_capacity, "parameters": journal_parameters, "await_response": await_response});
    if remote::is_remote(&instance) {
        line["instance"] = json!(instance); // where it went: the journal names the instance of a remote intention
    }
    append_trace(
        ctx.port,
        &ctx.cid,
        "capacity_intention",
        line,
        Some(&dispatch),
        Some(json!({"intention_id": id})),
        Some(&format!("intention_{}_{}", ctx.cid, py::str_of(&id))),
        None,
    )?;
    let parameters = py::or(intention.get("parameters"), json!({}));
    if !py::truthy(Some(&await_response)) {
        return ctx.port.fire_and_forget(&dispatch, &parameters, &to_type);
    }
    let key = (ctx.cid.clone(), py::str_of(&id));
    inflight(|s| s.insert(key.clone()));
    let port = ctx.port.for_capacity(CAP);
    let (cid, intention) = (ctx.cid.clone(), intention.clone());
    // it runs beside the cognitive loop: the pilot is not blocked by slow members of a wait group
    let first = json!({"ref": dispatch, "params": parameters, "to_type": to_type, "timeout_s": await_timeout_s(), "busy_attempts": null});
    let discovery = remote::discovery_instances(&intention, &if ctx.capacity_ref.is_none() { remote::addresses(Some(&ctx.pilot)) } else { Vec::new() });
    let discovery_timeout = remote::timeout_of(Some(&ctx.pilot));
    ctx.port.spawn(("call_capacity_response", first), Box::new(move || awaited(&port, &cid, &intention, &to_type, discovery, discovery_timeout)));
    Ok(())
}

/// Invoke and wait for the Response, then deliver it as a capacity_response message. A thread of its own is an outside writer of the
/// journal: it never has the identity of the loop.
fn awaited(shared: &SharedPort, cid: &str, intention: &Value, to_type: &str, discovery: Option<Vec<String>>, discovery_timeout: f64) {
    inference_window::forget_role();
    let port = shared.as_ref();
    let target = py::str_of(&intention["target_capacity"]);
    let parameters = py::or(intention.get("parameters"), json!({}));
    let mut response = if let Some(instances) = discovery {
        // discovery over the instances: one merged Response, with who answered
        let answers = remote::ask_all(port, &target, &parameters, to_type, &instances, discovery_timeout, Some(await_timeout_s()));
        remote::discovery_response(&target, &parameters, &answers)
    } else {
        let dispatch = remote::dispatch_ref(&target, &remote::instance_of(intention));
        match port.call_capacity_response(&dispatch, &parameters, to_type, Some(await_timeout_s()), None) {
            Ok(r) => Value::Object(r),
            Err(f) => json!({"status": "error", "error": {"origin": "wrapper", "code": "internal", "message": format!("no Response obtained: {}", f.text())}}),
        }
    };
    inflight(|s| s.remove(&(cid.to_string(), py::str_of(&intention["id"]))));
    if target == mcp::CALL_CAPACITY && status_of(&response) != Some("ok") {
        // an error answer says nothing of the call itself, so the gateway is asked
        if let Some(known) = mcp_status_answer(port, &py::str_of(&intention["id"])) {
            response = known;
        }
    }
    let message = build_response_message(cid, intention, &response);
    let mut last: Option<Fault> = None;
    for attempt in 0..delivery_attempts() {
        match port.call(&format!("{CONTEXT}/mailbox.send"), &json!({"continuity_id": cid, "message": message})) {
            Ok(_) => return,
            Err(f) if f.is("Refused") => return, // the same Response was already delivered (idempotent retry)
            Err(f) if f.is("NotFound") || f.is("ConsistencyError") => return, // the continuity was deleted meanwhile
            Err(f) if recoverable(&f) => {
                last = Some(f); // transient or not: delivery is idempotent, so ask again
                event::sleep(delivery_backoff_s() * f64::powi(2.0, attempt as i32));
            }
            Err(_) => return, // Python lets it end the task: nobody reads it
        }
    }
    // no one reads a background task: the loss is written where the continuity can see it
    let error = last.map(|f| f.text()).unwrap_or_else(|| "None".into());
    let _ = trace(port, cid, "error", json!({"event": "response_delivery_failed", "intention_id": intention["id"], "error": error}));
}

/// The canonical Message of a Response: never send the raw Response to mailbox.send.
fn build_response_message(cid: &str, intention: &Value, response: &Value) -> Value {
    let instance = remote::instance_of(intention);
    let mut content = json!({"response": response});
    if remote::is_remote(&instance) {
        content["instance"] = json!(instance); // the answer of another instance says so
    }
    json!({
        "id": format!("response_{cid}_{}", py::str_of(&intention["id"])),
        "from": remote::dispatch_ref(&py::str_of(&intention["target_capacity"]), &instance),
        "to": cid,
        "kind": "capacity_response",
        "content": content,
        "correlation": {"intention_id": intention["id"]},
    })
}

fn send_message(ctx: &Ctx, pilot_message: &Value, current_message_id: &Value, ends_chain: bool) -> Res<()> {
    let kind = crate::substrate::states::field(pilot_message, "kind")?.clone();
    let to = crate::substrate::states::field(pilot_message, "to")?.clone();
    let mut correlation = py::obj(pilot_message.get("correlation"));
    let out_id = new_id("out");
    // The line of the journal says which message it answers, and (the last message of a step that ends the chain) that the treatment is
    // complete. What goes to another continuity keeps the correlation the model gave.
    let mut line_correlation = correlation.clone();
    if py::truthy(Some(current_message_id)) {
        line_correlation.insert("causation_id".into(), current_message_id.clone());
    }
    let mut content = obj(json!({"event": "message_out", "kind": kind, "content": crate::substrate::states::field(pilot_message, "content")?}));
    if ends_chain {
        content.insert("ends_chain".into(), json!(true));
    }
    append_trace(ctx.port, &ctx.cid, "pilot", Value::Object(content), Some(&py::str_of(&to)), Some(Value::Object(line_correlation)), Some(&out_id), None)?;
    if kind == "continuity" {
        let target = check_continuity_id(Some(&to))?;
        correlation.entry("continuity_id").or_insert(json!(ctx.lineage_id)); // the id the delegating parent knows
        ctx.call("mailbox.send", json!({"continuity_id": target, "message": {"id": out_id, "from": format!("continuity:{}", ctx.cid), "to": target,
            "kind": "continuity", "content": pilot_message["content"], "correlation": correlation}}))?;
    }
    Ok(())
}

// =============================================================================
// MCP tools of a Matter pilot (substrate/mcp.rs)
/// The native tools offered to this inference: the gateway's projection for the pilot's servers, asked once per run and kept for it.
fn mcp_tools(ctx: &mut Ctx) -> Res<Option<Vec<Value>>> {
    let Some(section) = mcp::section(&ctx.pilot).cloned() else { return Ok(None) };
    if ctx.capacity_ref.is_some() {
        return Ok(None);
    }
    let now = event::monotonic();
    if let Some(projection) = &ctx.mcp_projection {
        let tools = py::list(projection.get("tools"));
        if now - projection.get("at").and_then(Value::as_f64).unwrap_or(0.0) < mcp::PROJECTION_REFRESH_S as f64 {
            return Ok(if tools.is_empty() { None } else { Some(tools) });
        }
        if mcp::tool_turn_open(&groups_of(&ctx.port.matter_read(&ctx.ids.runtime, None)?.content)) {
            return Ok(if tools.is_empty() { None } else { Some(tools) }); // never a new projection while a tool turn waits for its results
        }
    }
    let servers = py::list(section.get("servers"));
    let mandatory = py::list(section.get("mandatory"));
    let asked = match mcp::require_key() {
        Err(unavailable) => Err(Fault::other("McpUnavailable", unavailable.0)),
        Ok(()) => ctx.port.call(mcp::TOOLS_CAPACITY, &json!({"servers": servers, "mandatory": mandatory})),
    };
    let payload = match asked {
        Ok(p) => p,
        Err(f) if f.class == "McpUnavailable" || recoverable(&f) => {
            trace(ctx.port, &ctx.cid, "error", json!({"event": "mcp_unavailable", "error": f.text()}))?;
            if py::truthy(section.get("mandatory")) {
                return Err(agentic(format!("a mandatory MCP server cannot be prepared: {}", f.text()), Map::new()));
            }
            let unavailable: Vec<Value> = servers.iter().map(|alias| json!({"server": alias, "reason": "gateway_unavailable"})).collect();
            ctx.mcp_projection = Some(json!({"projection_id": null, "tools": [], "at": now, "unavailable": unavailable}));
            return Ok(None);
        }
        Err(f) => return Err(f),
    };
    let tools: Vec<Value> = py::list(payload.get("tools"))
        .iter()
        .map(|t| json!({"name": t.get("model_name"), "description": py::or(t.get("description"), json!("")), "input_schema": t.get("input_schema")}))
        .collect();
    let unavailable = py::or(payload.get("unavailable"), json!([]));
    ctx.mcp_projection = Some(json!({"projection_id": payload.get("projection_id"), "tools": tools, "at": now, "unavailable": unavailable}));
    let names: Vec<Value> = tools.iter().map(|t| t["name"].clone()).collect();
    trace(ctx.port, &ctx.cid, "event", json!({"event": "mcp_projection", "projection_id": payload.get("projection_id"),
        "registry_version": payload.get("registry_version"), "tools": names, "unavailable": unavailable}))?;
    Ok(if tools.is_empty() { None } else { Some(tools) })
}

/// The tool turn of the model is its decision line, written before any call.
fn record_tool_turn(ctx: &Ctx, message_id: &Value, output: &Value) -> Res<Value> {
    let calls: Vec<Value> = py::list(output.get("tool_calls"))
        .iter()
        .map(|c| {
            let id = c.get("id").cloned().unwrap_or(Value::Null);
            json!({"id": id, "call_id": mcp::call_id(&ctx.cid, &py::str_of(&id)), "name": c.get("name"), "arguments": c.get("arguments")})
        })
        .collect();
    let projection_id = ctx.mcp_projection.as_ref().and_then(|p| p.get("projection_id").cloned()).unwrap_or(Value::Null);
    let (provider, model) = model_of(&ctx.pilot);
    let summary: Vec<Value> = calls.iter().map(|c| json!({"id": c["id"], "call_id": c["call_id"], "name": c["name"]})).collect();
    let correlation = if py::truthy(Some(message_id)) { json!({"causation_id": message_id}) } else { json!({}) };
    let mut content = json!({"step": mcp::TOOL_TURN, "assistant_content": py::or(output.get("assistant_content"), json!([])),
                            "projection_id": projection_id, "calls": summary});
    if let Some(effort) = ctx.pilot["model"].get("effort").filter(|value| py::truthy(Some(value))) {
        content["inference_effort"] = effort.clone();
    }
    if let Some(protocol) = ctx.pilot["model"].get("protocol").filter(|value| py::truthy(Some(value))) {
        content["inference_protocol"] = protocol.clone();
    }
    continuity_store::append(ctx.port, &ctx.cid, &[json!({
        "kind": "completion", "id": new_id("decision"),
        "content": content,
        "from": format!("model:{}/{}", py::str_of(&provider), py::str_of(&model)), "to": format!("continuity:{}", ctx.cid), "correlation": correlation})])?;
    Ok(json!({"calls": calls, "projection_id": projection_id}))
}

/// The calls of a tool turn: the whole batch checked first; then one wait group over all of them, created before the first is sent, and
/// one awaited intention to the gateway per call. A call that is not sent gets an explicit answer.
fn apply_mcp(ctx: &mut Ctx, turn: &Value) -> Res<Value> {
    let calls = py::list(turn.get("calls"));
    let offered: HashSet<String> = ctx
        .mcp_projection
        .as_ref()
        .map(|p| py::list(p.get("tools")).iter().map(|t| py::str_of(t.get("name").unwrap_or(&Value::Null))).collect())
        .unwrap_or_default();
    let mut why = mcp::check_batch(&calls, &offered, mcp::max_calls(&ctx.pilot));
    let mut envelopes: HashMap<String, String> = HashMap::new();
    let projection_id = py::str_of(turn.get("projection_id").unwrap_or(&Value::Null));
    if why.is_none() {
        let pilot = pilot_reference(Some(&ctx.pilot_ref)).unwrap_or_default();
        for c in &calls {
            let call = py::str_of(&c["call_id"]);
            match mcp::envelope(&ctx.cid, &call, &projection_id, &py::str_of(&c["name"]), &mcp::arguments_text(&c["arguments"]), &pilot) {
                Ok(e) => {
                    envelopes.insert(call, e);
                }
                Err(unavailable) => {
                    why = Some(unavailable.0);
                    break;
                }
            }
        }
    }
    let expected: Vec<Value> =
        calls.iter().map(|c| json!({"type": "intention", "ref": c["call_id"], "correlation": {"intention_id": c["call_id"]}})).collect();
    let group = json!({"id": new_id("wg_mcp"), "condition": "all", "received": [], "status": "waiting", "expected": expected});
    create_wait_group(ctx, &group)?;
    if let Some(why) = why {
        let ids: Vec<Value> = calls.iter().map(|c| c["call_id"].clone()).collect();
        trace(ctx.port, &ctx.cid, "error", json!({"event": "mcp_calls_not_sent", "reason": why, "call_ids": ids}))?;
        for c in &calls {
            let call = py::str_of(&c["call_id"]);
            deliver(ctx, &call, &mcp::not_executed(&call, &format!("not_sent: {why}")))?;
        }
        return Ok(json!({"state": "waiting", "stimulus": null}));
    }
    for (index, c) in calls.iter().enumerate() {
        let call = py::str_of(&c["call_id"]);
        let args_text = mcp::arguments_text(&c["arguments"]);
        let intention = json!({"id": call, "target_capacity": mcp::CALL_CAPACITY, "target_type": "user", "await_response": true,
            "parameters": {"call_id": call, "origin": "agentic", "envelope": envelopes[&call], "projection_id": turn["projection_id"],
                "tool": c["name"], "arguments_json": args_text},
            // the journal keeps what was called, never the envelope; the arguments are in the decision line already
            "journal_parameters": {"call_id": call, "tool": c["name"], "projection_id": turn["projection_id"]}});
        if let Err(f) = emit(ctx, &intention) {
            // nothing of this call and of those after it was sent: each is answered as such
            for rest in &calls[index..] {
                let rest_call = py::str_of(&rest["call_id"]);
                deliver(ctx, &rest_call, &mcp::not_executed(&rest_call, &format!("not_sent: {}", f.text())))?;
            }
            break;
        }
    }
    Ok(json!({"state": "waiting", "stimulus": null}))
}

fn deliver(ctx: &Ctx, call: &str, response: &Value) -> Res<()> {
    let message = build_response_message(&ctx.cid, &json!({"id": call, "target_capacity": mcp::CALL_CAPACITY}), response);
    deliver_ignoring(ctx.port, &ctx.cid, &message)
}

/// The gateway's terminal state of a call, as the answer of its intention; None when the gateway cannot give one.
fn mcp_status_answer(port: &dyn Port, call: &str) -> Option<Value> {
    let status = port.call(mcp::STATUS_CAPACITY, &json!({"call_id": call})).ok()?;
    let terminal = ["completed", "remote_error", "outcome_unknown", "failed_before_transmission"];
    if py::truthy(status.get("known")) && status.get("state").and_then(Value::as_str).is_some_and(|s| terminal.contains(&s)) {
        return Some(json!({"status": "ok", "payload": status}));
    }
    None
}
