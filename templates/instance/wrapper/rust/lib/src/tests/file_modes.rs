/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Files a wrapper writes are readable by their owner only (Wrapper.md §14.1.5, vector V9). The test runs under the umask of
//! the shell (022 by default), which leaves a file created without an explicit mode readable by others.

#![cfg(unix)]

use std::os::unix::fs::PermissionsExt;

use serde_json::json;

use super::transit::runtime_with;

fn mode(path: &std::path::Path) -> u32 {
    std::fs::metadata(path).unwrap().permissions().mode() & 0o777
}

#[test]
fn an_atomic_write_is_private_to_its_owner() {
    let directory = std::env::temp_dir().join(format!("brique-rust-modes-{}", crate::ids::new_id()));
    std::fs::create_dir_all(&directory).unwrap();
    let target = directory.join("state.json");
    crate::write_atomic(&target, br#"{"a":1}"#).unwrap();
    assert_eq!(mode(&target), 0o600);
    std::fs::remove_dir_all(&directory).unwrap();
}

#[test]
fn a_transit_file_is_private_to_its_owner() {
    let (runtime, root) = runtime_with(&[]);
    let reference = runtime.transit().unwrap().write_file(br#"{"large":true}"#.to_vec(), "json").unwrap();
    assert_eq!(mode(std::path::Path::new(reference["@file"].as_str().unwrap())), 0o600, "{}", json!(reference));
    let _ = std::fs::remove_dir_all(root);
}
