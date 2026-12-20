/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { chmod, mkdir, mkdtemp, readdir, rm, stat, utimes, writeFile } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { verifyLockfile } from "./lockfile-check.mjs";
import { ABANDONED_STAGE_AGE_MS, removeAbandonedStages } from "./abandoned-stages.mjs";

const repository = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");

// A fake `npm` first on PATH: `ci` succeeds or fails as asked, every other command fails,
// which interrupts the build after the lockfile gate and before anything is published.
async function fakeNpm(root, ciExitCode) {
  const bin = path.join(root, "bin");
  await mkdir(bin, { recursive: true });
  const file = path.join(bin, "npm");
  await writeFile(file, `#!/bin/sh\nif [ "$1" = "ci" ]; then exit ${ciExitCode}; fi\nexit 1\n`);
  await chmod(file, 0o755);
  return bin;
}

function runBuild(bin, output) {
  return spawnSync(process.execPath, ["scripts/build-runtime.mjs", "--output", output], {
    cwd: repository, encoding: "utf8", env: { ...process.env, PATH: `${bin}:${process.env.PATH}` },
  });
}

async function leftovers(parent) {
  return (await readdir(parent)).filter((name) => name.startsWith(".brique-runtime-stage-"));
}

test("a divergent lockfile stops the runtime build before any staging or publication", async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), "bq-lock-"));
  try {
    const output = path.join(root, "out", "runtime");
    const result = runBuild(await fakeNpm(root, 1), output);
    assert.notEqual(result.status, 0);
    assert.match(result.stderr, /package-lock\.json does not match/);
    await assert.rejects(stat(output));
    assert.deepEqual(await leftovers(path.dirname(output)).catch(() => []), []);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("an interrupted runtime build publishes nothing and removes its staging directory", async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), "bq-interrupt-"));
  try {
    const output = path.join(root, "out", "runtime");
    const result = runBuild(await fakeNpm(root, 0), output);
    assert.notEqual(result.status, 0);
    await assert.rejects(stat(output));
    assert.deepEqual(await leftovers(path.dirname(output)), []);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("the repository's own lockfile is in sync", () => {
  assert.doesNotThrow(() => verifyLockfile(repository));
});

// The Linux runtime a deployment carries: cross-compiled, never executed here, its build information read from the binary.
// It needs the native bin/brique and bin/brique-launcher of this tree (npm run build:brique).
test("a linux/arm64 cross package records the target platform and the build of its own binaries", { skip: process.platform === "win32" || spawnSync("go", ["version"]).error ? "needs go" : false, timeout: 600_000 }, async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), "bq-cross-"));
  try {
    const output = path.join(root, "linux-arm64");
    const result = spawnSync(process.execPath, ["scripts/build-runtime.mjs", "--output", output, "--prebuilt", "--target", "linux/arm64"], { cwd: repository, encoding: "utf8" });
    assert.equal(result.status, 0, result.stderr);
    const manifest = JSON.parse(await (await import("node:fs/promises")).readFile(path.join(output, "brique-runtime.json"), "utf8"));
    assert.deepEqual(manifest.platform, { os: "linux", arch: "arm64" });
    assert.equal(manifest.engine_build.os, "linux");
    assert.equal(manifest.engine_build.arch, "arm64");
    assert.match(manifest.engine_build.go_version, /^go1\./);
    assert.ok(!manifest.files.some((file) => file.path.startsWith("node_modules/")), "a cross package carries no native UI compiler");
    const go = spawnSync("go", ["version", "-m", path.join(output, "bin", "brique")], { encoding: "utf8" });
    assert.match(go.stdout, /GOOS=linux/);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("build-runtime refuses a target other than the deployment platforms", () => {
  const result = spawnSync(process.execPath, ["scripts/build-runtime.mjs", "--output", "/nonexistent/x", "--target", "darwin/arm64"], { cwd: repository, encoding: "utf8" });
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /--target linux\/amd64\|linux\/arm64/);
});

test("an abandoned work directory is removed and a recent one is kept", async () => {
  const parent = await mkdtemp(path.join(os.tmpdir(), "brique-stage-cleanup-"));
  try {
    const old = path.join(parent, "brique-runtime-old");
    const recent = path.join(parent, "brique-runtime-recent");
    const unrelated = path.join(parent, "other-old");
    for (const directory of [old, recent, unrelated]) await mkdir(directory);
    const past = new Date(Date.now() - ABANDONED_STAGE_AGE_MS - 60_000);
    await utimes(old, past, past);
    await utimes(unrelated, past, past);
    assert.deepEqual(await removeAbandonedStages(parent, "brique-runtime-"), [old]);
    assert.deepEqual((await readdir(parent)).sort(), ["brique-runtime-recent", "other-old"]);
  } finally {
    await rm(parent, { recursive: true, force: true });
  }
});
