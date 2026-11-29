/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The optimistic-concurrency loop (substrate/cas.py): read, recompute, write guarded by expected_revision, again after a short random
//! pause when another writer got there first (BRIQUE_CAS_ATTEMPTS, BRIQUE_CAS_PAUSE_BASE_MS, BRIQUE_CAS_PAUSE_CAP_MS, the settings of
//! the wrapper runtime).

use brique_wrapper::{json, Value};

use super::errors::{concurrency, Res};
use super::locks::critical;
use super::patch::apply_operations;
use super::port::Port;
use super::schemas::validate_state;

fn attempts_setting() -> i64 {
    brique_wrapper::declare_setting("BRIQUE_CAS_ATTEMPTS", 12, 1, "attempts of a guarded write that lost a race").max(1)
}

fn pause(attempt: i64) {
    let base = brique_wrapper::declare_setting("BRIQUE_CAS_PAUSE_BASE_MS", 2, 0, "first bound of the pause after a lost race");
    let cap = brique_wrapper::declare_setting("BRIQUE_CAS_PAUSE_CAP_MS", 50, 0, "largest bound of the pause after a lost race");
    let bound = cap.min(base.saturating_mul(1i64 << attempt.min(30))) as f64;
    let random = f64::from(super::ids::random_pause_fraction());
    super::event::sleep(random * bound / 1000.0);
}

/// Run `step` again when another writer got there first (RevisionMismatch); ConcurrencyError when the attempts are used up.
pub fn guarded<T>(attempts: Option<i64>, key: &str, ident: &str, mut step: impl FnMut() -> Res<T>) -> Res<T> {
    let attempts = attempts.map_or_else(attempts_setting, |a| a.max(1));
    for attempt in 0..attempts {
        match step() {
            Err(fault) if fault.is("RevisionMismatch") => pause(attempt),
            other => return other,
        }
    }
    let mut details = brique_wrapper::Map::new();
    details.insert(key.into(), json!(ident));
    details.insert("attempts".into(), json!(attempts));
    Err(concurrency(format!("revision conflicts on {ident} exhausted {attempts} attempts"), details))
}

/// compute(content) -> (new content | None, result); None as new content means "nothing to write".
pub type Compute<'a, T> = dyn FnMut(Value) -> Res<(Option<Value>, T)> + 'a;

/// Read, recompute, write guarded by expected_revision; bounded retry on conflict. With a continuity_id the whole loop runs inside the
/// short critical-section lock of that continuity. `schema` validates what is written.
pub fn update_matter<T>(
    port: &dyn Port,
    matter_id: &str,
    continuity_id: Option<&str>,
    schema: Option<&str>,
    attempts: Option<i64>,
    compute: &mut Compute<'_, T>,
) -> Res<T> {
    let mut step = || -> Res<T> {
        let view = port.matter_read(matter_id, None)?;
        let (new_content, result) = compute(view.content.clone())?;
        let Some(new_content) = new_content else { return Ok(result) };
        if let Some(schema) = schema {
            validate_state(schema, &new_content)?;
        }
        port.matter_write(matter_id, &new_content, Some(view.revision))?;
        Ok(result)
    };
    match continuity_id {
        None => guarded(attempts, "matter_id", matter_id, step),
        Some(cid) => {
            let yielding = || port.yielding();
            let _lock = critical(&[cid], Some(&yielding));
            guarded(attempts, "matter_id", matter_id, &mut step)
        }
    }
}

/// update_matter in its usual form: in the lock of the continuity, validated against the schema of its kind.
pub fn update<T>(
    port: &dyn Port,
    matter_id: &str,
    continuity_id: &str,
    schema: &str,
    mut compute: impl FnMut(Value) -> Res<(Option<Value>, T)>,
) -> Res<T> {
    update_matter(port, matter_id, Some(continuity_id), Some(schema), None, &mut compute)
}

/// ops(content) -> the semantic operations, or none when nothing must change.
pub type Ops<'a> = dyn FnMut(&Value) -> Res<Vec<Value>> + 'a;

/// Read the Matter, derive semantic operations from what was read, apply them and commit the whole content with one guarded write.
/// On a conflict the target is re-read and the operations recomputed. True when a write was made.
pub fn patch_matter(port: &dyn Port, matter_id: &str, continuity_id: Option<&str>, attempts: Option<i64>, ops: &mut Ops<'_>) -> Res<bool> {
    let mut step = || -> Res<bool> {
        let view = port.matter_read(matter_id, None)?;
        let operations = ops(&view.content)?;
        if operations.is_empty() {
            return Ok(false);
        }
        port.matter_write(matter_id, &apply_operations(&view.content, &operations)?, Some(view.revision))?;
        Ok(true)
    };
    match continuity_id {
        None => guarded(attempts, "matter_id", matter_id, step),
        Some(cid) => {
            let yielding = || port.yielding();
            let _lock = critical(&[cid], Some(&yielding));
            guarded(attempts, "matter_id", matter_id, &mut step)
        }
    }
}

/// The same protocol for a Structure. The writers of this wrapper take turns under a short lock that gives the execution slot back
/// while it waits; expected_revision stays the guarantee against a writer from outside.
pub fn patch_structure(port: &dyn Port, structure_id: &str, attempts: Option<i64>, ops: &mut Ops<'_>) -> Res<bool> {
    let step = || -> Res<bool> {
        let view = port.structure_read(structure_id)?;
        let operations = ops(&view.functional)?;
        if operations.is_empty() {
            return Ok(false);
        }
        port.structure_patch(structure_id, &json!({"operations": operations}), view.revision)?;
        Ok(true)
    };
    let key = format!("structure:{structure_id}");
    let yielding = || port.yielding();
    let _lock = critical(&[key.as_str()], Some(&yielding));
    guarded(attempts, "structure_id", structure_id, step)
}
