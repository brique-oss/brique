/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import type { Socket } from "node:net";

import { launchBrique } from "../launchers/BriqueLauncher.js";

// The engine VS Code starts gets a lifetime pipe on descriptor 3, as under the Launcher: when the host is gone, the
// engine sees its end and stops instead of surviving with the instance lock.
test("the engine started by the host reads a lifetime pipe on descriptor 3", { skip: process.platform === "win32" }, async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "brique-lifetime-"));
  const marker = path.join(dir, "lost");
  const engine = path.join(dir, "brique");
  // A stand-in for the engine: it checks its flag, then waits for the end of descriptor 3.
  fs.writeFileSync(engine, `#!/bin/sh
case " $* " in *" -supervisor_lifetime_handle 3 "*) ;; *) exit 3 ;; esac
cat <&3 >/dev/null
echo lost > "${marker}"
`, { mode: 0o700 });
  fs.writeFileSync(path.join(dir, "context.json"), "{}");
  const launched = launchBrique(engine, path.join(dir, "context.json"));
  const exited = new Promise<number | null>((resolve) => launched.process.on("exit", resolve));
  await new Promise((resolve) => setTimeout(resolve, 200));
  assert.equal(fs.existsSync(marker), false, "the engine saw its lifetime end while the host lives");
  (launched.process.stdio[3] as Socket).destroy(); // the host is gone
  assert.equal(await exited, 0);
  assert.equal(fs.existsSync(marker), true);
  fs.rmSync(dir, { recursive: true, force: true });
});
