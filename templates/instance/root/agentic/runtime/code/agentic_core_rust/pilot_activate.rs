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
use crate::pilot_run::{claimed_by_me, release_absorbed, user_waiting, set_current_message, publish_idle};
use crate::request_compose::{build_request, model_of, plain_dumps};
use crate::substrate::cas::update;
use crate::decision_normalize::known_families;
#[cfg(test)]
use crate::decision_validate::{MAX_INTENTIONS, validate_output};
use crate::substrate::remote;
use crate::substrate::errors::{agentic, consistency, invalid, refused, Fault, Res};
use crate::substrate::ids::{check_continuity_id, matter_ids, new_id, new_run_id, MatterIds, CONTEXT};
use crate::substrate::journal::{measure_line, trace};
use crate::substrate::kinds::EFFECT_KINDS;
use crate::substrate::locks::critical;
use crate::substrate::policy::{context_refusal, refusal, Policy};
use crate::substrate::port::Port;
use crate::substrate::pressure::pressure;
use crate::substrate::schemas::{decode_provider_output};
use crate::substrate::states::entries;
use crate::substrate::{continuity_store, event, inference_window, liveness, mcp, memory, pilot_ref, py, requirement, settings};

pub const CAP: &str = "pilot.activate";
/// hard stop against a runaway cognitive loop
pub(crate) const MAX_CYCLES: usize = 10_000;
/// a pilot that asks this many times in a row for what its policy refuses fails its treatment
pub(crate) const MAX_REFUSALS: i64 = 3;

fn float_setting(name: &str, default: f64, minimum: f64, what: &str, cell: &'static OnceLock<f64>) -> f64 {
    *cell.get_or_init(|| settings::float(name, default, minimum, what))
}

fn int_setting(name: &str, default: i64, minimum: i64, what: &str, cell: &'static OnceLock<i64>) -> i64 {
    *cell.get_or_init(|| settings::int(name, default, minimum, what))
}

fn poll_s() -> f64 {
    static V: OnceLock<f64> = OnceLock::new();
    float_setting("POLL_S", 5.0, 0.05, "safety net while waiting: liveness.notify wakes the run first, re-reading the Matters each second would buy nothing", &V)
}

pub(crate) fn await_timeout_s() -> f64 {
    static V: OnceLock<f64> = OnceLock::new();
    float_setting("AWAIT_TIMEOUT_S", 600.0, 1.0, "bound of an awaited intention's Response", &V)
}

fn wait_timeout_default_s() -> f64 {
    static V: OnceLock<f64> = OnceLock::new();
    float_setting("WAIT_TIMEOUT_S", 3600.0, 1.0, "how long a wait group waits for answers that never come; limits.wait_timeout_s lowers or raises it", &V)
}

pub(crate) fn delivery_attempts() -> i64 {
    static V: OnceLock<i64> = OnceLock::new();
    int_setting("DELIVERY_ATTEMPTS", 3, 1, "a Response that mailbox.send does not take is offered again this many times", &V)
}

pub(crate) fn delivery_backoff_s() -> f64 {
    static V: OnceLock<f64> = OnceLock::new();
    float_setting("DELIVERY_BACKOFF_S", 0.2, 0.0, "pause before a Response that mailbox.send did not take is offered again (doubled at each attempt)", &V)
}

fn max_chain_steps() -> i64 {
    static V: OnceLock<i64> = OnceLock::new();
    int_setting("MAX_CHAIN_STEPS", 50, 1, "inferences allowed in the chain of ONE message (projection / failure resumptions included)", &V)
}

/// (continuity_id, intention_id) of awaited invocations alive in THIS process.
static INFLIGHT: Mutex<Option<HashSet<(String, String)>>> = Mutex::new(None);

pub(crate) fn inflight<T>(f: impl FnOnce(&mut HashSet<(String, String)>) -> T) -> T {
    f(INFLIGHT.lock().unwrap_or_else(|e| e.into_inner()).get_or_insert_with(HashSet::new))
}

/// Recoverable failures of a treatment: an AgenticError or a timeout (asyncio.TimeoutError).
pub(crate) fn recoverable(f: &Fault) -> bool {
    f.is_agentic() || f.class == "TimeoutError"
}

pub(crate) fn status_of(v: &Value) -> Option<&str> {
    v.get("status").and_then(Value::as_str)
}

pub(crate) fn groups_of(rt: &Value) -> Vec<Value> {
    py::list(rt.get("active_wait_groups"))
}

/// Inferences allowed for ONE message: the pilot may lower the default ceiling, never raise it.
pub(crate) fn chain_limit(pilot: &Value) -> i64 {
    match py::obj(pilot.get("limits")).get("max_inferences_per_message") {
        Some(v) if py::is_int(Some(v)) && v.as_i64().unwrap_or(0) > 0 => v.as_i64().unwrap_or(0).min(max_chain_steps()),
        _ => max_chain_steps(),
    }
}

pub struct Ctx<'a> {
    pub(crate) port: &'a dyn Port,
    pub(crate) cid: String,
    pub(crate) ids: MatterIds,
    pub(crate) pilot: Value,
    pub(crate) run_id: Option<String>,
    /// the identifier a delegating parent knows
    pub(crate) lineage_id: String,
    pub(crate) measured_tokens: Option<i64>,
    pub(crate) measured_estimated: bool,
    pub(crate) measured_detail: Map<String, Value>,
    /// why the provider stopped on its last answer
    pub(crate) last_finish: Option<String>,
    /// set when a Capacity, not a pilot_definition, decides
    pub(crate) capacity_ref: Option<Value>,
    pub(crate) compaction_failed: bool,
    /// outputs refused by the policy in a row, in the chain of the current message
    pub(crate) refusals: i64,
    /// the pilot_ref this run decides with
    pub(crate) pilot_ref: Value,
    /// user messages absorbed by the chain in progress, claimed until its end
    pub(crate) absorbed: Vec<Value>,
    /// the MCP tools offered to this run, pinned for the run
    pub(crate) mcp_projection: Option<Value>,
    /// the output of the last inference when the model called native tools
    pub(crate) last_tool_output: Option<Value>,
    /// the cognitive vocabulary of the world, collected once per effective activation and stable for all of it (never persisted):
    /// an object (possibly empty), or None when it could not be read (then the reason)
    pub(crate) cognitive_vocabulary: Option<Value>,
    pub(crate) cognitive_unavailable: Option<String>,
    /// the message of the failure, for the journal
    pub(crate) cognitive_message: Option<String>,
    /// with remote instances: connected and not_connected of the collection
    pub(crate) cognitive_instances: Option<(Vec<String>, Map<String, Value>)>,
    /// the explicit initial disposition of a pilot_definition with prompt_matters, composed once per effective activation and after
    /// set_pilot (None: the legacy disposition); or the configuration failure that stops the first treatment before any inference
    pub(crate) disposition: Option<String>,
    pub(crate) disposition_error: Option<Fault>,
}

impl Ctx<'_> {
    pub(crate) fn run(&self) -> Value {
        self.run_id.clone().map(Value::from).unwrap_or(Value::Null)
    }

    pub(crate) fn call(&self, cap: &str, params: Value) -> Res<Map<String, Value>> {
        self.port.call(&format!("{CONTEXT}/{cap}"), &params)
    }
}

// =============================================================================
/// A wake answers at once; any other activation may last as long as the run it drives or waits for, so it acknowledges itself as
/// long-running before its single final answer.
pub(crate) fn owned_context<'a>(port: &'a dyn Port, params: &Value) -> Res<Ctx<'a>> {
    if !port.called_by("/root/agentic/runtime", "pilot.activate") {
        return Err(refused("the transformation requires the active pilot protocol", Map::new()));
    }
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let ids = matter_ids(&cid)?;
    let state = port.matter_read(&ids.runtime, None)?.content;
    let run_id = params["run_id"].as_str().filter(|v| !v.is_empty()).ok_or_else(|| refused("the run no longer owns the continuity", Map::new()))?;
    if state["run_id"].as_str() != Some(run_id) {
        return Err(refused("the run no longer owns the continuity", Map::new()));
    }
    Ok(Ctx {
        port, cid: cid.clone(), ids, pilot: params.get("pilot").cloned().unwrap_or(json!({})), run_id: Some(run_id.into()),
        lineage_id: params["lineage_id"].as_str().unwrap_or(&cid).to_string(), measured_tokens: None, measured_estimated: false,
        measured_detail: Map::new(), last_finish: None, capacity_ref: params.get("capacity_ref").filter(|v| !v.is_null()).cloned(),
        compaction_failed: false, refusals: params["refusals"].as_i64().unwrap_or(0), pilot_ref: params["pilot_ref"].clone(),
        absorbed: py::list(params.get("absorbed")), mcp_projection: None, last_tool_output: None,
        cognitive_vocabulary: None, cognitive_unavailable: None, cognitive_message: None, cognitive_instances: None,
        disposition: None, disposition_error: None,
    })
}

// <brique:import name="/root/agentic/cognition/schema/user_message" signature="schema" resolution="wrapper_internal">
// <brique:import name="/root/agentic/continuity/continuity.project" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/continuity/continuity.succeed" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/decision/decision.normalize" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/decision/decision.validate" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/decision/schema/pilot_output" signature="schema" resolution="wrapper_internal">
// <brique:import name="/root/agentic/mailbox/mailbox.ack" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/mailbox/mailbox.read" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/mailbox/mailbox.release" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/mailbox/mailbox.send" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/prompt/prompt.compose" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/llm/infer" signature="capacity" resolution="engine_external">
// <brique:import name="/root/llm/infer.resolve" signature="capacity" resolution="engine_external">
// <brique:import name="/root/mcp/client/call" signature="capacity" resolution="engine_external">
// <brique:import name="/root/mcp/client/status" signature="capacity" resolution="engine_external">
// <brique:import name="/root/mcp/client/tools" signature="capacity" resolution="engine_external">
// <brique:import name="/root/vocabulary.query" signature="capacity" resolution="engine_external">

// <brique:import name="/root/agentic/runtime/pilot.run" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/runtime/pilot.step" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/cognition/vocabulary.collect" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/cognition/inference.decide" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/cognition/request.compose" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/memory/memory.evocation.perceive" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/memory/memory.evocation.record" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/decision/decision.apply" signature="capacity" resolution="wrapper_internal">
// <brique:capacity name="pilot.activate">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    port.own_authority_when_self_called(); // a run that agentic_core started itself acts with its own principal
    if params.get("wake") == Some(&Value::Bool(true)) {
        return run_inner(port, params);
    }
    let _keepalive = port.keepalive();
    run_inner(port, params)
}
// </brique:capacity>

fn run_inner(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let cid = check_continuity_id(params.get("continuity_id"))?;
    // <brique:section id="#resolve_state">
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
    // <brique:section id="#resolve_pilot">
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
    // <brique:section id="#ownership">
    let wake = params.get("wake") == Some(&Value::Bool(true));
    let deadline = event::monotonic() + await_timeout_s();
    let acquired = loop {
        // <brique:section id="#acquire_or_resume">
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
    let driven = released_after(&cid, &mut ctx, |ctx| ctx.run_id.clone(), role, |ctx| {
        // #cognitive_vocabulary: after the acquisition, before the activity, once
        // #compose_disposition: once per effective activation, kept for all of it
        let collected =
                // <brique:section id="#compose_disposition">
            if ctx.capacity_ref.is_none() { collect_cognitive_vocabulary(ctx).and_then(|_| compose_disposition(ctx)) } else { Ok(()) }; // for a pilot_definition only
            collected.and_then(|_| drive(ctx, acquired == "recovered"))
    });
    let status = match driven {
        Err(f) if f.is("NotFound") => "deleted".to_string(), // the continuity vanished under the run (continuity.delete)
        other => other?,
    };
    Ok(obj(json!({"continuity_id": cid, "run_id": ctx.run(), "status": status, "current_message_id": null})))
}

/// Runs the activity of a run, then gives back what the run holds, whatever its end: a result, an error or a panic (review
/// X4-11/J2-08), as Python's `finally`. The loop leaves its role, no reservation of the window outlives the run, and the run
/// is no longer live, under the run id it has at the end (a run may take a new one on the way). A panic goes on after.
fn released_after<C, T>(
    cid: &str,
    ctx: &mut C,
    run_id: impl FnOnce(&C) -> Option<String>,
    role: inference_window::LoopRole,
    activity: impl FnOnce(&mut C) -> T,
) -> T {
    let ended = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| activity(&mut *ctx)));
    inference_window::leave_loop(role);
    inference_window::clear(cid); // no reservation outlives the run: its requests become normal messages
    liveness::drop_live(cid, run_id(ctx).as_deref().unwrap_or(""));
    ended.unwrap_or_else(|panic| std::panic::resume_unwind(panic))
}

pub(crate) const VOCABULARY_QUERY: &str = "/root/vocabulary.query";
const COGNITIVE_HEADER: &str = "## Cognitive vocabulary\n";

/// The cognitive vocabulary of the world: one vocabulary.query on the branch objective.cognition, made by the runtime, never by the
/// model. An absent branch is an empty vocabulary; any other failure leaves it unknown, said to the journal and to the model. Only a
/// pilot_definition receives it: a Capacity pilot is a deterministic workflow, whose cognitive activity is a sub-continuity of its own.
fn collect_cognitive_vocabulary(ctx: &mut Ctx) -> Res<()> {
    crate::vocabulary_collect::collect(ctx)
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

pub(crate) fn cognitive_of(ctx: &Ctx) -> Option<String> {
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
pub(crate) fn reload_pilot(ctx: &mut Ctx) -> Res<()> {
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
    if ctx.capacity_ref.is_some() || ctx.pilot.get("prompt_matters").is_none() {
        return Ok(());
    }
    let params = Value::Object(["prompt_matters", "prompt"].iter().filter_map(|name| {
        ctx.pilot.get(*name).map(|value| ((*name).into(), value.clone()))
    }).collect());
    match ctx.port.call_capacity(&format!("{CONTEXT}/prompt/prompt.compose"), &params, "user", None) {
        Ok(composed) => ctx.disposition = composed.get("disposition").and_then(Value::as_str).map(str::to_owned),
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
pub(crate) fn acquire(ctx: &mut Ctx) -> Res<(Option<String>, Value)> {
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
    crate::pilot_run::drive(ctx, recovered)
}

// -----------------------------------------------------------------------------
/// The run is waiting: runtime.status = waiting, and the same run resumes when a group is satisfied.
pub(crate) fn wait_for_resumption(ctx: &mut Ctx) -> Res<String> {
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
        // A user may have reserved the window just before the tool wait was created.
        // While that turn is open, its answers must be free to enter the journal.
        if mcp::tool_turn_open(&groups) {
            inference_window::clear(&ctx.cid);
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
            match ctx.call("mailbox/mailbox.send", json!({"continuity_id": ctx.cid, "message": message})) {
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
pub(crate) fn recover(ctx: &mut Ctx) -> Res<Option<Value>> {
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
        ctx.call("mailbox/mailbox.ack", json!({"continuity_id": ctx.cid, "message_id": message_id, "run_id": ctx.run()}))?;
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
    match port.call(&format!("{CONTEXT}/mailbox/mailbox.send"), &json!({"continuity_id": cid, "message": message})) {
        Err(f) if f.is("Refused") || f.is("ConsistencyError") => Ok(()), // already delivered, or the real answer came first under the same id
        other => other.map(|_| ()),
    }
}

/// What the resumed cognition is told: that the wait ended and how many answers it holds.
pub(crate) fn wait_result(group: &Value) -> Value {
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
pub(crate) fn record_context_tokens(ctx: &Ctx, message_id: &Value) -> Res<()> {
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

pub(crate) fn compaction_required(ctx: &Ctx) -> Res<bool> {
    let level = pressure(&ctx.pilot, last_tokens(ctx)?);
    if !level.is_some_and(|l| l["level"] == "required") {
        return Ok(false);
    }
    let mbx = ctx.port.matter_read(&ctx.ids.mailbox, None)?.content;
    Ok(entries(&mbx)?.iter().any(|e| status_of(e) == Some("pending") && e.get("priority").and_then(Value::as_str) == Some("normal")))
}

/// Inference of compaction at the safe point, then succession. Best effort: a failure leaves the continuity as it is.
pub(crate) fn compact(ctx: &mut Ctx) -> Res<String> {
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
        ctx.call("continuity/continuity.succeed", json!({"continuity_id": ctx.cid, "summary": summary, "run_id": ctx.run()}))?;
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
pub(crate) fn decide_succession(ctx: &mut Ctx, succession: &Value) -> Res<Value> {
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
        ctx.call("mailbox/mailbox.release", json!({"continuity_id": ctx.cid, "message_id": current, "run_id": ctx.run()}))?;
    }
    ctx.call("continuity/continuity.succeed", json!({"continuity_id": ctx.cid, "summary": succession.get("summary"), "run_id": ctx.run()}))?;
    Ok(json!({"state": "archived", "stimulus": null}))
}

pub(crate) fn chain_step(ctx: &mut Ctx, message_id: &Value, stimulus: Option<Value>, group: Option<Value>, absorbed: &[Value]) -> Res<Value> {
    crate::pilot_step::step(ctx, message_id, stimulus, group, absorbed)
}

/// The encounters since the previous perception, and the memories they evoke. None when the pilot has no automatic evocation or the new
/// lines record no encounter; {"failed": reason} when the perception failed (its encounters stay for the next one).
pub(crate) fn perceive_memories(ctx: &Ctx) -> Res<Option<Value>> {
    crate::memory_evocation_perceive::perceive(ctx)
}

pub(crate) fn record_perception(ctx: &Ctx, perceived: Option<&Value>) -> Res<()> {
    crate::memory_evocation_record::record(ctx, perceived)
}

pub(crate) fn capacity_step(ctx: &mut Ctx, _continuity: &Value, current: Option<&Value>, stimulus: Option<&Value>, group: Option<&Value>) -> Res<Value> {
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
    let output = match normalize_decision(ctx, &json!({}), &output, &used).and_then(|(normalized, _)| validate_decision(ctx, &normalized, &used, &[])) {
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

pub(crate) fn project(ctx: &Ctx, projection: &Value, mode: &str, budget: &Value) -> Res<Map<String, Value>> {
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
    ctx.call("continuity/continuity.project", Value::Object(params))
}

pub(crate) fn prepare_model(ctx: &mut Ctx, journal: &continuity_store::Shared) -> Res<()> {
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

/// The context window the pilot is given (limits.context_tokens of its pilot_ref), when there is one.
pub(crate) fn window_of(ctx: &Ctx) -> Option<i64> {
    let sources = [Some(&ctx.pilot_ref), ctx.capacity_ref.as_ref(), Some(&ctx.pilot)];
    sources.into_iter().flatten().find_map(|s| {
        py::obj(s.get("limits")).get("context_tokens").filter(|v| py::is_int(Some(v)) && v.as_i64().unwrap_or(0) > 0).and_then(Value::as_i64)
    })
}

/// #extract_pilot_output: the structured answer of the provider, back to the canonical pilot_output.
fn infer(ctx: &mut Ctx, request: &Value) -> Res<Value> {
    crate::inference_decide::infer(ctx, request)
}

pub(crate) fn normalize_decision(ctx: &Ctx, pilot: &Value, output: &Value, used: &HashSet<String>) -> Res<(Value, Vec<Value>)> {
    let result = ctx.port.call_capacity(&format!("{CONTEXT}/decision/decision.normalize"),
        &json!({"pilot": pilot, "output": output, "used_intention_ids": used_ids_in_order(used)}), "user", None)?;
    Ok((result["output"].clone(), py::list(result.get("repairs"))))
}

pub(crate) fn validate_decision(ctx: &Ctx, output: &Value, used: &HashSet<String>, instances: &[String]) -> Res<Value> {
    let result = ctx.port.call_capacity(&format!("{CONTEXT}/decision/decision.validate"),
        &json!({"output": output, "used_intention_ids": used_ids_in_order(used), "instances": instances}), "user", None)?;
    Ok(result["output"].clone())
}

/// An intention aimed at a capacity that the pilot_definition lists is routed with the family the definition declares.
pub fn declare_families(pilot: &Value, mut output: Value) -> Value {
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

/// The decision of the pilot, as it wrote it, is a line of the journal before any of its effects.
pub(crate) fn record_decision(ctx: &Ctx, message_id: &Value, said: &Value) -> Res<()> {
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
pub(crate) fn trace_repairs(ctx: &Ctx, repairs: &[Value]) -> Res<()> {
    if !repairs.is_empty() {
        trace(ctx.port, &ctx.cid, "event", json!({"event": "output_repaired", "repairs": repairs}))?;
    }
    Ok(())
}

/// The invalid output as the model wrote it (bounded) and why the provider stopped.
pub(crate) fn what_the_model_wrote(ctx: &Ctx, output: &Value) -> Map<String, Value> {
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
pub(crate) fn used_intention_ids(ctx: &Ctx) -> Res<HashSet<String>> {
    let journal = continuity_store::get(ctx.port, &ctx.cid)?;
    let ids = continuity_store::lock(&journal).intention_ids.clone();
    Ok(ids)
}

fn used_ids_in_order(used: &HashSet<String>) -> Vec<&str> {
    let mut ids: Vec<&str> = used.iter().map(String::as_str).collect();
    ids.sort_unstable();
    ids
}

pub(crate) fn infer_valid(ctx: &mut Ctx, request: &Value, used: &HashSet<String>) -> Res<(Value, Value)> {
    crate::inference_decide::infer_valid(ctx, request, used)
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
pub(crate) fn refusal_of(intention: &Value, policy: &Policy) -> Option<String> {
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

pub(crate) fn stimulus_of(result: &Value) -> Value {
    let mut stimulus = obj(result.clone());
    stimulus.insert("kind".into(), json!("execution_result"));
    Value::Object(stimulus)
}

pub(crate) fn execution_error(ctx: &Ctx, result: &Value) -> Res<()> {
    let mut content = obj(json!({"event": "execution_error"}));
    content.extend(obj(result.clone()));
    trace(ctx.port, &ctx.cid, "error", Value::Object(content))?;
    Ok(())
}

pub(crate) fn apply(ctx: &mut Ctx, output: &Value) -> Res<Value> {
    // Same-wrapper native invocation preserves the run's delegation and background tasks.
    crate::decision_apply::apply(ctx, output)
}

pub(crate) fn complete_group(ctx: &Ctx, group_id: &Value, consume: &[Value]) -> Res<()> {
    for item in consume {
        // the captured results were consumed by the resumed inference
        match ctx.call("mailbox/mailbox.ack", json!({"continuity_id": ctx.cid, "message_id": item.get("message_id"), "run_id": ctx.run()})) {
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

pub(crate) fn build_response_message(cid: &str, intention: &Value, response: &Value) -> Value {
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

pub(crate) fn mcp_tools(ctx: &mut Ctx) -> Res<Option<Vec<Value>>> {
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
pub(crate) fn record_tool_turn(ctx: &Ctx, message_id: &Value, output: &Value) -> Res<Value> {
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
pub(crate) fn apply_mcp(ctx: &mut Ctx, turn: &Value) -> Res<Value> {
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
    crate::decision_apply::create_wait_group(ctx, &group)?;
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
        if let Err(f) = crate::decision_apply::emit(ctx, &intention) {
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
    match ctx.port.call(&format!("{CONTEXT}/mailbox/mailbox.send"), &json!({"continuity_id": ctx.cid, "message": message})) {
        Err(f) if f.is("IdentityConflict") => {
            note_abandoned(ctx.port, &ctx.cid, &json!(call), &f);
            Ok(())
        }
        Err(f) if f.is("Refused") || f.is("ConsistencyError") => Ok(()), // already delivered under the same id
        other => other.map(|_| ()),
    }
}

/// A real answer that cannot be delivered because another message already holds its id is never dropped without a trace
/// (review X3-13): the abandonment is written in the journal of the continuity.
pub(crate) fn note_abandoned(port: &dyn Port, cid: &str, intention_id: &Value, f: &Fault) {
    let _ = trace(
        port,
        cid,
        "error",
        json!({"event": "response_delivery_abandoned", "intention_id": intention_id, "reason": f.reason, "error": f.text()}),
    );
}

/// The gateway's terminal state of a call, as the answer of its intention; None when the gateway cannot give one.
pub(crate) fn mcp_status_answer(port: &dyn Port, call: &str) -> Option<Value> {
    let status = port.call(mcp::STATUS_CAPACITY, &json!({"call_id": call})).ok()?;
    let terminal = ["completed", "remote_error", "outcome_unknown", "failed_before_transmission"];
    if py::truthy(status.get("known")) && status.get("state").and_then(Value::as_str).is_some_and(|s| terminal.contains(&s)) {
        return Some(json!({"status": "ok", "payload": status}));
    }
    None
}

#[cfg(test)]
mod output_bound_tests {
    use super::*;

    fn problems(count: usize) -> String {
        let intentions: Vec<Value> = (0..count)
            .map(|n| json!({"id": format!("i{n}"), "target_capacity": "/root/agentic/mailbox/mailbox.send", "parameters": {}, "await_response": false}))
            .collect();
        match validate_output(&json!({ "intentions": intentions }), &HashSet::new(), &[]) {
            Ok(_) => String::new(),
            Err(fault) => fault.message,
        }
    }

    /// A pilot output holds at most 32 intentions (/root/agentic/decision/schema/pilot_output, max_count), as in the Python core.
    #[test]
    fn more_intentions_than_the_bound_is_an_invalid_output() {
        assert_eq!(MAX_INTENTIONS, 32);
        assert!(problems(33).contains("at most 32 intentions per output, got 33"), "{}", problems(33));
        assert!(!problems(32).contains("at most"), "{}", problems(32));
    }
}

#[cfg(test)]
mod release_tests {
    //! A run gives back what it holds whatever its end, a panic included (review X4-11/J2-08).
    use super::{inference_window, liveness, released_after};

    #[test]
    fn a_run_that_panics_releases_its_liveness_and_its_window() {
        let cid = "c-release-on-panic";
        liveness::mark_live(cid, "r1");
        let role = inference_window::enter_loop(cid);
        assert!(inference_window::is_loop_of(cid));
        let mut run_id = Some("r2".to_string()); // the run took a new id on the way
        liveness::drop_live(cid, "r1");
        liveness::mark_live(cid, "r2");
        let ended = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| {
            released_after(cid, &mut run_id, |id| id.clone(), role, |_| -> () { panic!("an unexpected value") })
        }));
        assert!(ended.is_err(), "the panic goes on after the release");
        assert!(!liveness::is_live(cid, Some("r2")), "the run is no longer live");
        assert!(!inference_window::is_loop_of(cid), "the thread left the role of the loop");
    }

    #[test]
    fn a_run_that_ends_releases_the_same_way() {
        let cid = "c-release-on-end";
        liveness::mark_live(cid, "r1");
        let role = inference_window::enter_loop(cid);
        let status = released_after(cid, &mut Some("r1".to_string()), |id| id.clone(), role, |_| "idle");
        assert_eq!(status, "idle");
        assert!(!liveness::is_live(cid, Some("r1")));
        assert!(!inference_window::is_loop_of(cid));
    }
}
