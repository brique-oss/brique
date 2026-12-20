/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import { readdir, rm, stat } from "node:fs/promises";
import path from "node:path";

// A work directory older than this was left by an interrupted run (Ctrl-C, a killed job): no build or packaging takes
// that long, so a run in progress never loses its own.
export const ABANDONED_STAGE_AGE_MS = 60 * 60 * 1000;

// removeAbandonedStages removes, in parent, the work directories named prefix* an interrupted run left (review
// X1-06, L-14). It returns their paths.
export async function removeAbandonedStages(parent, prefix, now = Date.now()) {
  let entries;
  try {
    entries = await readdir(parent, { withFileTypes: true });
  } catch {
    return [];
  }
  const removed = [];
  for (const entry of entries) {
    if (!entry.isDirectory() || !entry.name.startsWith(prefix)) continue;
    const directory = path.join(parent, entry.name);
    try {
      if (now - (await stat(directory)).mtimeMs < ABANDONED_STAGE_AGE_MS) continue;
      await rm(directory, { recursive: true, force: true });
      removed.push(directory);
    } catch {
      // gone meanwhile or not ours to remove: left alone
    }
  }
  return removed;
}
