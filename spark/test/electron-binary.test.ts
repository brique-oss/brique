/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// Electron 42+ downloads its binary on first use instead of during npm install.
// Spark must say what to do when the package is there but the binary is not.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import test from "node:test";

import { resolveElectronBinary } from "../hosts/electron/ElectronHostRunner.js";

async function instanceWithElectronPackage(): Promise<string> {
  const root = await fs.mkdtemp(path.join(os.tmpdir(), "spark-electron-binary-"));
  const packageRoot = path.join(root, "node_modules", "electron");
  await fs.mkdir(packageRoot, { recursive: true });
  await fs.writeFile(path.join(root, "package.json"), "{}", "utf-8");
  await fs.writeFile(
    path.join(packageRoot, "package.json"),
    JSON.stringify({ name: "electron", version: "0.0.0", main: "index.js" }),
    "utf-8"
  );
  // Like Electron 42+: requiring the package would try to download the binary.
  await fs.writeFile(
    path.join(packageRoot, "index.js"),
    'throw new Error("Electron failed to install correctly.");',
    "utf-8"
  );
  return root;
}

test("an Electron package without its downloaded binary asks for npm install in the instance", async () => {
  const root = await instanceWithElectronPackage();
  assert.throws(
    () => resolveElectronBinary(root),
    (error: Error) =>
      error.message ===
      `Electron is installed in ${root} but its binary is not downloaded. Run npm install in ${root}.`
  );
});

test("a missing Electron package asks for npm install in the instance", async () => {
  const root = await fs.mkdtemp(path.join(os.tmpdir(), "spark-electron-absent-"));
  await fs.writeFile(path.join(root, "package.json"), "{}", "utf-8");
  assert.throws(
    () => resolveElectronBinary(root),
    (error: Error) => error.message === `Electron is not installed in ${root}. Run npm install in ${root}.`
  );
});
