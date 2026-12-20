/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The waits for a key are served in arrival order (FIFO, Wrapper.md §14.1.4, vector V10): a section that waits for a held key
//! gets it before the holder, which lets it go and asks for it again at once. A section signals that it waits through the
//! `yielding` hook, called just before it blocks; the race is run many times, since a lock without order loses it only now and
//! then.

use std::sync::mpsc::channel;
use std::sync::{Arc, Mutex};

use crate::KeyedLocks;

#[test]
fn a_waiting_section_gets_the_key_before_the_holder_asks_again() {
    let locks = KeyedLocks::default();
    for round in 0..200 {
        let order = Arc::new(Mutex::new(Vec::<&str>::new()));
        let held = locks.critical(&["k"], || ());
        let (waits, waiting) = channel::<()>();
        let waiter = {
            let (locks, order) = (locks.clone(), order.clone());
            std::thread::spawn(move || {
                let _section = locks.critical(&["k"], || waits.send(()).unwrap());
                order.lock().unwrap().push("waiter");
            })
        };
        waiting.recv().unwrap();
        drop(held);
        {
            let _again = locks.critical(&["k"], || ());
            order.lock().unwrap().push("holder again");
        }
        waiter.join().unwrap();
        assert_eq!(*order.lock().unwrap(), ["waiter", "holder again"], "round {round}");
    }
    assert_eq!(locks.len(), 0, "no lock is left once every section is over");
}

#[test]
fn three_waits_are_served_in_arrival_order() {
    let locks = KeyedLocks::default();
    let order = Arc::new(Mutex::new(Vec::<String>::new()));
    let held = locks.critical(&["k"], || ());
    let mut waiters = Vec::new();
    for name in ["w1", "w2", "w3"] {
        let (waits, waiting) = channel::<()>();
        let (locks, order) = (locks.clone(), order.clone());
        waiters.push(std::thread::spawn(move || {
            let _section = locks.critical(&["k"], || waits.send(()).unwrap());
            order.lock().unwrap().push(name.to_string());
        }));
        waiting.recv().unwrap(); // each one waits before the next arrives
    }
    drop(held);
    for waiter in waiters {
        waiter.join().unwrap();
    }
    assert_eq!(*order.lock().unwrap(), ["w1", "w2", "w3"]);
}
