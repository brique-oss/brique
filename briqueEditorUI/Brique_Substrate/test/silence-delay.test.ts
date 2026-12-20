/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import assert from "node:assert/strict";
import test from "node:test";
import { EXECUTION_TIMEOUT_MS, executeThroughBridge, type PulseBridge } from "../execution/bridge.js";

// The editor waits as long as the engine's silence delay (10 s) before it reports a call as failed (review I-03, decision C).
test("a call is in progress until the engine's 10 s silence delay, not 5 s", async (t) => {
  assert.equal(EXECUTION_TIMEOUT_MS, 10_000);
  t.mock.timers.enable({ apis: ["setTimeout"] });
  let callback: ((message: unknown) => void) | undefined;
  const bridge: PulseBridge = {
    prepare: () => ({ intentionId: "i1", send: async () => {} }),
    subscribe: (_id, cb) => { callback = cb; return () => {}; },
  };
  let settled: string | undefined;
  const call = executeThroughBridge(bridge, { capability: "meaning.update" } as never).then(() => { settled = "answered"; }, (error: Error) => { settled = error.message; });
  t.mock.timers.tick(6_000);
  await Promise.resolve();
  assert.equal(settled, undefined, "still in progress at 6 s");
  callback?.({ intention_id: "i1", status: "ok", payload: {} });
  await call;
  assert.equal(settled, "answered");
});

test("past the silence delay the error says the operation may still be running", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const bridge: PulseBridge = { prepare: () => ({ intentionId: "i2", send: async () => {} }), subscribe: () => () => {} };
  const call = executeThroughBridge(bridge, { capability: "wrapper.start" } as never);
  t.mock.timers.tick(10_000);
  await assert.rejects(call, /no answer to wrapper\.start for 10 s; the operation may still be running/);
});
