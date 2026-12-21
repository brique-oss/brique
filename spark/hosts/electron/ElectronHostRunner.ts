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

import { sparkAssetsDirectory } from "../../util/sparkAssets.js";

import { spawn, type ChildProcess } from "child_process";
import { existsSync, readFileSync } from "fs";
import { createRequire } from "module";
import path from "path";

import {
  createRendererPayload,
  rendererPayloadToEnv,
  toBuiltFileUrl,
} from "../rendererPayload.js";
import type { SparkHostInput } from "../types.js";
import type { ElectronHostConfig, ElectronHostHandle } from "./types.js";

export function startElectronHost(input: SparkHostInput): ElectronHostHandle {
  const hostConfig = getElectronHostConfig(input.hostConfig);
  const sparkRoot = hostConfig?.sparkRoot ?? process.cwd();
  const electronBinary = resolveElectronBinary(hostConfig?.packageRoot ?? sparkRoot, sparkRoot);
  const electronMain = path.resolve(
    sparkAssetsDirectory(sparkRoot),
    "spark",
    "hosts",
    "electron",
    "main.cjs"
  );
  const rendererEntrypoint =
    hostConfig?.renderer?.entrypoint ??
    path.join(sparkAssetsDirectory(sparkRoot), "spark", "hosts", "electron", "renderer", "index.html");
  const absRendererEntrypoint = path.resolve(rendererEntrypoint);
  const { ELECTRON_RUN_AS_NODE: _removed, ...parentEnv } = process.env;
  const exitCallbacks: Array<() => void> = [];

  const proc: ChildProcess = spawn(electronBinary, [electronMain], {
    stdio: hostConfig?.onLog ? ["ignore", "pipe", "pipe"] : "inherit",
    env: {
      ...parentEnv,
      ...buildElectronEnv(input, absRendererEntrypoint),
      SPARK_WINDOW_TITLE: hostConfig?.window?.title ?? input.ui.rootView.name,
    },
  });

  if (hostConfig?.onLog) {
    attachLogPipe(proc.stdout, hostConfig.onLog);
    attachLogPipe(proc.stderr, hostConfig.onLog);
  }

  let exited = false;
  function onExit() {
    exited = true;
    for (const callback of exitCallbacks.splice(0)) callback();
  }
  proc.once("error", (error) => {
    hostConfig?.onLog?.(`Electron could not open: ${error.message}`);
    onExit();
  });
  proc.once("exit", onExit);

  return {
    stop: () => {
      if (!proc.killed) proc.kill();
    },
    onExit: (callback) => {
      if (exited) queueMicrotask(callback);
      else exitCallbacks.push(callback);
    },
  };
}

function attachLogPipe(
  stream: NodeJS.ReadableStream | null,
  onLog: (line: string) => void
): void {
  if (!stream) return;
  stream.on("data", (chunk: Buffer | string) => {
    for (const line of String(chunk).split(/\r?\n/u)) {
      if (line.trim()) onLog(line);
    }
  });
}

export function buildElectronEnv(
  input: SparkHostInput,
  rendererEntrypoint: string
): Record<string, string> {
  const hostConfig = getElectronHostConfig(input.hostConfig);
  return rendererPayloadToEnv(
    createRendererPayload(input, (sourcePathOrUrl) =>
      toBuiltFileUrl(sourcePathOrUrl, hostConfig?.sparkRoot)
    ),
    rendererEntrypoint
  );
}

function getElectronHostConfig(hostConfig: unknown): ElectronHostConfig | undefined {
  if (
    typeof hostConfig === "object" &&
    hostConfig !== null &&
    (hostConfig as { kind?: unknown }).kind === "electron"
  ) {
    return hostConfig as ElectronHostConfig;
  }

  return undefined;
}

// Electron 42+ no longer downloads its binary during npm install: the package
// fetches it on first use, which fails from a VS Code extension host. The
// instance package.json downloads it in postinstall; Spark only reads it.
export function resolveElectronBinary(sparkRoot = process.cwd(), workspaceRoot = sparkRoot): string {
  const roots = [...new Set([sparkRoot, workspaceRoot])];
  let installedIn: string | null = null;
  for (const root of roots) {
    const packageRoot = resolveElectronPackageRoot(root);
    if (!packageRoot) continue;
    installedIn ??= root;
    const binary = electronPackageBinary(packageRoot);
    if (binary && existsSync(binary)) return binary;
  }

  if (installedIn) {
    throw new Error(
      `Electron is installed in ${installedIn} but its binary is not downloaded. Run npm install in ${installedIn}.`
    );
  }
  throw new Error(`Electron is not installed in ${roots.join(" or ")}. Run npm install in ${sparkRoot}.`);
}

function resolveElectronPackageRoot(root: string): string | null {
  try {
    const requireFromRoot = createRequire(path.join(root, "package.json"));
    return path.dirname(requireFromRoot.resolve("electron/package.json"));
  } catch {
    return null;
  }
}

function electronPackageBinary(packageRoot: string): string | null {
  const executablePathFile = path.join(packageRoot, "path.txt");
  if (!existsSync(executablePathFile)) return null;

  const executablePath = readFileSync(executablePathFile, "utf-8").trim();
  if (!executablePath) return null;

  const overrideDistPath = process.env.ELECTRON_OVERRIDE_DIST_PATH;
  if (overrideDistPath) {
    return path.join(overrideDistPath, executablePath);
  }

  return path.join(packageRoot, "dist", executablePath);
}
