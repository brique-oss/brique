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
import {
  deserializeMessage,
  FlowRegistry,
  PathRegistry,
  PulseRuntime,
  MatterRegistry,
  serializeMessage,
  SubscriptionRegistry,
  TransportManager,
} from "../runtime";
import { ManualTransport, sampleIntentionInput, sampleResponse } from "./helpers";

test("wire protocol serializes and deserializes intention messages", () => {
  const message = {
    kind: "intention" as const,
    ts: "2026-04-25T00:00:00.000Z",
    intention: {
      ...sampleIntentionInput(),
      intention_id: "i-1",
    },
  };

  const serialized = serializeMessage(message);
  assert.equal(JSON.parse(serialized).kind, "intention");
  assert.deepEqual(deserializeMessage(serialized), message);
});

test("wire protocol serializes and deserializes response messages", () => {
  const message = sampleResponse("i-1");

  const serialized = serializeMessage(message);
  assert.equal(JSON.parse(serialized).kind, "response");
  assert.deepEqual(deserializeMessage(serialized), message);
});

test("wire protocol preserves unsafe int64 values as exact decimal strings", () => {
  const message = deserializeMessage(
    '{"kind":"response","ts":"2026-04-25T00:00:00.000Z","response":{"intention_id":"i-64","to":{"context":"@ui_main","cap":"ui","type":"user"},"from":{"context":"/root","cap":"matter.stat","type":"matter"},"identity":{"id":"brique"},"status":"ok","payload":{"revision":1798765432109876543,"total_bytes":42}}}'
  );
  assert.equal(message.kind, "response");
  if (message.kind !== "response") return;
  assert.equal(message.response.payload?.revision, "1798765432109876543");
  assert.equal(message.response.payload?.total_bytes, 42);
});

test("wire protocol rejects control-plane messages above 4 MiB", () => {
  const message = sampleResponse("i-large");
  message.response.payload = { data: "x".repeat(4 * 1024 * 1024) };
  assert.throws(() => serializeMessage(message), /4 MiB control-plane limit/i);
});

test("wire protocol tolerates unknown fields", () => {
  const message = deserializeMessage(
    JSON.stringify({
      ...sampleResponse("i-1"),
      extra: true,
    })
  );

  assert.equal(message.kind, "response");
});

test("intention file actions use one-way calls and match the correlated local result", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({ transportManager: manager, transportName: "default", uiName: "panel" });
  try {
    const intention = { ...sampleIntentionInput(), intention_id: "external-id", await_response: false };
    const exported = pulse.exportIntentionFile("partner", intention, "/transfer");
    const sent = transport.sent[0];
    assert.equal(sent.kind, "intention");
    if (sent.kind !== "intention") throw new Error("export was not sent");
    assert.deepEqual(sent.intention.to, { context: "/root", type: "communication", cap: "intention.export" });
    assert.equal(sent.intention.await_response, false);
    assert.deepEqual(sent.intention.params, { principal_id: "partner", intention });

    const feedback = (parent: string, params: Record<string, unknown>) => ({
      kind: "intention" as const,
      ts: new Date().toISOString(),
      intention: {
        ...intention,
        intention_id: "feedback-id",
        from: { context: "/root", type: "communication", cap: "intention.file.result" },
        to: { ...sent.intention.from, cap: "intention.file.result" },
        correlation: { parent_intention_id: parent },
        params,
      },
    });
    transport.receive(feedback("other-request", { action: "intention.export", ok: false, reason: "wrong_request" }));
    const envelope = { format: "brique-encrypted-intention-file", version: "1", ciphertext: "Y2lwaGVydGV4dA" };
    transport.receive(feedback(sent.intention.intention_id, { action: "intention.export", ok: true, envelope }));
    const file = await exported;
    assert.deepEqual(JSON.parse(file), envelope);

    const imported = pulse.importIntentionFile(file, "/transfer");
    const dropped = transport.sent[1];
    assert.equal(dropped.kind, "intention");
    if (dropped.kind !== "intention") throw new Error("import was not sent");
    assert.equal(dropped.intention.await_response, false);
    assert.deepEqual(dropped.intention.params, { envelope: file });
    transport.receive(feedback(dropped.intention.intention_id, { action: "intention.import", ok: false, reason: "replay_duplicate" }));
    // The refusal keeps the engine's typed reason, not only its words (review X3-14).
    await assert.rejects(imported, (err: unknown) => {
      const refusal = err as { code?: string; reason?: string; message?: string };
      return refusal.code === "refused" && refusal.reason === "replay_duplicate" && refusal.message === "replay_duplicate";
    });
  } finally {
    pulse.teardown();
  }
});

test("wire protocol handles unknown kind best-effort", () => {
  const message = deserializeMessage(
    JSON.stringify({
      kind: "progress",
      ts: "2026-04-25T00:00:00.000Z",
      intention_id: "i-progress",
      value: 1,
    })
  ) as unknown as { kind: string; intention_id: string };

  assert.equal(message.kind, "progress");
  assert.equal(message.intention_id, "i-progress");
});

test("wire protocol tolerates missing fields best-effort", () => {
  const message = deserializeMessage(
    JSON.stringify({
      kind: "response",
      ts: "2026-04-25T00:00:00.000Z",
    })
  );

  assert.equal(message.kind, "response");
});

test("emitIntention generates an id, preserves input, sends, and binds pathUI", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });

  const input = sampleIntentionInput();
  const intentionId = await pulse.emitIntention(input, "/panel/result");

  assert.equal(typeof intentionId, "string");
  assert.equal(transport.sent.length, 1);
  assert.equal(transport.sent[0].kind, "intention");
  assert.equal(transport.sent[0].intention.intention_id, intentionId);
  assert.equal(transport.sent[0].intention.await_response, true);
  assert.deepEqual(transport.sent[0].intention.to, input.to);
  assert.deepEqual(transport.sent[0].intention.from, input.from);
  assert.deepEqual(transport.sent[0].intention.identity, input.identity);
  assert.deepEqual(transport.sent[0].intention.params, input.params);
  assert.deepEqual(transport.sent[0].intention.correlation, {
    root_intention_id: intentionId,
    parent_intention_id: null,
  });
  assert.equal(pulse.getIntentionIdForPath("/panel/result"), intentionId);

  pulse.teardown();
});

test("emitIntention does not bind pathUI when absent", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });

  await pulse.emitIntention(sampleIntentionInput());

  assert.equal(pulse.getIntentionIdForPath("/panel/result"), null);
  pulse.teardown();
});

test("emitIntention propagates transport errors", async () => {
  const transport = new ManualTransport();
  transport.close();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });

  await assert.rejects(() => pulse.emitIntention(sampleIntentionInput()));
});

test("emitIntentionAndWait resolves on the final response and ignores intermediate running responses", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
    responseTimeoutMs: 200,
  });

  const promise = pulse.emitIntentionAndWait(sampleIntentionInput());
  const intentionId = transport.sent[0].kind === "intention"
    ? transport.sent[0].intention.intention_id
    : "";
  assert.notEqual(intentionId, "");

  const running = sampleResponse(intentionId);
  running.response.status = "running";
  running.response.payload = {};
  transport.receive(running);
  transport.receive(running);

  const final = sampleResponse(intentionId);
  transport.receive(final);

  const response = await promise;
  assert.equal(response.status, "ok");
  assert.deepEqual(response.payload, { value: "done" });
});

test("emitIntentionAndWait rejects on timeout when only running responses arrive", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
    responseTimeoutMs: 20,
  });

  const promise = pulse.emitIntentionAndWait(sampleIntentionInput());
  const intentionId = transport.sent[0].kind === "intention"
    ? transport.sent[0].intention.intention_id
    : "";

  const running = sampleResponse(intentionId);
  running.response.status = "running";
  transport.receive(running);

  await assert.rejects(
    () => promise,
    /Timed out waiting for response/
  );
});

test("dispatch routes only matching intention subscribers and updates flow/path", () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });

  const receivedA: unknown[] = [];
  const receivedB: unknown[] = [];
  pulse.subscribeToIntention("i-a", (message) => receivedA.push(message));
  pulse.subscribeToIntention("i-b", (message) => receivedB.push(message));

  const message = sampleResponse("i-a", "@ui_main:/workspace/result");
  transport.receive(message);

  assert.equal(receivedA.length, 1);
  assert.equal(receivedB.length, 0);
  assert.equal(pulse.getFlow("i-a")?.lastMessage, message);
  assert.equal(pulse.getIntentionIdForPath("/workspace/result"), "i-a");

  pulse.teardown();
});

test("dispatch ignores messages without intention_id", () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  let calls = 0;

  pulse.subscribeToIntention("i-a", () => {
    calls += 1;
  });

  transport.receive({
    kind: "response",
    ts: "2026-04-25T00:00:00.000Z",
    response: undefined,
  } as never);

  assert.equal(calls, 0);
  pulse.teardown();
});

test("dispatch routes unknown correlated message kinds", () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const received: unknown[] = [];

  pulse.subscribeToIntention("i-progress", (message) => {
    received.push(message);
  });

  transport.receive({
    kind: "progress",
    ts: "2026-04-25T00:00:00.000Z",
    intention_id: "i-progress",
  } as never);

  assert.equal(received.length, 1);
  pulse.teardown();
});

test("SubscriptionRegistry supports unsubscribe, multiple subscribers, and isolation", () => {
  const registry = new SubscriptionRegistry();
  const calls: string[] = [];
  const message = sampleResponse("i-1");

  const unsubscribeA = registry.subscribe("i-1", () => calls.push("a"));
  registry.subscribe("i-1", () => calls.push("b"));
  registry.subscribe("i-2", () => calls.push("wrong"));

  registry.notify("i-1", message);
  assert.deepEqual(calls, ["a", "b"]);

  unsubscribeA();
  unsubscribeA();
  registry.notify("i-1", message);
  assert.deepEqual(calls, ["a", "b", "b"]);
});

test("FlowRegistry stores last message, isolates flows, and respects max history", () => {
  const registry = new FlowRegistry(2);
  const first = sampleResponse("i-1");
  const second = sampleResponse("i-1");
  const third = sampleResponse("i-1");
  const other = sampleResponse("i-2");

  registry.update("i-1", first);
  registry.update("i-1", second);
  registry.update("i-1", third);
  registry.update("i-2", other);

  assert.equal(registry.get("i-1")?.lastMessage, third);
  assert.deepEqual(registry.get("i-1")?.messages, [second, third]);
  assert.deepEqual(registry.get("i-2")?.messages, [other]);

  registry.clear();
  assert.equal(registry.has("i-1"), false);
});

test("FlowRegistry exposes stable idle and active snapshots", () => {
  const registry = new FlowRegistry(2);
  const idleA = registry.getSnapshot("missing");
  const idleB = registry.getSnapshot("missing");

  assert.equal(idleA, idleB);
  assert.equal(idleA.status, "idle");
  assert.equal(idleA.intentionId, null);

  const first = sampleResponse("i-1");
  registry.update("i-1", first);

  const snapshotA = registry.getSnapshot("i-1");
  const snapshotB = registry.getSnapshot("i-1");

  assert.equal(snapshotA, snapshotB);
  assert.equal(snapshotA.intentionId, "i-1");
  assert.equal(snapshotA.status, "success");
  assert.equal(snapshotA.message, first);
  assert.deepEqual(snapshotA.payload, { value: "done" });
  assert.equal(snapshotA.terminal, true);
});

test("FlowRegistry notifies only subscribers for changed flow", () => {
  const registry = new FlowRegistry();
  const calls: string[] = [];
  const unsubscribeA = registry.subscribe("i-a", () => calls.push("a"));
  registry.subscribe("i-b", () => calls.push("b"));

  registry.update("i-a", sampleResponse("i-a"));
  assert.deepEqual(calls, ["a"]);

  unsubscribeA();
  unsubscribeA();
  registry.update("i-a", sampleResponse("i-a"));
  assert.deepEqual(calls, ["a"]);

  registry.update("i-b", sampleResponse("i-b"));
  assert.deepEqual(calls, ["a", "b"]);
});

test("FlowRegistry notifies subscribers when terminal flow is purged", async () => {
  const registry = new FlowRegistry(100, 30);
  const snapshots: string[] = [];
  registry.subscribe("i-terminal", () => {
    snapshots.push(registry.getSnapshot("i-terminal").status);
  });

  registry.update("i-terminal", sampleResponse("i-terminal"));
  assert.deepEqual(snapshots, ["success"]);

  await delay(60);

  assert.deepEqual(snapshots, ["success", "idle"]);
});

test("FlowRegistry purges terminal flows after TTL", async () => {
  const registry = new FlowRegistry(100, 30);

  registry.update("i-terminal", sampleResponse("i-terminal"));
  assert.equal(registry.has("i-terminal"), true);

  await delay(60);

  assert.equal(registry.has("i-terminal"), false);
});

test("FlowRegistry does not purge non-terminal flows", async () => {
  const registry = new FlowRegistry(100, 30);

  const nonTerminal = {
    ...sampleResponse("i-progress"),
    response: { ...sampleResponse("i-progress").response, status: "progress" },
  };
  registry.update("i-progress", nonTerminal as never);

  await delay(60);

  assert.equal(registry.has("i-progress"), true);

  registry.clear();
});

test("FlowRegistry cancel clears pending terminal TTL timers", () => {
  const registry = new FlowRegistry(100, 30);

  registry.update("i-terminal", sampleResponse("i-terminal"));
  assert.equal(registry.has("i-terminal"), true);

  registry.delete("i-terminal");
  assert.equal(registry.has("i-terminal"), false);
});

function delay(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

test("PathRegistry binds, replaces, clears, and notifies", () => {
  const registry = new PathRegistry();
  const changes: Array<string | null> = [];
  registry.subscribe((path, intentionId) => {
    if (path === "/result") changes.push(intentionId);
  });

  registry.activatePath("/result", "i-1");
  registry.activatePath("/result", "i-2");
  registry.deactivatePath("/result");

  assert.equal(registry.isPathActive("/result"), false);
  assert.equal(registry.getIntentionIdForPath("/result"), null);
  assert.deepEqual(changes, ["i-1", "i-2", null]);
});

test("PathRegistry exposes stable inactive and active snapshots", () => {
  const registry = new PathRegistry();
  const inactiveA = registry.getSnapshot("/result");
  const inactiveB = registry.getSnapshot("/result");

  assert.equal(inactiveA, inactiveB);
  assert.deepEqual(inactiveA, {
    pathUI: "/result",
    intentionId: null,
    active: false,
  });

  registry.activatePath("/result", "i-1");

  const activeA = registry.getSnapshot("/result");
  const activeB = registry.getSnapshot("/result");

  assert.equal(activeA, activeB);
  assert.deepEqual(activeA, {
    pathUI: "/result",
    intentionId: "i-1",
    active: true,
  });
});

test("PathRegistry path subscriptions are isolated and idempotent", () => {
  const registry = new PathRegistry();
  const calls: string[] = [];
  const unsubscribeA = registry.subscribePath("/a", () => calls.push("a"));
  registry.subscribePath("/b", () => calls.push("b"));

  registry.activatePath("/a", "i-a");
  assert.deepEqual(calls, ["a"]);

  unsubscribeA();
  unsubscribeA();
  registry.activatePath("/a", "i-a2");
  assert.deepEqual(calls, ["a"]);

  registry.activatePath("/b", "i-b");
  assert.deepEqual(calls, ["a", "b"]);
});

test("PathRegistry clear notifies active path snapshot subscribers", () => {
  const registry = new PathRegistry();
  const snapshots: Array<string | null> = [];
  registry.subscribePath("/a", () => {
    snapshots.push(registry.getSnapshot("/a").intentionId);
  });
  registry.subscribePath("/b", () => {
    snapshots.push(registry.getSnapshot("/b").intentionId);
  });

  registry.activatePath("/a", "i-a");
  registry.activatePath("/b", "i-b");
  registry.clear();

  assert.deepEqual(snapshots, ["i-a", "i-b", null, null]);
});

test("PulseRuntime exposes path snapshots and path snapshot subscriptions", () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const snapshots: Array<string | null> = [];

  pulse.subscribeToPathSnapshot("/slot", () => {
    snapshots.push(pulse.getPathSnapshot("/slot").intentionId);
  });

  pulse.activatePath("/slot", "i-1");

  assert.deepEqual(pulse.getPathSnapshot("/slot"), {
    pathUI: "/slot",
    intentionId: "i-1",
    active: true,
  });
  assert.deepEqual(snapshots, ["i-1"]);

  pulse.teardown();
});

test("MatterRegistry normalizes contextualized keys and exposes stable active snapshots", () => {
  const registry = new MatterRegistry();
  const key = {
    context: " /root/text_context ",
    matterId: " text_buffer ",
    readMode: " data|brique ",
  };

  registry.registerReader(key);
  const snapshotA = registry.getSnapshot(key);
  const snapshotB = registry.getSnapshot({
    context: "/root/text_context",
    matterId: "text_buffer",
    readMode: "data|brique",
  });

  assert.equal(snapshotA, snapshotB);
  assert.equal(snapshotA.address.context, "/root/text_context");
  assert.equal(snapshotA.address.matterId, "text_buffer");
  assert.equal(snapshotA.readMode, "data|brique");
  assert.equal(snapshotA.status, "idle");
});

test("MatterRegistry separates same matter id by context", () => {
  const registry = new MatterRegistry();
  const textKey = {
    context: "/root/text_context",
    matterId: "value",
    readMode: null,
  };
  const counterKey = {
    context: "/root/counter_context",
    matterId: "value",
    readMode: null,
  };

  registry.registerReader(textKey);
  registry.registerReader(counterKey);
  registry.setReady(textKey, { matter_id: "value", data: { value: "text" } });
  registry.setReady(counterKey, { matter_id: "value", data: { value: 1 } });

  assert.deepEqual(registry.getSnapshot(textKey).data, { value: "text" });
  assert.deepEqual(registry.getSnapshot(counterKey).data, { value: 1 });
});

test("MatterRegistry refcounts readers and removes entry after last reader", () => {
  const registry = new MatterRegistry();
  const key = {
    context: "/root/text_context",
    matterId: "text_buffer",
    readMode: null,
  };

  registry.registerReader(key);
  registry.registerReader(key);
  registry.setReady(key, { data: { value: "hello" }, revision: 2 });

  assert.equal(registry.has(key), true);
  assert.equal(registry.getReaderCount(key), 2);
  assert.deepEqual(registry.getSnapshot(key).data, { value: "hello" });
  assert.equal(registry.getSnapshot(key).revision, 2);

  registry.unregisterReader(key);
  assert.equal(registry.has(key), true);
  assert.equal(registry.getReaderCount(key), 1);

  registry.unregisterReader(key);
  assert.equal(registry.has(key), false);
  assert.equal(registry.getSnapshot(key).status, "idle");
  assert.equal(registry.getSnapshot(key).data, null);
});

test("MatterRegistry refcounts subscribers and clears subscription on last subscriber", () => {
  const registry = new MatterRegistry();
  const key = {
    context: "/root/text_context",
    matterId: "text_buffer",
    readMode: null,
  };

  registry.registerSubscriber(key);
  registry.registerSubscriber(key);
  registry.setSubscription(key, "sub-1");

  assert.equal(registry.getSubscriberCount(key), 2);
  assert.equal(registry.getSnapshot(key).subscribed, true);
  assert.equal(registry.getSnapshot(key).subId, "sub-1");

  registry.unregisterSubscriber(key);
  assert.equal(registry.has(key), true);
  assert.equal(registry.getSubscriberCount(key), 1);
  assert.equal(registry.getSnapshot(key).subId, "sub-1");

  registry.unregisterSubscriber(key);
  assert.equal(registry.has(key), false);
  assert.equal(registry.getSnapshot(key).subscribed, false);
  assert.equal(registry.getSnapshot(key).subId, null);
});

test("MatterRegistry notifies only subscribers for changed matter key", () => {
  const registry = new MatterRegistry();
  const textKey = {
    context: "/root/text_context",
    matterId: "value",
    readMode: null,
  };
  const counterKey = {
    context: "/root/counter_context",
    matterId: "value",
    readMode: null,
  };
  const calls: string[] = [];
  const unsubscribeText = registry.subscribeToSnapshot(textKey, () => calls.push("text"));
  registry.subscribeToSnapshot(counterKey, () => calls.push("counter"));

  registry.registerReader(textKey);
  assert.deepEqual(calls, []);

  registry.setReady(textKey, { data: { value: "text" } });
  assert.deepEqual(calls, ["text"]);

  unsubscribeText();
  unsubscribeText();
  registry.setReady(textKey, { data: { value: "next" } });
  assert.deepEqual(calls, ["text"]);

  registry.registerReader(counterKey);
  registry.setReady(counterKey, { data: { value: 1 } });
  assert.deepEqual(calls, ["text", "counter"]);
});

test("MatterRegistry marks active entries stale and deleted", () => {
  const registry = new MatterRegistry();
  const key = {
    context: "/root/text_context",
    matterId: "text_buffer",
    readMode: null,
  };

  registry.registerReader(key);
  registry.setReady(key, { data: { value: "hello" } });
  registry.markStale(key, {
    event: "matter_written",
    matterId: "text_buffer",
    revision: 3,
    substanceMode: "brique",
    sourceIntentionId: "i-write",
  });

  assert.equal(registry.getSnapshot(key).status, "stale");
  assert.equal(registry.getSnapshot(key).revision, 3);
  assert.equal(registry.getSnapshot(key).lastEvent?.event, "matter_written");

  registry.markDeleted(key, {
    event: "matter_deleted",
    matterId: "text_buffer",
    revision: 4,
    substanceMode: "brique",
    sourceIntentionId: "i-delete",
  });

  assert.equal(registry.getSnapshot(key).status, "deleted");
  assert.equal(registry.getSnapshot(key).data, null);
  assert.equal(registry.getSnapshot(key).payload, null);
  assert.equal(registry.getSnapshot(key).lastEvent?.event, "matter_deleted");
});

test("PulseRuntime owns an active MatterRegistry and clears it on teardown", () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const key = {
    context: "/root/text_context",
    matterId: "text_buffer",
    readMode: null,
  };

  pulse.matter.registerReader(key);
  pulse.matter.setReady(key, { data: { value: "hello" } });

  assert.equal(pulse.matter.has(key), true);

  pulse.teardown();

  assert.equal(pulse.matter.has(key), false);
  assert.equal(pulse.matter.getSnapshot(key).status, "idle");
});

test("PulseRuntime matter.read emits canonical matter intention and updates snapshot", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const key = {
    context: "/root/text_context",
    matterId: "text_buffer",
    readMode: "data|brique",
  };

  pulse.matter.registerReader(key);
  const read = pulse.matter.read(key);

  assert.equal(pulse.matter.getSnapshot(key).status, "loading");
  assert.equal(transport.sent.length, 1);
  assert.equal(transport.sent[0].kind, "intention");
  assert.equal(transport.sent[0].intention.to.context, "/root/text_context");
  assert.equal(transport.sent[0].intention.to.cap, "matter.read");
  assert.equal(transport.sent[0].intention.to.type, "matter");
  assert.deepEqual(transport.sent[0].intention.correlation, {
    root_intention_id: transport.sent[0].intention.intention_id,
    parent_intention_id: null,
  });
  assert.equal(transport.sent[0].intention.from.context, "@ui_main:/matter");
  assert.deepEqual(transport.sent[0].intention.params, {
    matter_id: "text_buffer",
    read_mode: "data|brique",
  });

  transport.receive(matterResponse(transport.sent[0].intention.intention_id, {
    matter_id: "text_buffer",
    data: { value: "hello" },
    revision: 7,
  }));

  const snapshot = await read;
  assert.equal(snapshot.status, "ready");
  assert.deepEqual(snapshot.data, { value: "hello" });
  assert.equal(snapshot.revision, 7);

  pulse.teardown();
});

test("PulseRuntime matter.read forwards and isolates byte or line ranges", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({ transportManager: manager, transportName: "default" });
  const key = {
    context: "/root/log_context",
    matterId: "conversation",
    readMode: "data",
    dataRange: { unit: "lines" as const, tail: 20 },
  };

  pulse.matter.registerReader(key);
  const read = pulse.matter.read(key);
  assert.deepEqual(transport.sent[0].intention.params, {
    matter_id: "conversation",
    read_mode: "data",
    data_range: { unit: "lines", tail: 20 },
  });
  assert.notEqual(
    pulse.matter.getSnapshot(key),
    pulse.matter.getSnapshot({ ...key, dataRange: { unit: "lines", tail: 10 } })
  );

  transport.receive(matterResponse(transport.sent[0].intention.intention_id, {
    matter_id: "conversation",
    data: { kind: "inline", bytes: "last lines" },
  }));
  await read;
  pulse.teardown();
});

test("PulseRuntime matter.read streams Brique HTTP lease handles", async () => {
  const originalFetch = globalThis.fetch;
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const key = {
    context: "/root/stream_context",
    matterId: "stream_payload",
    readMode: null,
  };

  globalThis.fetch = async (input, init) => {
    assert.equal(
      String(input),
      "http://127.0.0.1:18204/substance/read-1"
    );
	assert.equal(new Headers(init?.headers).get("Authorization"), "Bearer secret");

    return new Response(new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(new Uint8Array([1, 2]));
        controller.enqueue(new Uint8Array([3, 4]));
        controller.close();
      },
    }));
  };

  try {
    pulse.matter.registerReader(key);
    const read = pulse.matter.read(key);

    transport.receive(matterResponse(transport.sent[0].intention.intention_id, {
      matter_id: "stream_payload",
      data: {
        kind: "http",
        http: {
          base_url: "http://127.0.0.1:18204",
          path: "/substance/read-1",
          tok: "secret",
        },
      },
    }));

    const snapshot = await read;
    assert.equal(snapshot.status, "ready");
    assert.deepEqual(snapshot.data, new Uint8Array([1, 2, 3, 4]));
    assert.equal(snapshot.streamBytesReceived, 4);
    assert.equal(snapshot.streamChunksReceived, 2);
  } finally {
    globalThis.fetch = originalFetch;
    pulse.teardown();
  }
});

test("PulseRuntime aborts an HTTP lease that exceeds its declared size", async () => {
  const originalFetch = globalThis.fetch;
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({ transportManager: manager, transportName: "default" });
  const key = { context: "/root/stream_context", matterId: "bounded", readMode: null };
  let cancelled = false;

  globalThis.fetch = async () => new Response(new ReadableStream<Uint8Array>({
    start(controller) {
      controller.enqueue(new Uint8Array([1, 2, 3]));
    },
    cancel() { cancelled = true; },
  }));

  try {
    pulse.matter.registerReader(key);
    const read = pulse.matter.read(key);
    transport.receive(matterResponse(transport.sent[0].intention.intention_id, {
      matter_id: "bounded",
      data: { kind: "http", http: {
        base_url: "http://127.0.0.1:18204", path: "/substance/bounded", tok: "secret", total_bytes: 2,
      } },
    }));
    const snapshot = await read;
    assert.equal(snapshot.status, "error");
    assert.equal(cancelled, true);
    assert.equal(snapshot.streamBytesReceived, 0);
  } finally {
    globalThis.fetch = originalFetch;
    pulse.teardown();
  }
});

test("PulseRuntime uploads a Matter lease with Bearer and signed digest parameters", async () => {
  const originalFetch = globalThis.fetch;
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({ transportManager: manager, transportName: "default" });
  let uploaded = "";
  globalThis.fetch = async (input, init) => {
    assert.equal(String(input), "https://engine.example/brique/substance/write-1");
    assert.equal(init?.method, "PUT");
    assert.equal(new Headers(init?.headers).get("Authorization"), "Bearer upload-secret");
    uploaded = String(init?.body);
    return new Response(JSON.stringify({ ok: true, revision: 4, message_sha256: "ab" }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  };

  try {
    const write = pulse.matter.writeHTTP({
      context: "/root/files", matterId: "document", body: "new-data",
      expectedRevision: 3, expectedSHA256: "a".repeat(64),
    });
    assert.deepEqual(transport.sent[0].intention.params, {
      matter_id: "document", http_data: true, expected_revision: 3, expected_sha256: "a".repeat(64),
    });
    transport.receive(matterResponse(transport.sent[0].intention.intention_id, {
      ok: true,
      matter_id: "document",
      http_data: {
        base_url: "https://engine.example/brique",
        path: "/substance/write-1",
        tok: "upload-secret",
        method: "PUT",
      },
    }));
    assert.deepEqual(await write, { ok: true, revision: 4, message_sha256: "ab" });
    assert.equal(uploaded, "new-data");
  } finally {
    globalThis.fetch = originalFetch;
    pulse.teardown();
  }
});

test("MatterRegistry resets stream counters when a new read starts", () => {
  const registry = new MatterRegistry();
  const key = {
    context: "/root/stream_context",
    matterId: "stream_payload",
    readMode: null,
  };

  registry.registerReader(key);
  registry.setStreaming(key);
  registry.appendChunk(key, new Uint8Array([1, 2, 3]));

  assert.equal(registry.getSnapshot(key).streamBytesReceived, 3);
  assert.equal(registry.getSnapshot(key).streamChunksReceived, 1);
  assert.equal(registry.getSnapshot(key).data, null, "partial bytes are not repeatedly concatenated");

  registry.setLoading(key);

  const snapshot = registry.getSnapshot(key);
  assert.equal(snapshot.status, "loading");
  assert.equal(snapshot.data, null);
  assert.equal(snapshot.payload, null);
  assert.equal(snapshot.streamBytesReceived, 0);
  assert.equal(snapshot.streamChunksReceived, 0);
});

test("PulseRuntime matter.read stores refused responses as snapshot errors", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const key = {
    context: "/root/text_context",
    matterId: "missing",
    readMode: null,
  };

  pulse.matter.registerReader(key);
  const read = pulse.matter.read(key);

  transport.receive(matterResponse(
    transport.sent[0].intention.intention_id,
    {},
    "error",
    {
      code: "refused",
      message: "matter not in runtime catalog",
    }
  ));

  await assert.rejects(read);
  assert.equal(pulse.matter.getSnapshot(key).status, "error");
  assert.deepEqual(pulse.matter.getSnapshot(key).error, {
    code: "refused",
    message: "matter not in runtime catalog",
  });

  pulse.teardown();
});

test("PulseRuntime matter.acquireReader deduplicates active reads", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const key = {
    context: "/root/text_context",
    matterId: "text_buffer",
    readMode: null,
  };

  pulse.matter.acquireReader(key);
  pulse.matter.acquireReader(key);

  assert.equal(pulse.matter.getReaderCount(key), 2);
  assert.equal(transport.sent.length, 1);
  assert.equal(transport.sent[0].intention.to.cap, "matter.read");
  assert.equal(pulse.matter.getReadRequestCount(key), 1);
  assert.equal(pulse.matter.hasPendingRead(key), true);

  transport.receive(matterResponse(transport.sent[0].intention.intention_id, {
    data: { value: "shared" },
    revision: 1,
  }));

  await waitForMicrotasks();
  assert.equal(pulse.matter.getSnapshot(key).status, "ready");
  assert.deepEqual(pulse.matter.getSnapshot(key).data, { value: "shared" });
  assert.equal(pulse.matter.hasPendingRead(key), false);

  pulse.teardown();
});

test("PulseRuntime matter.releaseReader prevents late reads from recreating state", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const key = {
    context: "/root/text_context",
    matterId: "text_buffer",
    readMode: null,
  };

  pulse.matter.acquireReader(key);
  const intentionId = transport.sent[0].intention.intention_id;
  pulse.matter.releaseReader(key);

  assert.equal(pulse.matter.has(key), false);

  transport.receive(matterResponse(intentionId, {
    data: { value: "late" },
    revision: 2,
  }));

  await waitForMicrotasks();
  assert.equal(pulse.matter.has(key), false);

  pulse.teardown();
});

test("PulseRuntime matter reacquire after full release starts a new read and ignores the old response", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const key = {
    context: "/root/text_context",
    matterId: "text_buffer",
    readMode: null,
  };

  pulse.matter.acquireReader(key);
  const oldReadId = transport.sent[0].intention.intention_id;
  pulse.matter.releaseReader(key);

  assert.equal(pulse.matter.has(key), false);

  pulse.matter.acquireReader(key);
  const newReadId = transport.sent[1].intention.intention_id;

  assert.notEqual(newReadId, oldReadId);
  assert.equal(transport.sent.length, 2);
  assert.equal(pulse.matter.getSnapshot(key).status, "loading");

  transport.receive(matterResponse(oldReadId, {
    data: { value: "old" },
    revision: 1,
  }));
  await waitForMicrotasks();

  assert.equal(pulse.matter.getSnapshot(key).status, "loading");
  assert.equal(pulse.matter.getSnapshot(key).data, null);

  transport.receive(matterResponse(newReadId, {
    data: { value: "new" },
    revision: 2,
  }));
  await waitForMicrotasks();

  assert.equal(pulse.matter.getSnapshot(key).status, "ready");
  assert.deepEqual(pulse.matter.getSnapshot(key).data, { value: "new" });
  assert.equal(pulse.matter.getSnapshot(key).revision, 2);

  pulse.teardown();
});

test("PulseRuntime matter.subscribe stores returned sub_id", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const key = {
    context: "/root/text_context",
    matterId: "text_buffer",
    readMode: null,
  };

  const subscribe = pulse.matter.subscribe(key);

  assert.equal(transport.sent.length, 1);
  assert.equal(transport.sent[0].intention.to.cap, "matter.subscribe");
  assert.deepEqual(transport.sent[0].intention.params, {
    matter_id: "text_buffer",
  });

  transport.receive(matterResponse(transport.sent[0].intention.intention_id, {
    ok: true,
    matter_id: "text_buffer",
    sub_id: "sub-1",
    substance_mode: "brique",
  }));

  const snapshot = await subscribe;
  assert.equal(snapshot.subscribed, true);
  assert.equal(snapshot.subId, "sub-1");
  assert.equal(pulse.matter.getSubscriberCount(key), 1);

  pulse.teardown();
});

test("PulseRuntime matter.acquireSubscription shares Brique subscription", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const key = {
    context: "/root/text_context",
    matterId: "text_buffer",
    readMode: null,
  };

  pulse.matter.acquireSubscription(key);
  pulse.matter.acquireSubscription(key);

  assert.equal(pulse.matter.getSubscriberCount(key), 2);
  assert.equal(transport.sent.length, 1);
  assert.equal(transport.sent[0].intention.to.cap, "matter.subscribe");

  transport.receive(matterResponse(transport.sent[0].intention.intention_id, {
    matter_id: "text_buffer",
    sub_id: "sub-1",
  }));
  await waitForMicrotasks();

  assert.equal(pulse.matter.getSnapshot(key).subId, "sub-1");

  pulse.matter.releaseSubscription(key);
  assert.equal(pulse.matter.getSubscriberCount(key), 1);
  assert.equal(transport.sent.length, 1);

  pulse.matter.releaseSubscription(key);
  assert.equal(transport.sent.length, 2);
  assert.equal(transport.sent[1].intention.to.cap, "matter.unsubscribe");

  transport.receive(matterResponse(transport.sent[1].intention.intention_id, {
    matter_id: "text_buffer",
    sub_id: "sub-1",
    removed: true,
  }));
  await waitForMicrotasks();

  assert.equal(pulse.matter.has(key), false);

  pulse.teardown();
});

test("PulseRuntime matter.acquireSubscription cleans up late subscribe responses", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const key = {
    context: "/root/text_context",
    matterId: "text_buffer",
    readMode: null,
  };

  pulse.matter.acquireSubscription(key);
  const subscribeIntentionId = transport.sent[0].intention.intention_id;
  pulse.matter.releaseSubscription(key);

  assert.equal(pulse.matter.has(key), false);

  transport.receive(matterResponse(subscribeIntentionId, {
    matter_id: "text_buffer",
    sub_id: "sub-late",
  }));
  await waitForMicrotasks();

  assert.equal(transport.sent.length, 2);
  assert.equal(transport.sent[1].intention.to.cap, "matter.unsubscribe");
  assert.deepEqual(transport.sent[1].intention.params, {
    matter_id: "text_buffer",
    sub_id: "sub-late",
  });

  transport.receive(matterResponse(transport.sent[1].intention.intention_id, {
    matter_id: "text_buffer",
    sub_id: "sub-late",
    removed: true,
  }));
  await waitForMicrotasks();

  assert.equal(pulse.matter.has(key), false);

  pulse.teardown();
});

test("PulseRuntime matter.unsubscribe clears subscription state", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const key = {
    context: "/root/text_context",
    matterId: "text_buffer",
    readMode: null,
  };

  const subscribe = pulse.matter.subscribe(key);
  transport.receive(matterResponse(transport.sent[0].intention.intention_id, {
    ok: true,
    matter_id: "text_buffer",
    sub_id: "sub-1",
  }));
  await subscribe;

  const unsubscribe = pulse.matter.unsubscribe({
    ...key,
    subId: "sub-1",
  });

  assert.equal(transport.sent.length, 2);
  assert.equal(transport.sent[1].intention.to.cap, "matter.unsubscribe");
  assert.deepEqual(transport.sent[1].intention.params, {
    matter_id: "text_buffer",
    sub_id: "sub-1",
  });

  transport.receive(matterResponse(transport.sent[1].intention.intention_id, {
    ok: true,
    matter_id: "text_buffer",
    sub_id: "sub-1",
    removed: true,
  }));

  const snapshot = await unsubscribe;
  assert.equal(snapshot.subscribed, false);
  assert.equal(snapshot.subId, null);
  assert.equal(pulse.matter.has(key), false);

  pulse.teardown();
});

test("PulseRuntime builds UI-origin intentions from pathUI", () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });

  const intention = pulse.createUIIntention({
    to: {
      context: "/root/text_context",
      cap: "set_text",
      type: "user",
    },
    targetPathUI: "/text/result",
    params: { value: "hello" },
  });

  assert.equal(intention.await_response, true);
  assert.deepEqual(intention.to, {
    context: "/root/text_context",
    cap: "set_text",
    type: "user",
  });
  assert.deepEqual(intention.from, {
    context: "@ui_main:/text/result",
    cap: "ui",
    type: "user",
  });
  assert.deepEqual(intention.identity, {
    id: "pulse-ui",
    kind: "ui",
  });
  assert.deepEqual(intention.params, { value: "hello" });

  pulse.teardown();
});

test("PulseRuntime UI-origin intention supports source path and custom identity", () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
    identity: {
      id: "sandbox-user",
      kind: "human",
    },
  });

  const intention = pulse.createUIIntention({
    to: {
      context: "/root/text_context",
      cap: "set_text",
      type: "user",
    },
    sourcePathUI: "/toolbar/input",
    targetPathUI: "/text/result",
  });

  assert.equal(intention.from.context, "@ui_main:/toolbar/input");
  assert.deepEqual(intention.identity, {
    id: "sandbox-user",
    kind: "human",
  });

  pulse.teardown();
});

test("PulseRuntime emits UI-origin intention and binds target path", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
    uiName: "panel",
  });

  const intentionId = await pulse.emitUIIntention({
    to: {
      context: "/root/text_context",
      cap: "set_text",
      type: "user",
    },
    targetPathUI: "/text/result",
    params: { value: "hello" },
  });

  assert.equal(transport.sent.length, 1);
  assert.equal(transport.sent[0].kind, "intention");
  assert.equal(transport.sent[0].intention.intention_id, intentionId);
  assert.equal(transport.sent[0].intention.from.context, "@ui_panel:/text/result");
  assert.equal(pulse.getIntentionIdForPath("/text/result"), intentionId);

  pulse.teardown();
});

test("PulseRuntime dispatches matter_written event to matching subscription", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const key = {
    context: "/root/text_context",
    matterId: "text_buffer",
    readMode: null,
  };

  const subscribe = pulse.matter.subscribe(key);
  transport.receive(matterResponse(transport.sent[0].intention.intention_id, {
    ok: true,
    matter_id: "text_buffer",
    sub_id: "sub-1",
  }));
  await subscribe;

  transport.receive(matterEvent("matter_written", "text_buffer", {
    sub_id: "sub-1",
    revision: 9,
    source_intention_id: "i-write",
  }));

  const snapshot = pulse.matter.getSnapshot(key);
  assert.equal(snapshot.status, "stale");
  assert.equal(snapshot.revision, 9);
  assert.equal(snapshot.lastEvent?.event, "matter_written");
  assert.equal(snapshot.lastEvent?.sourceIntentionId, "i-write");

  pulse.teardown();
});

test("PulseRuntime dispatches matter_deleted event to matching subscription", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const key = {
    context: "/root/text_context",
    matterId: "text_buffer",
    readMode: null,
  };

  pulse.matter.registerReader(key);
  pulse.matter.setReady(key, { data: { value: "hello" } });
  pulse.matter.setSubscription(key, "sub-1");

  transport.receive(matterEvent("matter_deleted", "text_buffer", {
    sub_id: "sub-1",
    revision: 10,
  }));

  const snapshot = pulse.matter.getSnapshot(key);
  assert.equal(snapshot.status, "deleted");
  assert.equal(snapshot.data, null);
  assert.equal(snapshot.payload, null);
  assert.equal(snapshot.lastEvent?.event, "matter_deleted");

  pulse.teardown();
});

test("PulseRuntime handles append metadata and explicitly acknowledges durable events", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({ transportManager: manager, transportName: "default" });
  const key = { context: "/root/text_context", matterId: "text_buffer", readMode: null };

  const subscribing = pulse.matter.subscribe({ ...key, durable: true });
  assert.deepEqual(transport.sent[0].intention.params, {
    matter_id: "text_buffer",
    durable: true,
  });
  transport.receive(matterResponse(transport.sent[0].intention.intention_id, {
    ok: true,
    matter_id: "text_buffer",
    sub_id: "sub-durable",
    durable: true,
  }));
  await subscribing;

  transport.receive(matterEvent("matter_appended", "text_buffer", {
    sub_id: "sub-durable",
    event_id: "event-1",
    revision: "1798765432109876543",
    byte_offset: 10,
    byte_length: 4,
    total_bytes: 14,
    op: "append",
    line_offset: 2,
    line_length: 1,
    total_lines: 3,
  }));
  const event = pulse.matter.getSnapshot(key).lastEvent;
  assert.equal(event?.event, "matter_appended");
  assert.equal(event?.revision, "1798765432109876543");
  assert.equal(event?.byteOffset, 10);
  assert.equal(event?.totalBytes, 14);
  assert.equal(event?.op, "append");
  assert.equal(event?.totalLines, 3);

  const acknowledging = pulse.matter.acknowledgeEvent(event!);
  assert.equal(transport.sent[1].intention.to.cap, "matter.subscription.ack");
  assert.deepEqual(transport.sent[1].intention.params, {
    sub_id: "sub-durable",
    event_id: "event-1",
  });
  transport.receive(matterResponse(transport.sent[1].intention.intention_id, {
    ok: true,
    sub_id: "sub-durable",
    event_id: "event-1",
    removed: true,
  }));
  await acknowledging;
  pulse.teardown();
});

test("PulseRuntime ignores matter events for inactive matters", () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const key = {
    context: "/root/text_context",
    matterId: "text_buffer",
    readMode: null,
  };

  transport.receive(matterEvent("matter_written", "text_buffer", {
    sub_id: "missing-sub",
    revision: 1,
  }));

  assert.equal(pulse.matter.has(key), false);
  assert.equal(pulse.matter.getSnapshot(key).status, "idle");

  pulse.teardown();
});

test("PulseRuntime does not apply ambiguous matter events by matter_id only", () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const textKey = {
    context: "/root/text_context",
    matterId: "shared",
    readMode: null,
  };
  const counterKey = {
    context: "/root/counter_context",
    matterId: "shared",
    readMode: null,
  };

  pulse.matter.registerReader(textKey);
  pulse.matter.registerReader(counterKey);
  pulse.matter.setReady(textKey, { data: { value: "text" } });
  pulse.matter.setReady(counterKey, { data: { value: 1 } });

  transport.receive(matterEvent("matter_written", "shared", {
    revision: 2,
  }));

  assert.equal(pulse.matter.getSnapshot(textKey).status, "ready");
  assert.equal(pulse.matter.getSnapshot(counterKey).status, "ready");

  pulse.teardown();
});

test("displayMode has default value, updates, notifies, and resets", () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  const changes: string[] = [];

  assert.equal(pulse.getDisplayMode(), "idle");
  pulse.subscribeToDisplayMode((mode) => changes.push(mode));
  pulse.setDisplayMode("workspace");

  assert.equal(pulse.getDisplayMode(), "workspace");
  assert.deepEqual(changes, ["workspace"]);

  pulse.clearProjection();
  assert.equal(pulse.getDisplayMode(), "idle");
  assert.deepEqual(changes, ["workspace", "idle"]);
  pulse.teardown();
});

function matterResponse(
  intentionId: string,
  payload: Record<string, unknown>,
  status = "ok",
  error?: {
    code?: string;
    message?: string;
  }
) {
  return {
    kind: "response" as const,
    ts: "2026-04-25T00:00:00.000Z",
    response: {
      intention_id: intentionId,
      to: {
        context: "@ui_main:/matter",
        cap: "ui",
        type: "user",
      },
      from: {
        context: "/root/text_context",
        cap: "matter.read",
        type: "matter",
      },
      identity: {
        id: "brique",
      },
      status,
      payload,
      error,
    },
  };
}

function matterEvent(
  event: "matter_written" | "matter_deleted" | "matter_appended" | "matter_truncated",
  matterId: string,
  params: Record<string, unknown> = {}
) {
  return {
    kind: "intention" as const,
    ts: "2026-04-25T00:00:00.000Z",
    intention: {
      intention_id: `evt-${event}-${matterId}`,
      await_response: false,
      to: {
        context: "@ui_main:/matter",
        cap: "ui",
        type: "user",
      },
      from: {
        context: "/root/text_context",
        cap: "matter_event",
        type: "matter",
      },
      identity: {
        id: "brique",
      },
      params: {
        event,
        matter_id: matterId,
        substance_mode: "brique",
        ...params,
      },
    },
  };
}

function waitForMicrotasks(): Promise<void> {
  return new Promise((resolve) => {
    setImmediate(resolve);
  });
}

test("TransportManager uses default/named transports and throws for unknown names", () => {
  const manager = new TransportManager();
  const first = new ManualTransport();
  const second = new ManualTransport();

  manager.register("first", first);
  manager.register("second", second);

  assert.equal(manager.get(), first);
  assert.equal(manager.get("second"), second);
  assert.throws(() => manager.get("missing"), /Transport not found/);

  manager.clear();
  assert.equal(first.closed, true);
  assert.equal(second.closed, true);
});

test("PulseRuntime uses default transport when no transportName is provided", async () => {
  const first = new ManualTransport();
  const second = new ManualTransport();
  const manager = new TransportManager();
  manager.register("first", first);
  manager.register("second", second);

  const pulse = new PulseRuntime({ transportManager: manager });
  await pulse.emitIntention(sampleIntentionInput());

  assert.equal(first.sent.length, 1);
  assert.equal(second.sent.length, 0);
  pulse.teardown();
});

test("PulseRuntime exposes default UI runtime identity", () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });

  assert.equal(pulse.ui.getName(), "main");
  assert.equal(pulse.ui.getAddressPrefix(), "@ui_main");
  assert.equal(pulse.ui.addressForPath("/text/result"), "@ui_main:/text/result");
  assert.equal(pulse.ui.addressForPath("text/result"), "@ui_main:/text/result");

  pulse.teardown();
});

test("PulseRuntime supports custom UI runtime identity", () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
    uiName: "panel",
  });

  assert.equal(pulse.ui.getName(), "panel");
  assert.equal(pulse.ui.getAddressPrefix(), "@ui_panel");
  assert.equal(pulse.ui.addressForPath("/slot"), "@ui_panel:/slot");

  pulse.teardown();
});

test("PulseRuntime supports explicit UI address prefix", () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
    uiName: "panel",
    uiAddressPrefix: "custom_panel",
  });

  assert.equal(pulse.ui.getName(), "panel");
  assert.equal(pulse.ui.getAddressPrefix(), "@custom_panel");
  assert.equal(pulse.ui.addressForPath("slot"), "@custom_panel:/slot");

  pulse.teardown();
});

test("PulseRuntime uses named transport and throws for unknown transport", async () => {
  const first = new ManualTransport();
  const second = new ManualTransport();
  const manager = new TransportManager();
  manager.register("first", first);
  manager.register("second", second);

  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "second",
  });
  await pulse.emitIntention(sampleIntentionInput());

  assert.equal(first.sent.length, 0);
  assert.equal(second.sent.length, 1);
  pulse.teardown();

  assert.throws(
    () =>
      new PulseRuntime({
        transportManager: manager,
        transportName: "missing",
      }),
    /Transport not found/
  );
});

test("PulseRuntime teardown closes selected transport and clears subscribers", () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
  });
  let calls = 0;

  pulse.subscribeToIntention("i-1", () => {
    calls += 1;
  });

  pulse.teardown();
  transport.receive(sampleResponse("i-1"));

  assert.equal(transport.closed, true);
  assert.equal(calls, 0);
});

test("PulseRuntime teardown rejects requests in flight without waiting for their timeout", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({
    transportManager: manager,
    transportName: "default",
    responseTimeoutMs: 60_000,
  });
  const pending = pulse.emitIntentionAndWait({
    await_response: true,
    to: { context: "/root/ctx", type: "matter", cap: "matter.read" },
    from: { context: "@ui_main:/matter", type: "user", cap: "ui" },
    params: { matter_id: "doc" },
  });
  await new Promise((resolve) => setTimeout(resolve, 0));

  pulse.teardown();

  await assert.rejects(pending, (err: unknown) => (err as { code?: string }).code === "runtime_closed");
  pulse.teardown();
});

test("MatterRegistry keeps the last complete read while a refresh is loading", () => {
  const registry = new MatterRegistry();
  const key = { context: "/root/ctx", matterId: "doc", readMode: null };
  registry.registerReader(key);
  registry.setReady(key, { data: { value: 1 }, revision: 3 });

  registry.setLoading(key);

  const snapshot = registry.getSnapshot(key);
  assert.equal(snapshot.status, "loading");
  assert.deepEqual(snapshot.data, { value: 1 });
  assert.equal(snapshot.revision, 3);
});

test("PulseRuntime routes events of two keys following one matter by sub_id", async () => {
  const transport = new ManualTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({ transportManager: manager, transportName: "default" });
  const tail = { context: "/root/ctx", matterId: "log", readMode: null, dataRange: { unit: "lines" as const, tail: 10 } };
  const head = { context: "/root/ctx", matterId: "log", readMode: null };

  const a = pulse.matter.subscribe(tail);
  transport.receive(matterResponse(transport.sent[0].intention.intention_id, { ok: true, matter_id: "log", sub_id: "sub-a" }));
  await a;
  const b = pulse.matter.subscribe(head);
  transport.receive(matterResponse(transport.sent[1].intention.intention_id, { ok: true, matter_id: "log", sub_id: "sub-b" }));
  await b;

  transport.receive(matterEvent("matter_written", "log", { sub_id: "sub-b", revision: 5 }));
  assert.equal(pulse.matter.getSnapshot(head).status, "stale");
  assert.notEqual(pulse.matter.getSnapshot(tail).status, "stale");
  transport.receive(matterEvent("matter_written", "log", { sub_id: "sub-a", revision: 6 }));
  assert.equal(pulse.matter.getSnapshot(tail).status, "stale");

  pulse.teardown();
});

class StatefulTransport extends ManualTransport {
  private readonly listeners = new Set<(state: "connected" | "disconnected") => void>();
  subscribeToConnectionState(cb: (state: "connected" | "disconnected") => void) {
    this.listeners.add(cb);
    return () => { this.listeners.delete(cb); };
  }
  setState(state: "connected" | "disconnected") {
    for (const cb of this.listeners) cb(state);
  }
}

test("PulseRuntime rejects requests in flight when the connection is lost", async () => {
  const transport = new StatefulTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({ transportManager: manager, transportName: "default", responseTimeoutMs: 60_000 });
  transport.setState("connected");

  const read = pulse.matter.read({ context: "/root/ctx", matterId: "doc" });
  const outcome = read.then(() => "answered", (err) => (err as { code?: string }).code);
  await new Promise((resolve) => setTimeout(resolve, 10));
  transport.setState("disconnected");

  assert.equal(await outcome, "connection_lost");
  assert.equal(pulse.matter.hasPendingRead({ context: "/root/ctx", matterId: "doc" }), false);
  pulse.teardown();
});

// T-14: a write that was on the wire when the connection dropped has an unknown outcome.
// Pulse says so, never resends it on its own, and does not let a late answer turn it into a success.
test("PulseRuntime never resends a lost write and ignores its late answer", async () => {
  const transport = new StatefulTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({ transportManager: manager, transportName: "default", responseTimeoutMs: 60_000 });
  transport.setState("connected");

  const write = pulse.emitIntentionAndWait({
    await_response: true,
    to: { context: "/root/ctx", type: "matter", cap: "matter.write" },
    from: { context: "@ui_main:/matter", type: "user", cap: "ui" },
    params: { matter_id: "doc", data: "payload" },
  });
  const outcome = write.then(() => "answered", (err) => (err as { code?: string }).code);
  await new Promise((resolve) => setTimeout(resolve, 10));
  const lostId = transport.sent[0].intention.intention_id;

  transport.setState("disconnected");
  assert.equal(await outcome, "connection_lost", "a lost write must report an unknown outcome");

  transport.setState("connected");
  await new Promise((resolve) => setTimeout(resolve, 50));
  const sentOnce = transport.sent.filter((message) => message.kind === "intention" && message.intention.intention_id === lostId);
  assert.equal(sentOnce.length, 1, "the lost write was sent again without the caller asking");
  assert.equal(
    transport.sent.filter((message) => message.kind === "intention" && message.intention.to.cap === "matter.write").length,
    1,
    "a business write was retried implicitly"
  );

  // The engine may have executed it and answered after the cut: that answer must go nowhere.
  assert.doesNotThrow(() => transport.receive(sampleResponse(lostId)));
  assert.equal(await outcome, "connection_lost");
  pulse.teardown();
});

test("PulseRuntime cancels an active Matter HTTP reader when the connection is lost", async () => {
  const originalFetch = globalThis.fetch;
  const transport = new StatefulTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({ transportManager: manager, transportName: "default" });
  const key = { context: "/root/ctx", matterId: "large", readMode: null };
  let fetchAborted = false;
  let readerCancelled = false;

  globalThis.fetch = async (_input, init) => {
    init?.signal?.addEventListener("abort", () => { fetchAborted = true; });
    return new Response(new ReadableStream<Uint8Array>({
      pull() {},
      cancel() { readerCancelled = true; },
    }));
  };

  try {
    transport.setState("connected");
    pulse.matter.registerReader(key);
    const read = pulse.matter.read(key);
    transport.receive(matterResponse(transport.sent[0].intention.intention_id, {
      matter_id: "large",
      data: {
        kind: "http",
        http: { base_url: "http://127.0.0.1:18204", path: "/substance/large", tok: "secret" },
      },
    }));
    await new Promise((resolve) => setTimeout(resolve, 0));

    transport.setState("disconnected");
    await read;

    assert.equal(fetchAborted, true);
    assert.equal(readerCancelled, true);
  } finally {
    globalThis.fetch = originalFetch;
    pulse.teardown();
  }
});

// T-17: reading a large Matter by HTTP must cost a number of copies that does not
// grow with the number of chunks. The size is doubled four times with fixed-size
// chunks: every byte must be copied the same small number of times each time
// (once when the chunk is owned, once when the result is assembled), so the
// copied volume doubles with the size instead of quadrupling.
test("PulseRuntime copies each streamed byte a constant number of times as sizes double", async () => {
  const originalFetch = globalThis.fetch;
  const originalSlice = Uint8Array.prototype.slice;
  const originalSet = Uint8Array.prototype.set;
  let copied = 0;
  let counting = false;
  Uint8Array.prototype.slice = function (this: Uint8Array, ...args: [number?, number?]) {
    const result = originalSlice.apply(this, args);
    if (counting) copied += result.length;
    return result;
  } as typeof Uint8Array.prototype.slice;
  Uint8Array.prototype.set = function (this: Uint8Array, source: ArrayLike<number>, offset?: number) {
    if (counting) copied += source.length;
    return originalSet.call(this, source, offset);
  } as typeof Uint8Array.prototype.set;

  const chunkBytes = 64 * 1024;
  const measurements: Array<{ size: number; copied: number }> = [];
  try {
    for (const size of [1, 2, 4, 8].map((mebibytes) => mebibytes * 1024 * 1024)) {
      const transport = new StatefulTransport();
      const manager = new TransportManager();
      manager.register("default", transport);
      const pulse = new PulseRuntime({ transportManager: manager, transportName: "default" });
      const key = { context: "/root/ctx", matterId: "stream", readMode: null };
      globalThis.fetch = async () => {
        let sent = 0;
        return new Response(new ReadableStream<Uint8Array>({
          pull(controller) {
            if (sent >= size) { controller.close(); return; }
            controller.enqueue(new Uint8Array(chunkBytes).fill(7));
            sent += chunkBytes;
          },
        }));
      };
      transport.setState("connected");
      pulse.matter.registerReader(key);
      const read = pulse.matter.read(key);
      transport.receive(matterResponse(transport.sent[0].intention.intention_id, {
        matter_id: "stream",
        data: { kind: "http", http: { base_url: "http://127.0.0.1:18204", path: "/substance/stream", tok: "secret" } },
      }));
      copied = 0;
      counting = true;
      await read;
      for (let attempt = 0; attempt < 400 && pulse.matter.getSnapshot(key).status !== "ready"; attempt++) {
        await new Promise((resolve) => setTimeout(resolve, 5));
      }
      counting = false;
      assert.equal(pulse.matter.getSnapshot(key).status, "ready", `a ${size} byte stream did not complete`);
      measurements.push({ size, copied });
      pulse.teardown();
    }
  } finally {
    counting = false;
    Uint8Array.prototype.slice = originalSlice;
    Uint8Array.prototype.set = originalSet;
    globalThis.fetch = originalFetch;
  }

  for (const { size, copied: bytes } of measurements) {
    assert.ok(bytes >= size, `copied ${bytes} bytes for ${size}: fewer than the payload itself`);
    assert.ok(bytes <= 2.5 * size, `copied ${bytes} bytes for ${size}: more than the constant two copies per byte`);
  }
  for (let index = 1; index < measurements.length; index++) {
    const growth = measurements[index].copied / measurements[index - 1].copied;
    assert.ok(growth > 1.8 && growth < 2.2, `doubling the size multiplied the copied volume by ${growth.toFixed(2)}, not 2`);
  }
});

test("PulseRuntime creates a fresh subscription and rereads after a reconnection", async () => {
  const transport = new StatefulTransport();
  const manager = new TransportManager();
  manager.register("default", transport);
  const pulse = new PulseRuntime({ transportManager: manager, transportName: "default" });
  const key = { context: "/root/ctx", matterId: "doc", readMode: null };
  transport.setState("connected");

  const subscribed = pulse.matter.subscribe(key);
  transport.receive(matterResponse(transport.sent[0].intention.intention_id, { ok: true, matter_id: "doc", sub_id: "sub-1" }));
  await subscribed;
  pulse.matter.registerReader(key);
  pulse.matter.setReady(key, { data: { v: 1 }, revision: 1 });

  transport.setState("disconnected");
  assert.equal(pulse.matter.getSnapshot(key).subId, null, "the lost channel no longer owns the old subscription");
  const before = transport.sent.length;
  transport.setState("connected");
  await new Promise((resolve) => setTimeout(resolve, 10));

  const resent = transport.sent.slice(before).map((m) => m.kind === "intention" ? m.intention : null);
  const subscribe = resent.find((i) => i?.to.cap === "matter.subscribe");
  assert.equal(subscribe?.params?.sub_id, undefined, "a sub_id from the lost channel is never reused");
  assert.ok(resent.some((i) => i?.to.cap === "matter.read"), "the held key is read again");
  assert.deepEqual(pulse.matter.getSnapshot(key).data, { v: 1 }, "previous data stays while reading");

  if (!subscribe) throw new Error("missing replacement subscription");
  transport.receive(matterResponse(subscribe.intention_id, { ok: true, matter_id: "doc", sub_id: "sub-2" }));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(pulse.matter.getSnapshot(key).subId, "sub-2");
  pulse.teardown();
});

test("FlowRegistry purges refused responses and unanswered intentions after TTL (I-07)", async () => {
  const registry = new FlowRegistry(100, 30);
  const refused = {
    ...sampleResponse("i-refused"),
    response: { ...sampleResponse("i-refused").response, status: "refused" },
  };
  const intention = (id: string, awaitResponse: boolean) => ({
    kind: "intention" as const,
    ts: "2026-04-25T00:00:00.000Z",
    intention: { ...sampleIntentionInput(), intention_id: id, await_response: awaitResponse },
  });
  registry.update("i-refused", refused as never);
  registry.update("i-event", intention("i-event", false) as never);
  registry.update("i-waiting", intention("i-waiting", true) as never);

  await delay(60);

  assert.equal(registry.has("i-refused"), false);
  assert.equal(registry.has("i-event"), false);
  assert.equal(registry.has("i-waiting"), true);
  registry.clear();
});
