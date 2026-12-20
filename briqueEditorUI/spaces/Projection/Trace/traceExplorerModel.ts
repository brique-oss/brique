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

import type { StructureNode, TraceEvent, TraceTimeRange } from "../../../Brique_Substrate/capability/typed.js";

export type TraceWindowUnit = "s" | "m" | "h" | "d";

export function traceScrollReachedLoadBoundary(
  scrollTop: number,
  clientHeight: number,
  scrollHeight: number,
  threshold = 80,
): boolean {
  return scrollHeight > clientHeight
    && scrollTop > 0
    && scrollTop + clientHeight >= scrollHeight - threshold;
}

const TRACE_WINDOW_MS: Record<TraceWindowUnit, number> = {
  s: 1_000,
  m: 60_000,
  h: 3_600_000,
  d: 86_400_000,
};

export function traceWindowRange(depth: number, unit: TraceWindowUnit, nowMs = Date.now()): TraceTimeRange | undefined {
  return traceWindowRangeBetween(depth, unit, 0, unit, nowMs);
}

/** Builds an inclusive range between two offsets relative to now. The older offset comes first. */
export function traceWindowRangeBetween(
  fromDepth: number,
  fromUnit: TraceWindowUnit,
  toDepth: number,
  toUnit: TraceWindowUnit,
  nowMs = Date.now(),
): TraceTimeRange | undefined {
  if (!Number.isFinite(fromDepth) || fromDepth <= 0 || !Number.isFinite(toDepth) || toDepth < 0) return undefined;
  const fromOffsetMs = fromDepth * TRACE_WINDOW_MS[fromUnit];
  const toOffsetMs = toDepth * TRACE_WINDOW_MS[toUnit];
  if (!Number.isFinite(fromOffsetMs) || !Number.isFinite(toOffsetMs) || fromOffsetMs <= toOffsetMs) return undefined;
  return {
    from_ts_ns: Math.max(1, (nowMs - fromOffsetMs) * 1_000_000),
    to_ts_ns: Math.max(1, (nowMs - toOffsetMs + (toOffsetMs === 0 ? 1_000 : 0)) * 1_000_000),
  };
}

/** An exact intention identity is global to its trace chain, so time must not hide it. */
export function traceSearchTimeRange(intentionId: string, depth: number, unit: TraceWindowUnit, nowMs = Date.now()): TraceTimeRange | undefined {
  return intentionId.trim() ? undefined : traceWindowRange(depth, unit, nowMs);
}

/** Exact Intention lookup stays global; other searches use the requested relative range. */
export function traceSearchTimeRangeBetween(
  intentionId: string,
  fromDepth: number,
  fromUnit: TraceWindowUnit,
  toDepth: number,
  toUnit: TraceWindowUnit,
  nowMs = Date.now(),
): TraceTimeRange | undefined {
  return intentionId.trim()
    ? undefined
    : traceWindowRangeBetween(fromDepth, fromUnit, toDepth, toUnit, nowMs);
}

export type TraceMatterRef = {
  context: string;
  id: string;
  repr?: string;
  mode?: string;
};

export type TraceIntentionContent = {
  params?: Record<string, unknown>;
  matters: TraceMatterRef[];
  to?: { context?: string; cap?: string; type?: string };
};

export type TraceIntentionNode = {
  id: string;
  rootId: string;
  parentId?: string;
  cap?: string;
  type?: string;
  status?: string;
  errorCode?: string;
  firstTs: number;
  lastTs: number;
  contexts: string[];
  events: TraceEvent[];
  childIds: string[];
  content?: TraceIntentionContent;
};

export type TraceCausalGraph = {
  nodes: Map<string, TraceIntentionNode>;
  roots: string[];
  unresolvedParents: string[];
};

export type TraceEventRelations = {
  parentId?: string;
  rootId?: string;
  childCount: number;
};

export function traceEventIsAnomaly(event: TraceEvent): boolean {
  return event.status === "error" || !!event.error_code || /Error|Reject|Drop|Saturated|Orphan/i.test(event.trace_kind);
}

/** Restores causal navigation on Response rows, whose wire form has no correlation object. */
export function traceEventRelations(event: TraceEvent, node?: TraceIntentionNode): TraceEventRelations {
  return {
    parentId: clean(event.parent_intention_id) || node?.parentId,
    rootId: clean(event.root_intention_id) || node?.rootId,
    childCount: node?.childIds.length ?? 0,
  };
}

export function traceEventIntentionContent(event: TraceEvent, node?: TraceIntentionNode): TraceIntentionContent | undefined {
  return parseIntentionContent(event.intention_json) ?? node?.content;
}

export type TraceRouteEndpoint = { value: string; inspectable: boolean };

/** Keeps UI/Wrapper endpoints visible without pretending that trace.inspect can open them as Contexts. */
export function traceEventRouteEndpoints(event: TraceEvent, currentContext?: string): TraceRouteEndpoint[] {
  const eventContext = normalizeAbsoluteContext(clean(event.context_id)) || normalizeAbsoluteContext(clean(currentContext));
  return [event.from_context, event.to_context]
    .flatMap((value): string[] => {
      const endpoint = clean(value);
      const normalized = endpoint?.startsWith("/") ? normalizeAbsoluteContext(endpoint) : endpoint;
      return normalized && normalized !== eventContext ? [normalized] : [];
    })
    .filter((value, index, values) => values.indexOf(value) === index)
    .map((value) => ({ value, inspectable: isInspectableTraceContext(value) }));
}

export type TraceCapacityLayer = "wrapper" | "engine" | "interface";
export type TraceLayerSelection = Record<TraceCapacityLayer, boolean>;

const ENGINE_CAPACITY_TYPES = new Set(["matter", "reflexive", "execution", "control", "trace"]);

/** Returns the layer that owns the targeted capacity. Message origin and crossed boundaries do not affect it. */
export function traceCapacityLayers(event: TraceEvent): TraceCapacityLayer[] {
  const type = clean(event.type)?.toLowerCase();
  const cap = clean(event.cap)?.toLowerCase();
  if (type === "user") return [cap === "ui" ? "interface" : "wrapper"];
  if (type && ENGINE_CAPACITY_TYPES.has(type)) return ["engine"];

  // Compatibility for projections that expose the capacity but not its type.
  if (cap === "ui") return ["interface"];
  const family = clean(event.family)?.toLowerCase();
  if (family === "matter" || family === "reflexive" || family === "execution" || family === "trace") return ["engine"];
  return [];
}

/** Classifies the capacity named by a trace event, independently of the trace family. */
export function traceCapacityLayer(event: TraceEvent): TraceCapacityLayer | undefined {
  const type = clean(event.type)?.toLowerCase();
  if (type === "user") {
    return clean(event.cap)?.toLowerCase() === "ui" ? "interface" : "wrapper";
  }
  if (type && ENGINE_CAPACITY_TYPES.has(type)) return "engine";
  return traceCapacityLayers(event)[0];
}

export function traceEventVisibleInLayers(event: TraceEvent, selected: TraceLayerSelection): boolean {
  const layers = traceCapacityLayers(event);
  if (layers.length > 0) return layers.some((layer) => selected[layer]);
  return selected.interface && selected.wrapper && selected.engine;
}

/** Resolves the Context that owns the displayed capacity, not a wrapper/UI transport pseudo-Context. */
export function traceCapacityContext(event: TraceEvent, content = parseIntentionContent(event.intention_json)): string | undefined {
  const eventContext = clean(event.context_id);
  if (traceCapacityLayer(event) === "interface") return undefined;
  if (clean(event.msg_kind) === "response") {
    const source = clean(event.from_context);
    if (source?.startsWith("/")) return normalizeAbsoluteContext(source);
    const wrapperSource = wrapperRelativeContext(source);
    if (wrapperSource !== undefined) return contextBelowBoundary(eventContext, wrapperSource);
    if (source && !source.startsWith("@")) return contextBelowBoundary(eventContext, source);
    return eventContext;
  }
  const destination = clean(content?.to?.context) || clean(event.to_context);
  if (destination?.startsWith("/")) return normalizeAbsoluteContext(destination);
  const wrapperDestination = wrapperRelativeContext(destination);
  if (wrapperDestination !== undefined) return contextBelowBoundary(eventContext, wrapperDestination);
  return eventContext;
}

export function buildTraceCausalGraph(input: TraceEvent[]): TraceCausalGraph {
  const events = deduplicateTraceEvents(input).sort((left, right) => left.ts_ns - right.ts_ns);
  const nodes = new Map<string, TraceIntentionNode>();

  for (const event of events) {
    const id = clean(event.intention_id);
    if (!id) continue;
    const content = parseIntentionContent(event.intention_json);
    const correlation = parseCorrelation(event.intention_json);
    const parentId = clean(event.parent_intention_id) || correlation.parentId;
    const rootId = clean(event.root_intention_id) || correlation.rootId || id;
    const contexts = [normalizeAbsoluteContext(clean(event.context_id)), traceCapacityContext(event, content)]
      .filter((value): value is string => !!value)
      .filter((value, index, values) => values.indexOf(value) === index);
    const existing = nodes.get(id);
    if (!existing) {
      nodes.set(id, {
        id,
        rootId,
        parentId,
        cap: clean(event.cap) || clean(content?.to?.cap),
        type: clean(event.type) || clean(content?.to?.type),
        status: clean(event.status),
        errorCode: clean(event.error_code),
        firstTs: event.ts_ns,
        lastTs: event.ts_ns,
        contexts,
        events: [event],
        childIds: [],
        content,
      });
      continue;
    }
    existing.events.push(event);
    existing.firstTs = Math.min(existing.firstTs, event.ts_ns);
    existing.lastTs = Math.max(existing.lastTs, event.ts_ns);
    existing.parentId ||= parentId;
    if (existing.rootId === existing.id && rootId !== id) existing.rootId = rootId;
    existing.cap ||= clean(event.cap) || clean(content?.to?.cap);
    existing.type ||= clean(event.type) || clean(content?.to?.type);
    existing.status = clean(event.status) || existing.status;
    existing.errorCode = clean(event.error_code) || existing.errorCode;
    existing.content ||= content;
    for (const context of contexts) {
      if (!existing.contexts.includes(context)) existing.contexts.push(context);
    }
  }

  const unresolved = new Set<string>();
  for (const node of nodes.values()) {
    if (!node.parentId || node.parentId === node.id) continue;
    const parent = nodes.get(node.parentId);
    if (parent) parent.childIds.push(node.id);
    else unresolved.add(node.parentId);
  }
  for (const node of nodes.values()) {
    node.childIds.sort((left, right) => (nodes.get(left)?.firstTs ?? 0) - (nodes.get(right)?.firstTs ?? 0));
  }

  const roots = [...nodes.values()]
    .filter((node) => !node.parentId || node.parentId === node.id || !nodes.has(node.parentId))
    .sort((left, right) => left.firstTs - right.firstTs)
    .map((node) => node.id);

  return { nodes, roots, unresolvedParents: [...unresolved] };
}

export function deduplicateTraceEvents(events: TraceEvent[]): TraceEvent[] {
  const seen = new Set<string>();
  return events.filter((event) => {
    const key = event.event_id !== undefined
      ? `${event.context_id ?? ""}:event:${String(event.event_id)}`
      : `${event.context_id ?? ""}:${event.ts_ns}:${event.trace_kind}:${event.intention_id ?? ""}:${event.msg_kind ?? ""}:${event.cap ?? ""}:${event.status ?? ""}`;
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
}

export type TracePageMerge = {
  events: TraceEvent[];
  nextOffset: number;
  hasMore: boolean;
};

/**
 * Appends one server page while keeping the server offset independent from UI
 * deduplication. The offset must advance by the raw page length, otherwise a
 * duplicate at a segment boundary would make the next request overlap.
 */
export function mergeTraceEventPage(current: TraceEvent[], page: TraceEvent[], offset: number, pageSize: number): TracePageMerge {
  return {
    events: deduplicateTraceEvents([...current, ...page]),
    nextOffset: offset + page.length,
    hasMore: page.length === pageSize,
  };
}

export function parseIntentionContent(value: string | undefined): TraceIntentionContent | undefined {
  if (!value) return undefined;
  try {
    const raw = JSON.parse(value) as Record<string, unknown>;
    const params = isRecord(raw.params) ? raw.params : undefined;
    const toRaw = isRecord(raw.to) ? raw.to : undefined;
    const matters = Array.isArray(raw.matters)
      ? raw.matters.flatMap((entry): TraceMatterRef[] => {
          if (!isRecord(entry)) return [];
          const context = clean(entry.context);
          const id = clean(entry.id);
          return context && id ? [{ context, id, repr: clean(entry.repr), mode: clean(entry.mode) }] : [];
        })
      : [];
    return {
      params,
      matters,
      to: toRaw ? { context: clean(toRaw.context), cap: clean(toRaw.cap), type: clean(toRaw.type) } : undefined,
    };
  } catch {
    return undefined;
  }
}

export function collectContextIds(root: StructureNode, rootContext = "/root"): string[] {
  const explicitRoot = [root.context, root.id, root.path].map(clean).find((value) => value?.startsWith("/"));
  const contexts = new Set<string>([explicitRoot || rootContext]);
  const visit = (node: StructureNode, parentContext: string) => {
    for (const child of node.children ?? []) {
      let childContext = parentContext;
      if (child.kind === "context") {
        const explicit = [child.context, child.id, child.path].map(clean).find((value) => value?.startsWith("/"));
        childContext = explicit || (clean(child.name) ? `${parentContext}/${clean(child.name)}` : parentContext);
        contexts.add(childContext);
      }
      visit(child, childContext);
    }
  };
  visit(root, [...contexts][0]);
  return [...contexts];
}

/** Returns real Contexts crossed by trace routes; UI and wrapper pseudo-contexts are not inspectable. */
export function traceRouteContexts(events: TraceEvent[]): string[] {
  const contexts = new Set<string>();
  for (const event of events) {
    for (const candidate of [event.context_id, event.from_context, event.to_context]) {
      const context = clean(candidate);
      const normalized = context?.startsWith("/") ? normalizeAbsoluteContext(context) : undefined;
      if (normalized) contexts.add(normalized);
    }
    const capacityContext = traceCapacityContext(event);
    if (capacityContext) contexts.add(capacityContext);
  }
  return [...contexts];
}

/** UI and Wrapper endpoints start with @ and cannot be addressed by trace.inspect. */
export function isInspectableTraceContext(value: unknown): value is string {
  return typeof value === "string" && value.trim().startsWith("/");
}

function parseCorrelation(value: string | undefined): { parentId?: string; rootId?: string } {
  if (!value) return {};
  try {
    const raw = JSON.parse(value) as Record<string, unknown>;
    const correlation = isRecord(raw.correlation) ? raw.correlation : undefined;
    return correlation
      ? { parentId: clean(correlation.parent_intention_id), rootId: clean(correlation.root_intention_id) }
      : {};
  } catch {
    return {};
  }
}

function clean(value: unknown): string | undefined {
  return typeof value === "string" && value.trim() ? value.trim() : undefined;
}

function wrapperRelativeContext(value: string | undefined): string | undefined {
  if (!value) return undefined;
  const match = /^@wrapper_[^:]+:(.*)$/.exec(value);
  if (!match) return undefined;
  const routed = match[1];
  // One slash is the wrapper transport separator (`:/memory`). Two slashes
  // mean that the transported value already carries an absolute Context.
  return routed.startsWith("//") ? routed.slice(1) : routed.replace(/^\/+/, "");
}

function contextBelowBoundary(boundary: string | undefined, relative: string): string | undefined {
  const cleanBoundary = normalizeAbsoluteContext(boundary);
  if (!cleanBoundary) return undefined;
  if (relative.startsWith("/")) return normalizeAbsoluteContext(relative);
  const cleanRelative = relative.replace(/^\/+|\/+$/g, "");
  if (!cleanRelative) return cleanBoundary;
  if (cleanRelative.split("/").some((segment) => !segment || segment === "." || segment === "..")) return undefined;
  const boundaryWithoutSlash = cleanBoundary.slice(1);
  if (cleanRelative === boundaryWithoutSlash || cleanRelative.startsWith(`${boundaryWithoutSlash}/`)) {
    return `/${cleanRelative}`;
  }
  return `${cleanBoundary}/${cleanRelative}`;
}

function normalizeAbsoluteContext(value: string | undefined): string | undefined {
  if (!value) return undefined;
  const normalized = `/${value.trim().replace(/^\/+/, "").replace(/\/+$/g, "")}`;
  const segments = normalized.slice(1).split("/");
  if (segments.some((segment) => !segment || segment === "." || segment === "..")) return undefined;
  return normalized;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

const FLOW_ROOT_MARGIN_NS = 1_000_000_000;
const FLOW_LOOKBACK_NS = 3_600_000_000_000;
const FLOW_FUTURE_NS = 60_000_000_000;

/**
 * The window an instance-wide flow read covers, from what the list already shows: nothing in a flow precedes its root
 * intention, so the read starts there and skips every older trace segment. When only later events of the flow are
 * known, it starts an hour before the earliest one. Undefined when nothing of the flow is known: the whole trace is read.
 */
export function traceFlowTimeRange(events: TraceEvent[], rootId: string, nowNs: number): TraceTimeRange | undefined {
  let earliest: number | undefined;
  let rootSeen = false;
  for (const event of events) {
    const own = event.intention_id === rootId;
    if (!own && event.root_intention_id !== rootId) continue;
    if (own && event.msg_kind === "intention") rootSeen = true;
    if (Number.isFinite(event.ts_ns) && (earliest === undefined || event.ts_ns < earliest)) earliest = event.ts_ns;
  }
  if (earliest === undefined) return undefined;
  return { from_ts_ns: earliest - (rootSeen ? FLOW_ROOT_MARGIN_NS : FLOW_LOOKBACK_NS), to_ts_ns: Math.max(nowNs, earliest) + FLOW_FUTURE_NS };
}

/** Whether a trace read stopped on its time, size or segment budget before reading everything it was asked. */
export function traceReadIsPartial(diagnostics: unknown): boolean {
  if (!diagnostics || typeof diagnostics !== "object") return false;
  const record = diagnostics as Record<string, unknown>;
  return record.resource_truncated === true || record.segments_truncated === true;
}

/**
 * What the list says about the read behind it (review E-02): a read that stopped on its budget is partial, and an instance
 * search names the Contexts it could not read instead of announcing the entire instance.
 */
export function traceSearchNotice(instanceSearch: boolean, withoutWindow: boolean, diagnostics: unknown): string | undefined {
  const record = isRecord(diagnostics) ? diagnostics : {};
  if (traceReadIsPartial(diagnostics)) {
    const unscanned = typeof record.trace_folders_unscanned === "number" ? record.trace_folders_unscanned : 0;
    const cut = typeof record.trace_folders_truncated === "number" ? record.trace_folders_truncated : 0;
    const parts = [unscanned > 0 ? `${unscanned} Context${unscanned === 1 ? "" : "s"} not read` : "", cut > 0 ? `${cut} read in part` : ""].filter(Boolean);
    return `Partial read: trace budget reached${parts.length > 0 ? ` (${parts.join(", ")})` : ""}; older events may be missing`;
  }
  return instanceSearch ? `Entire instance searched${withoutWindow ? " without time window" : ""}` : undefined;
}

/** Whether the root intention of a flow is absent from what was read: the tree is then partial (review I-10). */
export function traceFlowRootMissing(events: TraceEvent[], rootId: string): boolean {
  return !events.some((event) => event.intention_id === rootId && event.msg_kind === "intention");
}

export type TraceListFooter = "loading" | "error" | "older" | "beginning" | "none";

/**
 * The foot of the event list (review I-04): while older events remain, a button asks for them, so that a filtered list that
 * does not fill the view (and so cannot scroll) still reaches them.
 */
export function traceListFooter(state: { hasMore: boolean; loadingMore: boolean; loadMoreError?: string }, shown: number): TraceListFooter {
  if (state.loadingMore) return "loading";
  if (state.loadMoreError) return "error";
  if (state.hasMore) return "older";
  return shown > 0 ? "beginning" : "none";
}
