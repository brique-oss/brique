#!/usr/bin/env node
// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

// The local continuous integration: what must hold before a commit.
//
//   npm run ci        ignore rules, build from what Git would carry, the engine suite, the SSH bench (with Docker),
//                     the TypeScript checks and suites, and the four wrapper libraries (Python on every version
//                     present, Go under -race).
//   npm run ci:full   adds govulncheck, the engine suite under -race, and clippy and the tests of the Rust cores.
//
// Nothing is written in the repository: builds and copies go to a temporary directory removed at the end.

import { spawnSync } from "node:child_process";
import { cpSync, mkdirSync, mkdtempSync, rmSync, existsSync, readFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const full = process.argv.includes("--full");
const work = mkdtempSync(path.join(os.tmpdir(), "brique-ci-"));
const results = [];

// Tracked files that an ignore rule covers, and why each is allowed to stay so.
const ALLOWED_IGNORED_TRACKED = [
  // The template's projection is shipped once; in an instance created from the template it is rebuilt state that
  // must stay out of the instance's Git (and so out of a deployment's `git add -A`).
  /^templates\/instance\/root\/projection\//,
];

function run(command, args, options = {}) {
  const started = Date.now();
  const result = spawnSync(command, args, {
    cwd: options.cwd || root, env: { ...process.env, ...(options.env || {}) },
    encoding: "utf8", maxBuffer: 256 << 20, timeout: options.timeout || 20 * 60 * 1000,
  });
  const output = `${result.stdout || ""}${result.stderr || ""}`;
  return { ok: result.status === 0 && !result.error, output, seconds: (Date.now() - started) / 1000, error: result.error };
}

function step(name, action) {
  process.stdout.write(`… ${name}\n`);
  let outcome;
  try { outcome = action(); } catch (error) { outcome = { ok: false, output: String(error && error.stack || error) }; }
  if (outcome.skipped) {
    results.push({ name, status: "skipped", detail: outcome.skipped });
    process.stdout.write(`  skipped: ${outcome.skipped}\n`);
    return;
  }
  results.push({ name, status: outcome.ok ? "ok" : "FAILED", seconds: outcome.seconds });
  if (!outcome.ok) process.stdout.write(`${tail(outcome.output, 40)}\n`);
}

function tail(text, lines) {
  return String(text || "").trimEnd().split("\n").slice(-lines).map((l) => `  | ${l}`).join("\n");
}

function has(command, args = ["--version"]) {
  return !spawnSync(command, args, { stdio: "ignore" }).error;
}

// 1. No source is hidden by an ignore rule.
step("ignore rules hide no source", () => {
  const listed = run("git", ["ls-files", "-ci", "--exclude-standard"]);
  if (!listed.ok) return listed;
  const hidden = listed.output.split("\n").filter(Boolean).filter((file) => !ALLOWED_IGNORED_TRACKED.some((re) => re.test(file)));
  return { ok: hidden.length === 0, output: hidden.length ? `tracked files under an ignore rule:\n${hidden.join("\n")}` : "" };
});

// 2. Build from what Git would carry: tracked and new files that no rule ignores, nothing else.
step("go build and vet from what Git would carry", () => {
  const files = spawnSync("git", ["ls-files", "-z", "-co", "--exclude-standard"], { cwd: root, encoding: "buffer", maxBuffer: 256 << 20 });
  if (files.status !== 0) return { ok: false, output: String(files.stderr) };
  const copy = path.join(work, "carried");
  for (const file of files.stdout.toString("utf8").split("\0").filter(Boolean)) {
    const source = path.join(root, file);
    if (!existsSync(source)) continue; // deleted but not yet committed
    mkdirSync(path.dirname(path.join(copy, file)), { recursive: true });
    cpSync(source, path.join(copy, file), { verbatimSymlinks: true });
  }
  const build = run("go", ["build", "./..."], { cwd: copy });
  if (!build.ok) return build;
  return run("go", ["vet", "./..."], { cwd: copy });
});

// 3. The engine, launcher and tools.
step("go test (engine, launcher, tools)", () => run("go", ["test", ...(full ? ["-race"] : []), "./..."]));

// 3b. The SSH bench: the remote flows of the Launcher against a real sshd in a throwaway Linux container (review F-19).
step("SSH bench (Launcher remote flows)", () => {
  if (spawnSync("docker", ["info"], { stdio: "ignore" }).status !== 0) return { skipped: "Docker is not running" };
  if (!has("ssh", ["-V"]) || !has("ssh-keygen", ["-?"])) return { skipped: "no OpenSSH client" };
  return run("go", ["test", "-count=1", "-run", "^TestSSHBench$", "./launcher"], { env: { BRIQUE_SSH_BENCH: "1" } });
});

// 4. TypeScript.
for (const script of ["typecheck", "test:brique-editor", "test:spark", "test:deployment", "test:pulse"]) {
  step(`npm run ${script}`, () => {
    if (script === "test:pulse" && !existsSync(path.join(root, "pulse/adapters/react/node_modules/react-test-renderer"))) {
      return { ok: false, output: "pulse/adapters/react has no dependencies: run `npm ci --prefix pulse/adapters/react`" };
    }
    return run("npm", ["run", "-s", script]);
  });
}

// 4b. Dependencies: no known high or critical vulnerability, and new instances get the Electron of the repository.
// Electron is kept on a supported major (^x.y.z takes its fixes); a vulnerable major appears here, as 41 did.
step("npm audit (high and critical)", () => {
  const audit = run("npm", ["audit", "--audit-level=high"]);
  if (!audit.ok && /ENOTFOUND|ECONNREFUSED|EAI_AGAIN|network/i.test(audit.output)) return { skipped: "registry unreachable" };
  return audit;
});
step("instance template uses the Electron of the repository", () => {
  const range = (file) => {
    const manifest = JSON.parse(readFileSync(path.join(root, file), "utf8"));
    return manifest.devDependencies?.electron ?? manifest.dependencies?.electron;
  };
  const repository = range("package.json"), template = range("templates/instance/package.json");
  return { ok: repository === template, output: `package.json has electron ${repository}, the instance template ${template}` };
});

step("instance template lockfile matches its package.json and has no high vulnerability", () => {
  const template = path.join(root, "templates/instance");
  const locked = run("npm", ["ci", "--dry-run", "--ignore-scripts", "--offline"], { cwd: template });
  if (!locked.ok) return { ok: false, output: "templates/instance/package-lock.json does not match its package.json: run npm install --package-lock-only there\n" + locked.output };
  const audit = run("npm", ["audit", "--audit-level=high"], { cwd: template });
  if (!audit.ok && /ENOTFOUND|ECONNREFUSED|EAI_AGAIN|network/i.test(audit.output)) return { skipped: "registry unreachable" };
  return audit;
});

// 5. The wrapper libraries.
const wrapper = (...parts) => path.join(root, "templates/instance/wrapper", ...parts);
const pythons = ["python3", "python3.12", "python3.13", "python3.14"].filter((p) => has(p));
const pythonVersion = (p) => run(p, ["-c", "import sys;print('%d.%d'%sys.version_info[:2])"]).output.trim();
const seen = new Set();
for (const python of pythons) {
  const version = pythonVersion(python);
  if (seen.has(version)) continue;
  seen.add(version);
  step(`wrapper library: Python ${version}`, () => run(python, ["-B", "-m", "unittest", "discover", "-s", "tests"], { cwd: wrapper("python/lib"), timeout: 5 * 60 * 1000 }));
}
if (![...seen].some((v) => Number(v.split(".")[1]) >= 12)) {
  results.push({ name: "wrapper library: Python ≥ 3.12", status: "skipped", detail: "no python3.12+ found (the deployment image runs 3.13)" });
}
step("wrapper library: Go (-race)", () => run("go", ["test", "-race", "./..."], { cwd: wrapper("go/lib") }));
step("wrapper library: Rust", () => has("cargo")
  ? run("cargo", ["test", "-q"], { cwd: wrapper("rust/lib"), env: { CARGO_TARGET_DIR: path.join(work, "cargo-wrapper") } })
  : { skipped: "cargo not found" });
step("wrapper library: C++", () => {
  if (!has("c++")) return { skipped: "c++ not found" };
  const binary = path.join(work, "runtime_test");
  const compiled = run("c++", ["-std=c++17", "-pthread", "-Wall", "-Wextra", "-pedantic", "-I.", "tests/runtime_test.cpp", "-lcurl", "-o", binary], { cwd: wrapper("cpp/lib") });
  return compiled.ok ? run(binary, [], { cwd: wrapper("cpp/lib") }) : compiled;
});

// 6. Full only: vulnerabilities and the Rust cores.
if (full) {
  step("govulncheck", () => run("go", ["run", "golang.org/x/vuln/cmd/govulncheck@latest", "./..."]));
  for (const core of ["templates/instance/root/agentic/code/agentic_core_rust", "templates/instance/root/llm/code/llm_core_rust"]) {
    const env = { CARGO_TARGET_DIR: path.join(work, "cargo-" + path.basename(core)) };
    step(`clippy: ${path.basename(core)}`, () => has("cargo") ? run("cargo", ["clippy", "-q", "--", "-D", "clippy::correctness"], { cwd: path.join(root, core), env }) : { skipped: "cargo not found" });
    step(`tests: ${path.basename(core)}`, () => has("cargo") ? run("cargo", ["test", "-q"], { cwd: path.join(root, core), env }) : { skipped: "cargo not found" });
  }
}

rmSync(work, { recursive: true, force: true });
const width = Math.max(...results.map((r) => r.name.length));
process.stdout.write("\n");
for (const r of results) {
  const time = r.seconds !== undefined ? ` (${r.seconds.toFixed(0)} s)` : "";
  process.stdout.write(`${r.name.padEnd(width)}  ${r.status}${time}${r.detail ? `: ${r.detail}` : ""}\n`);
}
const failed = results.filter((r) => r.status === "FAILED").length;
process.stdout.write(failed ? `\n${failed} step(s) failed.\n` : "\nAll steps passed.\n");
process.exit(failed ? 1 : 0);
