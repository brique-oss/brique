/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import assert from "node:assert/strict";
import { createRequire } from "node:module";
import test from "node:test";

const { LOAD_TIMEOUT_MS, loadWithin } = createRequire(import.meta.url)("../launcher/desktop/load_within.cjs");

function fakeWindow(load) {
  const window = { stopped: 0, destroyed: false, loaded: [] };
  window.isDestroyed = () => window.destroyed;
  window.webContents = { stop: () => { window.stopped++; } };
  window.loadURL = (url) => { window.loaded.push(url); return load(); };
  return window;
}

test("the panel load is bounded to 30 s by default", () => {
  assert.equal(LOAD_TIMEOUT_MS, 30_000);
});

test("a load that never finishes is stopped and rejected, so the Retry / Quit dialog appears", async () => {
  const window = fakeWindow(() => new Promise(() => {}));
  await assert.rejects(Promise.race([
    loadWithin(window, "http://127.0.0.1:1/", 20),
    new Promise((resolve) => setTimeout(() => resolve("still waiting"), 500)),
  ]).then((value) => { if (value === "still waiting") throw new Error("still waiting"); }), /did not load within/);
  assert.equal(window.stopped, 1);
  assert.deepEqual(window.loaded, ["http://127.0.0.1:1/"]);
});

test("a load that finishes in time resolves and is not stopped", async () => {
  const window = fakeWindow(() => Promise.resolve());
  await loadWithin(window, "http://127.0.0.1:1/", 50);
  await new Promise((resolve) => setTimeout(resolve, 80));
  assert.equal(window.stopped, 0);
});

test("a load that fails keeps its own error", async () => {
  const window = fakeWindow(() => Promise.reject(new Error("ERR_CONNECTION_REFUSED")));
  await assert.rejects(loadWithin(window, "http://127.0.0.1:1/", 50), /ERR_CONNECTION_REFUSED/);
});

test("a window closed meanwhile is not touched", async () => {
  const window = fakeWindow(() => new Promise(() => {}));
  window.destroyed = true;
  await assert.rejects(loadWithin(window, "http://127.0.0.1:1/", 10), /did not load within/);
  assert.equal(window.stopped, 0);
});
