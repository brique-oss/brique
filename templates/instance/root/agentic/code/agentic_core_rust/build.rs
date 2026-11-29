/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// The data schemas of /root/agentic (root/agentic/schema) are built into the wrapper: the engine rebuilds it when it starts, so a
// change of a schema takes effect as the Python implementation reads it, at the next start.

use std::path::Path;

fn main() {
    // the manifest of this build, read when the script runs: a target directory shared by several copies of the crate keeps one script
    let manifest = std::env::var("CARGO_MANIFEST_DIR").expect("CARGO_MANIFEST_DIR");
    let dir = Path::new(&manifest).join("../../schema");
    println!("cargo:rerun-if-changed={}", dir.display());
    let mut names: Vec<String> = std::fs::read_dir(&dir)
        .expect("root/agentic/schema")
        .filter_map(|e| e.ok())
        .map(|e| e.file_name().to_string_lossy().to_string())
        .filter(|n| n.ends_with(".json"))
        .collect();
    names.sort();
    let mut out = String::from("pub static SCHEMAS: &[(&str, &str)] = &[\n");
    for name in names {
        let path = dir.join(&name).canonicalize().expect("schema path");
        println!("cargo:rerun-if-changed={}", path.display());
        out.push_str(&format!("    ({:?}, include_str!({:?})),\n", name.trim_end_matches(".json"), path.display().to_string()));
    }
    out.push_str("];\n");
    let target = Path::new(&std::env::var("OUT_DIR").expect("OUT_DIR")).join("schemas_table.rs");
    std::fs::write(target, out).expect("write schemas_table.rs");
}
