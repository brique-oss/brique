/*
 * Copyright 2026 Nicolas Cassan
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

import { spawnSync } from "node:child_process";
import { chmodSync, existsSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { iconPng } from "./shortcut.mjs";

const scriptDir = path.dirname(fileURLToPath(import.meta.url));
const rootDir = path.resolve(scriptDir, "..");
const engineDir = path.join(rootDir, "engine");
const args = process.argv.slice(2);
const release = args.includes("--release");
// --target linux/<arch> cross-compiles the binaries a deployment runs, into bin/linux-<arch>/; without it, this computer's.
const targetIndex = args.indexOf("--target");
const target = targetIndex >= 0 ? args[targetIndex + 1] : "";
if (targetIndex >= 0 && !["linux/amd64", "linux/arm64"].includes(target)) {
  console.error("--target expects linux/amd64 or linux/arm64");
  process.exit(1);
}
const unknownArgs = args.filter((arg, index) => arg !== "--release" && !(targetIndex >= 0 && (index === targetIndex || index === targetIndex + 1)));
if (unknownArgs.length) {
  console.error(`Unknown option: ${unknownArgs[0]}`);
  process.exit(1);
}
const [targetOS, targetArch] = target ? target.split("/") : [];
const outputDir = target ? path.join(rootDir, "bin", `${targetOS}-${targetArch}`) : path.join(rootDir, "bin");
const suffix = !target && process.platform === "win32" ? ".exe" : "";
// Keep in sync with util/briqueBinaryName.ts (this script runs standalone,
// outside the tsc/dist pipeline, so it cannot import compiled TS output).
const outputBin = path.join(outputDir, "brique" + suffix);
// The administration tool of an instance's security (identity, keys, access rights, HTTPS).
const securityBin = path.join(outputDir, "brique-sec" + suffix);
const launcherBin = path.join(outputDir, "brique-launcher" + suffix);
const webHostBin = path.join(outputDir, "brique-web" + suffix);
const browserHostBin = path.join(outputDir, "brique-browser-host" + suffix);

// Release packages do not need DWARF debugger data. Keep the Go symbol and
// line tables so panic traces and operational diagnostics remain readable.
// -trimpath keeps the paths of this computer out of the binaries (they are sent to servers) and makes a build the same
// from any clone; panic traces then name module paths, which stay readable.
const goBuildArgs = (output, packagePath) => [
  "build", "-C", rootDir, "-trimpath",
  ...(release ? ["-ldflags=-w"] : []),
  "-o", output, packagePath,
];
// A cross build is static: the deployment image provides no C library the binaries were linked against.
const goEnvironment = target ? { ...process.env, GOOS: targetOS, GOARCH: targetArch, CGO_ENABLED: "0" } : process.env;

if (spawnSync("go", ["version"], { stdio: "ignore" }).error) {
  console.error("go is required to build Brique");
  process.exit(1);
}

if (!existsSync(path.join(rootDir, "go.mod"))) {
  console.error(`go.mod not found in ${rootDir}`);
  process.exit(1);
}

mkdirSync(outputDir, { recursive: true });

console.log(`Building Brique${target ? ` for ${target}` : ""}...`);
console.log(`  source: ${engineDir}`);
console.log(`  output: ${outputDir}`);

for (const [label, output, packagePath] of [
  ["Brique Engine", outputBin, "./cmd/brique"],
  ["brique-sec", securityBin, "./cmd/brique-sec"],
  ["brique-launcher", launcherBin, "./cmd/brique-launcher"],
  ["brique-web", webHostBin, "./cmd/brique-web"],
  ["brique-browser-host", browserHostBin, "./cmd/brique-browser-host"],
]) {
  console.log(`Building ${label}...`);
  const result = spawnSync("go", goBuildArgs(output, packagePath), { stdio: "inherit", env: goEnvironment });
  if (result.status !== 0) process.exit(result.status ?? 1);
  if (target || process.platform !== "win32") chmodSync(output, 0o755);
}
if (!target) writeFileSync(path.join(outputDir, "brique-launcher.png"), iconPng());

console.log(`Brique binary ready: ${outputBin}`);
console.log(`brique-sec ready: ${securityBin}`);
console.log(`brique-launcher ready: ${launcherBin}`);
console.log(`brique-web ready: ${webHostBin}`);
console.log(`brique-browser-host ready: ${browserHostBin}`);
