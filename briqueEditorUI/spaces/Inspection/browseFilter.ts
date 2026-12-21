/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import type { CapabilityMeaningQueryFilter } from "../../Brique_Substrate/capability/typed.js";
import type {
  CurrentSemanticFilter,
  SemanticWindowSelectionEntry,
  SemanticWindowConfig,
  SemanticWindowSelections,
} from "../Projection/Semantic/contracts.js";

/**
 * The Browse filter of the current Semantic selection: the windows with at least one selected value,
 * the selected kinds and the context filter. null when nothing is selected, so Browse has nothing to ask.
 */
export function browseFilterFrom(
  windowList: SemanticWindowConfig[],
  selections: SemanticWindowSelections,
  kinds: Iterable<string>,
  contextFilterMode: "off" | "strict" | "subtree",
  targetContext: string | undefined
): CurrentSemanticFilter | null {
  const windows = windowList
    .map((w) => {
      const sel = selections[w.id];
      return {
        windowId: w.id,
        activePath: w.path,
        selectedKeys: sel?.selectedKeys ?? [],
        combinator: sel?.combinator ?? ("AND" as const),
        valueLevel: w.valueLevel,
      };
    })
    .filter((w) => w.selectedKeys.length > 0 && w.activePath.length > 0);
  const kindList = Array.from(kinds);
  const context =
    contextFilterMode !== "off" && targetContext
      ? { ctxId: targetContext, mode: contextFilterMode }
      : undefined;
  if (windows.length === 0 && kindList.length === 0 && !context) return null;
  return { windows, kinds: kindList, context };
}

/** Two Browse filters ask the same question (so the second needs no new query). */
export function sameBrowseFilter(a: CurrentSemanticFilter | null, b: CurrentSemanticFilter | null): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

/**
 * What Browse tells the person about Cmd+Enter, which alone runs the query: nothing selected yet, a
 * selection not run yet (or changed since the last run), or the results of the current selection.
 */
export type BrowseHint = "select" | "run" | "rerun" | "current";

export function browseHint(asked: CurrentSemanticFilter | null, selection: CurrentSemanticFilter | null): BrowseHint {
  if (!selection) return "select";
  if (!asked) return "run";
  return sameBrowseFilter(asked, selection) ? "current" : "rerun";
}

/**
 * The Browse selection to show for these windows: null (no Browse selection yet, or Use just entered) gives
 * the default values of each window; a selection is kept as it is, even emptied on purpose, for the windows
 * that still exist.
 */
export function reconcileBrowseSelection(
  windows: SemanticWindowConfig[],
  selection: SemanticWindowSelections | null
): SemanticWindowSelections {
  const reconciled: SemanticWindowSelections = {};
  for (const w of windows) {
    const entry: SemanticWindowSelectionEntry | undefined = selection === null
      ? (w.defaultKeys.length > 0 ? { selectedKeys: w.defaultKeys, combinator: w.defaultCombinator } : undefined)
      : selection[w.id];
    if (entry && entry.selectedKeys.length > 0) reconciled[w.id] = entry;
  }
  return reconciled;
}

/**
 * The meaning.query filters of a Browse filter, one per window with a selection. A window of values asks that
 * its path equals the selected values (EQ); a window of keys, that the node at its path has the selected keys
 * (EXISTS with keys). OR asks for any of them, AND for all. The windows combine with AND.
 */
export function meaningQueryFilters(filter: CurrentSemanticFilter): CapabilityMeaningQueryFilter[] {
  return filter.windows
    .filter((w) => w.selectedKeys.length > 0 && w.activePath.length > 0)
    .map((w): CapabilityMeaningQueryFilter => ({
      path: w.activePath.join("."),
      op: w.valueLevel ? "EQ" : "EXISTS",
      value: w.selectedKeys,
      match: w.combinator === "AND" ? "ALL" : "ANY",
    }));
}
