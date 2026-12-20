use brique_wrapper::{json, Map, Value};
use crate::mailbox_read::obj;
use crate::substrate::errors::{refused, Res};
use crate::substrate::ids::{check_continuity_id, matter_ids, MatterIds};
use crate::substrate::locks::critical;
use crate::substrate::port::Port;
use crate::substrate::{continuity_store, inference_window};

pub const CAP: &str = "continuity.remove_owned";

// <brique:capacity name="continuity.remove_owned">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    if !port.called_by("/root/agentic/continuity", "continuity.delete") {
        return Err(refused("continuity.remove_owned requires the continuity.delete protocol", Map::new()));
    }
    let cid = check_continuity_id(params.get("continuity_id"))?;
    delete_owned(port, &cid, &matter_ids(&cid)?)?;
    Ok(obj(json!({"continuity_id": cid})))
}
// </brique:capacity>

fn delete_owned(port: &dyn Port, cid: &str, ids: &MatterIds) -> Res<()> {
    // runtime first: pilot.activate and mailbox.send fail on a missing runtime, so no new run can start
    let yielding = || port.yielding();
    let _lock = critical(&[cid], Some(&yielding));
    // <brique:section id="#delete_runtime">
    // <brique:section id="#delete_mailbox">
    // <brique:section id="#delete_journal">
    // <brique:section id="#delete_continuity">
    for matter_id in [&ids.runtime, &ids.mailbox, &ids.journal, &ids.continuity] {
        if port.matter_exists(matter_id, None)? {
            match port.matter_delete(matter_id) {
                Err(fault) if fault.is("NotFound") => {}
                other => other?,
            }
        }
    }
    continuity_store::forget(cid); // the in-memory continuity goes with its Matters
    inference_window::clear(cid); // a reservation never outlives the continuity
    Ok(())
}
