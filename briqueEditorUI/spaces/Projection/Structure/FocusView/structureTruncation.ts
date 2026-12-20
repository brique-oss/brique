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

import type { ReadStructurePayload, StructureNode } from "../../../../Brique_Substrate/capability/typed.js";

// I-05: the focus view asks for as many entries per folder as the engine
// allows, and says which folders are still shown in part.
export const FOCUS_MAX_PER_PATH = 1000;

export type TruncatedFolder = { name: string; shown: number; total: number };

export function truncatedFolders(payload: ReadStructurePayload | undefined): TruncatedFolder[] {
  if (!payload?.root) return [];
  const out: TruncatedFolder[] = [];
  const walk = (node: StructureNode, label: string) => {
    if (node.children_truncated) {
      out.push({ name: label, shown: node.children?.length ?? 0, total: node.children_total ?? 0 });
    }
    for (const child of node.children ?? []) walk(child, child.name ?? child.path ?? "?");
  };
  walk(payload.root, payload.root.name ?? "context");
  return out;
}

export function structureTruncationNotice(payload: ReadStructurePayload | undefined): string | undefined {
  const folders = truncatedFolders(payload);
  const parts = folders.map((f) => `${f.name}: ${f.shown} of ${f.total}`);
  if (payload?.truncated) parts.push(`answer cut at ${payload.nodes_returned ?? "?"} of ${payload.nodes_total ?? "?"} nodes`);
  return parts.length ? `Shown in part — ${parts.join(" · ")}` : undefined;
}
