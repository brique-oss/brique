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

import { spawn, type ChildProcess } from "child_process";
import path from "path";

export type BriqueProcess = {
  process: ChildProcess;
  stop: () => void;
};

export type BriqueLaunchOptions = {
  runtimeDirectory?: string;
  websocketAddress?: string;
  securityDirectory?: string;
  securityGeneration?: string;
  auditMaxFileMiB?: number;
  auditRetentionDays?: number;
};

// engineLifetime is how the engine receives the lifetime pipe on this platform: the flag and the stdio of spawn.
export function engineLifetime(platform: NodeJS.Platform): { args: string[]; stdio: ("ignore" | "pipe")[] } {
  if (platform === "win32") {
    return { args: ["-supervisor_lifetime_handle", "stdin"], stdio: ["pipe", "pipe", "pipe"] };
  }
  return { args: ["-supervisor_lifetime_handle", "3"], stdio: ["ignore", "pipe", "pipe", "pipe"] };
}

// stopEngine asks the engine to stop in order. On macOS and Linux a SIGTERM does. Windows has no signal for another
// process (kill terminates it at once): there the end of its lifetime pipe, its standard input, is the request,
// and it is terminated only if it is still running after ENGINE_STOP_GRACE_MS.
export const ENGINE_STOP_GRACE_MS = 5_000;

export function stopEngine(proc: ChildProcess, platform: NodeJS.Platform): void {
  if (proc.killed || proc.exitCode !== null) return;
  if (platform === "win32" && proc.stdin && !proc.stdin.destroyed) {
    proc.stdin.end();
    setTimeout(() => { if (proc.exitCode === null && !proc.killed) proc.kill(); }, ENGINE_STOP_GRACE_MS).unref();
    return;
  }
  proc.kill();
}

export function launchBrique(
  binaryPath: string,
  contextPath: string,
  options: BriqueLaunchOptions = {},
): BriqueProcess {
  const absBinary = path.resolve(binaryPath);
  const absContext = path.resolve(contextPath);
  const rootDir = path.dirname(absContext);

  if (options.securityGeneration && !options.securityDirectory) {
    throw new Error("securityGeneration requires securityDirectory");
  }
  const args = ["-root_path", rootDir];
  if (options.runtimeDirectory) {
    args.push("-runtime_dir", path.resolve(options.runtimeDirectory));
  }
  if (options.websocketAddress) {
    args.push("-websocket_addr", options.websocketAddress);
  }
  if (options.securityDirectory) {
    args.push("-security_dir", path.resolve(options.securityDirectory));
  }
  if (options.securityGeneration) {
    args.push("-security_generation", options.securityGeneration);
  }
  if (options.auditMaxFileMiB !== undefined) {
    args.push("-audit_max_file_mib", String(options.auditMaxFileMiB));
  }
  if (options.auditRetentionDays !== undefined) {
    args.push("-audit_retention_days", String(options.auditRetentionDays));
  }

  // A lifetime pipe, as the Launcher gives its engines: when this host dies, even killed, the engine reads its end
  // and stops in order instead of surviving with the instance lock. Descriptor 3 on macOS and Linux; Windows passes
  // a child only its stdio, so there the pipe is the engine's standard input.
  const { args: lifetimeArgs, stdio } = engineLifetime(process.platform);
  args.push(...lifetimeArgs);
  const proc = spawn(absBinary, args, { stdio });

  proc.stdout?.on("data", (data) => {
    console.log(`[brique] ${data.toString()}`);
  });

  proc.stderr?.on("data", (data) => {
    console.error(`[brique:error] ${data.toString()}`);
  });

  proc.on("error", (err) => {
    console.error("[brique:error]", err);
  });

  proc.on("exit", (code) => {
    console.log(`[brique] exited with code ${code}`);
  });

  return {
    process: proc,
    stop: () => stopEngine(proc, process.platform),
  };
}

