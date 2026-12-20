/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use brique_wrapper::{HandlerResult, Params};
use serde_json::Value;
use crate::model_configuration::{select, Snapshot};

// <brique:capacity name="infer.resolve">
// <brique:section id="#root">
pub fn infer_resolve(params: &Params, snapshot: &Snapshot) -> HandlerResult {
    Ok(Value::Object(select(params, snapshot)?))
}
// </brique:capacity>
