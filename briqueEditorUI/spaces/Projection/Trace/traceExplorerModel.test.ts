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
import type { TraceEvent } from "../../../Brique_Substrate/capability/typed.js";
import { buildTraceCausalGraph, collectContextIds, isInspectableTraceContext, mergeTraceEventPage, parseIntentionContent, traceCapacityContext, traceCapacityLayer, traceCapacityLayers, traceEventIntentionContent, traceEventIsAnomaly, traceEventRelations, traceEventRouteEndpoints, traceEventVisibleInLayers, traceFlowTimeRange, traceReadIsPartial, traceRouteContexts, traceScrollReachedLoadBoundary, traceSearchTimeRange, traceSearchTimeRangeBetween, traceWindowRange, traceWindowRangeBetween } from "./traceExplorerModel.js";

test("trace pagination starts only after a real scroll reaches the bottom", () => {
  assert.equal(traceScrollReachedLoadBoundary(0, 600, 500), false);
  assert.equal(traceScrollReachedLoadBoundary(0, 600, 900), false);
  assert.equal(traceScrollReachedLoadBoundary(100, 600, 900), false);
  assert.equal(traceScrollReachedLoadBoundary(220, 600, 900), true);
});

test("trace window accepts seconds, minutes, hours and days without an arbitrary maximum", () => {
  const now = 2_000_000_000;
  assert.equal(traceWindowRange(30, "s", now)?.from_ts_ns, (now - 30_000) * 1_000_000);
  assert.equal(traceWindowRange(5, "m", now)?.from_ts_ns, (now - 300_000) * 1_000_000);
  assert.equal(traceWindowRange(2, "h", now)?.from_ts_ns, (now - 7_200_000) * 1_000_000);
  assert.equal(traceWindowRange(365, "d", now)?.from_ts_ns, 1);
  assert.equal(traceWindowRange(0, "m", now), undefined);
  assert.deepEqual(traceWindowRangeBetween(5, "h", 30, "m", now), {
    from_ts_ns: (now - 18_000_000) * 1_000_000,
    to_ts_ns: (now - 1_800_000) * 1_000_000,
  });
  assert.equal(traceWindowRangeBetween(5, "m", 30, "m", now), undefined);
  assert.equal(traceWindowRangeBetween(5, "m", -1, "m", now), undefined);
  assert.equal(traceSearchTimeRange("unique-intention", 5, "m", now), undefined);
  assert.deepEqual(traceSearchTimeRange("", 5, "m", now), traceWindowRange(5, "m", now));
  assert.equal(traceSearchTimeRangeBetween("unique-intention", 5, "h", 30, "m", now), undefined);
  assert.deepEqual(traceSearchTimeRangeBetween("", 5, "h", 30, "m", now), traceWindowRangeBetween(5, "h", 30, "m", now));
});

test("trace lazy loading advances by the raw page and deduplicates stable event ids", () => {
  const first = { ts_ns: 3, event_id: "segment:3", context_id: "/root", trace_kind: "CommIngress" };
  const duplicate = { ...first };
  const older = { ts_ns: 2, event_id: "segment:2", context_id: "/root", trace_kind: "CommIngress" };
  const merged = mergeTraceEventPage([first], [duplicate, older], 500, 2);
  assert.deepEqual(merged.events, [first, older]);
  assert.equal(merged.nextOffset, 502);
  assert.equal(merged.hasMore, true);
  assert.equal(mergeTraceEventPage(merged.events, [older], 502, 2).hasMore, false);
});

test("trace anomalies include failed responses and operational rejection events", () => {
  assert.equal(traceEventIsAnomaly({ ts_ns: 1, trace_kind: "CommEgress", status: "error" }), true);
  assert.equal(traceEventIsAnomaly({ ts_ns: 2, trace_kind: "FamilyExit", error_code: "failed" }), true);
  assert.equal(traceEventIsAnomaly({ ts_ns: 3, trace_kind: "ExecutionReject" }), true);
  assert.equal(traceEventIsAnomaly({ ts_ns: 4, trace_kind: "CommIngress", status: "ok" }), false);
});

test("trace causal graph links internal and cross-context children independently of ingress and egress", () => {
  const graph = buildTraceCausalGraph([
    { ts_ns: 1, event_id: 1, context_id: "/root", trace_kind: "FamilyEnter", msg_kind: "intention", intention_id: "root", cap: "compose" },
    { ts_ns: 2, event_id: 2, context_id: "/root", trace_kind: "FamilyEnter", msg_kind: "intention", intention_id: "inside", parent_intention_id: "root", root_intention_id: "root", cap: "normalize" },
    { ts_ns: 3, event_id: 1, context_id: "/root/service", trace_kind: "CommIngress", msg_kind: "intention", intention_id: "remote", parent_intention_id: "inside", root_intention_id: "root", cap: "publish", intention_json: JSON.stringify({ params: { release: "final" }, matters: [] }) },
    { ts_ns: 4, event_id: 2, context_id: "/root/service", trace_kind: "CommEgress", msg_kind: "response", intention_id: "remote", status: "ok" },
  ]);

  assert.deepEqual(graph.roots, ["root"]);
  assert.deepEqual(graph.nodes.get("root")?.childIds, ["inside"]);
  assert.deepEqual(graph.nodes.get("inside")?.childIds, ["remote"]);
  assert.equal(graph.nodes.get("remote")?.status, "ok");
  assert.equal(graph.nodes.get("remote")?.rootId, "root");
  assert.equal(graph.nodes.get("remote")?.parentId, "inside");
  assert.deepEqual(graph.nodes.get("remote")?.contexts, ["/root/service"]);
  assert.deepEqual(
    traceEventRelations({ ts_ns: 5, trace_kind: "CommEgress", msg_kind: "response", intention_id: "remote", status: "ok" }, graph.nodes.get("remote")),
    { parentId: "inside", rootId: "root", childCount: 0 },
  );
  assert.deepEqual(
    traceEventIntentionContent({ ts_ns: 5, trace_kind: "CommEgress", msg_kind: "response", intention_id: "remote", status: "ok" }, graph.nodes.get("remote"))?.params,
    { release: "final" },
  );
});

test("trace content exposes only structured params and Matter references", () => {
  const content = parseIntentionContent(JSON.stringify({
    to: { context: "/root/workspace", cap: "matter.read", type: "matter" },
    params: { read_mode: "data" },
    matters: [
      { context: "/root/workspace", id: "source", repr: "input" },
      { context: "/root/workspace", repr: "invalid" },
    ],
  }));

  assert.deepEqual(content?.params, { read_mode: "data" });
  assert.deepEqual(content?.matters, [{ context: "/root/workspace", id: "source", repr: "input", mode: undefined }]);
  assert.equal(content?.to?.cap, "matter.read");
});

test("context collection keeps explicit nested context identifiers", () => {
  assert.deepEqual(collectContextIds({
    kind: "context",
    context: "/root",
    children: [{
      kind: "context",
      name: "workspace",
      children: [{ kind: "context", context: "/root/workspace/service", name: "service" }],
    }],
  }), ["/root", "/root/workspace", "/root/workspace/service"]);
});

test("trace capacity layer distinguishes wrapper capacities from engine plumbing", () => {
  assert.equal(traceCapacityLayer({ ts_ns: 1, trace_kind: "CommIngress", cap: "mailbox.send", type: "user" }), "wrapper");
  assert.equal(traceCapacityLayer({ ts_ns: 2, trace_kind: "MatterRead", cap: "matter.read", type: "matter" }), "engine");
  assert.equal(traceCapacityLayer({ ts_ns: 3, trace_kind: "CommEgress", cap: "ui", type: "user" }), "interface");
  assert.equal(traceCapacityLayer({ ts_ns: 4, trace_kind: "Debug" }), undefined);
  assert.deepEqual(traceCapacityLayers({ ts_ns: 5, trace_kind: "CommIngress", family: "communication", cap: "mailbox.send", type: "user", from_context: "@ui_agentic:/agentic/window", to_context: "/root/agentic" }), ["wrapper"]);
  assert.deepEqual(traceCapacityLayers({ ts_ns: 6, trace_kind: "CommIngress", family: "communication", cap: "read.meaning", type: "reflexive", from_context: "@ui_main:/", to_context: "/root/agentic" }), ["engine"]);
  assert.deepEqual(traceCapacityLayers({ ts_ns: 7, trace_kind: "CommEgress", family: "communication", cap: "ui", type: "user", from_context: "/root/agentic", to_context: "@ui_agentic:/matter" }), ["interface"]);
  assert.deepEqual(traceCapacityLayers({ ts_ns: 8, trace_kind: "CommIngress", family: "communication" }), []);

  const wrapperOnly = { interface: false, wrapper: true, engine: false };
  const engineOnly = { interface: false, wrapper: false, engine: true };
  const interfaceOnly = { interface: true, wrapper: false, engine: false };
  assert.equal(traceEventVisibleInLayers({ ts_ns: 9, trace_kind: "CommIngress", cap: "mailbox.send", type: "user" }, wrapperOnly), true);
  assert.equal(traceEventVisibleInLayers({ ts_ns: 10, trace_kind: "CommIngress", cap: "mailbox.send", type: "user" }, interfaceOnly), false);
  assert.equal(traceEventVisibleInLayers({ ts_ns: 11, trace_kind: "CommIngress", cap: "matter.read", type: "matter" }, engineOnly), true);
  assert.equal(traceEventVisibleInLayers({ ts_ns: 12, trace_kind: "CommIngress", cap: "ui", type: "user" }, interfaceOnly), true);
  assert.equal(traceEventVisibleInLayers({ ts_ns: 13, trace_kind: "FamilyError" }, wrapperOnly), false);
  assert.equal(traceEventVisibleInLayers({ ts_ns: 14, trace_kind: "FamilyError" }, { interface: true, wrapper: true, engine: true }), true);
});

test("wrapper transport pseudo-context resolves to the owning Context", () => {
  assert.equal(traceCapacityContext({ ts_ns: 1, trace_kind: "CommEgress", msg_kind: "intention", context_id: "/root/agentic", to_context: "@wrapper_agentic_core:/", cap: "mailbox.send", type: "user" }), "/root/agentic");
  assert.equal(traceCapacityContext({ ts_ns: 2, trace_kind: "CommEgress", msg_kind: "intention", context_id: "/root/agentic", to_context: "@wrapper_agentic_core_rust:/memory", cap: "memory.prepare", type: "user" }), "/root/agentic/memory");
  assert.equal(traceCapacityContext({ ts_ns: 3, trace_kind: "CommIngress", msg_kind: "response", context_id: "/root/agentic", from_context: "memory", cap: "memory.prepare", type: "user" }), "/root/agentic/memory");
  assert.equal(traceCapacityContext({ ts_ns: 4, trace_kind: "CommEgress", msg_kind: "intention", context_id: "/root/agentic", to_context: "@wrapper_agentic_core:/memory/archive", cap: "memory.read", type: "user" }), "/root/agentic/memory/archive");
  assert.equal(traceCapacityContext({ ts_ns: 5, trace_kind: "CommIngress", msg_kind: "response", context_id: "/root/agentic", from_context: "root/agentic/memory", cap: "memory.prepare", type: "user" }), "/root/agentic/memory");
  assert.equal(traceCapacityContext({ ts_ns: 6, trace_kind: "CommIngress", msg_kind: "response", context_id: "/root/agentic", from_context: "//root/agentic/memory", cap: "memory.prepare", type: "user" }), "/root/agentic/memory");
  assert.equal(traceCapacityContext({ ts_ns: 7, trace_kind: "CommEgress", msg_kind: "intention", context_id: "/root/agentic", to_context: "@wrapper_agentic_core://root/agentic/memory", cap: "memory.prepare", type: "user" }), "/root/agentic/memory");
  assert.equal(traceCapacityContext({ ts_ns: 8, trace_kind: "CommEgress", msg_kind: "intention", context_id: "/root/agentic", to_context: "/root/llm", cap: "infer", type: "user" }), "/root/llm");
  assert.equal(traceCapacityContext({ ts_ns: 9, trace_kind: "CommEgress", msg_kind: "intention", context_id: "/root/agentic", to_context: "@ui_agentic:/matter", cap: "ui", type: "user" }), undefined);
  assert.equal(traceCapacityContext({ ts_ns: 10, trace_kind: "CommIngress", msg_kind: "response", context_id: "/root/agentic", from_context: "/root/llm", cap: "infer", type: "user" }), "/root/llm");
  assert.equal(traceCapacityContext({ ts_ns: 11, trace_kind: "CommEgress", msg_kind: "response", context_id: "/root/agentic", from_context: "/root/agentic", cap: "mailbox.send", type: "user" }), "/root/agentic");
});

test("flow discovery follows only real Context routes", () => {
  assert.deepEqual(traceRouteContexts([
    { ts_ns: 1, trace_kind: "CommIngress", context_id: "/root/agentic", from_context: "@ui_agentic:/agentic/window", to_context: "/root/agentic" },
    { ts_ns: 2, trace_kind: "CommEgress", context_id: "/root/agentic", from_context: "/root/agentic", to_context: "@wrapper_agentic_core:/" },
    { ts_ns: 3, trace_kind: "CommEgress", context_id: "/root/agentic", from_context: "/root/agentic", to_context: "/root/llm" },
    { ts_ns: 4, trace_kind: "CommEgress", msg_kind: "intention", context_id: "/root/agentic", to_context: "@wrapper_agentic_core:/memory", cap: "memory.prepare", type: "user" },
  ]), ["/root/agentic", "/root/llm", "/root/agentic/memory"]);
  assert.equal(isInspectableTraceContext("/root/llm"), true);
  assert.equal(isInspectableTraceContext("@ui_agentic:/agentic/window"), false);
  assert.equal(isInspectableTraceContext("@wrapper_agentic_core:/"), false);
  assert.deepEqual(traceEventRouteEndpoints({
    ts_ns: 4,
    trace_kind: "CommIngress",
    context_id: "/root/agentic",
    from_context: "@ui_agentic:/agentic/window",
    to_context: "/root/agentic",
  }), [{ value: "@ui_agentic:/agentic/window", inspectable: false }]);
  assert.deepEqual(traceEventRouteEndpoints({
    ts_ns: 5,
    trace_kind: "CommIngress",
    context_id: "/root/agentic",
    from_context: "/root/llm",
    to_context: "/root/agentic",
  }), [{ value: "/root/llm", inspectable: true }]);
  assert.deepEqual(traceEventRouteEndpoints({
    ts_ns: 6,
    trace_kind: "CommIngress",
    context_id: "/root/agentic",
    from_context: "//root/agentic/memory",
    to_context: "/root/agentic",
  }), [{ value: "/root/agentic/memory", inspectable: true }]);
});

test("a flow read starts at its root intention when the list shows it, and earlier when it does not", () => {
  const event = (intention_id: string, root_intention_id: string, ts_ns: number, msg_kind: string) => ({ intention_id, root_intention_id, ts_ns, msg_kind }) as TraceEvent;
  const now = 9_000_000_000_000;
  const events = [event("root", "root", 5_000_000_000_000, "intention"), event("child", "root", 5_100_000_000_000, "intention"), event("other", "other", 1_000, "intention")];
  assert.deepEqual(traceFlowTimeRange(events, "root", now), { from_ts_ns: 4_999_000_000_000, to_ts_ns: now + 60_000_000_000 });
  assert.deepEqual(traceFlowTimeRange(events.slice(1), "root", now), { from_ts_ns: 5_100_000_000_000 - 3_600_000_000_000, to_ts_ns: now + 60_000_000_000 });
  assert.equal(traceFlowTimeRange(events, "unknown", now), undefined);
  assert.equal(traceReadIsPartial({ resource_truncated: true }), true);
  assert.equal(traceReadIsPartial({ events_matched: 3 }), false);
});
