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


// Start the interactive desktop client. The Go supervisor lives independently.
import { existsSync } from "node:fs";
import { spawn, spawnSync } from "node:child_process";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const rootDir = fileURLToPath(new URL("../", import.meta.url));
const require = createRequire(import.meta.url);

export function desktopInvocation() {
  return { binary: require("electron"), args: [path.join(rootDir, "launcher", "desktop")] };
}

function main() {
  const launcher = path.join(rootDir, "bin", process.platform === "win32" ? "brique-launcher.exe" : "brique-launcher");
  if (!existsSync(launcher)) {
    console.error("brique-launcher is not built yet. Run npm run setup.");
    process.exitCode = 1;
    return;
  }
  const supplied = process.argv.slice(2);
  if (supplied.includes("--no-open")) {
    const result = spawnSync(launcher, ["ui", ...supplied], { stdio: "inherit", windowsHide: true });
    process.exitCode = result.status ?? 1;
    return;
  }

  const { binary, args } = desktopInvocation();
  const detach = supplied.includes("--detach");
  const env = { ...process.env };
  delete env.ELECTRON_RUN_AS_NODE;
  const child = spawn(binary, [...args, ...supplied.filter((arg) => arg !== "--detach")], {
    stdio: detach ? "ignore" : "inherit",
    detached: detach,
    windowsHide: true,
    env,
  });
  child.once("error", (error) => {
    console.error("Could not start Brique Launcher:", error.message);
    process.exitCode = 1;
  });
  if (detach) child.unref();
  else child.once("exit", (code) => { process.exitCode = code ?? 1; });
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) main();
