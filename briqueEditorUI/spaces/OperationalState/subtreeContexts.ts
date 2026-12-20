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

import {
  STRUCTURE_MAX_NODES,
  type ReadStructureParams,
  type ReadStructurePayload,
  type StructureNode,
} from "../../Brique_Substrate/capability/typed.js";

// I-05: actions over a subtree (Restart Children, Rebuild Tree) read the
// context hierarchy whole: depth 0 is the engine's hierarchy-only read, with
// no depth limit, and the per-folder and node caps at their maximum.
export const COMPLETE_HIERARCHY_READ: ReadStructureParams = {
  depth: 0,
  max_per_path: 1000,
  max_nodes: STRUCTURE_MAX_NODES,
};

export type SubtreeContexts = {
  // Context paths under base, parents before children; base itself excluded.
  contexts: string[];
  // The direct child names of base.
  children: string[];
  // Set when the engine cut the answer: some contexts are missing.
  incomplete: boolean;
};

export function subtreeContexts(payload: ReadStructurePayload, base: string): SubtreeContexts {
  const contexts: string[] = [];
  const children: string[] = [];
  let incomplete = payload.truncated === true;
  const walk = (node: StructureNode, parentPath: string, direct: boolean) => {
    if (node.children_truncated) incomplete = true;
    for (const child of node.children ?? []) {
      if (child.kind !== "context" || !child.name) continue;
      const path = `${parentPath}/${child.name}`;
      contexts.push(path);
      if (direct) children.push(child.name);
      walk(child, path, false);
    }
  };
  walk(payload.root, base.replace(/\/+$/, ""), true);
  return { contexts, children, incomplete };
}

export const INCOMPLETE_SUBTREE_NOTICE =
  "the engine cut the hierarchy; contexts beyond its limits were not reached";
