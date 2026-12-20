/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import assert from "node:assert/strict";
import test from "node:test";
import { resolveUI } from "../ui/UIResolver.js";

// H-08: a root_view with a separator or a ".." is refused before any build writes a file.

test("a root_view that would leave ui/ is refused", async () => {
  for (const bad of ["../../outside", "a/b", "a\\\\b", "..", "x.y", "with space"]) {
    await assert.rejects(resolveUI({ root_view: bad, adapter: "react", host: "electron" } as never, "/tmp/ctx"), /component name/, bad);
  }
});

test("a component name passes the name check", async () => {
  await assert.rejects(
    resolveUI({ root_view: "WebPortal", adapter: "no-such-adapter", host: "electron" } as never, "/tmp/ctx"),
    (error: Error) => !/component name/.test(error.message),
  );
});
