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

import { useEffect, useMemo, useState } from "react";
import type {
  ActiveContextStructure,
  ElementGroup,
  ElementItem,
  ElementSelectionRequest,
  TargetOpeningRequest,
} from "./contracts.js";
import { ENGINE_CAPACITY_ITEMS, extractElementGroups } from "./contracts.js";
import { usePreview } from "../../../Overlay/PreviewContext.js";
import { useOpen } from "../../../Overlay/OpenContext.js";

const COMPACT_LIMIT = 3;
const ITEM_HEIGHT = 28;
const LIST_MAX_ITEMS = 10;
const DOC_COL_MAX_ITEMS = 5;

export type ElementGroupsProps = {
  activeContextStructure: ActiveContextStructure | undefined;
  activeContext: string;
  selectedElement: ElementItem | undefined;
  expanded: boolean;
  onSelectElement: (request: ElementSelectionRequest) => void;
  onOpenElement: (request: TargetOpeningRequest) => void;
  onOpenInNewTab?: (context: string, elementKind: string, elementName: string) => void;
};

export function ElementGroups({
  activeContextStructure,
  activeContext,
  selectedElement,
  expanded,
  onSelectElement,
  onOpenElement,
  onOpenInNewTab,
}: ElementGroupsProps) {
  const { requestPreview } = usePreview();
  const { requestOpen } = useOpen();
  const [engineCapacitiesOpen, setEngineCapacitiesOpen] = useState(false);
  const groups = activeContextStructure
    ? extractElementGroups(activeContextStructure.root)
    : [];

  useEffect(() => setEngineCapacitiesOpen(false), [activeContext]);

  if (groups.length === 0) {
    return (
      <div style={styles.empty}>
        {activeContextStructure ? "No elements in this context." : ""}
      </div>
    );
  }

  if (!expanded) {
    return (
      <>
        <div style={styles.compactBody}>
          {groups.map((group) => (
            <div key={group.kind} style={styles.compactSection}>
              <div style={styles.compactHeaderRow}>
                <span style={styles.compactHeader}>{group.label}</span>
                {group.kind === "capacity" && (
                  <EngineButton onClick={() => setEngineCapacitiesOpen(true)} />
                )}
              </div>
              {group.items.slice(0, COMPACT_LIMIT).map((item) => {
                const isSelected = selectedElement?.key === item.key;
                return (
                  <div
                    key={item.key}
                    style={{
                      ...styles.compactItem,
                      ...(isSelected ? styles.compactItemSelected : {}),
                    }}
                    onClick={(e) => {
                      if (e.shiftKey && (item.kind === "document" || item.kind === "matter")) requestOpen({ elementKind: item.kind, elementName: item.name, context: activeContext });
                      else onSelectElement({ element: item });
                    }}
                    onAuxClick={(e) => {
                      if (e.button === 1) { e.preventDefault(); onOpenInNewTab?.(activeContext, item.kind, item.name); }
                    }}
                    onDoubleClick={() => onOpenElement({ element: item })}
                    onMouseEnter={(e) => {
                      if (e.ctrlKey) requestPreview({ elementKind: item.kind, elementName: item.name, context: activeContext, pos: { x: e.clientX, y: e.clientY } });
                    }}
                    title={item.key}
                  >
                    {item.name}{item.capacityFamily && <span style={styles.family}> · {item.capacityFamily}</span>}
                  </div>
                );
              })}
              {group.items.length > COMPACT_LIMIT && (
                <div style={styles.compactMore}>…</div>
              )}
            </div>
          ))}
        </div>
        {engineCapacitiesOpen && <EngineCapacitiesDialog activeContext={activeContext} onClose={() => setEngineCapacitiesOpen(false)} onOpenInNewTab={onOpenInNewTab} onSelectElement={onSelectElement} selectedElement={selectedElement} />}
      </>
    );
  }

  const docGroup = groups.find((g) => g.kind === "document");
  const otherGroups = groups.filter((g) => g.kind !== "document");

  return (
    <div style={styles.body}>
      {docGroup && (
        <div style={styles.documentSection}>
          <DocumentBrick
            group={docGroup}
            activeContext={activeContext}
            selectedElement={selectedElement}
            onSelectElement={onSelectElement}
            onOpenElement={onOpenElement}
            onPreviewRequest={requestPreview}
            onOpenRequest={requestOpen}
            onOpenInNewTab={onOpenInNewTab}
          />
        </div>
      )}
      {otherGroups.length > 0 && (
        <div style={styles.brickGrid}>
          {otherGroups.map((group) => (
            <CategoryBrick
              key={group.kind}
              group={group}
              activeContext={activeContext}
              selectedElement={selectedElement}
              onSelectElement={onSelectElement}
              onOpenElement={onOpenElement}
              onPreviewRequest={requestPreview}
              onOpenRequest={requestOpen}
              onOpenInNewTab={onOpenInNewTab}
              onOpenEngineCapacities={group.kind === "capacity" ? () => setEngineCapacitiesOpen(true) : undefined}
            />
          ))}
        </div>
      )}
      {engineCapacitiesOpen && <EngineCapacitiesDialog activeContext={activeContext} onClose={() => setEngineCapacitiesOpen(false)} onOpenInNewTab={onOpenInNewTab} onSelectElement={onSelectElement} selectedElement={selectedElement} />}
    </div>
  );
}

type CategoryBrickProps = {
  group: ElementGroup;
  activeContext: string;
  selectedElement: ElementItem | undefined;
  onSelectElement: (request: ElementSelectionRequest) => void;
  onOpenElement: (request: TargetOpeningRequest) => void;
  onPreviewRequest: (target: { elementKind: string; elementName: string; context: string; pos: { x: number; y: number } }) => void;
  onOpenRequest: (target: { elementKind: string; elementName: string; context: string }) => void;
  onOpenInNewTab?: (context: string, elementKind: string, elementName: string) => void;
  onOpenEngineCapacities?: () => void;
};

function DocumentBrick({
  group,
  activeContext,
  selectedElement,
  onSelectElement,
  onOpenElement,
  onPreviewRequest,
  onOpenRequest,
  onOpenInNewTab,
}: CategoryBrickProps) {
  const renderItem = (item: ElementItem) => {
    const isSelected = selectedElement?.key === item.key;
    return (
      <div
        key={item.key}
        role="listitem"
        style={{ ...styles.documentItem, ...(isSelected ? styles.categoryItemSelected : {}) }}
        onClick={(e) => {
          if (e.shiftKey) onOpenRequest({ elementKind: item.kind, elementName: item.name, context: activeContext });
          else onSelectElement({ element: item });
        }}
        onAuxClick={(e) => {
          if (e.button === 1) { e.preventDefault(); onOpenInNewTab?.(activeContext, item.kind, item.name); }
        }}
        onDoubleClick={() => onOpenElement({ element: item })}
        onMouseEnter={(e) => {
          if (e.ctrlKey) onPreviewRequest({ elementKind: item.kind, elementName: item.name, context: activeContext, pos: { x: e.clientX, y: e.clientY } });
        }}
        title={item.key}
      >
        {item.name}
      </div>
    );
  };

  return (
    <div style={styles.documentBrick}>
      <div style={styles.categoryHeader}>
        <span style={styles.categoryLabel}>{group.label}</span>
        <span style={styles.categoryCount}>{group.items.length}</span>
      </div>
      <div
        style={styles.documentGrid}
        role="list"
        aria-label={`${group.label} (${group.items.length})`}
      >
        {group.items.map(renderItem)}
      </div>
    </div>
  );
}

function EngineButton({ onClick }: { onClick: () => void }) {
  return (
    <button
      onClick={(event) => {
        event.stopPropagation();
        onClick();
      }}
      style={styles.engineButton}
      title="Browse Engine capacities"
      type="button"
    >
      Engine
    </button>
  );
}

function EngineCapacitiesDialog({
  activeContext,
  selectedElement,
  onSelectElement,
  onOpenInNewTab,
  onClose,
}: {
  activeContext: string;
  selectedElement: ElementItem | undefined;
  onSelectElement: (request: ElementSelectionRequest) => void;
  onOpenInNewTab?: (context: string, elementKind: string, elementName: string) => void;
  onClose: () => void;
}) {
  const [query, setQuery] = useState("");
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [onClose]);

  const items = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return needle
      ? ENGINE_CAPACITY_ITEMS.filter((item) => item.name.toLowerCase().includes(needle) || item.capacityFamily?.toLowerCase().includes(needle))
      : ENGINE_CAPACITY_ITEMS;
  }, [query]);

  return (
    <div
      aria-label="Engine capacities"
      aria-modal="true"
      onMouseDown={onClose}
      role="dialog"
      style={styles.engineBackdrop}
    >
      <div onMouseDown={(event) => event.stopPropagation()} style={styles.engineDialog}>
        <header style={styles.engineDialogHeader}>
          <div>
            <strong>Engine capacities</strong>
            <div style={styles.engineContext}>{activeContext}</div>
          </div>
          <button aria-label="Close Engine capacities" onClick={onClose} style={styles.engineClose} type="button">×</button>
        </header>
        <input
          autoFocus
          onChange={(event) => setQuery(event.target.value)}
          placeholder="Filter by name or family…"
          style={styles.engineSearch}
          value={query}
        />
        <div aria-label={`${items.length} Engine capacities`} role="list" style={styles.engineList}>
          {items.map((item) => (
            <button
              key={item.key}
              onAuxClick={(event) => {
                if (event.button === 1) {
                  event.preventDefault();
                  onOpenInNewTab?.(activeContext, item.kind, item.name);
                }
              }}
              onClick={() => {
                onSelectElement({ element: item });
                onClose();
              }}
              role="listitem"
              style={{
                ...styles.engineItem,
                ...(selectedElement?.key === item.key ? styles.engineItemSelected : undefined),
              }}
              title={item.key}
              type="button"
            >
              <span>{item.name}</span>
              <span style={styles.engineFamily}>{item.capacityFamily}</span>
            </button>
          ))}
          {items.length === 0 && (
            <div style={styles.engineEmpty}>No Engine capacity matches this filter.</div>
          )}
        </div>
      </div>
    </div>
  );
}

function CategoryBrick({
  group,
  activeContext,
  selectedElement,
  onSelectElement,
  onOpenElement,
  onPreviewRequest,
  onOpenRequest,
  onOpenInNewTab,
  onOpenEngineCapacities,
}: CategoryBrickProps) {
  return (
    <div style={styles.categoryBrick}>
      <div style={styles.categoryHeader}>
        <span style={styles.categoryLabel}>{group.label}</span>
        <span style={styles.categoryHeaderActions}>
          {onOpenEngineCapacities && (
            <EngineButton onClick={onOpenEngineCapacities} />
          )}
          <span style={styles.categoryCount}>{group.items.length}</span>
        </span>
      </div>
      <div
        style={styles.categoryItems}
        role="list"
        aria-label={`${group.label} (${group.items.length})`}
      >
        {group.items.map((item) => {
          const isSelected = selectedElement?.key === item.key;
          return (
            <div
              key={item.key}
              role="listitem"
              style={{
                ...styles.categoryItem,
                ...(isSelected ? styles.categoryItemSelected : {}),
              }}
              onClick={(e) => {
                if (e.shiftKey && (item.kind === "document" || item.kind === "matter")) onOpenRequest({ elementKind: item.kind, elementName: item.name, context: activeContext });
                else onSelectElement({ element: item });
              }}
              onAuxClick={(e) => {
                if (e.button === 1) { e.preventDefault(); onOpenInNewTab?.(activeContext, item.kind, item.name); }
              }}
              onDoubleClick={() => onOpenElement({ element: item })}
              onMouseEnter={(e) => {
                if (e.ctrlKey) onPreviewRequest({ elementKind: item.kind, elementName: item.name, context: activeContext, pos: { x: e.clientX, y: e.clientY } });
              }}
              title={item.key}
            >
              {item.name}{item.capacityFamily && <span style={styles.family}> · {item.capacityFamily}</span>}
            </div>
          );
        })}
      </div>
    </div>
  );
}

const styles: Record<string, React.CSSProperties> = {
  body: {
    display: "flex",
    flexDirection: "column",
    flex: 1,
    overflowY: "auto",
    minHeight: 0,
  },
  documentSection: {
    padding: "10px 10px 0",
  },
  documentBrick: {
    display: "flex",
    flexDirection: "column",
    border: "1px solid var(--syn-structure-node-border)",
    borderRadius: "6px",
    background: "var(--syn-structure-node-bg)",
  },
  documentGrid: {
    display: "grid",
    gridTemplateColumns: "minmax(0, 1fr) minmax(0, 1fr)",
    maxHeight: DOC_COL_MAX_ITEMS * ITEM_HEIGHT,
    overflowY: "auto",
    padding: "4px 0",
    minHeight: 0,
  },
  documentItem: {
    padding: "4px 10px",
    fontSize: "12px",
    cursor: "pointer",
    userSelect: "none" as const,
    overflow: "hidden",
    textOverflow: "ellipsis",
    whiteSpace: "nowrap" as const,
    borderBottom: "1px solid var(--syn-border-soft)",
    minWidth: 0,
  },
  brickGrid: {
    display: "grid",
    gridTemplateColumns: "1fr 1fr",
    gap: "8px",
    padding: "10px",
    alignContent: "start",
  },
  categoryBrick: {
    display: "flex",
    flexDirection: "column",
    border: "1px solid var(--syn-structure-node-border)",
    borderRadius: "6px",
    background: "var(--syn-structure-node-bg)",
    alignSelf: "start",
  },
  categoryHeader: {
    display: "flex",
    alignItems: "center",
    justifyContent: "space-between",
    padding: "5px 8px",
    borderBottom: "1px solid var(--syn-border-soft)",
    background: "var(--syn-structure-panel-bg)",
  },
  categoryHeaderActions: { display: "flex", alignItems: "center", gap: 7 },
  categoryLabel: {
    fontSize: "10px",
    fontWeight: 700,
    textTransform: "uppercase",
    letterSpacing: "0.06em",
    opacity: 0.7,
  },
  categoryCount: {
    fontSize: "10px",
    opacity: 0.4,
  },
  family: { fontSize: "9px", opacity: 0.45 },
  categoryItems: {
    display: "flex",
    flexDirection: "column",
    padding: "4px 0",
    maxHeight: LIST_MAX_ITEMS * ITEM_HEIGHT,
    overflowY: "auto",
    minHeight: 0,
  },
  categoryItem: {
    padding: "3px 8px",
    fontSize: "12px",
    cursor: "pointer",
    userSelect: "none",
    overflow: "hidden",
    textOverflow: "ellipsis",
    whiteSpace: "nowrap",
    // The list is a flex column with a maximum height. Without this, a row (overflow: hidden, so its minimum height is 0)
    // shrinks to fit instead of overflowing: the rows are squashed and the list never scrolls.
    flexShrink: 0,
  },
  categoryItemSelected: {
    background: "var(--syn-selected-bg)",
    fontWeight: 600,
  },
  compactBody: {
    display: "flex",
    flexDirection: "column",
    flex: 1,
    overflowY: "auto",
    minHeight: 0,
  },
  compactSection: {
    display: "flex",
    flexDirection: "column",
  },
  compactHeader: {
    fontSize: "10px",
    fontWeight: 700,
    textTransform: "uppercase",
    letterSpacing: "0.06em",
    opacity: 0.5,
  },
  compactHeaderRow: {
    display: "flex",
    alignItems: "center",
    justifyContent: "space-between",
    padding: "6px 12px 3px",
  },
  compactItem: {
    padding: "4px 12px",
    fontSize: "12px",
    cursor: "pointer",
    userSelect: "none",
    borderBottom: "1px solid var(--syn-border-soft)",
    overflow: "hidden",
    textOverflow: "ellipsis",
    whiteSpace: "nowrap",
  },
  compactItemSelected: {
    background: "var(--syn-selected-bg)",
    fontWeight: 600,
  },
  compactMore: {
    padding: "2px 12px 6px",
    fontSize: "12px",
    opacity: 0.4,
  },
  engineButton: { border: "1px solid var(--syn-control-border)", borderRadius: 4, background: "var(--syn-control-bg)", color: "inherit", cursor: "pointer", fontFamily: "inherit", fontSize: 9, fontWeight: 700, padding: "2px 6px" },
  engineBackdrop: { position: "fixed", inset: 0, zIndex: 1400, display: "grid", placeItems: "center", background: "rgba(0, 0, 0, 0.42)", padding: 20 },
  engineDialog: { display: "flex", flexDirection: "column", width: "min(620px, 90vw)", maxHeight: "min(720px, 82vh)", border: "1px solid var(--syn-border-medium)", borderRadius: 8, background: "var(--syn-surface-overlay)", color: "var(--syn-text-primary)", boxShadow: "0 18px 60px rgba(0,0,0,0.45)", padding: 12 },
  engineDialogHeader: { display: "flex", alignItems: "flex-start", justifyContent: "space-between", gap: 12, marginBottom: 10, fontSize: 13 },
  engineContext: { marginTop: 3, fontSize: 9, fontWeight: 400, opacity: 0.45 },
  engineClose: { border: 0, background: "transparent", color: "inherit", cursor: "pointer", fontSize: 20, lineHeight: 1 },
  engineSearch: { border: "1px solid var(--syn-control-border)", borderRadius: 4, background: "var(--syn-control-bg)", color: "inherit", fontFamily: "inherit", fontSize: 11, padding: "7px 9px" },
  engineList: { display: "grid", gridTemplateColumns: "repeat(2, minmax(0, 1fr))", gap: 4, marginTop: 9, minHeight: 0, overflowY: "auto" },
  engineItem: { display: "flex", alignItems: "center", justifyContent: "space-between", gap: 8, minWidth: 0, border: "1px solid transparent", borderRadius: 4, background: "transparent", color: "inherit", cursor: "pointer", fontFamily: "inherit", fontSize: 11, padding: "6px 8px", textAlign: "left" },
  engineItemSelected: { borderColor: "var(--syn-selected-border)", background: "var(--syn-selected-bg)", fontWeight: 600 },
  engineFamily: { flexShrink: 0, fontSize: 8, opacity: 0.45 },
  engineEmpty: { gridColumn: "1 / -1", padding: 24, textAlign: "center", fontSize: 11, opacity: 0.45 },
  empty: {
    flex: 1,
    display: "flex",
    alignItems: "center",
    justifyContent: "center",
    opacity: 0.4,
    fontSize: "13px",
  },
};
