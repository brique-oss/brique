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

import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useBriqueSubstrate, useReconnectEpoch } from "../../../React_Substrate_Adapter/context.js";
import { createCapabilityClient } from "../../../Brique_Substrate/capability/index.js";
import type { CapabilityClient, TraceCapacityStatistics, TraceEvent, TraceFilters, TraceTimeRange } from "../../../Brique_Substrate/capability/typed.js";
import type { InspectionTarget } from "../../Inspection/contracts.js";
import { HoverText } from "../../shared/HoverText.js";
import { buildTraceCausalGraph, deduplicateTraceEvents, mergeTraceEventPage, parseIntentionContent, traceCapacityContext, traceCapacityLayer, traceCapacityLayers, traceEventIntentionContent, traceEventIsAnomaly, traceEventRelations, traceEventRouteEndpoints, traceEventVisibleInLayers, traceFlowRootMissing, traceFlowTimeRange, traceListFooter, traceReadIsPartial, traceRouteContexts, traceSearchNotice, traceScrollReachedLoadBoundary, traceSearchTimeRangeBetween, traceWindowRangeBetween, type TraceCausalGraph, type TraceCapacityLayer, type TraceIntentionNode, type TraceLayerSelection, type TraceListFooter, type TraceMatterRef, type TraceWindowUnit } from "./traceExplorerModel.js";

type TraceMode = "context" | "flow";
type MessageFilter = "all" | "intention" | "response" | "anomaly";
type LayerSelection = TraceLayerSelection;
type TraceSearchScope = "context" | "instance";
type LocalQuery = { context: string; scope: TraceSearchScope; filters: TraceFilters; includePayloads: boolean; timeRange?: TraceTimeRange };
type LocalState =
  | { kind: "idle" }
  | { kind: "loading"; previous?: TraceEvent[] }
  | { kind: "ready"; events: TraceEvent[]; durationMs?: number; hasMore: boolean; nextOffset: number; loadingMore: boolean; loadMoreError?: string; notice?: string; query: LocalQuery }
  | { kind: "error"; message: string; previous?: TraceEvent[] };
type FlowState =
  | { kind: "idle" }
  | { kind: "loading"; rootId: string }
  | { kind: "ready"; rootId: string; graph: TraceCausalGraph; events: TraceEvent[]; contexts: string[]; failures: string[]; windowed: boolean }
  | { kind: "error"; rootId: string; message: string };

export type ProjectionTraceSpaceProps = {
  active: boolean;
  context: string | undefined;
  onSelectedElementChange?: (target: InspectionTarget | undefined) => void;
};

export function ProjectionTraceSpace({ active, context, onSelectedElementChange }: ProjectionTraceSpaceProps) {
  const substrate = useBriqueSubstrate();
  const client = useMemo(() => createCapabilityClient(substrate), [substrate]);
  const [mode, setMode] = useState<TraceMode>("context");
  const [inspectedContext, setInspectedContext] = useState(context);
  const [messageKind, setMessageKind] = useState<MessageFilter>("all");
  const [layers, setLayers] = useState<LayerSelection>({ wrapper: true, engine: true, interface: true });
  const [capacity, setCapacity] = useState("");
  const [intentionFilter, setIntentionFilter] = useState("");
  const [windowFromDepth, setWindowFromDepth] = useState("5");
  const [windowFromUnit, setWindowFromUnit] = useState<TraceWindowUnit>("m");
  const [windowToDepth, setWindowToDepth] = useState("0");
  const [windowToUnit, setWindowToUnit] = useState<TraceWindowUnit>("m");
  const [includePayloads, setIncludePayloads] = useState(false);
  const [requestVersion, setRequestVersion] = useState(0);
  const [localState, setLocalState] = useState<LocalState>({ kind: "idle" });
  const [flowState, setFlowState] = useState<FlowState>({ kind: "idle" });
  const [selectedIntentionId, setSelectedIntentionId] = useState<string>();
  const [selectedEvent, setSelectedEvent] = useState<TraceEvent>();
  const localRequestRef = useRef(0);
  const flowRequestRef = useRef(0);
  const listScrollByContextRef = useRef(new Map<string, number>());

  useEffect(() => {
    setInspectedContext(context);
    setMode("context");
    setSelectedIntentionId(undefined);
    setSelectedEvent(undefined);
    setFlowState({ kind: "idle" });
  }, [context]);

  const loadLocal = useCallback(async () => {
    if (!inspectedContext) {
      localRequestRef.current += 1;
      setLocalState({ kind: "idle" });
      return;
    }
    const request = ++localRequestRef.current;
    const previous = localEvents(localState);
    setLocalState({ kind: "loading", previous });
    const filters: TraceFilters = {};
    if (messageKind === "intention" || messageKind === "response") filters.msg_kind = messageKind;
    if (capacity.trim()) filters.cap = capacity.trim();
    const intentionId = intentionFilter.trim();
    if (intentionId) filters.intention_id = intentionId;
    const timeRange = traceSearchTimeRangeBetween(
      intentionId,
      Number(windowFromDepth),
      windowFromUnit,
      Number(windowToDepth),
      windowToUnit,
    );
    if (!intentionId && !timeRange) {
      setLocalState({ kind: "error", message: "Trace range must start further in the past than it ends; From must be positive and To may be zero (now).", previous });
      return;
    }
    try {
      const instanceSearch = !!intentionId || !!capacity.trim();
      const queryContext = instanceSearch ? "/root" : inspectedContext;
      const scope: TraceSearchScope = instanceSearch ? "instance" : "context";
      const page = await readTracePage(client, queryContext, filters, includePayloads, 0, TRACE_PAGE_SIZE, "ts_ns DESC", timeRange, scope);
      if (request === localRequestRef.current) setLocalState({
        kind: "ready",
        ...mergeTraceEventPage([], page.events, 0, TRACE_PAGE_SIZE),
        durationMs: page.durationMs,
        loadingMore: false,
        notice: traceSearchNotice(instanceSearch, !!intentionId, page.diagnostics),
        query: { context: queryContext, scope, filters, includePayloads, timeRange },
      });
    } catch (error) {
      if (request === localRequestRef.current) setLocalState({ kind: "error", message: errorMessage(error), previous });
    }
  }, [capacity, client, includePayloads, inspectedContext, intentionFilter, localState, messageKind, windowFromDepth, windowFromUnit, windowToDepth, windowToUnit]);

  const loadMoreLocal = useCallback(async () => {
    if (localState.kind !== "ready" || !localState.hasMore || localState.loadingMore) return;
    const request = localRequestRef.current;
    const snapshot = localState;
    setLocalState({ ...snapshot, loadingMore: true, loadMoreError: undefined });
    try {
      const page = await readTracePage(client, snapshot.query.context, snapshot.query.filters, snapshot.query.includePayloads, snapshot.nextOffset, TRACE_PAGE_SIZE, "ts_ns DESC", snapshot.query.timeRange, snapshot.query.scope);
      if (request !== localRequestRef.current) return;
      const merged = mergeTraceEventPage(snapshot.events, page.events, snapshot.nextOffset, TRACE_PAGE_SIZE);
      setLocalState({ ...snapshot, ...merged, durationMs: (snapshot.durationMs ?? 0) + (page.durationMs ?? 0), loadingMore: false, loadMoreError: undefined });
    } catch (error) {
      if (request === localRequestRef.current) setLocalState({ ...snapshot, loadingMore: false, loadMoreError: errorMessage(error) });
    }
  }, [client, localState]);

  const reconnectEpoch = useReconnectEpoch();
  useEffect(() => {
    if (active) void loadLocal();
  }, [active, inspectedContext, requestVersion, reconnectEpoch]); // eslint-disable-line react-hooks/exhaustive-deps

  const loadFlow = useCallback(async (rootId: string, withoutWindow = false) => {
    if (!rootId || !inspectedContext) return;
    const request = ++flowRequestRef.current;
    setFlowState({ kind: "loading", rootId });
    try {
      const timeRange = withoutWindow ? undefined : traceFlowTimeRange(localEvents(localState), rootId, Date.now() * 1_000_000);
      const flow = await readTraceEvents(client, "/root", { root_intention_id: rootId }, includePayloads, 5_000, "ts_ns ASC", timeRange, "instance");
      if (request !== flowRequestRef.current) return;
      // A root read outside the window (an older flow, or a list that shows only its end) leaves the tree partial (review I-10).
      const rootMissing = traceFlowRootMissing(flow.events, rootId);
      const failures = [
        ...(flow.limitReached ? ["5,000-event flow limit reached"] : []),
        ...(flow.partial ? ["trace read budget reached"] : []),
        ...(rootMissing ? [timeRange ? "root intention outside the window read" : "root intention not found in the trace"] : []),
      ];
      setFlowState({ kind: "ready", rootId, graph: buildTraceCausalGraph(flow.events), events: flow.events, contexts: traceRouteContexts(flow.events), failures, windowed: !!timeRange });
    } catch (error) {
      if (request === flowRequestRef.current) setFlowState({ kind: "error", rootId, message: errorMessage(error) });
    }
  }, [client, includePayloads, inspectedContext, localState]);

  const allEvents = localEvents(localState);
  const events = allEvents.filter((event) => traceEventVisibleInLayers(event, layers) && (messageKind !== "anomaly" || traceEventIsAnomaly(event)));
  const localGraph = useMemo(() => buildTraceCausalGraph(allEvents), [allEvents]);
  const graph = flowState.kind === "ready" ? flowState.graph : localGraph;
  const selectedNode = selectedIntentionId ? graph.nodes.get(selectedIntentionId) ?? localGraph.nodes.get(selectedIntentionId) : undefined;

  const selectIntention = useCallback((id: string, event?: TraceEvent) => {
    const known = graph.nodes.get(id) ?? localGraph.nodes.get(id);
    setSelectedIntentionId(id);
    setSelectedEvent(undefined);
    setMode("flow");
    if (event?.context_id || known?.contexts[0]) setInspectedContext(event?.context_id || known?.contexts[0]);
    void loadFlow(event?.root_intention_id || known?.rootId || id);
  }, [graph.nodes, loadFlow, localGraph.nodes]);

  const focusNode = useCallback((node: TraceIntentionNode) => {
    setSelectedIntentionId(node.id);
    setSelectedEvent(undefined);
    setMode("flow");
  }, []);

  const openFlow = useCallback((rootId?: string) => {
    const root = rootId || selectedNode?.rootId || selectedIntentionId;
    if (!root) return;
    if (rootId) setSelectedIntentionId(rootId);
    setMode("flow");
    void loadFlow(root);
  }, [loadFlow, selectedIntentionId, selectedNode?.rootId]);

  const openElement = useCallback((target: InspectionTarget) => onSelectedElementChange?.(target), [onSelectedElementChange]);
  const stats = eventStats(events);
  const statisticsTimeRange = traceWindowRangeBetween(
    Number(windowFromDepth),
    windowFromUnit,
    Number(windowToDepth),
    windowToUnit,
  );

  useEffect(() => {
    if (!active || mode === "context" || !selectedIntentionId) return;
    const rootId = selectedNode?.rootId || selectedIntentionId;
    void loadFlow(rootId);
  }, [includePayloads]); // eslint-disable-line react-hooks/exhaustive-deps

  return (
    <section aria-label="Trace explorer" style={styles.root}>
      <header style={styles.header}>
        <div><div style={styles.eyebrow}>Trace explorer</div><button disabled={!inspectedContext} onClick={() => setMode("context")} style={styles.contextButton} type="button">{inspectedContext ?? "No context selected"}</button></div>
        <div style={styles.headerActions}>
          <ModeButton active={mode === "context"} onClick={() => setMode("context")}>List</ModeButton>
          <ModeButton active={mode === "flow"} disabled={!selectedIntentionId} onClick={() => openFlow()}>Tree</ModeButton>
          <button disabled={!inspectedContext || localState.kind === "loading"} onClick={() => setRequestVersion((value) => value + 1)} style={styles.button} type="button">{localState.kind === "loading" ? "Loading…" : "Refresh"}</button>
        </div>
      </header>

      {mode === "context" && <>
        <div style={styles.filters}>
          <LayerFilter value={layers} onChange={(layer, checked) => setLayers((current) => ({ ...current, [layer]: checked }))} />
          <FilterSelect label="Message" onChange={setMessageKind} value={messageKind} options={["all", "intention", "response", "anomaly"]} />
          <FilterInput label="Capacity" onChange={setCapacity} placeholder="contains…" value={capacity} />
          <FilterInput label="Intention" onChange={setIntentionFilter} placeholder="intention id" value={intentionFilter} />
          <WindowFilter
            disabled={!!intentionFilter.trim()}
            fromDepth={windowFromDepth}
            fromUnit={windowFromUnit}
            onFromDepth={setWindowFromDepth}
            onFromUnit={setWindowFromUnit}
            onToDepth={setWindowToDepth}
            onToUnit={setWindowToUnit}
            toDepth={windowToDepth}
            toUnit={windowToUnit}
          />
          <PayloadToggle checked={includePayloads} onChange={setIncludePayloads} />
          <button disabled={!inspectedContext} onClick={() => void loadLocal()} style={styles.applyButton} type="button">Apply</button>
        </div>
        <div style={styles.summary}>
          <Summary value={events.length} label="events" /><Summary value={stats.intentions} label="intentions" /><Summary value={stats.responses} label="responses" /><Summary value={stats.errors} label="anomalies" tone={stats.errors > 0 ? "error" : undefined} />
          {localState.kind === "ready" && localState.hasMore && <span style={styles.notice}>scroll for older events</span>}
          {localState.kind === "ready" && localState.notice && <span style={styles.notice}>{localState.notice}</span>}
          {localState.kind === "ready" && localState.durationMs !== undefined && <span style={styles.duration}>{localState.durationMs} ms</span>}
        </div>
        <EventViewport state={localState} context={inspectedContext} events={events} onLoadMore={loadMoreLocal} scrollByContext={listScrollByContextRef.current}>
          {events.map((event, index) => <TraceEventRow currentContext={inspectedContext} event={event} includePayloads={includePayloads} key={eventKey(event, index)} node={event.intention_id ? localGraph.nodes.get(event.intention_id) : undefined} onContext={setInspectedContext} onElement={openElement} onRoot={openFlow} onSelectEvent={setSelectedEvent} onSelectIntention={selectIntention} />)}
        </EventViewport>
      </>}

      {mode === "flow" && <FlowView flowState={flowState} onContext={(value) => { setInspectedContext(value); setMode("context"); }} onNode={focusNode} onReadWithoutWindow={(rootId) => void loadFlow(rootId, true)} selectedId={selectedIntentionId} />}
      {selectedEvent && mode !== "flow" && <EventDetail client={client} context={selectedEvent.context_id || inspectedContext} event={selectedEvent} includePayloads={includePayloads} onClose={() => setSelectedEvent(undefined)} timeRange={statisticsTimeRange} />}
    </section>
  );
}

function FlowView({ flowState, selectedId, onNode, onContext, onReadWithoutWindow }: { flowState: FlowState; selectedId: string | undefined; onNode: (node: TraceIntentionNode) => void; onContext: (context: string, intentionId: string) => void; onReadWithoutWindow: (rootId: string) => void }) {
  if (flowState.kind === "idle") return <EmptyState text="Select an intention to build its complete flow." />;
  if (flowState.kind === "loading") return <EmptyState text={`Building flow ${shortId(flowState.rootId)}…`} />;
  if (flowState.kind === "error") return <EmptyState error text={flowState.message} />;
  const selected = selectedId ? flowState.graph.nodes.get(selectedId) : undefined;
  const root = flowState.graph.nodes.get(selected?.rootId ?? flowState.rootId);
  const parent = selected?.parentId ? flowState.graph.nodes.get(selected.parentId) : undefined;
  const roots = selected ? [selected.id] : root ? [root.id] : flowState.graph.roots;
  return <div style={styles.flowRoot}>
    <div style={styles.flowHeader}>
      <span><strong>{flowState.graph.nodes.size}</strong> intentions across <strong>{flowState.contexts.length}</strong> Contexts</span>
      <span style={styles.treeNavigation}>
        {root && selected?.id !== root.id && <InlineButton onClick={() => onNode(root)}>root {shortId(root.id)}</InlineButton>}
        {parent && <InlineButton onClick={() => onNode(parent)}>parent {shortId(parent.id)}</InlineButton>}
        {flowState.failures.length > 0 && <span style={styles.warning}>{flowState.failures.join(" · ")} · partial tree</span>}
        {flowState.failures.length > 0 && flowState.windowed && <InlineButton onClick={() => onReadWithoutWindow(flowState.rootId)} title="Read the whole trace of the instance for this flow">read without window</InlineButton>}
      </span>
    </div>
    <div style={styles.flowCanvas}>{roots.length === 0 && <EmptyState text="No correlated intention was found for this root." />}{roots.map((id) => <FlowBranch graph={flowState.graph} id={id} key={id} onContext={onContext} onNode={onNode} selectedId={selectedId} visited={new Set()} />)}</div>
  </div>;
}

function FlowBranch({ graph, id, selectedId, visited, onNode, onContext }: { graph: TraceCausalGraph; id: string; selectedId: string | undefined; visited: Set<string>; onNode: (node: TraceIntentionNode) => void; onContext: (context: string, intentionId: string) => void }) {
  const node = graph.nodes.get(id);
  if (!node) return null;
  if (visited.has(id)) return <div style={styles.cycle}>Cycle · {shortId(id)}</div>;
  const nextVisited = new Set(visited).add(id);
  const routes = intentionRoutes(node.events);
  return <div style={styles.branch}>
    <div aria-label={`Intention ${node.id}`} onClick={() => onNode(node)} onKeyDown={(event) => { if (event.key === "Enter" || event.key === " ") onNode(node); }} role="button" tabIndex={0} style={{ ...styles.flowNode, ...(selectedId === node.id ? styles.flowNodeSelected : undefined), ...(node.errorCode || node.status === "error" ? styles.flowNodeError : undefined) }}>
      <span style={styles.flowNodeCap}>{node.cap ?? "Intention"}</span><span title={node.id}>{shortId(node.id)}</span>{node.status && <Status value={node.status} error={!!node.errorCode || node.status === "error"} />}
      {routes.map((route) => <span key={route} style={styles.flowRoute}>{route}</span>)}
      <span style={styles.flowContexts}>{node.contexts.map((candidate) => <button key={candidate} onClick={(event) => { event.stopPropagation(); onContext(candidate, node.id); }} style={styles.contextLink} type="button">{candidate}</button>)}</span>
    </div>
    {node.childIds.length > 0 && <div style={styles.children}>{node.childIds.map((childId) => <FlowBranch graph={graph} id={childId} key={childId} onContext={onContext} onNode={onNode} selectedId={selectedId} visited={nextVisited} />)}</div>}
  </div>;
}

function TraceEventRow({ event, currentContext, node, includePayloads, onSelectIntention, onSelectEvent, onRoot, onContext, onElement }: {
  event: TraceEvent; currentContext: string | undefined; node: TraceIntentionNode | undefined; includePayloads: boolean;
  onSelectIntention: (id: string, event?: TraceEvent) => void; onSelectEvent: (event: TraceEvent) => void; onRoot: (rootId?: string) => void;
  onContext: (context: string) => void; onElement: (target: InspectionTarget) => void;
}) {
  const error = traceEventIsAnomaly(event);
  const content = traceEventIntentionContent(event, node);
  const eventContext = event.context_id || currentContext;
  const capContext = traceCapacityContext(event, content);
  const capacityLayer = traceCapacityLayer(event);
  const capacityLayers = traceCapacityLayers(event);
  const remoteEndpoints = traceEventRouteEndpoints(event, eventContext);
  const { parentId, rootId, childCount } = traceEventRelations(event, node);
  const preview = intentionPreview(content, includePayloads);
  return <article onClick={() => onSelectEvent(event)} style={{ ...styles.event, ...(error ? styles.eventError : undefined) }}>
    <time style={styles.time}>{event.ts_rfc3339 ? formatTime(event.ts_rfc3339) : formatNanoseconds(event.ts_ns)}</time><span style={{ ...styles.eventType, ...(error ? styles.eventTypeError : undefined) }}>{semanticEventKind(event)}</span>
    <div style={styles.eventMain}><div style={styles.eventHead}>
      {event.intention_id ? <HoverText text={preview}><InlineButton onClick={() => onSelectIntention(event.intention_id!, event)} title={event.intention_id}>{shortId(event.intention_id)}</InlineButton></HoverText> : <span style={styles.muted}>No intention</span>}
      {event.cap && capContext ? <InlineButton onClick={() => onElement({ context: capContext, elementKind: "capacity", elementName: event.cap!, capacitySource: capacityLayer === "engine" ? "native" : "declared" })} title={`${capContext}/${event.cap}`}>{event.cap}</InlineButton> : event.cap ? <span>{event.cap}</span> : null}{capacityLayers.map((layer) => <LayerBadge key={layer} layer={layer} />)}{event.status && <Status value={event.status} error={error} />}{event.error_code && <span style={styles.errorCode}>error: {event.error_code}</span>}{event.reason_code && event.reason_code !== event.error_code && <span style={styles.reasonCode}>reason: {event.reason_code}</span>}
    </div><div style={styles.eventLinks}>
      {parentId && <span>parent <InlineButton onClick={() => onSelectIntention(parentId, event)} title={parentId}>{shortId(parentId)}</InlineButton></span>}{childCount > 0 && event.intention_id && <InlineButton onClick={() => onSelectIntention(event.intention_id!, event)}>{childCount} child{childCount === 1 ? "" : "ren"}</InlineButton>}{rootId && <span>root <InlineButton onClick={() => onRoot(rootId)} title={rootId}>{shortId(rootId)}</InlineButton></span>}
      {remoteEndpoints.map((endpoint) => endpoint.inspectable ? <InlineButton key={endpoint.value} onClick={() => onContext(endpoint.value)}>↗ {endpoint.value}</InlineButton> : <span key={endpoint.value}>↗ {endpoint.value}</span>)}{content?.matters.map((matter) => <MatterLink key={`${matter.context}:${matter.id}:${matter.repr ?? ""}`} matter={matter} onElement={onElement} />)}<span title={event.trace_kind}>{event.trace_kind}</span>
    </div></div>
  </article>;
}

function MatterLink({ matter, onElement }: { matter: TraceMatterRef; onElement: (target: InspectionTarget) => void }) {
  return <InlineButton onClick={() => onElement({ context: matter.context, elementKind: "matter", elementName: matter.id })} title={`${matter.context}/${matter.id}`}>◉ {matter.repr ? `${matter.repr}:` : ""}{matter.id}</InlineButton>;
}

type EventStatisticsState =
  | { kind: "idle" }
  | { kind: "loading" }
  | { kind: "ready"; value: TraceCapacityStatistics; partial: boolean }
  | { kind: "error"; message: string };
type EventExecutionState =
  | { kind: "idle" }
  | { kind: "loading" }
  | { kind: "ready"; durationMs?: number }
  | { kind: "error" };

function EventDetail({ client, context, event, includePayloads, timeRange, onClose }: { client: CapabilityClient; context: string | undefined; event: TraceEvent; includePayloads: boolean; timeRange: TraceTimeRange | undefined; onClose: () => void }) {
  const payload = event.intention_json ?? event.response_json;
  const [statistics, setStatistics] = useState<EventStatisticsState>({ kind: "idle" });
  const [execution, setExecution] = useState<EventExecutionState>({ kind: "idle" });
  useEffect(() => setStatistics({ kind: "idle" }), [context, event.intention_id, event.cap, event.type, timeRange?.from_ts_ns, timeRange?.to_ts_ns]);
  useEffect(() => {
    let cancelled = false;
    if (!context || !event.cap || !event.intention_id) {
      setExecution({ kind: "idle" });
      return () => { cancelled = true; };
    }
    setExecution({ kind: "loading" });
    void client.trace.inspect(context, {
      mode: "statistics",
      filters: { cap: event.cap, intention_id: event.intention_id, ...(event.type ? { type: event.type } : {}) },
    }).then((result) => {
      if (cancelled) return;
      if (!result.ok || !result.payload?.statistics) {
        setExecution({ kind: "error" });
        return;
      }
      setExecution({ kind: "ready", durationMs: result.payload.statistics.execution_ms?.average });
    }).catch(() => { if (!cancelled) setExecution({ kind: "error" }); });
    return () => { cancelled = true; };
  }, [client, context, event.cap, event.intention_id, event.type]);
  const loadStatistics = useCallback(async () => {
    if (!context || !event.cap || !timeRange) return;
    setStatistics({ kind: "loading" });
    try {
      const result = await client.trace.inspect(context, {
        mode: "statistics",
        filters: { cap: event.cap, ...(event.type ? { type: event.type } : {}) },
        time_range: timeRange,
      });
      if (!result.ok || !result.payload?.statistics) throw new Error(result.error?.message ?? "Unable to compute statistics");
      setStatistics({ kind: "ready", value: result.payload.statistics, partial: traceReadIsPartial(result.payload.diagnostics) });
    } catch (error) {
      setStatistics({ kind: "error", message: errorMessage(error) });
    }
  }, [client, context, event.cap, event.type, timeRange]);
  return <aside aria-label="Selected trace event" style={styles.detail}><div style={styles.detailHeader}><strong>{semanticEventKind(event)} · {event.trace_kind}</strong><button aria-label="Close event detail" onClick={onClose} style={styles.closeButton} type="button">×</button></div>
    <div style={styles.detailGrid}><Detail label="Context" value={event.context_id} /><Detail label="Intention" value={event.intention_id} /><Detail label="Execution" value={eventExecutionLabel(execution)} /><Detail label="Parent" value={event.parent_intention_id} /><Detail label="Root" value={event.root_intention_id} /><Detail label="Family" value={event.family} /><Detail label="Route" value={[event.from_context, event.to_context].filter(Boolean).join(" → ")} /><Detail label="Status" value={event.status} /><Detail label="Error" value={event.error_code} /><Detail label="Reason" value={event.reason_code} /></div>
    <div style={styles.statisticsActions}><button disabled={!context || !event.cap || !timeRange || statistics.kind === "loading"} onClick={() => void loadStatistics()} style={styles.button} type="button">{statistics.kind === "loading" ? "Computing…" : "Statistics"}</button>{!event.cap && <span style={styles.muted}>No Capacity on this event</span>}{!timeRange && <span style={styles.warning}>Select a valid range first</span>}</div>
    {statistics.kind === "error" && <div style={styles.warning}>{statistics.message}</div>}
    {statistics.kind === "ready" && <><CapacityStatistics value={statistics.value} />{statistics.partial && <div style={styles.warning}>Statistics are partial because the trace scan reached a resource limit.</div>}</>}
    {includePayloads && payload && <pre style={styles.pre}>{prettyPayload(payload)}</pre>}{!includePayloads && <div style={styles.muted}>Enable payloads to inspect parameters</div>}{includePayloads && !payload && <div style={styles.muted}>Parameters not recorded or not authorized</div>}<details style={styles.raw}><summary>Raw event</summary><pre style={styles.pre}>{JSON.stringify(event, null, 2)}</pre></details>
  </aside>;
}

function CapacityStatistics({ value }: { value: TraceCapacityStatistics }) {
  return <section aria-label={`Statistics for ${value.capacity}`} style={styles.statistics}>
    <div style={styles.statisticsTitle}>{value.capacity}</div>
    <div style={styles.statisticsGrid}>
      <Statistic label="Calls" value={String(value.calls)} />
      <Statistic label="Average" value={formatDuration(value.execution_ms?.average)} />
      <Statistic label="Minimum" value={formatDuration(value.execution_ms?.minimum)} />
      <Statistic label="Maximum" value={formatDuration(value.execution_ms?.maximum)} />
      <Statistic label="Average recurrence" value={formatDuration(value.recurrence_ms)} />
      <Statistic label="Success / Error" value={formatOutcomeRates(value)} />
    </div>
  </section>;
}

function Statistic({ label, value }: { label: string; value: string }) { return <div><span style={styles.statisticLabel}>{label}</span><strong style={styles.statisticValue}>{value}</strong></div>; }
function eventExecutionLabel(state: EventExecutionState): string | undefined {
  if (state.kind === "idle") return undefined;
  if (state.kind === "loading") return "Computing…";
  if (state.kind === "error") return "Unavailable";
  return state.durationMs === undefined ? "No terminal Response" : formatDuration(state.durationMs);
}

function EventViewport({ state, context, events, children, onLoadMore, scrollByContext }: { state: LocalState; context: string | undefined; events: TraceEvent[]; children: React.ReactNode; onLoadMore: () => void; scrollByContext: Map<string, number> }) {
  const viewportRef = useRef<HTMLDivElement>(null);
  const loadMorePendingRef = useRef(false);
  useLayoutEffect(() => {
    const viewport = viewportRef.current;
    if (!viewport || !context) return;
    viewport.scrollTop = scrollByContext.get(context) ?? 0;
  }, [context, scrollByContext]);
  useEffect(() => {
    if (state.kind !== "ready" || !state.loadingMore) loadMorePendingRef.current = false;
  }, [state]);
  return <div onScroll={(event) => {
    const viewport = event.currentTarget;
    if (context) scrollByContext.set(context, viewport.scrollTop);
    if (
      event.isTrusted
      && state.kind === "ready"
      && state.hasMore
      && !state.loadingMore
      && !loadMorePendingRef.current
      && traceScrollReachedLoadBoundary(viewport.scrollTop, viewport.clientHeight, viewport.scrollHeight)
    ) {
      loadMorePendingRef.current = true;
      onLoadMore();
    }
  }} ref={viewportRef} style={styles.timeline}>{!context && <EmptyState text="Select a Context to inspect its trace." />}{context && state.kind === "idle" && <EmptyState text="Open Trace to load events." />}{state.kind === "loading" && events.length === 0 && <EmptyState text="Reading trace…" />}{state.kind === "error" && events.length === 0 && <EmptyState error text={state.message} />}{state.kind === "error" && events.length > 0 && <div style={styles.warning}>{state.message} · showing previous result</div>}{state.kind === "ready" && events.length === 0 && <EmptyState text={state.hasMore ? "No event matches these filters in what was read." : "No event matches these filters."} />}{children}{state.kind === "ready" && <ListFooter footer={traceListFooter(state, events.length)} error={state.loadMoreError} onLoadMore={onLoadMore} />}</div>;
}

// The foot of the list: while older events remain, a button asks for them, so that a filtered list too short to scroll still
// reaches them (review I-04).
function ListFooter({ footer, error, onLoadMore }: { footer: TraceListFooter; error?: string; onLoadMore: () => void }) {
  if (footer === "none") return null;
  return <div style={styles.loadMore}>{footer === "loading" ? "Loading older events…"
    : footer === "error" ? <><span style={styles.warning}>{error}</span><button onClick={onLoadMore} style={styles.inlineButton} type="button">Retry</button></>
    : footer === "older" ? <button onClick={onLoadMore} style={styles.inlineButton} type="button">Load older events</button>
    : "Beginning of selected window"}</div>;
}

function PayloadToggle({ checked, onChange }: { checked: boolean; onChange: (value: boolean) => void }) { return <label style={styles.checkboxLabel}><input checked={checked} onChange={(event) => onChange(event.target.checked)} type="checkbox" />Payloads</label>; }
function ModeButton({ active, disabled, onClick, children }: { active: boolean; disabled?: boolean; onClick: () => void; children: React.ReactNode }) { return <button disabled={disabled} onClick={onClick} style={{ ...styles.modeButton, ...(active ? styles.modeButtonActive : undefined), ...(disabled ? styles.disabled : undefined) }} type="button">{children}</button>; }
function InlineButton({ active, children, onClick, title }: { active?: boolean; children: React.ReactNode; onClick: () => void; title?: string }) { return <button onClick={(event) => { event.stopPropagation(); onClick(); }} style={{ ...styles.inlineButton, ...(active ? styles.inlineButtonActive : undefined) }} title={title} type="button">{children}</button>; }
function Relation({ label, children }: { label: string; children: React.ReactNode }) { return <div style={styles.relation}><span style={styles.relationLabel}>{label}</span><div style={styles.relationValues}>{children}</div></div>; }
function Status({ value, error }: { value: string; error: boolean }) { return <span style={{ ...styles.status, ...(error ? styles.statusError : undefined) }}>{value}</span>; }
function LayerBadge({ layer }: { layer: TraceCapacityLayer }) { return <span style={{ ...styles.layerBadge, ...(layer === "wrapper" ? styles.layerBadgeWrapper : layer === "interface" ? styles.layerBadgeInterface : undefined) }}>{layer === "interface" ? "UI" : layer}</span>; }
function LayerFilter({ value, onChange }: { value: LayerSelection; onChange: (layer: TraceCapacityLayer, checked: boolean) => void }) {
  const options: Array<{ layer: TraceCapacityLayer; label: string }> = [{ layer: "interface", label: "UI" }, { layer: "wrapper", label: "Wrapper" }, { layer: "engine", label: "Engine" }];
  return <fieldset style={styles.layerFilter}><legend style={styles.fieldLabel}>Layers</legend>{options.map((option) => <label key={option.layer} style={styles.layerOption}><input checked={value[option.layer]} onChange={(event) => onChange(option.layer, event.target.checked)} type="checkbox" />{option.label}</label>)}</fieldset>;
}
function Detail({ label, value }: { label: string; value: string | undefined }) { return value ? <><span style={styles.detailLabel}>{label}</span><span>{value}</span></> : null; }
function FilterSelect<T extends string>({ label, value, options, onChange }: { label: string; value: T; options: readonly T[]; onChange: (value: T) => void }) { return <label style={styles.field}><span style={styles.fieldLabel}>{label}</span><select onChange={(event) => onChange(event.target.value as T)} style={styles.control} value={value}>{options.map((option) => <option key={option} value={option}>{option}</option>)}</select></label>; }
function FilterInput({ label, value, placeholder, onChange }: { label: string; value: string; placeholder: string; onChange: (value: string) => void }) { return <label style={styles.field}><span style={styles.fieldLabel}>{label}</span><input onChange={(event) => onChange(event.target.value)} placeholder={placeholder} style={styles.control} value={value} /></label>; }
function WindowFilter({ fromDepth, fromUnit, toDepth, toUnit, disabled, onFromDepth, onFromUnit, onToDepth, onToUnit }: {
  fromDepth: string; fromUnit: TraceWindowUnit; toDepth: string; toUnit: TraceWindowUnit; disabled?: boolean;
  onFromDepth: (value: string) => void; onFromUnit: (value: TraceWindowUnit) => void;
  onToDepth: (value: string) => void; onToUnit: (value: TraceWindowUnit) => void;
}) {
  const title = disabled ? "Ignored when searching by unique intention id" : "Relative to now; use To 0 for now";
  return <fieldset disabled={disabled} style={{ ...styles.windowField, ...(disabled ? styles.disabled : undefined) }} title={title}><legend style={styles.fieldLabel}>Range ago</legend><RelativeTimeInput depth={fromDepth} label="From" min="1" onDepth={onFromDepth} onUnit={onFromUnit} unit={fromUnit} /><RelativeTimeInput depth={toDepth} label="To" min="0" onDepth={onToDepth} onUnit={onToUnit} unit={toUnit} /></fieldset>;
}
function RelativeTimeInput({ depth, unit, label, min, onDepth, onUnit }: { depth: string; unit: TraceWindowUnit; label: string; min: string; onDepth: (value: string) => void; onUnit: (value: TraceWindowUnit) => void }) {
  return <label style={styles.windowBound}><span style={styles.windowBoundLabel}>{label}</span><span style={styles.windowControl}><input aria-label={`Trace range ${label.toLowerCase()}`} min={min} onChange={(event) => onDepth(event.target.value)} step="1" style={styles.windowDepth} type="number" value={depth} /><select aria-label={`Trace range ${label.toLowerCase()} unit`} onChange={(event) => onUnit(event.target.value as TraceWindowUnit)} style={styles.windowUnit} value={unit}><option value="s">s</option><option value="m">m</option><option value="h">h</option><option value="d">d</option></select></span></label>;
}
function Summary({ value, label, tone }: { value: number; label: string; tone?: "error" }) { return <span style={{ ...styles.summaryItem, ...(tone === "error" ? styles.summaryError : undefined) }}><strong>{value}</strong> {label}</span>; }
function EmptyState({ text, error }: { text: string; error?: boolean }) { return <div style={{ ...styles.empty, ...(error ? styles.emptyError : undefined) }}>{text}</div>; }

async function readTraceEvents(
  client: CapabilityClient,
  context: string,
  filters: TraceFilters,
  includePayloads: boolean,
  maximum: number,
  orderBy: "ts_ns ASC" | "ts_ns DESC" = "ts_ns ASC",
  timeRange?: TraceTimeRange,
  scope: TraceSearchScope = "context",
): Promise<{ events: TraceEvent[]; durationMs?: number; limitReached: boolean; partial: boolean }> {
  const pageSize = 500; const events: TraceEvent[] = []; let durationMs = 0; let offset = 0; let partial = false;
  while (offset < maximum) {
    const limit = Math.min(pageSize, maximum - offset);
    const result = await readTracePage(client, context, filters, includePayloads, offset, limit, orderBy, timeRange, scope);
    const page = result.events; events.push(...page); durationMs += result.durationMs ?? 0;
    // A read that stopped on its budget is not continued: the next page would stop at the same place.
    if (result.partial) { partial = true; break; }
    if (page.length < limit) break;
    offset += page.length;
  }
  return { events: deduplicateTraceEvents(events), durationMs, limitReached: events.length >= maximum, partial };
}

const TRACE_PAGE_SIZE = 500;

async function readTracePage(
  client: CapabilityClient,
  context: string,
  filters: TraceFilters,
  includePayloads: boolean,
  offset: number,
  limit: number,
  orderBy: "ts_ns ASC" | "ts_ns DESC",
  timeRange?: TraceTimeRange,
  scope: TraceSearchScope = "context",
): Promise<{ events: TraceEvent[]; durationMs?: number; partial: boolean; diagnostics?: unknown }> {
  const result = await client.trace.inspect(context, { mode: "events", limit, offset, order_by: orderBy, include_payloads: includePayloads, filters, time_range: timeRange, scope });
  if (!result.ok) throw new Error(result.error?.message ?? `Unable to inspect trace in ${context}`);
  return { events: result.payload?.events ?? [], durationMs: result.payload?.duration_ms, partial: traceReadIsPartial(result.payload?.diagnostics), diagnostics: result.payload?.diagnostics };
}

async function mapWithConcurrency<T, R>(values: T[], concurrency: number, task: (value: T) => Promise<R>): Promise<R[]> {
  const output = new Array<R>(values.length); let cursor = 0;
  const worker = async () => { while (cursor < values.length) { const index = cursor++; output[index] = await task(values[index]); } };
  await Promise.all(Array.from({ length: Math.min(concurrency, values.length) }, worker)); return output;
}

function localEvents(state: LocalState): TraceEvent[] { return state.kind === "ready" ? state.events : state.kind === "loading" || state.kind === "error" ? state.previous ?? [] : []; }
function eventStats(events: TraceEvent[]) { return { intentions: events.filter((event) => event.msg_kind === "intention").length, responses: events.filter((event) => event.msg_kind === "response").length, errors: events.filter(traceEventIsAnomaly).length }; }
function semanticEventKind(event: TraceEvent): string { if (traceEventIsAnomaly(event)) return "Anomaly"; if (event.msg_kind === "intention") return "Intention"; if (event.msg_kind === "response") return "Response"; if (/Await|ResponseEnter/i.test(event.trace_kind)) return "Waiting"; if (/Family|Wrapper|Wrp/i.test(event.trace_kind)) return "Processing"; return event.trace_kind; }
function intentionRoutes(events: TraceEvent[]): string[] {
  const routes = new Set<string>();
  for (const event of events) {
    const source = event.from_context;
    const destination = event.to_context;
    if (source || destination) routes.add(`${source ?? "?"} → ${destination ?? "?"}`);
  }
  return [...routes].slice(0, 3);
}
function intentionPreview(content: ReturnType<typeof parseIntentionContent>, includePayloads: boolean): string { if (!includePayloads) return "Enable payloads to inspect parameters"; return !content ? "Parameters not recorded or not authorized" : JSON.stringify({ params: content.params ?? {}, matters: content.matters, to: content.to }, null, 2); }
function eventKey(event: TraceEvent, index: number): string { return `${event.context_id ?? ""}:${String(event.event_id ?? `${event.ts_ns}:${index}`)}`; }
function formatTime(value: string): string { const date = new Date(value); return Number.isNaN(date.valueOf()) ? value : date.toISOString().slice(11, 23); }
function formatNanoseconds(value: number): string { return Number.isFinite(value) ? String(value) : "—"; }
function formatDuration(value: number | undefined): string {
  if (value === undefined || !Number.isFinite(value)) return "—";
  if (value < 1) return `${value.toFixed(2)} ms`;
  if (value < 1_000) return `${value.toFixed(value < 10 ? 2 : 1)} ms`;
  if (value < 60_000) return `${(value / 1_000).toFixed(2)} s`;
  if (value < 3_600_000) return `${(value / 60_000).toFixed(2)} min`;
  return `${(value / 3_600_000).toFixed(2)} h`;
}
function formatOutcomeRates(value: TraceCapacityStatistics): string {
  if (value.completed <= 0) return "—";
  return `${Math.round((value.successes / value.completed) * 100)}% / ${Math.round((value.errors / value.completed) * 100)}%`;
}
function shortId(value: string): string { return value.length > 18 ? `${value.slice(0, 8)}…${value.slice(-6)}` : value; }
function prettyPayload(value: string): string { try { return JSON.stringify(JSON.parse(value), null, 2); } catch { return value; } }
function errorMessage(error: unknown): string { return error instanceof Error ? error.message : "Unable to inspect trace"; }

const styles: Record<string, React.CSSProperties> = {
  root: { display: "flex", position: "relative", flexDirection: "column", width: "100%", height: "100%", background: "var(--syn-trace-bg)", color: "var(--syn-text-primary)", fontFamily: "monospace", overflow: "hidden" },
  header: { display: "flex", alignItems: "center", justifyContent: "space-between", gap: 16, padding: "12px 18px", borderBottom: "1px solid var(--syn-border-soft)" },
  eyebrow: { fontSize: 9, fontWeight: 800, letterSpacing: "0.12em", textTransform: "uppercase", opacity: 0.45 },
  contextButton: { marginTop: 3, border: 0, background: "transparent", color: "inherit", cursor: "pointer", fontFamily: "inherit", fontSize: 13, fontWeight: 700, padding: 0 },
  headerActions: { display: "flex", alignItems: "center", gap: 5 },
  button: { border: "1px solid var(--syn-control-border)", borderRadius: 5, background: "var(--syn-control-bg)", color: "inherit", cursor: "pointer", fontFamily: "inherit", padding: "5px 10px" },
  modeButton: { border: "1px solid transparent", borderRadius: 5, background: "transparent", color: "inherit", cursor: "pointer", fontFamily: "inherit", fontSize: 10, padding: "5px 8px", opacity: 0.6 },
  modeButtonActive: { borderColor: "var(--syn-selected-border)", background: "var(--syn-control-active-bg)", opacity: 1 }, disabled: { opacity: 0.3, cursor: "default" },
  filters: { display: "flex", alignItems: "end", flexWrap: "wrap", gap: 8, padding: "9px 18px", background: "var(--syn-operational-panel-bg)", borderBottom: "1px solid var(--syn-border-soft)" },
  layerFilter: { display: "flex", alignItems: "center", gap: 8, minHeight: 27, boxSizing: "border-box", margin: 0, border: "1px solid var(--syn-control-border)", borderRadius: 4, padding: "2px 8px 4px" }, layerOption: { display: "flex", alignItems: "center", gap: 3, fontSize: 10, fontWeight: 600 },
  field: { display: "flex", flexDirection: "column", gap: 3 }, fieldLabel: { fontSize: 9, fontWeight: 700, textTransform: "uppercase", opacity: 0.45 },
  control: { minWidth: 118, border: "1px solid var(--syn-control-border)", borderRadius: 4, background: "var(--syn-control-bg)", color: "inherit", fontFamily: "inherit", fontSize: 11, padding: "5px 7px" },
  windowField: { display: "flex", alignItems: "end", gap: 7, minHeight: 27, boxSizing: "border-box", margin: 0, border: "1px solid var(--syn-control-border)", borderRadius: 4, padding: "2px 7px 5px" }, windowBound: { display: "flex", flexDirection: "column", gap: 2 }, windowBoundLabel: { fontSize: 8, opacity: 0.45 },
  windowControl: { display: "flex", alignItems: "stretch" }, windowDepth: { width: 54, border: "1px solid var(--syn-control-border)", borderRight: 0, borderRadius: "4px 0 0 4px", background: "var(--syn-control-bg)", color: "inherit", fontFamily: "inherit", fontSize: 11, padding: "5px 7px" }, windowUnit: { width: 42, border: "1px solid var(--syn-control-border)", borderRadius: "0 4px 4px 0", background: "var(--syn-control-bg)", color: "inherit", fontFamily: "inherit", fontSize: 11, padding: "5px 4px" },
  checkboxLabel: { display: "flex", alignItems: "center", gap: 5, minHeight: 27, fontSize: 10, opacity: 0.8 },
  applyButton: { border: "1px solid var(--syn-selected-border)", borderRadius: 4, background: "var(--syn-control-active-bg)", color: "inherit", cursor: "pointer", fontFamily: "inherit", fontSize: 10, padding: "5px 9px" },
  summary: { display: "flex", alignItems: "center", gap: 14, padding: "7px 18px", borderBottom: "1px solid var(--syn-border-soft)", fontSize: 10 }, summaryItem: { opacity: 0.65 }, summaryError: { color: "var(--syn-feedback-error)", opacity: 1 }, duration: { marginLeft: "auto", opacity: 0.35 },
  timeline: { flex: 1, minHeight: 0, overflowY: "auto", padding: "4px 18px 24px" },
  loadMore: { display: "flex", alignItems: "center", justifyContent: "center", gap: 8, minHeight: 42, fontSize: 10, opacity: 0.55 },
  event: { display: "grid", gridTemplateColumns: "86px 82px minmax(0, 1fr)", minHeight: 48, borderBottom: "1px solid var(--syn-border-soft)", cursor: "default", padding: "7px 6px", boxSizing: "border-box" }, eventError: { background: "var(--syn-feedback-error-bg)" },
  time: { paddingTop: 2, fontSize: 10, opacity: 0.45 }, eventType: { paddingTop: 2, fontSize: 10, fontWeight: 800 }, eventTypeError: { color: "var(--syn-feedback-error)" }, eventMain: { minWidth: 0 },
  eventHead: { display: "flex", alignItems: "center", flexWrap: "wrap", gap: 7 }, eventLinks: { display: "flex", alignItems: "center", flexWrap: "wrap", gap: "3px 10px", marginTop: 5, fontSize: 9, opacity: 0.58 },
  inlineButton: { border: 0, borderRadius: 3, background: "transparent", color: "inherit", cursor: "pointer", fontFamily: "inherit", fontSize: "inherit", padding: "1px 3px", textDecoration: "underline", textDecorationColor: "var(--syn-selected-border)", textUnderlineOffset: 2 }, inlineButtonActive: { background: "var(--syn-control-active-bg)", textDecoration: "none" },
  status: { borderRadius: 10, background: "var(--syn-control-bg)", padding: "2px 6px", fontSize: 9, fontWeight: 700 }, statusError: { color: "var(--syn-feedback-error)" }, errorCode: { color: "var(--syn-feedback-error)", fontSize: 9 }, reasonCode: { color: "var(--syn-feedback-warning)", fontSize: 9 }, muted: { fontSize: 10, opacity: 0.4 },
  layerBadge: { border: "1px solid var(--syn-border-soft)", borderRadius: 999, padding: "1px 5px", fontSize: 8, letterSpacing: "0.06em", textTransform: "uppercase", opacity: 0.72 },
  layerBadgeWrapper: { borderColor: "var(--syn-accent)", color: "var(--syn-accent)" }, layerBadgeInterface: { borderColor: "var(--syn-warning)", color: "var(--syn-warning)" },
  empty: { display: "grid", minHeight: 180, placeItems: "center", fontSize: 11, opacity: 0.45 }, emptyError: { color: "var(--syn-feedback-error)", opacity: 1 }, warning: { color: "var(--syn-feedback-warning)", fontSize: 10 }, notice: { padding: "7px 18px", fontSize: 10, opacity: 0.5 },
  followRoot: { display: "flex", flexDirection: "column", flex: 1, minHeight: 0 }, followToolbar: { display: "flex", alignItems: "center", gap: 10, padding: "10px 18px", borderBottom: "1px solid var(--syn-border-soft)" }, followIdentity: { display: "flex", alignItems: "center", gap: 8, minWidth: 0, marginRight: "auto", fontSize: 11 }, followLabel: { fontSize: 9, fontWeight: 800, textTransform: "uppercase", opacity: 0.45 },
  relations: { display: "grid", gridTemplateColumns: "repeat(3, minmax(0, 1fr))", gap: 8, padding: "10px 18px", background: "var(--syn-operational-panel-bg)", borderBottom: "1px solid var(--syn-border-soft)" }, relation: { minWidth: 0 }, relationLabel: { display: "block", marginBottom: 5, fontSize: 9, fontWeight: 800, textTransform: "uppercase", opacity: 0.45 }, relationValues: { display: "flex", alignItems: "center", flexWrap: "wrap", gap: 5, fontSize: 10 }, followEvents: { flex: 1, minHeight: 0, overflowY: "auto", padding: "5px 18px 180px" },
  flowRoot: { display: "flex", flexDirection: "column", flex: 1, minHeight: 0 }, flowHeader: { display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12, padding: "8px 18px", borderBottom: "1px solid var(--syn-border-soft)", fontSize: 10, opacity: 0.7 }, treeNavigation: { display: "flex", alignItems: "center", gap: 8 }, flowCanvas: { flex: 1, minHeight: 0, overflow: "auto", padding: 24 },
  branch: { display: "flex", alignItems: "center", gap: 32, position: "relative", margin: "7px 0" }, children: { display: "flex", position: "relative", flexDirection: "column", gap: 5, paddingLeft: 16, borderLeft: "1px solid var(--syn-border-medium)" },
  flowNode: { display: "flex", flexDirection: "column", alignItems: "flex-start", gap: 4, width: 230, boxSizing: "border-box", border: "1px solid var(--syn-control-border)", borderRadius: 7, background: "var(--syn-control-bg)", color: "inherit", cursor: "pointer", fontFamily: "inherit", fontSize: 9, padding: "9px 10px", textAlign: "left" }, flowNodeSelected: { borderColor: "var(--syn-selected-border)", boxShadow: "0 0 0 1px var(--syn-selected-border)" }, flowNodeError: { borderColor: "var(--syn-feedback-error)" }, flowNodeCap: { fontSize: 11, fontWeight: 800 }, flowRoute: { maxWidth: "100%", opacity: 0.7, overflowWrap: "anywhere" }, flowContexts: { display: "flex", flexDirection: "column", gap: 2, maxWidth: "100%", opacity: 0.55, overflowWrap: "anywhere" }, contextLink: { border: 0, background: "transparent", color: "inherit", cursor: "pointer", fontFamily: "inherit", fontSize: "inherit", padding: 0, textAlign: "left", textDecoration: "underline" }, cycle: { border: "1px dashed var(--syn-feedback-warning)", borderRadius: 4, padding: 6, fontSize: 9 },
  detail: { position: "absolute", right: 12, bottom: 12, zIndex: 3, width: "min(520px, calc(100% - 24px))", maxHeight: "45%", overflow: "auto", boxSizing: "border-box", border: "1px solid var(--syn-border-medium)", borderRadius: 8, background: "var(--syn-surface-overlay)", boxShadow: "0 12px 40px rgba(0,0,0,0.35)", padding: 12, fontSize: 10 }, detailHeader: { display: "flex", justifyContent: "space-between", alignItems: "center", gap: 10, marginBottom: 9 }, closeButton: { border: 0, background: "transparent", color: "inherit", cursor: "pointer", fontSize: 18 }, detailGrid: { display: "grid", gridTemplateColumns: "72px minmax(0, 1fr)", gap: "4px 8px", overflowWrap: "anywhere" }, detailLabel: { opacity: 0.45 }, pre: { maxHeight: 260, overflow: "auto", borderRadius: 4, background: "var(--syn-control-bg)", padding: 9, fontSize: 10, whiteSpace: "pre-wrap", overflowWrap: "anywhere" }, raw: { marginTop: 8 },
  statisticsActions: { display: "flex", alignItems: "center", gap: 8, marginTop: 12 }, statistics: { marginTop: 10, border: "1px solid var(--syn-border-soft)", borderRadius: 6, background: "var(--syn-control-bg)", padding: 10 }, statisticsTitle: { marginBottom: 8, fontSize: 11, fontWeight: 800 }, statisticsGrid: { display: "grid", gridTemplateColumns: "repeat(3, minmax(0, 1fr))", gap: "10px 12px" }, statisticLabel: { display: "block", marginBottom: 2, fontSize: 8, textTransform: "uppercase", opacity: 0.45 }, statisticValue: { display: "block", fontSize: 11 },
};
