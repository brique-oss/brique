/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! A thread that ends a work takes the next ready one itself: queued works never make a new thread each (Wrapper.md §14,
//! vector V11), and once every work is over no more threads stay than the concurrency.

use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::mpsc::channel;
use std::sync::{Arc, Mutex};

use crate::Scheduler;

#[test]
fn an_ending_work_hands_its_thread_to_the_next_one() {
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
    for i in 0..300 {
        let ran = ran.clone();
        assert!(scheduler.submit(&format!("k{}", i % 7), i % 2 == 0, Box::new(move |_| {
            ran.fetch_add(1, Ordering::SeqCst);
        })));
    }
    open.send(()).unwrap();
    open.send(()).unwrap();
    scheduler.close();
    assert_eq!(ran.load(Ordering::SeqCst), 302);
    assert_eq!(scheduler.threads_created(), 2, "the 300 queued works ran on the threads of the 2 that ended");
    assert!(scheduler.stats().threads <= 2, "{} threads once every work is over", scheduler.stats().threads);
}
