/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import assert from "node:assert/strict";
import test from "node:test";
import { compiledCrates, describeFindings } from "./dependency-status.mjs";

const tree = "llm_core_rust v0.1.0 (/x/llm_core_rust)\ngenai v0.7.7\nserde_with v3.25.0\nserde v1.0.228\nserde v1.0.228 (*)\n\n";

test("the compiled crates are read from cargo tree", () => {
  assert.deepEqual([...compiledCrates(tree)].sort(), ["genai 0.7.7", "llm_core_rust 0.1.0", "serde 1.0.228", "serde_with 3.25.0"]);
});

test("a finding on a crate only in Cargo.lock is said not compiled", () => {
  const result = { found: [{ name: "chrono", version: "0.4.46", ids: ["RUSTSEC-2026-0543"] }, { name: "serde_with", version: "3.25.0", ids: ["RUSTSEC-X"] }] };
  assert.equal(describeFindings(result, compiledCrates(tree)),
    "serde_with 3.25.0 (RUSTSEC-X); only in Cargo.lock, not compiled (optional dependency whose feature is off): chrono 0.4.46 (RUSTSEC-2026-0543)");
  assert.equal(describeFindings({ found: [result.found[0]] }, compiledCrates(tree)),
    "none; only in Cargo.lock, not compiled (optional dependency whose feature is off): chrono 0.4.46 (RUSTSEC-2026-0543)");
});

test("without the graph every finding counts, and an unreachable base is said", () => {
  assert.equal(describeFindings({ found: [{ name: "chrono", version: "0.4.46", ids: ["RUSTSEC-2026-0543"] }] }), "chrono 0.4.46 (RUSTSEC-2026-0543)");
  assert.equal(describeFindings({ found: [] }), "none");
  assert.equal(describeFindings({ found: [], error: "offline" }), "not available (offline)");
});
