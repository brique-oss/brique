/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import assert from "node:assert/strict";
import { mkdtempSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { npmCommand } from "./npm-command.mjs";
import { verifyLockfile } from "./lockfile-check.mjs";

test("npm is started from PATH outside Windows", () => {
  assert.deepEqual(npmCommand(["ci"], { platform: "linux", env: {}, execPath: "/usr/bin/node" }), { command: "npm", args: ["ci"] });
  assert.deepEqual(npmCommand(["ci"], { platform: "darwin", env: {}, execPath: "/usr/bin/node" }), { command: "npm", args: ["ci"] });
});

test("on Windows npm's JavaScript entry point runs with the current node, never npm.cmd", () => {
  const execPath = "C:\\Program Files\\nodejs\\node.exe";
  assert.deepEqual(npmCommand(["audit"], { platform: "win32", env: {}, execPath }),
    { command: execPath, args: ["C:\\Program Files\\nodejs\\node_modules\\npm\\bin\\npm-cli.js", "audit"] });
  const cli = "C:\\Users\\a\\AppData\\Roaming\\npm\\node_modules\\npm\\bin\\npm-cli.js";
  assert.deepEqual(npmCommand(["audit"], { platform: "win32", env: { npm_execpath: cli }, execPath }),
    { command: execPath, args: [cli, "audit"] });
  // An npm_execpath that is not a script (a .cmd shim, another package manager's binary) is not run with node.
  assert.equal(npmCommand([], { platform: "win32", env: { npm_execpath: "C:\\x\\pnpm.exe" }, execPath }).args[0],
    "C:\\Program Files\\nodejs\\node_modules\\npm\\bin\\npm-cli.js");
});

test("an npm that cannot start is reported as such, not as a lockfile mismatch", (t) => {
  if (process.platform === "win32") return t.skip("npm runs through node on Windows");
  const saved = process.env.PATH;
  process.env.PATH = mkdtempSync(path.join(os.tmpdir(), "brique-no-npm-"));
  try {
    assert.throws(() => verifyLockfile(process.cwd()), /cannot run npm to check package-lock\.json \(ENOENT\)/);
  } finally {
    process.env.PATH = saved;
  }
});
