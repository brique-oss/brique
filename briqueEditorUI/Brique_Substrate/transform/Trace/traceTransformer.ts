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

import type { TraceEvent } from "../../capability/typed.js";
import type {
  ProjectionTransformer,
  TraceProjectionEdge,
  TraceProjectionModel,
  TraceProjectionNode,
  TraceProjectionWarning,
} from "../../types/index.js";

export const traceTransformer: ProjectionTransformer<"trace"> = {
  kind: "trace",

  transform(input): TraceProjectionModel {
    const raw = asRecord(input.raw);
    const source = Array.isArray(raw.events) ? raw.events : Array.isArray(input.raw) ? input.raw : [];
    const events = source.filter(isTraceEvent).sort((left, right) => left.ts_ns - right.ts_ns);
    const warnings: TraceProjectionWarning[] = [];
    if (source.length !== events.length) {
      warnings.push({
        id: "invalid-events",
        severity: "warning",
        message: `${source.length - events.length} malformed trace event(s) were ignored.`,
      });
    }

    const nodes: TraceProjectionNode[] = events.map((event, index) => ({
      id: eventNodeId(event, index),
      key: {
        context: event.context_id ?? input.key.context,
        kind: "trace",
        id: event.intention_id ?? String(event.event_id ?? index),
      },
      kind: event.msg_kind ?? event.trace_kind,
      label: eventLabel(event),
      data: event,
      metadata: {
        traceKind: event.trace_kind,
        intentionId: event.intention_id,
        direction: traceDirection(event.trace_kind),
      },
    }));

    const edges: TraceProjectionEdge[] = [];
    const previousByIntention = new Map<string, string>();
    events.forEach((event, index) => {
      if (!event.intention_id) return;
      const nodeId = nodes[index].id;
      const previous = previousByIntention.get(event.intention_id);
      if (previous) {
        edges.push({
          id: `${previous}->${nodeId}`,
          source: previous,
          target: nodeId,
          kind: "correlation",
          label: event.intention_id,
        });
      }
      previousByIntention.set(event.intention_id, nodeId);
    });

    return {
      key: input.key,
      kind: "trace",
      nodes,
      edges,
      metadata: {
        projection: "trace",
        root: input.key,
        generatedAt: Date.now(),
        warnings,
        eventCount: nodes.length,
      },
    };
  },
};

function isTraceEvent(value: unknown): value is TraceEvent {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const event = value as Partial<TraceEvent>;
  return typeof event.trace_kind === "string" && typeof event.ts_ns === "number";
}

function asRecord(value: unknown): Record<string, unknown> {
  return value && typeof value === "object" && !Array.isArray(value)
    ? value as Record<string, unknown>
    : {};
}

function eventNodeId(event: TraceEvent, index: number): string {
  return `trace:${String(event.event_id ?? `${event.ts_ns}:${index}`)}`;
}

function eventLabel(event: TraceEvent): string {
  const direction = traceDirection(event.trace_kind);
  const kind = event.msg_kind ?? event.trace_kind;
  const cap = event.cap ? ` · ${event.cap}` : "";
  const status = event.status ? ` · ${event.status}` : "";
  return `${direction ? `${direction} ` : ""}${kind}${cap}${status}`;
}

function traceDirection(kind: string): "ingress" | "egress" | undefined {
  if (kind === "CommIngress") return "ingress";
  if (kind === "CommEgress") return "egress";
  return undefined;
}
