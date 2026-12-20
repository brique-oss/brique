use brique_wrapper::{json, Map, Value};
use crate::mailbox_read::obj;
use crate::continuity_delete::{clean_structure, clean_cursors};
use crate::substrate::cas::patch_matter;
use crate::substrate::errors::{refused, Res};
use crate::substrate::ids::{CONTEXT, check_continuity_id, matter_ids};
use crate::substrate::port::Port;
use crate::substrate::py;

pub const CAP: &str = "continuity.unlink";

// <brique:import name="/root/agentic/continuity/continuity.delete" signature="capacity" resolution="wrapper_internal">
// <brique:capacity name="continuity.unlink">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    if !port.called_by("/root/agentic/continuity", "continuity.delete") {
        return Err(refused("continuity.unlink requires the continuity.delete protocol", Map::new()));
    }
    let _alive = port.keepalive();
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let cid = cid.as_str();
    let ids = matter_ids(cid)?;
    let cascade = py::truthy(params.get("cascade"));
    let children = py::list(params.get("children"));
    let parent_id = params["parent_id"].clone();
    let mut detached = Vec::new();
    let mut deleted_children = Vec::new();
    // --- #children -------------------------------------------------------------------
    // <brique:section id="#children">
    for child in &children {
        let child_id = py::str_of(child);
        if cascade {
            // <brique:section id="#cascade">
            let result = port.call(&format!("{CONTEXT}/continuity/continuity.delete"), &json!({"continuity_id": child, "cascade": true}))?;
            deleted_children.push(child.clone());
            deleted_children.extend(py::list(result.get("deleted_children")));
        } else {
            // <brique:section id="#detach">
            let child_matter = matter_ids(&child_id)?.continuity;
            if !port.matter_exists(&child_matter, None)? {
                continue;
            }
            patch_matter(port, &child_matter, Some(&child_id), None, &mut |f: &Value| {
                // <brique:section id="#derive_child_content">
                Ok(if f.get("parent_id").and_then(Value::as_str) == Some(cid) { vec![json!({"op": "delete", "path": ["parent_id"]})] } else { vec![] })
            })?;
            detached.push(child.clone());
        }
    }
    // --- #clean_relations --------------------------------------------------------------
    // <brique:section id="#clean_relations">
    // <brique:section id="#parent">
    if py::truthy(Some(&parent_id)) {
        let parent = py::str_of(&parent_id);
        let parent_matter = matter_ids(&parent)?.continuity;
        if port.matter_exists(&parent_matter, None)? {
            patch_matter(port, &parent_matter, Some(&parent), None, &mut |f: &Value| {
                // <brique:section id="#derive_parent_content">
                Ok(if py::list(f.get("children")).contains(&json!(cid)) {
                    vec![json!({"op": "remove", "path": ["children"], "value": cid})]
                } else {
                    vec![]
                })
            })?;
        }
    }
    // <brique:section id="#structures">
    clean_structure(port, &ids)?;
    clean_cursors(port, cid)?;
    Ok(obj(json!({"detached_children": detached, "deleted_children": deleted_children})))
}
// </brique:capacity>
