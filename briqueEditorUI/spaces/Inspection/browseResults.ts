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

import type { SemanticBrowseItem } from "./contracts.js";

export const BROWSE_QUERY_LIMIT = 200;

// One meaning.query answer per element kind, as the client returns it.
export type BrowseQueryAnswer = {
  kind?: string;
  ok: boolean;
  rows?: unknown[];
  truncated?: boolean;
  error?: string;
};

export type BrowseResult = {
  items: SemanticBrowseItem[];
  // I-05: what the list does not show. A full page may hide more rows; a
  // failed query hides everything of its kind.
  notices: string[];
};

export function mergeBrowseAnswers(answers: BrowseQueryAnswer[], limit = BROWSE_QUERY_LIMIT): BrowseResult {
  const merged = new Map<string, SemanticBrowseItem>();
  const notices: string[] = [];
  for (const answer of answers) {
    const label = answer.kind ?? "all kinds";
    if (!answer.ok) {
      notices.push(`${label}: query failed${answer.error ? ` (${answer.error})` : ""}`);
      continue;
    }
    const rows = answer.rows ?? [];
    for (const row of rows) {
      const item = row as SemanticBrowseItem;
      if (item.element_id) merged.set(item.element_id, item);
    }
    if (answer.truncated || rows.length >= limit) {
      notices.push(`${label}: first ${rows.length} shown, more may match; narrow the filter`);
    }
  }
  return { items: [...merged.values()], notices };
}
