/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import test from "node:test";
import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import type { ChildProcess } from "node:child_process";

import { engineLifetime, stopEngine } from "../launchers/BriqueLauncher.js";

test("the engine gets its lifetime on descriptor 3 on macOS and Linux, on its standard input on Windows", () => {
  assert.deepEqual(engineLifetime("darwin"), { args: ["-supervisor_lifetime_handle", "3"], stdio: ["ignore", "pipe", "pipe", "pipe"] });
  assert.deepEqual(engineLifetime("linux").args, ["-supervisor_lifetime_handle", "3"]);
  assert.deepEqual(engineLifetime("win32"), { args: ["-supervisor_lifetime_handle", "stdin"], stdio: ["pipe", "pipe", "pipe"] });
});

function fakeEngine() {
  const calls: string[] = [];
  const stdin = Object.assign(new EventEmitter(), { destroyed: false, end: () => { calls.push("end stdin"); } });
  const proc = Object.assign(new EventEmitter(), { killed: false, exitCode: null, stdin, kill: () => { calls.push("kill"); return true; } });
  return { proc: proc as unknown as ChildProcess, calls };
}

test("on Windows the engine is asked to stop by the end of its lifetime, not terminated at once", () => {
  const { proc, calls } = fakeEngine();
  stopEngine(proc, "win32");
  assert.deepEqual(calls, ["end stdin"]);
});

test("on macOS and Linux the engine is asked to stop by a signal", () => {
  const { proc, calls } = fakeEngine();
  stopEngine(proc, "linux");
  assert.deepEqual(calls, ["kill"]);
});
