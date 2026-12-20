/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import assert from "node:assert/strict";
import test from "node:test";
import { startChainedPoll } from "./chainedPoll.js";

const wait = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));

test("a read slower than the period is applied and never overlaps the next (I-01)", async () => {
  let inFlight = 0; let maxInFlight = 0; let reads = 0; const applied: number[] = [];
  const stop = startChainedPoll({
    read: async () => { inFlight++; maxInFlight = Math.max(maxInFlight, inFlight); const n = ++reads; await wait(30); inFlight--; return n; },
    onResult: (n) => applied.push(n),
    onError: () => assert.fail("no error"),
    periodMs: 5,
  });
  await wait(200);
  stop();
  assert.equal(maxInFlight, 1);
  assert.ok(applied.length >= 3, `applied ${applied.length}`);
  assert.deepEqual(applied, applied.map((_, i) => i + 1));
});

test("every failure is seen, and nothing is applied after the poll stops", async () => {
  let errors = 0; let results = 0;
  const stop = startChainedPoll({ read: async () => { await wait(10); throw new Error("unreachable"); }, onResult: () => results++, onError: () => errors++, periodMs: 1 });
  await wait(80);
  assert.ok(errors >= 3, `errors ${errors}`);
  stop();
  const after = errors;
  await wait(40);
  assert.equal(errors, after);
  assert.equal(results, 0);
});
