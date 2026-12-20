/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import assert from "node:assert/strict";
import test from "node:test";
import { createServer } from "node:net";
import { LocalWebSocketRelay } from "../hosts/LocalWebSocketRelay.js";
import { createFakeWebSocketServer } from "../../pulse/test/helpers.js";

// H-02: once the retries are spent, a send goes back through the address
// resolution — never the old address again. H-10 (decision A): a replaced
// relay stays down until reconnect(), the user taking back control.

async function deadUrl(): Promise<string> {
  const server = createServer();
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const address = server.address();
  await new Promise<void>((resolve) => server.close(() => resolve()));
  if (!address || typeof address === "string") throw new Error("no port");
  return `ws://127.0.0.1:${address.port}`;
}

const delay = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

test("after giving up, a send reaches the engine at its new address", async () => {
  const dead = await deadUrl();
  const server = await createFakeWebSocketServer();
  let resolved = 0;
  const relay = new LocalWebSocketRelay(dead, {
    maxRetries: 1,
    baseRetryDelayMs: 1,
    resolveReconnectUrl: async () => { resolved += 1; return resolved >= 2 ? server.url : dead; },
  });
  relay.open();
  await delay(150); // the first attempt and the single retry fail: the relay has given up
  assert.equal(resolved, 1);

  await relay.send(JSON.stringify({ kind: "probe" }));
  assert.equal(resolved, 2, "the send resolved the address again");
  assert.equal(await server.waitForMessage(), JSON.stringify({ kind: "probe" }));
  relay.close();
  await server.close();
});

test("a replaced relay refuses to send, then takes the route back on reconnect()", async () => {
  const server = await createFakeWebSocketServer();
  const relay = new LocalWebSocketRelay(server.url, { baseRetryDelayMs: 1 });
  const states: string[] = [];
  relay.subscribeToConnectionState((state) => states.push(state));
  relay.open();
  await server.waitForConnection();
  server.closeWithCode(4001);
  await delay(80);
  assert.equal(states.at(-1), "replaced");
  await assert.rejects(relay.send("{}"), /another window/);

  const back = server.waitForReconnection();
  relay.reconnect();
  await back;
  await delay(20);
  assert.equal(states.at(-1), "connected");
  relay.close();
  await server.close();
});
