/*
 * Copyright 2026 Nicolas Cassan
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

import assert from "node:assert/strict";
import test from "node:test";
import { PulseRuntime, TransportManager } from "../runtime";
import { ManualTransport, sampleIntentionInput } from "./helpers";

// I-07: finished flows are let go after a delay, but the flow a UI path shows
// (usePathFlow) stays while the path shows it.

function pushed(id: string) {
  return {
    kind: "intention" as const,
    ts: "2026-04-25T00:00:00.000Z",
    intention: {
      ...sampleIntentionInput(),
      intention_id: id,
      await_response: false,
      to: { context: "@ui_panel:/view", cap: "ui", type: "user" },
      from: { context: "/ctx/source", cap: "push", type: "user" },
    },
  };
}

test("the flow a path shows outlives the cleanup delay; the one it replaced does not", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({ transportManager: manager, transportName: "default", uiName: "panel", terminalFlowTtlMs: 20 });
  try {
    transport.receive(pushed("i-first"));
    await delay(60);
    assert.equal(pulse.getFlowSnapshot("i-first").intentionId, "i-first", "the shown flow is kept");

    transport.receive(pushed("i-second"));
    await delay(60);
    assert.equal(pulse.getFlowSnapshot("i-first").status, "idle", "the replaced flow is let go");
    assert.equal(pulse.getFlowSnapshot("i-second").intentionId, "i-second");
  } finally {
    pulse.teardown();
  }
});

test("an event no path shows is let go after the delay", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({ transportManager: manager, transportName: "default", uiName: "panel", terminalFlowTtlMs: 20 });
  try {
    const event = pushed("i-event");
    event.intention.to = { context: "/ctx/elsewhere", cap: "x", type: "user" };
    transport.receive(event);
    await delay(60);
    assert.equal(pulse.getFlowSnapshot("i-event").status, "idle");
  } finally {
    pulse.teardown();
  }
});

function delay(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}
