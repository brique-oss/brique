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

import path from "path";

import * as vscode from "vscode";

import { launchSparkContextUI } from "../../core/ContextUILauncher.js";
import { startSpark } from "../../core/SparkRuntime.js";
import type { SparkRuntimeHandle } from "../../core/types.js";
import { launchBrique } from "../../launchers/BriqueLauncher.js";
import { clearTraceSegments } from "../../traceFiles.js";
import {
  assertOpenableWithOS,
  clearEditorTraces,
  contextDescriptor,
  editorPath,
} from "../electron/editorPaths.cjs";
import { briqueBinaryName } from "../../util/briqueBinaryName.js";
import { verifyEngineRuntime } from "../../util/localDiscovery.js";
import { startVsCodeHost } from "./VsCodeHostRunner.js";
import { watchLauncherWorkspace, type LauncherWorkspace } from "./launcherWorkspace.js";

let editorRuntime: SparkRuntimeHandle | null = null;
let editorPanel: vscode.WebviewPanel | null = null;
let editorGeneration: string | undefined;
let editorDiscovery: string | undefined;
const projectionRuntimes = new Set<SparkRuntimeHandle>();
let outputChannel: vscode.OutputChannel | null = null;

export function activate(extensionContext: vscode.ExtensionContext): void {
  outputChannel = vscode.window.createOutputChannel("Spark");
  extensionContext.subscriptions.push(outputChannel);
  logSpark("Extension activated");

  extensionContext.subscriptions.push(
    vscode.commands.registerCommand("brique.openContext", async () => {
      const contextPath = await pickContextFile();
      if (!contextPath) return;
      await openSparkContext(extensionContext, contextPath);
    }),
    vscode.commands.registerCommand("brique.openWorkspaceContext", async () => {
      const contextPath = await pickWorkspaceContextFile();
      if (!contextPath) return;
      await openSparkContext(extensionContext, contextPath);
    }),
    vscode.commands.registerCommand("brique.stop", () => {
      stopEditorRuntime();
    }),
    vscode.commands.registerCommand("brique.launchContextUI", async (contextPath?: unknown) => {
      const selectedContextPath =
        typeof contextPath === "string" ? contextPath : await pickContextFile();
      if (!selectedContextPath) return;
      await launchContextUI(extensionContext, selectedContextPath);
    })
    // No "New Instance" here (decision B, H-03): an instance is created by the Launcher's "Create instance",
    // which also initializes its security, environments and registration.
  );
  void watchLauncherWorkspace(extensionContext, (request) =>
    openSparkContext(extensionContext, path.join(request.root, "context.json"), request), logSpark,
  ).catch((error: unknown) => logSpark(formatError(error)));
}

export function deactivate(): void {
  stopAllRuntimes();
  outputChannel = null;
}

export function formatBriqueEditorPanelTitle(contextPath: string): string {
  const contextDir = path.dirname(contextPath);
  const contextName = path.basename(contextDir);
  const instanceName = contextName === "root" ? path.basename(path.dirname(contextDir)) : contextName;
  return `Brique: ${instanceName || contextName}`;
}

async function openSparkContext(
  extensionContext: vscode.ExtensionContext,
  contextPath: string,
  attachment?: LauncherWorkspace,
): Promise<void> {
  try {
    if (attachment && editorRuntime?.contextPath === contextPath && editorGeneration === attachment.generation && editorPanel) {
      editorPanel.reveal(vscode.ViewColumn.One);
      return;
    }
    stopEditorRuntime();
    const sparkRoot = extensionContext.extensionUri.fsPath;
    const title = formatBriqueEditorPanelTitle(contextPath);
    logSpark(`Opening editor context ${contextPath}`);

    const runtime = await startSpark(
      {
        contextPath,
        runtimeDirectory: attachment?.discovery,
        sparkRoot,
        briqueBinaryPath: path.join(sparkRoot, "bin", briqueBinaryName()),
        uiConfig: {
          root_view: "BriqueEditorRoot",
          adapter: "react",
          host: "vscode",
        },
        host: "vscode",
        hostConfig: {
          kind: "vscode",
          panel: {
            title,
            viewColumn: vscode.ViewColumn.One,
          },
        },
      },
      {
        launchBrique: attachment
          ? () => { throw new Error("The Launcher engine is unavailable"); }
          : launchBrique,
        findEngineRuntime: attachment ? async (root, discovery) => {
          const engine = await verifyEngineRuntime(root, discovery);
          if (engine.state !== "ready" || engine.generation !== attachment.generation) {
            throw new Error("The Launcher engine changed before BriqueEditor opened");
          }
          return engine;
        } : undefined,
        startHost: (input) =>
          startVsCodeHost(input, {
            sparkRoot,
            createUri: (fsPath) => vscode.Uri.file(fsPath),
            onWebviewMessage: (message, respond) => {
              void handleEditorMessage(extensionContext, message, respond);
            },
            createWebviewPanel: (viewType, panelTitle, showOptions, options) => {
              const panel = vscode.window.createWebviewPanel(
                viewType,
                panelTitle,
                showOptions,
                options
              );
              editorPanel = panel;
              return panel;
            },
          }),
      }
    );

    editorRuntime = runtime;
    editorGeneration = attachment?.generation;
    editorDiscovery = attachment?.discovery;
    runtime.host.onExit(() => {
      if (editorRuntime === runtime) {
        editorRuntime = null;
        editorPanel = null;
        editorGeneration = undefined;
  editorDiscovery = undefined;
      }
      runtime.stop();
    });
  } catch (err) {
    stopEditorRuntime();
    logSpark(formatError(err));
    vscode.window.showErrorMessage(formatError(err));
  }
}

async function launchContextUI(
  extensionContext: vscode.ExtensionContext,
  contextPath: string
): Promise<void> {
  try {
    if (!editorRuntime) {
      vscode.window.showErrorMessage("No active Spark editor runtime.");
      return;
    }

    const sparkRoot = extensionContext.extensionUri.fsPath;
    logSpark(`Launching context UI ${contextPath}`);
    // H-06: a Context of the opened instance, in its declared tree (the Electron host's rule).
    const selected = await contextDescriptor(await editorRoot(), contextPath);

    const handle = await launchSparkContextUI({
      contextPath: selected,
      editorContextPath: editorRuntime.contextPath,
      editorRootContextId: editorRuntime.uiRuntime.rootContextId,
      runtimeDirectory: editorDiscovery,
      sparkRoot,
      onHostLog: (line) => logSpark(`[${path.basename(path.dirname(contextPath))}] ${line}`),
    });

    logSpark(
      `Resolved context UI host=${handle.ui.host} rootView=${handle.ui.rootView.name} transport=${handle.uiTransportUrl}`
    );

    projectionRuntimes.add(handle);
    handle.host.onExit(() => {
      projectionRuntimes.delete(handle);
    });
  } catch (err) {
    logSpark(formatError(err));
    vscode.window.showErrorMessage(formatError(err));
  }
}

function logSpark(message: string): void {
  const line = `[${new Date().toISOString()}] ${message}`;
  outputChannel?.appendLine(line);
  console.log(`[spark-extension] ${message}`);
}

async function handleEditorMessage(
  extensionContext: vscode.ExtensionContext,
  message: unknown,
  respond?: (message: unknown) => void,
): Promise<void> {
  try {
    if (isLaunchContextUIMessage(message)) {
      await launchContextUI(extensionContext, message.contextPath);
      return;
    }

    if (isOpenLocalPathMessage(message)) {
      await openLocalPath(message);
      return;
    }

    if (isOpenWithOSMessage(message)) {
      await openWithOS(message);
      return;
    }

    if (isStartFileDragMessage(message)) {
      await startFileDrag(message);
      return;
    }

    if (isClearTraceFilesMessage(message)) {
      try {
        const result = await clearTraceFiles(message);
        respond?.({ kind: "spark.clearTraceFiles.result", requestId: message.requestId, ok: true, result });
      } catch (error) {
        respond?.({ kind: "spark.clearTraceFiles.result", requestId: message.requestId, ok: false, error: formatError(error) });
        throw error;
      }
    }
  } catch (err) {
    logSpark(formatError(err));
    console.error("[spark-extension] webview message failed", err);
  }
}

// The opened instance: every path the editor names must stay in it (H-06, same module as the Electron host).
async function editorRoot(): Promise<string> {
  if (!editorRuntime) throw new Error("No active Spark editor runtime.");
  const fs = await import("node:fs/promises");
  return fs.realpath(path.dirname(path.resolve(editorRuntime.contextPath)));
}

async function openLocalPath(input: OpenLocalPathMessage): Promise<void> {
  if (input.path.trim() === "") return;

  const file = await editorPath(await editorRoot(), input.path);
  const uri = vscode.Uri.file(file.real);
  if (input.reveal) {
    await vscode.commands.executeCommand("revealInExplorer", uri);
    return;
  }

  await vscode.commands.executeCommand("vscode.open", uri);
}

async function pickContextFile(): Promise<string | undefined> {
  const uris = await vscode.window.showOpenDialog({
    canSelectFiles: true,
    canSelectFolders: false,
    canSelectMany: false,
    filters: {
      "Spark context": ["json"],
    },
    title: "Open Spark context.json",
  });

  return uris?.[0]?.fsPath;
}

async function pickWorkspaceContextFile(): Promise<string | undefined> {
  const matches = await vscode.workspace.findFiles(
    "**/context.json",
    "**/{node_modules,dist}/**",
    200
  );

  const rootMatches = await filterRootContextFiles(matches);

  if (rootMatches.length === 0) {
    vscode.window.showWarningMessage("No root context.json found in this workspace.");
    return undefined;
  }

  if (rootMatches.length === 1) {
    return rootMatches[0].fsPath;
  }

  const picked = await vscode.window.showQuickPick(
    rootMatches.map((uri: vscode.Uri) => ({
      label: vscode.workspace.asRelativePath(uri),
      uri,
    })),
    { title: "Open Spark root context" }
  );

  return picked?.uri.fsPath;
}

async function filterRootContextFiles(
  uris: readonly vscode.Uri[]
): Promise<vscode.Uri[]> {
  const fs = await import("node:fs/promises");
  const roots: vscode.Uri[] = [];

  for (const uri of uris) {
    try {
      const raw = await fs.readFile(uri.fsPath, "utf-8");
      const context = JSON.parse(raw) as {
        brique?: { ctx_type?: unknown };
      };

      if (context.brique?.ctx_type === "root") {
        roots.push(uri);
      }
    } catch {
      // Ignore invalid context candidates in the workspace picker.
    }
  }

  return roots;
}

function stopEditorRuntime(): void {
  editorPanel = null;
  editorGeneration = undefined;
  editorDiscovery = undefined;
  if (!editorRuntime) return;
  const runtime = editorRuntime;
  editorRuntime = null;
  runtime.stop();
}

function stopAllRuntimes(): void {
  stopEditorRuntime();
  for (const runtime of [...projectionRuntimes]) {
    projectionRuntimes.delete(runtime);
    runtime.stop();
  }
}

function isLaunchContextUIMessage(message: unknown): message is {
  kind: "spark.launchContextUI";
  contextPath: string;
} {
  return (
    typeof message === "object" &&
    message !== null &&
    (message as { kind?: unknown }).kind === "spark.launchContextUI" &&
    typeof (message as { contextPath?: unknown }).contextPath === "string"
  );
}

type OpenLocalPathMessage = {
  kind: "spark.openLocalPath";
  path: string;
  reveal?: boolean;
};

function isOpenLocalPathMessage(message: unknown): message is OpenLocalPathMessage {
  return (
    typeof message === "object" &&
    message !== null &&
    (message as { kind?: unknown }).kind === "spark.openLocalPath" &&
    typeof (message as { path?: unknown }).path === "string" &&
    (
      (message as { reveal?: unknown }).reveal === undefined ||
      typeof (message as { reveal?: unknown }).reveal === "boolean"
    )
  );
}

type OpenWithOSMessage = {
  kind: "spark.openWithOS";
  path: string;
};

function isOpenWithOSMessage(message: unknown): message is OpenWithOSMessage {
  return (
    typeof message === "object" &&
    message !== null &&
    (message as { kind?: unknown }).kind === "spark.openWithOS" &&
    typeof (message as { path?: unknown }).path === "string"
  );
}

async function openWithOS(input: OpenWithOSMessage): Promise<void> {
  if (input.path.trim() === "") return;
  const file = await editorPath(await editorRoot(), input.path);
  assertOpenableWithOS(file);
  await vscode.env.openExternal(vscode.Uri.file(file.real));
}

type StartFileDragMessage = {
  kind: "spark.startFileDrag";
  path: string;
};

function isStartFileDragMessage(message: unknown): message is StartFileDragMessage {
  return (
    typeof message === "object" &&
    message !== null &&
    (message as { kind?: unknown }).kind === "spark.startFileDrag" &&
    typeof (message as { path?: unknown }).path === "string"
  );
}

async function startFileDrag(input: StartFileDragMessage): Promise<void> {
  if (input.path.trim() === "") return;
  const file = await editorPath(await editorRoot(), input.path);
  if (!file.info.isFile()) throw new Error("Select a file to drag.");
  const { webContents } = await import("electron");
  webContents.getFocusedWebContents()?.startDrag({
    file: file.real,
    icon: file.real,
  });
}

type ClearTraceFilesMessage = {
  kind: "spark.clearTraceFiles";
  requestId: string;
  contextDirs: string[];
  recursive?: boolean;
};

function isClearTraceFilesMessage(message: unknown): message is ClearTraceFilesMessage {
  return (
    typeof message === "object" &&
    message !== null &&
    (message as { kind?: unknown }).kind === "spark.clearTraceFiles" &&
    typeof (message as { requestId?: unknown }).requestId === "string" &&
    Array.isArray((message as { contextDirs?: unknown }).contextDirs) &&
    (message as { contextDirs: unknown[] }).contextDirs.every((value) => typeof value === "string") &&
    ((message as { recursive?: unknown }).recursive === undefined || typeof (message as { recursive?: unknown }).recursive === "boolean")
  );
}

async function clearTraceFiles(input: ClearTraceFilesMessage): Promise<{ contextDirs: string[]; deletedCount: number }> {
  // H-06: the Electron host's checks — Contexts of the declared tree, a real trace directory, regular segments only.
  return clearEditorTraces(await editorRoot(), { contextDirs: input.contextDirs, recursive: input.recursive },
    clearTraceSegments as never);
}

function formatError(err: unknown): string {
  if (err instanceof Error) {
    return `Spark failed to start: ${err.message}`;
  }
  return `Spark failed to start: ${String(err)}`;
}
