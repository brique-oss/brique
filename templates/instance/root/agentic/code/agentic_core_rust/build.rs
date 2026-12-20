/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// The Schemas situated in Agentic and its child Contexts are embedded by their
// full Brique addresses. The engine rebuilds the wrapper when a Schema changes.

use std::path::Path;

fn collect_schemas(directory: &Path, context: &str, out: &mut String) {
    let schemas = directory.join("schema");
    println!("cargo:rerun-if-changed={}", directory.join("context.json").display());
    if schemas.is_dir() {
        println!("cargo:rerun-if-changed={}", schemas.display());
        let mut files: Vec<_> = std::fs::read_dir(&schemas)
            .expect("schema directory")
            .map(|entry| entry.expect("schema entry").path())
            .filter(|path| path.is_file() && path.extension().is_some_and(|ext| ext == "json"))
            .collect();
        files.sort();
        for path in files {
            let name = path.file_stem().expect("schema name").to_string_lossy();
            let address = format!("{context}/schema/{name}");
            let path = path.canonicalize().expect("schema path");
            println!("cargo:rerun-if-changed={}", path.display());
            out.push_str(&format!("    ({:?}, include_str!({:?})),\n", address, path.display().to_string()));
        }
    }

    let mut children: Vec<_> = std::fs::read_dir(directory)
        .expect("context directory")
        .map(|entry| entry.expect("context entry").path())
        .filter(|path| path.is_dir() && path.join("context.json").is_file())
        .collect();
    children.sort();
    for child in children {
        let name = child.file_name().expect("context name").to_string_lossy();
        collect_schemas(&child, &format!("{context}/{name}"), out);
    }
}

fn main() {
    // the manifest of this build, read when the script runs: a target directory shared by several copies of the crate keeps one script
    let manifest = std::env::var("CARGO_MANIFEST_DIR").expect("CARGO_MANIFEST_DIR");
    let mut out = String::from("pub static SCHEMAS: &[(&str, &str)] = &[\n");
    collect_schemas(&Path::new(&manifest).join("../.."), "/root/agentic", &mut out);
    out.push_str("];\n");
    let target = Path::new(&std::env::var("OUT_DIR").expect("OUT_DIR")).join("schemas_table.rs");
    std::fs::write(target, out).expect("write schemas_table.rs");
}
