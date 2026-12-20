/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! A thread that outlives the work that started it owns no execution slot: when the call it waits for is answered, the slot
//! stays free (vector V1, case g; the Python runtime's `lease.ended`). With one slot, a slot kept for ever stops the wrapper.

use std::sync::mpsc::channel;
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use crate::Scheduler;

#[test]
fn a_thread_that_outlives_its_work_keeps_no_slot() {
    for yield_after_end in [false, true] {
        let scheduler = Scheduler::new(1, 4).unwrap();
        let (yielded_tx, yielded_rx) = channel::<()>();
        let (answered_tx, answered_rx) = channel::<()>();
        let (ended_tx, ended_rx) = channel::<()>();
        let (resumed_tx, resumed_rx) = channel::<()>();
        let yielded_rx = Arc::new(Mutex::new(yielded_rx));
        let work_yielded = yielded_rx.clone();
        assert!(scheduler.submit(
            "a",
            false,
            Box::new(move |lease| {
                std::thread::spawn(move || {
                    if yield_after_end {
                        ended_rx.recv().unwrap();
                    }
                    let guard = lease.yield_slot(); // the call it waits for
                    yielded_tx.send(()).unwrap();
                    answered_rx.recv().unwrap();
                    drop(guard);
                    resumed_tx.send(()).unwrap();
                });
                if !yield_after_end {
                    work_yielded.lock().unwrap().recv().unwrap();
                }
            })
        ));
        let deadline = Instant::now() + Duration::from_secs(2);
        while scheduler.stats().pending != 0 {
            assert!(Instant::now() < deadline, "the first work did not end");
            std::thread::sleep(Duration::from_millis(1));
        }
        let _ = ended_tx.send(());
        if yield_after_end {
            yielded_rx.lock().unwrap().recv().unwrap();
        }
        answered_tx.send(()).unwrap();
        resumed_rx.recv().unwrap();
        let (ran_tx, ran_rx) = channel::<()>();
        assert!(scheduler.submit("b", false, Box::new(move |_| ran_tx.send(()).unwrap())));
        assert!(
            ran_rx.recv_timeout(Duration::from_secs(2)).is_ok(),
            "yield after end {yield_after_end}: the slot was kept by a thread whose work had ended"
        );
        scheduler.close();
        assert_eq!(scheduler.stats().active, 0, "yield after end {yield_after_end}");
    }
}
