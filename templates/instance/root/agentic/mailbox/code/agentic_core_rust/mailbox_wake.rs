use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::errors::Res;
use crate::substrate::ids::{check_continuity_id, matter_ids, MatterIds, CONTEXT};
use crate::substrate::journal::trace;
use crate::substrate::port::{wake_attempts, Port};
use crate::substrate::states::entries;
use crate::substrate::{liveness, py};

pub const CAP: &str = "mailbox.wake";

// <brique:import name="/root/agentic/runtime/pilot.activate" signature="capacity" resolution="wrapper_internal">
// <brique:capacity name="mailbox.wake">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let ids = matter_ids(&cid)?;
    if let Some(expected) = params.get("expected_run_id") {
        let state = port.matter_read(&ids.runtime, None)?.content;
        let same_owner = state.get("run_id").unwrap_or(&Value::Null) == expected;
        let working = matches!(state["status"].as_str(), Some("running" | "waiting"));
        return Ok(obj(json!({"wake": same_owner && working && wake_orphan(port, &cid, expected.as_str())?})));
    }
    Ok(obj(json!({"wake": wake_if_needed(port, &cid, &ids)?})))
}
// </brique:capacity>

fn work_waits(state: &Value, mailbox: &Value) -> bool {
    py::list(mailbox.get("entries")).iter().any(|e| e.get("status").and_then(Value::as_str) == Some("pending"))
        || py::truthy(state.get("current_message_id"))
        || py::truthy(state.get("active_wait_groups"))
}

fn wake_if_needed(port: &dyn Port, cid: &str, ids: &MatterIds) -> Res<bool> {
    let rt = port.matter_read(&ids.runtime, None)?.content;
    match rt.get("status").and_then(Value::as_str) {
        // <brique:section id="#activate_if_idle">
        Some("idle") => {
            let mbx = port.matter_read(&ids.mailbox, None)?.content;
            // pending work, or the interrupted chain of a suspended run that is now resumable
            if entries(&mbx)?.iter().any(|e| e.get("status").and_then(Value::as_str) == Some("pending"))
                || py::truthy(rt.get("current_message_id"))
                || py::truthy(rt.get("active_wait_groups"))
            {
                wake(port, cid)?;
                return Ok(true);
            }
            Ok(false)
        }
        Some("running" | "waiting") => {
            liveness::notify(cid);
            wake_orphan(port, cid, rt.get("run_id").and_then(Value::as_str))
        }
        _ => Ok(false), // suspended: no automatic wake
    }
}

/// Ask for the activation without waiting for the run, and make a terminal wake failure visible when work still needs that wake.
pub fn wake(port: &dyn Port, cid: &str) -> Res<()> {
    let own = port.own();
    let continuity = cid.to_string();
    let failed = move |error: Value| {
        // A timeout or a broken connection has an unknown outcome: re-read the durable state before saying that work was not woken.
        let report = || -> Res<()> {
            let ids = matter_ids(&continuity)?;
            let views = own.matter_read_many(&[ids.runtime.clone(), ids.mailbox.clone()])?;
            let state = &views[0].content;
            if !(state.get("status").and_then(Value::as_str) == Some("idle") && work_waits(state, &views[1].content)) {
                return Ok(());
            }
            let details = py::obj(error.get("details"));
            let reason = py::str_of(details.get("reason").unwrap_or(&json!("wake_failed")));
            let event = if reason == "busy" || reason == "loop busy" { "wake_refused" } else { "wake_failed" };
            let mut content = obj(json!({"event": event, "reason": reason}));
            if event == "wake_refused" {
                content.insert("attempts".into(), json!(wake_attempts()));
            }
            if py::truthy(details.get("outcome")) {
                content.insert("outcome".into(), details["outcome"].clone());
            }
            trace(own.as_ref(), &continuity, "error", Value::Object(content))?;
            Ok(())
        };
        let _ = report();
    };
    port.wake(&format!("{CONTEXT}/runtime/pilot.activate"), &json!({"continuity_id": cid, "wake": true}), Some(Box::new(failed)))
}

/// A running/waiting runtime whose run is not alive in this process is an orphan: recover it.
fn wake_orphan(port: &dyn Port, cid: &str, run_id: Option<&str>) -> Res<bool> {
    if liveness::is_alive(port, cid, run_id) {
        return Ok(false);
    }
    wake(port, cid)?;
    Ok(true)
}
