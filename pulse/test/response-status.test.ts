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

import assert from "node:assert/strict";
import test from "node:test";
import { FlowRegistry, TERMINAL_STATUSES, isSuccessStatus } from "../runtime";
import { sampleResponse } from "./helpers";

// X7-12: one list of terminal statuses. A status the flow view shows as
// finished is one the cleanup lets go, and the reverse.

function response(id: string, status: string) {
  const base = sampleResponse(id);
  return { ...base, response: { ...base.response, status } };
}

test("every terminal status ends the flow in the view and in the cleanup", async () => {
  const registry = new FlowRegistry(100, 10);
  for (const status of [...TERMINAL_STATUSES, "running", "accepted", "deferred"]) {
    registry.update(`i-${status}`, response(`i-${status}`, status) as never);
    const snapshot = registry.getSnapshot(`i-${status}`);
    assert.equal(snapshot.terminal, TERMINAL_STATUSES.has(status), status);
    if (snapshot.terminal) assert.equal(snapshot.status, isSuccessStatus(status) ? "success" : "error", status);
  }
  await new Promise((resolve) => setTimeout(resolve, 40));
  for (const status of TERMINAL_STATUSES) assert.equal(registry.has(`i-${status}`), false, `${status} let go`);
  assert.equal(registry.has("i-running"), true);
  registry.clear();
});
