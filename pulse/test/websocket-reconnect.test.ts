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
import { createServer } from "node:net";
import { WebSocketTransport } from "../runtime";
import { createFakeWebSocketServer } from "./helpers";

// I-06: a page must come back after an engine restart or Update, however long
// the engine stays down, and at the engine's new address if it moved.

async function deadUrl(): Promise<string> {
  const server = createServer();
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const address = server.address();
  await new Promise<void>((resolve) => server.close(() => resolve()));
  if (!address || typeof address === "string") throw new Error("no port");
  return `ws://127.0.0.1:${address.port}`;
}

test("the transport keeps retrying past five attempts", async () => {
  const url = await deadUrl();
  let attempts = 0;
  const transport = new WebSocketTransport(url, {
    baseDelayMs: 1,
    maxDelayMs: 5,
    resolveUrl: () => { attempts += 1; return url; },
  });
  await waitFor(() => attempts > 8, 3000);
  transport.close();
});

test("each retry reads the address again and reaches the engine where it now listens", async () => {
  const dead = await deadUrl();
  const server = await createFakeWebSocketServer();
  let calls = 0;
  const states: string[] = [];
  const transport = new WebSocketTransport(dead, {
    baseDelayMs: 1,
    maxDelayMs: 5,
    resolveUrl: () => (++calls >= 2 ? server.url : dead),
  });
  transport.subscribeToConnectionState((state) => states.push(state));
  await server.waitForConnection();
  await waitFor(() => states.at(-1) === "connected", 2000);
  transport.close();
  await server.close();
});

test("a replaced transport says so and takes the route back on reconnect()", async () => {
  const server = await createFakeWebSocketServer();
  const states: string[] = [];
  const transport = new WebSocketTransport(server.url, { baseDelayMs: 1 });
  transport.subscribeToConnectionState((state) => states.push(state));
  await server.waitForConnection();
  await waitFor(() => states.at(-1) === "connected", 2000);

  server.closeWithCode(4001);
  await waitFor(() => states.at(-1) === "replaced", 2000);
  await delay(50);
  assert.equal(states.at(-1), "replaced", "no reconnection on its own");

  const late: string[] = [];
  transport.subscribeToConnectionState((state) => late.push(state));
  assert.deepEqual(late, ["replaced"], "a late subscriber learns the replaced state");

  const back = server.waitForReconnection();
  transport.reconnect();
  await back;
  await waitFor(() => states.at(-1) === "connected", 2000);
  transport.close();
  await server.close();
});

async function waitFor(predicate: () => boolean, timeoutMs: number): Promise<void> {
  const start = Date.now();
  while (!predicate()) {
    if (Date.now() - start > timeoutMs) throw new Error("condition timed out");
    await delay(5);
  }
}

function delay(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}
