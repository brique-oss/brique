/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { findManifests, parseRequirement } from "./dependency-status.mjs";

test("a requirement line gives its name, range, upper bound, pin and marker", () => {
  assert.deepEqual(parseRequirement("cryptography>=44,<47"), { name: "cryptography", spec: ">=44,<47", upper: "47", pinned: undefined, marker: undefined });
  assert.deepEqual(parseRequirement('litellm==1.83.9; python_version < "3.10"'),
    { name: "litellm", spec: "==1.83.9", upper: undefined, pinned: "1.83.9", marker: 'python_version < "3.10"' });
  assert.equal(parseRequirement("uvicorn[standard] >= 0.30 # server").name, "uvicorn");
  assert.equal(parseRequirement("# comment"), undefined);
  assert.equal(parseRequirement("-r base.txt"), undefined);
});

test("manifests are found outside build outputs, dependencies and environments", () => {
  const root = mkdtempSync(path.join(os.tmpdir(), "brique-deps-"));
  for (const directory of ["a", "a/node_modules/x", "b/target", "c/venv", "d"]) mkdirSync(path.join(root, directory), { recursive: true });
  for (const file of ["a/package.json", "a/node_modules/x/package.json", "b/target/Cargo.toml", "c/venv/requirements.txt", "d/requirements-dev.txt", "d/Cargo.toml"]) {
    writeFileSync(path.join(root, file), "{}");
  }
  const found = findManifests(root, ["package.json", "Cargo.toml", /^requirements.*\.txt$/]).map((file) => path.relative(root, file)).sort();
  assert.deepEqual(found, ["a/package.json", "d/Cargo.toml", "d/requirements-dev.txt"].map((file) => file.split("/").join(path.sep)));
});
