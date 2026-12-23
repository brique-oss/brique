/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import path from "node:path";
import { npmCommand } from "./npm-command.mjs";

// A runtime is only built from the dependencies its lockfile fixes (INV-12).
// `npm ci --dry-run` resolves package.json against package-lock.json and fails on
// any divergence without installing, running scripts or touching the network.
export function verifyLockfile(directory) {
  const npm = npmCommand(["ci", "--dry-run", "--ignore-scripts", "--offline"]);
  const result = spawnSync(npm.command, npm.args, {
    cwd: directory, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"],
  });
  // npm that cannot start says nothing about the lockfile: report it as such, not as a mismatch.
  if (result.error) {
    throw new Error(`cannot run npm to check package-lock.json (${result.error.code || result.error.message})`);
  }
  if (result.status !== 0) {
    throw new Error("package-lock.json does not match package.json (or a dependency is not locked): refusing to build a runtime");
  }
}

// The packages a build copies come from node_modules, not from the lockfile: what is installed must be what the
// lockfile fixes. npm records the installed tree in node_modules/.package-lock.json; every locked package that is
// not optional must be installed at its locked version, and an optional one, when present, too.
export function verifyInstalled(directory) {
  const read = (file) => JSON.parse(readFileSync(path.join(directory, file), "utf8")).packages || {};
  let locked, installed;
  try {
    locked = read("package-lock.json");
    installed = read(path.join("node_modules", ".package-lock.json"));
  } catch {
    throw new Error("node_modules is missing or was not installed by npm: run `npm ci` before building a package");
  }
  const differ = [];
  for (const [name, entry] of Object.entries(locked)) {
    if (!name) continue;
    const present = installed[name];
    if (!present) {
      if (!entry.optional) differ.push(`${name}: not installed`);
    } else if (present.version !== entry.version) {
      differ.push(`${name}: ${present.version} installed, ${entry.version} locked`);
    }
  }
  if (differ.length) {
    throw new Error(`node_modules does not match package-lock.json (${differ.slice(0, 5).join("; ")}${differ.length > 5 ? "; …" : ""}): run \`npm ci\``);
  }
}
