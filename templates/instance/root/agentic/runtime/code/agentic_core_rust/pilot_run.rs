use std::collections::HashMap;
use brique_wrapper::{json, Map, Value};
use crate::mailbox_read::obj;
use crate::pilot_activate::{Ctx, owned_context, MAX_CYCLES, chain_limit, recover, reload_pilot, acquire, complete_group,
    compaction_required, compact, wait_result, wait_for_resumption, chain_step, status_of, groups_of};
use crate::substrate::errors::{agentic, refused, Fault, Res};
use crate::substrate::cas::update;
use crate::substrate::journal::trace;
use crate::substrate::states::{entries, find_entry};
use crate::substrate::port::Port;
use crate::substrate::{continuity_store, inference_window, liveness, mcp, py};

pub const CAP: &str = "pilot.run";

// <brique:import name="/root/agentic/runtime/control.drain" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/runtime/pilot.step" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/mailbox/mailbox.read" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/mailbox/mailbox.ack" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/mailbox/mailbox.release" signature="capacity" resolution="wrapper_internal">
// <brique:capacity name="pilot.run">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let mut ctx = owned_context(port, params)?;
    ctx.cognitive_vocabulary = params.get("cognitive_vocabulary").filter(|v| !v.is_null()).cloned();
    ctx.cognitive_unavailable = params["cognitive_unavailable"].as_str().map(str::to_string);
    ctx.disposition = params["disposition"].as_str().map(str::to_string);
    if let Some(instances) = params.get("cognitive_instances").filter(|v| v.is_object()) {
        ctx.cognitive_instances = Some((py::list(instances.get("connected")).iter().map(py::str_of).collect(), py::obj(instances.get("not_connected"))));
    }
    if let Some(error) = params["disposition_error"].as_str() {
        ctx.disposition_error = Some(Fault::new("ConfigurationError", error, Map::new()));
    }
    let _alive = port.keepalive();
    let role = inference_window::enter_loop(&ctx.cid);
    let result = drive(&mut ctx, py::truthy(params.get("recovered")));
    inference_window::leave_loop(role);
    Ok(obj(json!({"status": result?})))
}
// </brique:capacity>

pub(crate) fn drive(ctx: &mut Ctx, recovered: bool) -> Res<String> {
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
        // <brique:section id="#select_work">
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
            // <brique:section id="#read_normal">
            let got = ctx.call("mailbox/mailbox.read", json!({"continuity_id": ctx.cid, "run_id": ctx.run(), "priority": "normal"}))?;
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
        // <brique:section id="#resume">
        // <brique:section id="#wait_resume">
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
            // any fault of the step, typed or not, as in Python (review J1-01)
            Err(f) => {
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
        };
        stimulus = done.get("stimulus").cloned().filter(|s| !s.is_null());
        match done.get("state").and_then(Value::as_str) {
            Some("waiting") => {
                if wait_for_resumption(ctx)? == "lost" {
                    return Ok("waiting".into());
                }
            }
            Some("complete") => {
                // <brique:section id="#complete">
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

/// Claim the user messages that wait while a chain is in progress, in arrival order. They are not made the current message.
pub(crate) fn absorb(ctx: &mut Ctx) -> Res<Vec<Value>> {
    let mut got = Vec::new();
    loop {
        let read = ctx.call("mailbox/mailbox.read", json!({"continuity_id": ctx.cid, "run_id": ctx.run(), "priority": "normal", "kind": "user"}))?;
        let message_id = read.get("message_id").cloned().unwrap_or(Value::Null);
        if message_id.is_null() {
            return Ok(got);
        }
        got.push(message_id.clone());
        ctx.absorbed.push(message_id);
    }
}

pub(crate) fn claimed_by_me(ctx: &Ctx, message_id: &Value) -> Res<bool> {
    let mailbox = ctx.port.matter_read(&ctx.ids.mailbox, None)?.content;
    let entry = find_entry(&entries(&mailbox)?, &py::str_of(message_id));
    Ok(entry.is_some_and(|e| status_of(&e) == Some("claimed") && e.get("claimed_by") == Some(&ctx.run())))
}

/// The chain does not end normally (failure, succession): the absorbed messages go back in the queue, to be taken again.
pub(crate) fn release_absorbed(ctx: &mut Ctx) -> Res<()> {
    for message_id in ctx.absorbed.clone() {
        if claimed_by_me(ctx, &message_id)? {
            ctx.call("mailbox/mailbox.release", json!({"continuity_id": ctx.cid, "message_id": message_id, "run_id": ctx.run()}))?;
        }
    }
    ctx.absorbed.clear();
    Ok(())
}

/// Is a user message waiting in the queue? The entries do not carry the kind of their message: it is read in the journal.
pub(crate) fn user_waiting(ctx: &Ctx, mailbox_state: &Value) -> Res<bool> {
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

pub(crate) fn controls(ctx: &mut Ctx) -> Res<String> {
    let result = ctx.call("runtime/control.drain", json!({"continuity_id": ctx.cid, "run_id": ctx.run()}))?;
    Ok(py::str_of(&result["status"]))
}

pub(crate) fn set_current_message(ctx: &Ctx, message_id: &Value) -> Res<()> {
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

pub(crate) fn complete(ctx: &mut Ctx, message_id: &Value) -> Res<()> {
    ctx.refusals = 0;
    // <brique:section id="#ack">
    ctx.call("mailbox/mailbox.ack", json!({"continuity_id": ctx.cid, "message_id": message_id, "run_id": ctx.run()}))?;
    for absorbed in ctx.absorbed.clone() {
        // the messages the chain absorbed end with it
        match ctx.call("mailbox/mailbox.ack", json!({"continuity_id": ctx.cid, "message_id": absorbed, "run_id": ctx.run()})) {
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
pub(crate) fn fail(ctx: &mut Ctx, message_id: &Value, exc: &Fault) -> Res<String> {
    ctx.refusals = 0;
    release_absorbed(ctx)?;
    trace(ctx.port, &ctx.cid, "error", json!({"event": "treatment_failed", "message_id": message_id, "error": exc.text()}))?;
    let mut released = Map::new();
    if claimed_by_me(ctx, message_id)? {
        // <brique:section id="#release">
        released = ctx.call("mailbox/mailbox.release", json!({"continuity_id": ctx.cid, "message_id": message_id, "run_id": ctx.run(), "failed": true}))?;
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

pub(crate) fn publish_idle(ctx: &Ctx) -> Res<bool> {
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
// <brique:section id="#settle">
pub(crate) fn settle(ctx: &mut Ctx) -> Res<String> {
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
