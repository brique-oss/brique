/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// The agentic interface of the instance template shows a run that died as interrupted, with Resume (decision J2-02): which continuities it asks
// continuity.stranded about, and what it shows for them.
import assert from "node:assert/strict";
import test from "node:test";

import { STATE_LABELS, stateOf, strandedCandidates } from "../../templates/instance/root/agentic/ui/model/state.ts";

test("the continuities a dead run can strand, and the one in front of the person, are examined", () => {
  const runtimes = [
    { head: "c", status: "waiting" },
    { head: "a", status: "running" },
    { head: "b", status: "idle" },
    { head: "d", status: "suspended" },
    { head: "e" },
  ];
  assert.deepEqual(strandedCandidates(runtimes, null), ["a", "c"]);
  assert.deepEqual(strandedCandidates(runtimes, "b"), ["a", "b", "c"]);
  assert.deepEqual(strandedCandidates(runtimes, "a"), ["a", "c"]);
});

test("a stranded continuity is shown interrupted whatever its runtime says", () => {
  assert.equal(stateOf("waiting", { stranded: true }), "stranded");
  assert.equal(STATE_LABELS[stateOf("running", { stranded: true })], "interrupted");
  assert.equal(stateOf("waiting", { stranded: false }), "waiting");
});
