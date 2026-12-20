use brique_wrapper::{json, Map, Value};
use crate::mailbox_read::obj;
use crate::substrate::continuity_store;
use crate::substrate::controls::{apply_at_safe_point, parse_control, DELETED};
use crate::substrate::errors::{refused, Fault, Res};
use crate::substrate::ids::{check_continuity_id, matter_ids, MatterIds};
use crate::substrate::port::Port;
use crate::substrate::py;

pub const CAP: &str = "control.drain";

// <brique:import name="/root/agentic/mailbox/mailbox.read" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/mailbox/mailbox.ack" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/continuity/continuity.delete" signature="capacity" resolution="wrapper_internal">
// <brique:capacity name="control.drain">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    if !port.called_by("/root/agentic/runtime", "pilot.activate") && !port.called_by("/root/agentic/runtime", "pilot.run") {
        return Err(refused("control.drain requires the active pilot protocol", Map::new()));
    }
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let ids = matter_ids(&cid)?;
    let run_id = params["run_id"].as_str().filter(|r| !r.is_empty()).ok_or_else(|| refused("the run no longer owns the continuity", Map::new()))?;
    let state = port.matter_read(&ids.runtime, None)?.content;
    if state["run_id"].as_str() != Some(run_id) {
        return Err(refused("the run no longer owns the continuity", Map::new()));
    }
    let _alive = port.keepalive();
    Ok(obj(json!({"status": drain(port, &cid, &ids, run_id)?})))
}
// </brique:capacity>

/// Claim, apply and acknowledge pending controls one at a time, in seq order, until none remains.
fn drain(port: &dyn Port, cid: &str, ids: &MatterIds, run_id: &str) -> Res<String> {
    let mut applied = false;
    loop {
        // <brique:section id="#read_control">
        let got = port.call("/root/agentic/mailbox/mailbox.read", &json!({"continuity_id": cid, "run_id": run_id, "priority": "control"}))?;
        let message_id = got.get("message_id").cloned().unwrap_or(Value::Null);
        if message_id.is_null() {
            return Ok(if applied { "changed" } else { "none" }.into());
        }
        // <brique:section id="#load_control">
        let message = {
            let journal = continuity_store::get(port, cid)?;
            let m = continuity_store::lock(&journal).message(&py::str_of(&message_id));
            m.ok_or_else(|| Fault::other("TypeError", "'NoneType' object is not subscriptable"))?
        };
        let (action, content) = parse_control(message.get("content"))?;
        // <brique:section id="#apply_control">
        // <brique:section id="#suspend">
        // <brique:section id="#resume">
        // <brique:section id="#set_intention">
        // <brique:section id="#set_pilot">
        // <brique:section id="#delete">
        let verdict = apply_at_safe_point(port, cid, ids, run_id, &action, &content)?;
        // <brique:section id="#acknowledge_unless_deleted">
        if verdict == DELETED {
            // <brique:section id="#terminal_delete">
            return Ok("deleted".into()); // terminal: the mailbox disappeared with the continuity, no ack
        }
        // <brique:section id="#ack_control">
        port.call("/root/agentic/mailbox/mailbox.ack", &json!({"continuity_id": cid, "message_id": message_id, "run_id": run_id}))?;
        applied = true;
        if action == "suspend" {
            return Ok("suspended".into());
        }
    }
}
