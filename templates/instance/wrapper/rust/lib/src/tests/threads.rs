/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Threads follow the work that runs, not the work accepted (Wrapper.md §14, vector V11): queued works take no thread, a thread
//! that cannot be created refuses the work (`busy`) without stopping the wrapper, and a background job runs beside the works.

use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::mpsc::channel;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use crate::Scheduler;

#[test]
fn queued_works_take_no_thread() {
    let scheduler = Scheduler::new(2, 1000).unwrap();
    let (open, gate) = channel::<()>();
    let gate = Arc::new(Mutex::new(gate));
    let ran = Arc::new(AtomicUsize::new(0));
    for _ in 0..2 {
        let (gate, ran) = (gate.clone(), ran.clone());
        assert!(scheduler.submit("busy", false, Box::new(move |_| {
            gate.lock().unwrap().recv().unwrap();
            ran.fetch_add(1, Ordering::SeqCst);
        })));
    }
    for i in 0..500 {
        let ran = ran.clone();
        assert!(scheduler.submit(&format!("k{}", i % 7), i % 2 == 0, Box::new(move |_| {
            ran.fetch_add(1, Ordering::SeqCst);
        })));
    }
    let stats = scheduler.stats();
    assert_eq!((stats.active, stats.pending), (2, 502));
    assert!(stats.threads <= 2, "{} threads for 2 running works and 500 queued", stats.threads);
    open.send(()).unwrap();
    open.send(()).unwrap();
    scheduler.close();
    assert_eq!(ran.load(Ordering::SeqCst), 502);
    assert!(scheduler.stats().threads <= 2, "idle threads are kept up to the concurrency");
}

#[test]
fn a_thread_that_cannot_be_created_refuses_the_work_and_the_wrapper_goes_on() {
    let scheduler = Scheduler::new(1, 4).unwrap();
    scheduler.refuse_threads(true);
    assert!(!scheduler.submit("a", true, Box::new(|_| panic!("a refused work never runs"))));
    let stats = scheduler.stats();
    assert_eq!((stats.refused, stats.pending, stats.ordered_chains), (1, 0, 0));
    scheduler.refuse_threads(false);
    let (done, finished) = channel::<()>();
    assert!(scheduler.submit("a", true, Box::new(move |_| done.send(()).unwrap())));
    finished.recv_timeout(Duration::from_secs(2)).expect("the next work runs");
    scheduler.close();
}

#[test]
fn a_background_job_runs_beside_the_works_without_a_slot() {
    let scheduler = Scheduler::new(1, 4).unwrap();
    let (open, gate) = channel::<()>();
    assert!(scheduler.submit("a", false, Box::new(move |_| gate.recv().unwrap())));
    let (done, finished) = channel::<()>();
    assert!(scheduler.spawn(Box::new(move || done.send(()).unwrap())).is_ok());
    finished.recv_timeout(Duration::from_secs(2)).expect("the job ran while the only slot was held");
    // the job has sent its answer, its thread may not be idle yet: wait until it is
    let deadline = std::time::Instant::now() + Duration::from_secs(2);
    while scheduler.idle_threads() != 1 {
        assert!(std::time::Instant::now() < deadline, "the thread of the job never became idle");
        std::thread::sleep(Duration::from_millis(1));
    }
    assert_eq!(scheduler.stats().active, 1);
    scheduler.refuse_threads(true);
    let (open_too, held) = channel::<()>();
    // the idle thread left by the job takes the next one; with every thread busy, a thread that cannot be created gives it back
    assert!(scheduler.spawn(Box::new(move || held.recv().unwrap())).is_ok());
    assert!(scheduler.spawn(Box::new(|| ())).is_err());
    open_too.send(()).unwrap();
    open.send(()).unwrap();
    scheduler.close();
}
