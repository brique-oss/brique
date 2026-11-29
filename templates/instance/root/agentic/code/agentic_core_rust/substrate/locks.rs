/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Critical-section locks keyed by continuity_id (substrate/locks.py, KeyedLocks of the wrapper library): a local optimization that
//! reduces revision conflicts inside one wrapper process; expected_revision on every write stays the guarantee. The keys of one block
//! are taken in sorted order. A lock is held only around "read, recompute, guarded write", never across an inference, a call or a wait.

use std::any::Any;
use std::collections::{BTreeSet, HashMap};
use std::sync::{Condvar, Mutex};

struct Table {
    /// key -> (taken, number of blocks that hold it or wait for it)
    entries: HashMap<String, (bool, usize)>,
}

static TABLE: Mutex<Option<Table>> = Mutex::new(None);
static FREED: Condvar = Condvar::new();

fn with_table<T>(f: impl FnOnce(&mut Table) -> T) -> T {
    let mut guard = TABLE.lock().unwrap_or_else(|e| e.into_inner());
    f(guard.get_or_insert_with(|| Table { entries: HashMap::new() }))
}

pub struct Critical {
    keys: Vec<String>,
}

impl Drop for Critical {
    fn drop(&mut self) {
        with_table(|table| {
            for key in self.keys.iter().rev() {
                if let Some(entry) = table.entries.get_mut(key) {
                    entry.0 = false;
                    entry.1 = entry.1.saturating_sub(1);
                    if entry.1 == 0 {
                        table.entries.remove(key);
                    }
                }
            }
        });
        FREED.notify_all();
    }
}

/// Take the locks of these keys. `yielding` (the port's): given, a wait for a lock that is taken does not hold the execution slot.
pub fn critical(keys: &[&str], yielding: Option<&dyn Fn() -> Box<dyn Any>>) -> Critical {
    let ordered: BTreeSet<String> = keys.iter().map(|k| k.to_string()).collect();
    let mut held = Critical { keys: Vec::new() };
    for key in ordered {
        let mut guard = TABLE.lock().unwrap_or_else(|e| e.into_inner());
        let table = guard.get_or_insert_with(|| Table { entries: HashMap::new() });
        let entry = table.entries.entry(key.clone()).or_insert((false, 0));
        entry.1 += 1;
        if entry.0 {
            let slot = yielding.map(|y| y());
            loop {
                guard = FREED.wait(guard).unwrap_or_else(|e| e.into_inner());
                let table = guard.get_or_insert_with(|| Table { entries: HashMap::new() });
                let entry = table.entries.entry(key.clone()).or_insert((false, 1));
                if !entry.0 {
                    entry.0 = true;
                    break;
                }
            }
            drop(guard);
            drop(slot);
        } else {
            entry.0 = true;
            drop(guard);
        }
        held.keys.push(key);
    }
    held
}

/// The keys that hold or wait for a lock: empty when nothing leaks.
pub fn in_use() -> Vec<String> {
    with_table(|table| table.entries.keys().cloned().collect())
}
