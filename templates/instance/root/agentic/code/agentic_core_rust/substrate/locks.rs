/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Continuities share this table of process-local locks. Writes still use revision guards.

use std::any::Any;
use std::sync::OnceLock;

use brique_wrapper::{CriticalSection, KeyedLocks};

static TABLE: OnceLock<KeyedLocks> = OnceLock::new();

pub fn critical(keys: &[&str], yielding: Option<&dyn Fn() -> Box<dyn Any>>) -> CriticalSection {
    TABLE.get_or_init(KeyedLocks::default).critical(keys, || yielding.map(|release_slot| release_slot()))
}
