/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import assert from "node:assert/strict";
import { createRequire } from "node:module";
import test from "node:test";

// H-06/H-08: one path module for both editor hosts; what the OS would run is
// never opened with it.

const { assertOpenableWithOS } = createRequire(import.meta.url)("../hosts/electron/editorPaths.cjs");
const file = (real: string, mode = 0o644) => ({ real, info: { isFile: () => true, mode } });

test("documents and folders open; what the OS runs or installs does not", () => {
  for (const ok of ["/i/doc/readme.md", "/i/data/table.csv", "/i/capacity/run.py"]) assert.doesNotThrow(() => assertOpenableWithOS(file(ok), "darwin"), ok);
  for (const refused of ["/i/x.app", "/i/x.jar", "/i/x.pkg", "/i/x.dmg", "/i/x.AppImage", "/i/x.webloc", "/i/x.reg", "/i/x.hta", "/i/x.terminal"]) {
    assert.throws(() => assertOpenableWithOS(file(refused), "darwin"), /document or folder/, refused);
  }
  assert.throws(() => assertOpenableWithOS(file("/i/tool", 0o755), "linux"), /document or folder/);
});

test("Windows script-host files are refused on Windows only", () => {
  assert.throws(() => assertOpenableWithOS(file("C:/i/a.js"), "win32"));
  assert.throws(() => assertOpenableWithOS(file("C:/i/a.vbs"), "win32"));
  assert.doesNotThrow(() => assertOpenableWithOS(file("/i/a.js"), "darwin"));
});
