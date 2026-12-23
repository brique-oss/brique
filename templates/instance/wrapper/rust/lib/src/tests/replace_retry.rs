/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! On Windows a file another process reads cannot be replaced until it is closed: the replacement is retried, as in the
//! engine and every runtime, and another error is reported at once.

use std::cell::Cell;
use std::io;

use crate::files::{replace_retrying, REPLACE_DELAYS_MS};

fn held(error: &io::Error) -> bool {
    error.kind() == io::ErrorKind::WouldBlock
}

#[test]
fn retried_while_held_then_replaced() {
    let attempts = Cell::new(0);
    let slept = Cell::new(0u128);
    let result = replace_retrying(
        || {
            attempts.set(attempts.get() + 1);
            if attempts.get() < 3 { Err(io::Error::from(io::ErrorKind::WouldBlock)) } else { Ok(()) }
        },
        held,
        |d| slept.set(slept.get() + d.as_millis()),
    );
    assert!(result.is_ok());
    assert_eq!(attempts.get(), 3);
    assert_eq!(slept.get(), 15);
}

#[test]
fn a_file_never_released_is_reported_and_another_error_at_once() {
    let attempts = Cell::new(0);
    let result = replace_retrying(
        || {
            attempts.set(attempts.get() + 1);
            Err(io::Error::from(io::ErrorKind::WouldBlock))
        },
        held,
        |_| {},
    );
    assert!(result.is_err());
    assert_eq!(attempts.get(), REPLACE_DELAYS_MS.len() + 1);
    attempts.set(0);
    let result = replace_retrying(
        || {
            attempts.set(attempts.get() + 1);
            Err(io::Error::from(io::ErrorKind::NotFound))
        },
        held,
        |_| {},
    );
    assert_eq!(result.unwrap_err().kind(), io::ErrorKind::NotFound);
    assert_eq!(attempts.get(), 1);
}
