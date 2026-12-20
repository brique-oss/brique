use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::mailbox_send::{accepted, matching_group, consume};
use crate::substrate::cas::{update, update_matter};
use crate::substrate::continuity_store::{self, lock};
use crate::substrate::controls::{apply_when_not_running, parse_control, APPLIED, DELETED};
use crate::substrate::errors::{invalid, refused, Fault, Res};
use crate::substrate::ids::{check_continuity_id, matter_ids, MatterIds};
use crate::substrate::locks::critical;
use crate::substrate::port::Port;
use crate::substrate::states::{entries, entries_mut, find_entry, find_entry_index};
use crate::substrate::{liveness, py};

pub const CAP: &str = "mailbox.route";

// <brique:import name="/root/agentic/mailbox/mailbox.wake" signature="capacity" resolution="wrapper_internal">
// <brique:capacity name="mailbox.route">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let mid = params["message_id"].as_str().filter(|id| !id.is_empty()).ok_or_else(|| invalid("message_id is required", Map::new()))?;
    let ids = matter_ids(&cid)?;
    let journal = continuity_store::get(port, &cid)?;
    // <brique:section id="#resolve_message">
    let message = accepted(&lock(&journal), mid)?;
    let mailbox = port.matter_read(&ids.mailbox, None)?.content;
    let entries = entries(&mailbox)?;
    let entry = find_entry(&entries, mid);
    let (Some(message), Some(entry)) = (message, entry) else {
        return Err(refused("routing requires a durable message and an active mailbox entry", crate::details! {"message_id": mid}));
    };
    let priority = py::str_of(&entry["priority"]);
    if !matches!(priority.as_str(), "expected" | "control" | "normal") || ((priority == "control") != (message["kind"] == "control")) {
        return Err(invalid("stored mailbox priority contradicts the message", Map::new()));
    }
    route(port, &cid, &ids, &message, &priority)
}
// </brique:capacity>

fn route(port: &dyn Port, cid: &str, ids: &MatterIds, message: &Value, priority: &str) -> Res<Map<String, Value>> {
    let mut out = obj(json!({"continuity_id": cid, "message_id": message["id"], "seq": message["seq"], "priority": priority,
        "status": "pending", "claimed_by": null, "wait_group_id": null, "wake": false, "redirected_to": null}));
    if priority == "expected" {
        // <brique:section id="#expected">
        route_expected(port, cid, ids, message, &mut out)?;
    } else if priority == "control" {
        // <brique:section id="#control">
        route_control(port, cid, ids, message, &mut out)?;
    }
    let normal = out["priority"] == "normal";
    if normal && message["kind"] == "capacity_response" && is_late_member(port, cid, message)? {
        consume(port, cid, ids, &py::str_of(&message["id"]))?;
        out.insert("status".into(), json!("consumed"));
        return Ok(out);
    }
    // A control that could not be applied now stays pending: if its run is dead nobody would reach its safe point, so the
    // continuity is woken to be taken over. A live run is only told.
    let control_waits = out["priority"] == "control" && matches!(out["status"].as_str(), Some("consumed" | "pending"));
    if normal || control_waits {
        // <brique:section id="#activate_if_needed">
        let woke = port.call("/root/agentic/mailbox/mailbox.wake", &json!({"continuity_id": cid}))?["wake"].clone();
        out.insert("wake".into(), json!(woke));
    }
    Ok(out)
}

/// A Response of an intention that a wait group expected, arriving after that group is no longer active.
fn is_late_member(port: &dyn Port, cid: &str, message: &Value) -> Res<bool> {
    let intention_id = py::obj(message.get("correlation")).get("intention_id").cloned();
    let Some(intention_id) = intention_id.filter(|i| py::truthy(Some(i))) else { return Ok(false) };
    let journal = continuity_store::get(port, cid)?;
    let found = lock(&journal).expected_refs.contains(&py::str_of(&intention_id));
    Ok(found)
}

fn outcome(message: &Value) -> String {
    let content = message.get("content");
    if message["kind"] == "capacity_response" {
        if let Some(Value::Object(response)) = content.and_then(|c| c.get("response")) {
            if response.get("status").and_then(Value::as_str) == Some("error") {
                return "error".into();
            }
        }
    }
    match content.and_then(|c| c.get("outcome")).and_then(Value::as_str) {
        Some(o @ ("success" | "error")) => o.into(),
        _ => "success".into(),
    }
}

fn satisfied(group: &Value) -> bool {
    let (expected, received) = (py::list(group.get("expected")), py::list(group.get("received")));
    match group.get("condition").and_then(Value::as_str) {
        Some("all") => received.len() >= expected.len(),
        Some("any") => !received.is_empty(),
        Some("first_success") => {
            received.iter().any(|r| r.get("outcome").and_then(Value::as_str) == Some("success")) || received.len() >= expected.len()
        }
        Some("n_of_m") => received.len() as i64 >= group.get("n").and_then(py::int_of).unwrap_or(0),
        _ => false,
    }
}

/// #claim_entry + #capture + #evaluate_wait. Falls back to normal when the wait group is gone.
fn route_expected(port: &dyn Port, cid: &str, ids: &MatterIds, message: &Value, out: &mut Map<String, Value>) -> Res<()> {
    let mid = py::str_of(&message["id"]);
    let mailbox = port.matter_read(&ids.mailbox, None)?.content;
    if let Some(existing) = find_entry(&entries(&mailbox)?, &mid) {
        if existing.get("status").and_then(Value::as_str) == Some("claimed") {
            // routed already (the classification is fixed at first acceptance): a retry reports it, changes nothing
            out.insert("status".into(), json!("claimed"));
            out.insert("claimed_by".into(), existing.get("claimed_by").cloned().unwrap_or(Value::Null));
            return Ok(());
        }
    }
    let result = {
        let yielding = || port.yielding();
        let _lock = critical(&[cid], Some(&yielding));
        // <brique:section id="#capture">
        let mut capture = |mut f: Value| -> Res<(Option<Value>, Value)> {
            let group = matching_group(&f, message)?;
            for g in py::list(f.get("active_wait_groups")) {
                for r in py::list(g.get("received")) {
                    if r.get("message_id").and_then(Value::as_str) == Some(mid.as_str()) {
                        return Ok((None, json!({"outcome": "captured", "group_id": g["id"], "run_id": f.get("run_id"),
                            "satisfied": g.get("status").and_then(Value::as_str) == Some("satisfied")})));
                    }
                }
            }
            let Some(index) = group else { return Ok((None, json!({"outcome": "nomatch"}))) };
            let correlation = py::obj(message.get("correlation"));
            let run_id = f.get("run_id").cloned().unwrap_or(Value::Null);
            let status = py::str_of(f.get("status").ok_or_else(|| Fault::other("KeyError", "'status'"))?);
            let groups = f.get_mut("active_wait_groups").and_then(Value::as_array_mut).ok_or_else(|| Fault::other("KeyError", "'active_wait_groups'"))?;
            let group = &mut groups[index];
            let received: Vec<Value> = py::list(group.get("received")).iter().map(|r| r.get("expected_ref").cloned().unwrap_or(Value::Null)).collect();
            let item = py::list(group.get("expected"))
                .into_iter()
                .find(|i| {
                    !received.contains(i.get("ref").unwrap_or(&Value::Null))
                        && py::truthy(i.get("correlation"))
                        && py::obj(i.get("correlation")).iter().all(|(k, v)| correlation.get(k).unwrap_or(&Value::Null) == v)
                })
                .ok_or_else(|| Fault::other("StopIteration", ""))?;
            let entry = json!({"expected_ref": item["ref"], "message_id": mid, "outcome": outcome(message)});
            match group.get_mut("received").and_then(Value::as_array_mut) {
                Some(list) => list.push(entry),
                None => group["received"] = json!([entry]),
            }
            // <brique:section id="#evaluate_wait">
            let now_satisfied = satisfied(group);
            if now_satisfied {
                group["status"] = json!("satisfied");
            }
            let group_id = group["id"].clone();
            let group_satisfied = group.get("status").and_then(Value::as_str) == Some("satisfied");
            if now_satisfied && status == "waiting" {
                f["status"] = json!("running");
            }
            Ok((Some(f), json!({"outcome": "captured", "group_id": group_id, "run_id": run_id, "satisfied": group_satisfied})))
        };
        let result = update_matter(port, &ids.runtime, None, Some("runtime"), None, &mut capture)?;
        if result["outcome"] == "nomatch" {
            update_matter(port, &ids.mailbox, None, Some("mailbox"), None, &mut |mut f: Value| {
                let list = entries_mut(&mut f)?;
                let Some(i) = find_entry_index(list, &mid) else { return Ok((None, ())) };
                let e = &mut list[i];
                if e.get("status").and_then(Value::as_str) != Some("pending") || e.get("priority").and_then(Value::as_str) == Some("normal") {
                    return Ok((None, ()));
                }
                e["priority"] = json!("normal");
                Ok((Some(f), ()))
            })?;
            out.insert("priority".into(), json!("normal"));
            return Ok(());
        }
        let run_id = result["run_id"].clone();
        // <brique:section id="#claim_entry">
        update_matter(port, &ids.mailbox, None, Some("mailbox"), None, &mut |mut f: Value| {
            let list = entries_mut(&mut f)?;
            let Some(i) = find_entry_index(list, &mid) else { return Ok((None, ())) };
            let e = &mut list[i];
            if e.get("status").and_then(Value::as_str) == Some("claimed") && e.get("claimed_by") == Some(&run_id) {
                return Ok((None, ()));
            }
            e["status"] = json!("claimed");
            e["claimed_by"] = run_id.clone();
            Ok((Some(f), ()))
        })?;
        result
    };
    out.insert("status".into(), json!("claimed"));
    out.insert("claimed_by".into(), result["run_id"].clone());
    out.insert("wait_group_id".into(), result["group_id"].clone());
    if result["satisfied"] == Value::Bool(true) {
        liveness::notify(cid);
        let woke = port.call("/root/agentic/mailbox/mailbox.wake", &json!({"continuity_id": cid, "expected_run_id": result["run_id"]}))?["wake"].clone();
        out.insert("wake".into(), json!(woke));
    }
    Ok(())
}

fn route_control(port: &dyn Port, cid: &str, ids: &MatterIds, message: &Value, out: &mut Map<String, Value>) -> Res<()> {
    let (action, content) = parse_control(message.get("content"))?;
    let rt = port.matter_read(&ids.runtime, None)?.content;
    let status = py::str_of(rt.get("status").ok_or_else(|| Fault::other("KeyError", "'status'"))?);
    // <brique:section id="#state_control">
    // <brique:section id="#resume">
    // <brique:section id="#delete">
    let verdict = apply_when_not_running(port, cid, ids, &action, &content, &status)?;
    if verdict == DELETED {
        out.insert("status".into(), json!("deleted"));
        return Ok(());
    }
    if verdict == APPLIED {
        let mid = py::str_of(&message["id"]);
        // <brique:section id="#consume_applied_control">
        update(port, &ids.mailbox, cid, "mailbox", |mut f| {
            let list = entries_mut(&mut f)?;
            let Some(i) = find_entry_index(list, &mid) else { return Ok((None, ())) };
            if list[i].get("status").and_then(Value::as_str) != Some("pending") {
                return Ok((None, ()));
            }
            list.retain(|x| x.get("message_id").and_then(Value::as_str) != Some(mid.as_str()));
            Ok((Some(f), ()))
        })?;
        out.insert("status".into(), json!("consumed"));
        return Ok(());
    }
    // deferred: stays pending; a live waiting run is told that a control is waiting for its safe point
    liveness::notify(cid);
    Ok(())
}
