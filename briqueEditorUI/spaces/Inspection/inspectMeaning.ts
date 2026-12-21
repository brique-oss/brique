/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import type { SemanticWindowConfig, SemanticWindowSelections, VocabularyPath } from "../Projection/Semantic/contracts.js";
import type { InspectionTarget } from "./contracts.js";

export type MeaningPatch = {
  path: VocabularyPath;
  valueLevel: boolean;
  add: string[];
  remove: string[];
};

/**
 * What Cmd+Enter writes to the inspected element: for each value window, the values selected now that its
 * meaning did not have (add) and those it had that are no longer selected (remove). The base is the meaning
 * read from that very element; windows without a change write nothing.
 */
export function meaningPatches(
  windowList: SemanticWindowConfig[],
  selections: SemanticWindowSelections,
  base: SemanticWindowSelections
): MeaningPatch[] {
  return windowList
    .map((w) => {
      const selectedKeys = selections[w.id]?.selectedKeys ?? [];
      const baseKeys = base[w.id]?.selectedKeys ?? [];
      return {
        path: w.path,
        valueLevel: w.valueLevel,
        add: selectedKeys.filter((key) => !baseKeys.includes(key)),
        remove: baseKeys.filter((key) => !selectedKeys.includes(key)),
      };
    })
    .filter((patch) => patch.valueLevel && patch.path.length >= 2 && (patch.add.length > 0 || patch.remove.length > 0));
}

/**
 * Cmd+Enter writes the meaning of the inspected element only when the windows show that element: its meaning
 * was read and seeded into the windows (seeded is that very target), no write is under way, and the Semantic
 * projection is the one shown. A target still loading, whose read failed, or replaced since, is never written:
 * the windows could still show the meaning of another element.
 */
export function canWriteMeaning(state: {
  target: InspectionTarget | undefined;
  seeded: InspectionTarget | undefined;
  writing: boolean;
  semanticShown: boolean;
}): boolean {
  const { target, seeded, writing, semanticShown } = state;
  if (!target || target.capacitySource === "native") return false;
  return seeded === target && !writing && semanticShown;
}
