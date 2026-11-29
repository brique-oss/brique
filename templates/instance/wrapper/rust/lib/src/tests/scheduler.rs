/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::mpsc::channel;
use std::sync::{Arc, Barrier, Mutex};
use std::time::Duration;

use crate::Scheduler;

#[test]
fn limits_must_be_positive() {
    assert!(Scheduler::new(0, 1).is_err());
    assert!(Scheduler::new(1, 0).is_err());
}

#[test]
fn a_full_queue_refuses_before_running() {
    let scheduler = Scheduler::new(1, 1).unwrap();
    let (release, gate) = channel::<()>();
    let gate = Arc::new(Mutex::new(gate));
    let ran = Arc::new(AtomicUsize::new(0));
    for _ in 0..2 {
        let (gate, ran) = (gate.clone(), ran.clone());
        assert!(scheduler.submit(
            "k",
            false,
            Box::new(move |_| {
                let _ = gate.lock().unwrap().recv();
                ran.fetch_add(1, Ordering::SeqCst);
            })
        ));
    }
    let ran_refused = ran.clone();
    assert!(!scheduler.submit(
        "k",
        false,
        Box::new(move |_| {
            ran_refused.fetch_add(100, Ordering::SeqCst);
        })
    ));
    assert_eq!(scheduler.stats().refused, 1);
    release.send(()).unwrap();
    release.send(()).unwrap();
    scheduler.close();
    assert_eq!(ran.load(Ordering::SeqCst), 2);
    assert!(!scheduler.submit("k", false, Box::new(|_| {})), "a closed scheduler accepts nothing");
}

#[test]
fn ordered_work_runs_in_arrival_order() {
    let scheduler = Scheduler::new(8, 64).unwrap();
    let order = Arc::new(Mutex::new(Vec::new()));
    for index in 0..20 {
        let order = order.clone();
        assert!(scheduler.submit(
            "matter:a",
            true,
            Box::new(move |_| {
                std::thread::sleep(Duration::from_millis((20 - index) % 3));
                order.lock().unwrap().push(index);
            })
        ));
    }
    scheduler.close();
    assert_eq!(*order.lock().unwrap(), (0..20).collect::<Vec<_>>());
    assert_eq!(scheduler.stats().ordered_chains, 0);
}

#[test]
fn parallel_work_uses_every_slot() {
    let scheduler = Scheduler::new(4, 16).unwrap();
    let barrier = Arc::new(Barrier::new(4));
    for _ in 0..4 {
        let barrier = barrier.clone();
        // would never pass the barrier if the four did not run at the same time
        assert!(scheduler.submit(
            "cap",
            false,
            Box::new(move |_| {
                barrier.wait();
            })
        ));
    }
    scheduler.close();
}

#[test]
fn a_waiting_work_gives_its_slot_back() {
    // one slot: the first work waits for the second, which needs the slot
    let scheduler = Scheduler::new(1, 4).unwrap();
    let (sender, receiver) = channel::<()>();
    let receiver = Arc::new(Mutex::new(receiver));
    let waiter = receiver.clone();
    assert!(scheduler.submit(
        "a",
        false,
        Box::new(move |lease| {
            let _resume = lease.yield_slot();
            waiter.lock().unwrap().recv_timeout(Duration::from_secs(5)).expect("the second work ran while the first waited");
        })
    ));
    std::thread::sleep(Duration::from_millis(20));
    assert!(scheduler.submit(
        "b",
        false,
        Box::new(move |_| {
            sender.send(()).unwrap();
        })
    ));
    scheduler.close();
    assert_eq!(scheduler.stats().active, 0);
}

#[test]
fn critical_sections_take_turns_without_holding_a_slot() {
    let scheduler = Scheduler::new(2, 64).unwrap();
    let inside = Arc::new(AtomicUsize::new(0));
    let total = Arc::new(AtomicUsize::new(0));
    for index in 0..12 {
        let (worker, inside, total) = (scheduler.clone(), inside.clone(), total.clone());
        // keys named in a different order must not wait for each other
        let keys: &'static [&'static str] = if index % 2 == 0 { &["x", "y"] } else { &["y", "x"] };
        assert!(scheduler.submit(
            "cap",
            false,
            Box::new(move |lease| {
                let _section = worker.critical(Some(&lease), keys);
                assert_eq!(inside.fetch_add(1, Ordering::SeqCst), 0, "two sections at once");
                std::thread::sleep(Duration::from_millis(2));
                inside.fetch_sub(1, Ordering::SeqCst);
                total.fetch_add(1, Ordering::SeqCst);
            })
        ));
    }
    scheduler.close();
    assert_eq!(total.load(Ordering::SeqCst), 12);
    assert_eq!(scheduler.stats().locks, 0);
}
