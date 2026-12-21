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

import { useEffect, useRef, useState } from "react";
import { useBriqueSubstrate } from "../../React_Substrate_Adapter/context.js";
import { createCapabilityClient } from "../../Brique_Substrate/capability/index.js";
import type { CapabilityMeaningQueryFilter } from "../../Brique_Substrate/capability/typed.js";
import type { CurrentSemanticFilter } from "../Projection/Semantic/contracts.js";
import type { InspectionTarget, SemanticBrowseItem, SemanticBrowseState } from "./contracts.js";
import { usePreview } from "../Overlay/PreviewContext.js";
import { isModKey } from "../shared/platformKeys.js";
import { useOpen } from "../Overlay/OpenContext.js";
import { BROWSE_QUERY_LIMIT, mergeBrowseAnswers, type BrowseResult } from "./browseResults.js";
import { browseHint, meaningQueryFilters } from "./browseFilter.js";
import { formatGesture } from "../shared/platformKeys.js";

const ROOT_CONTEXT = "/root";

export type BrowseViewProps = {
  /** The filter of the last Cmd+Enter: the one the results answer. */
  semanticFilter: CurrentSemanticFilter | null;
  /** The filter of the current Semantic selection: what Cmd+Enter would ask. */
  selectionFilter?: CurrentSemanticFilter | null;
  onTargetSelect: (target: InspectionTarget) => void;
  onActivateContext: (contextPath: string) => void;
  onOpenInNewTab?: (target: InspectionTarget) => void;
};

export function BrowseView({ semanticFilter, selectionFilter = null, onTargetSelect, onActivateContext, onOpenInNewTab }: BrowseViewProps) {
  const substrate = useRef(useBriqueSubstrate());
  const capabilityClient = useRef(createCapabilityClient(substrate.current));
  const querySeq = useRef(0);
  const [browseState, setBrowseState] = useState<SemanticBrowseState>({ kind: "idle" });
  const [notices, setNotices] = useState<string[]>([]);

  useEffect(() => {
    if (!semanticFilter) {
      setBrowseState({ kind: "idle" });
      return;
    }

    const seq = ++querySeq.current;
    setBrowseState({ kind: "loading" });
    setNotices([]);

    void runBrowseQuery(capabilityClient.current, semanticFilter).then(
      ({ items, notices: found }) => {
        if (seq !== querySeq.current) return;
        setNotices(found);
        setBrowseState({ kind: "ready", items });
      },
      (err: unknown) => {
        if (seq !== querySeq.current) return;
        setBrowseState({
          kind: "error",
          message: err instanceof Error ? err.message : "Query failed.",
        });
      }
    );
  }, [semanticFilter]);

  return (
    <section aria-label="Browse Brique elements" style={styles.root}>
      <BrowseHintLine hint={browseHint(semanticFilter, selectionFilter)} />
      {browseState.kind === "loading" && (
        <p style={styles.status}>Querying…</p>
      )}
      {browseState.kind === "error" && (
        <p style={{ ...styles.status, ...styles.statusError }}>{browseState.message}</p>
      )}
      {browseState.kind === "ready" && notices.length > 0 && (
        <p role="status" style={{ ...styles.status, ...styles.statusWarning }}>{notices.join(" · ")}</p>
      )}
      {browseState.kind === "ready" && browseState.items.length === 0 && notices.length === 0 && (
        <p style={styles.status}>No elements match the current filter.</p>
      )}
      {browseState.kind === "ready" && browseState.items.length > 0 && (
        <ul style={styles.list}>
          {browseState.items.map((item) => (
            <BrowseItem
              key={item.element_id}
              item={item}
              onSelect={onTargetSelect}
              onActivateContext={onActivateContext}
              onOpenInNewTab={onOpenInNewTab}
            />
          ))}
        </ul>
      )}
    </section>
  );
}

function BrowseItem({
  item,
  onSelect,
  onActivateContext,
  onOpenInNewTab,
}: {
  item: SemanticBrowseItem;
  onSelect: (target: InspectionTarget) => void;
  onActivateContext: (contextPath: string) => void;
  onOpenInNewTab?: (target: InspectionTarget) => void;
}) {
  const { requestPreview, dismissPreview } = usePreview();
  const { requestOpen } = useOpen();
  const ctxId = (item.ctx_id ?? "") || ROOT_CONTEXT;
  const elementName = item.element_type === "context" ? ctxId : item.name;
  const target: InspectionTarget = {
    context: ctxId,
    elementKind: item.element_type,
    elementName,
    sourcePath: deriveSourcePath(item.element_type, item.name),
  };

  return (
    <li style={styles.item}>
      <button
        style={styles.itemButton}
        type="button"
        onClick={(e) => {
          if (isModKey(e)) { dismissPreview(); onActivateContext(ctxId); return; }
          if (e.shiftKey && (target.elementKind === "document" || target.elementKind === "matter")) requestOpen({ elementKind: target.elementKind, elementName: target.elementName, context: target.context });
          else onSelect(target);
        }}
        onAuxClick={(e) => {
          if (e.button === 1) { e.preventDefault(); onOpenInNewTab?.(target); }
        }}
        onMouseEnter={(e) => {
          if (e.ctrlKey) requestPreview({ elementKind: target.elementKind, elementName: target.elementName, context: target.context, pos: { x: e.clientX, y: e.clientY } });
        }}
      >
        <span style={styles.itemKind}>{item.element_type}</span>
        <span style={styles.itemName}>{item.name}</span>
        <span style={styles.itemCtx}>{ctxId}</span>
      </button>
    </li>
  );
}

function deriveSourcePath(elementType: string, name: string): string | undefined {
  if (elementType === "matter") return `matter/${name}`;
  if (elementType === "capacity") return `capacity/${name}`;
  if (elementType === "structure") return `structure/${name}`;
  if (elementType === "schema") return `schema/${name}`;
  if (elementType === "document") return `document/${name}`;
  return undefined;
}

type CapabilityClient = ReturnType<typeof createCapabilityClient>;

async function runBrowseQuery(
  client: CapabilityClient,
  filter: CurrentSemanticFilter
): Promise<BrowseResult> {
  const filters: CapabilityMeaningQueryFilter[] = meaningQueryFilters(filter);

  const kinds = filter.kinds.length > 0 ? filter.kinds : [undefined];

  const results = await Promise.all(
    kinds.map((kind) =>
      client.meaning.query(ROOT_CONTEXT, {
        ...(kind ? { element_kind: kind } : {}),
        ...(filter.context ? { ctx_id: filter.context.ctxId, ctx_mode: filter.context.mode } : {}),
        ...(filters.length > 0 ? { filters } : {}),
        limit: BROWSE_QUERY_LIMIT,
        offset: 0,
      })
    )
  );

  return mergeBrowseAnswers(results.map((r, i) => ({
    kind: kinds[i],
    ok: r.ok,
    rows: r.payload?.result ?? [],
    truncated: r.payload?.truncated,
    error: r.error?.message,
  })));
}

// Cmd+Enter alone runs the query: this line always says what it would do, so it is never a hidden step.
function BrowseHintLine({ hint }: { hint: ReturnType<typeof browseHint> }) {
  const key = <kbd style={styles.kbd}>{formatGesture("{Mod} + Enter")}</kbd>;
  if (hint === "select") {
    return (
      <p role="status" style={styles.status}>
        Select values or keys in Semantic Projection (Use), then press {key} to browse. In Edit, the{" "}
        <strong>Default</strong> button of a window chooses what is selected when the view is used.
      </p>
    );
  }
  if (hint === "run") return <p role="status" style={{ ...styles.status, ...styles.hint, ...styles.statusPending }}>Press {key} to browse the selection.</p>;
  if (hint === "rerun") return <p role="status" style={{ ...styles.status, ...styles.hint, ...styles.statusPending }}>The selection changed: press {key} to browse it.</p>;
  return <p role="status" style={{ ...styles.status, ...styles.hint }}>Results of the current selection · {key} to browse again.</p>;
}

const styles: Record<string, React.CSSProperties> = {
  root: {
    display: "flex",
    flexDirection: "column",
    flex: 1,
    minWidth: 0,
    minHeight: 0,
    overflow: "hidden",
  },
  status: {
    padding: "16px 14px",
    margin: 0,
    color: "var(--syn-text-muted)",
    fontSize: 11,
    fontStyle: "italic",
    lineHeight: 1.6,
  },
  statusWarning: {
    color: "var(--syn-feedback-warning)",
    fontStyle: "normal",
    padding: "6px 14px",
  },
  statusError: {
    color: "var(--syn-feedback-error)",
    fontStyle: "normal",
  },
  // The line above the results: close to them.
  hint: {
    padding: "8px 14px 2px",
  },
  statusPending: {
    color: "var(--syn-nav-title)",
    fontWeight: 600,
  },
  kbd: {
    fontSize: 10,
    fontFamily: "monospace",
    background: "var(--syn-control-bg)",
    border: "1px solid var(--syn-control-border)",
    borderRadius: 3,
    padding: "1px 4px",
  },
  list: {
    listStyle: "none",
    margin: 0,
    padding: "4px 0",
    overflowY: "auto",
    flex: 1,
  },
  item: {
    margin: 0,
    padding: 0,
  },
  itemButton: {
    width: "100%",
    display: "grid",
    gridTemplateColumns: "auto 1fr auto",
    alignItems: "center",
    gap: 8,
    padding: "7px 14px",
    background: "transparent",
    border: "none",
    borderBottom: "1px solid var(--syn-border-soft)",
    color: "inherit",
    cursor: "pointer",
    textAlign: "left" as const,
    fontFamily: "monospace",
  },
  itemKind: {
    flexShrink: 0,
    fontSize: 9,
    fontWeight: 900,
    letterSpacing: "0.08em",
    textTransform: "uppercase" as const,
    color: "var(--syn-nav-title)",
    padding: "1px 5px",
    border: "1px solid var(--syn-border-medium)",
    borderRadius: 3,
  },
  itemName: {
    fontSize: 12,
    color: "var(--syn-text-primary)",
    overflow: "hidden",
    textOverflow: "ellipsis",
    whiteSpace: "nowrap" as const,
    minWidth: 0,
  },
  itemCtx: {
    fontSize: 10,
    color: "var(--syn-text-muted)",
    overflow: "hidden",
    textOverflow: "ellipsis",
    whiteSpace: "nowrap" as const,
    minWidth: 0,
    maxWidth: 120,
  },
};
