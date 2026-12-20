/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::collections::{BTreeSet, HashMap};
use std::sync::{Arc, Condvar, Mutex};

/// The lock of one key of a critical section. Waits are served in arrival order (FIFO, as in every runtime, Wrapper.md
/// §14.1.4): each one takes a ticket, and the lock goes to the next ticket when it is released, so a newcomer never passes a
/// section that was already waiting.
#[derive(Default)]
struct KeyLock {
    /// (next ticket to give, ticket served)
    tickets: Mutex<(u64, u64)>,
    released: Condvar,
}

impl KeyLock {
    /// Takes a ticket; true when it is served at once (the key was free and nobody waited).
    fn ticket(&self) -> (u64, bool) {
        let mut tickets = self.tickets.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
        let mine = tickets.0;
        tickets.0 += 1;
        (mine, mine == tickets.1)
    }

    fn wait_for(&self, mine: u64) {
        let mut tickets = self.tickets.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
        while tickets.1 != mine {
            tickets = self.released.wait(tickets).unwrap_or_else(|poisoned| poisoned.into_inner());
        }
    }

    fn release(&self) {
        self.tickets.lock().unwrap_or_else(|poisoned| poisoned.into_inner()).1 += 1;
        self.released.notify_all();
    }
}

/// Process-local locks for short critical sections on named resources.
#[derive(Clone, Default)]
pub struct KeyedLocks {
    entries: Arc<Mutex<HashMap<String, (Arc<KeyLock>, usize)>>>,
}

impl KeyedLocks {
    /// Acquire distinct keys in sorted order. The guard returned by `yielding` lives
    /// for the duration of a blocked acquisition, letting a wrapper return its slot.
    pub fn critical<G>(&self, keys: &[&str], yielding: impl Fn() -> G) -> CriticalSection {
        let ordered: BTreeSet<_> = keys.iter().copied().collect();
        let mut section = CriticalSection { table: self.clone(), held: Vec::with_capacity(ordered.len()) };
        for key in ordered {
            let lock = {
                let mut entries = self.entries.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
                let entry = entries.entry(key.into()).or_insert_with(|| (Arc::new(KeyLock::default()), 0));
                entry.1 += 1;
                entry.0.clone()
            };
            let (mine, served) = lock.ticket();
            if !served {
                let _resume = yielding();
                lock.wait_for(mine);
            }
            section.held.push((key.into(), lock));
        }
        section
    }

    pub(crate) fn len(&self) -> usize {
        self.entries.lock().unwrap_or_else(|poisoned| poisoned.into_inner()).len()
    }
}

/// The locks of a critical section, released in reverse order when it is dropped.
#[must_use = "the locks are released when the section is dropped"]
pub struct CriticalSection {
    table: KeyedLocks,
    held: Vec<(String, Arc<KeyLock>)>,
}

impl Drop for CriticalSection {
    fn drop(&mut self) {
        while let Some((key, lock)) = self.held.pop() {
            lock.release();
            let mut entries = self.table.entries.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
            if let Some(entry) = entries.get_mut(&key) {
                entry.1 -= 1;
                if entry.1 == 0 {
                    entries.remove(&key);
                }
            }
        }
    }
}
