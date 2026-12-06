/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import { randomUUID } from "node:crypto";
import { watch } from "node:fs";
import { lstat, mkdir, realpath, rename, unlink } from "node:fs/promises";
import path from "node:path";
import * as vscode from "vscode";
import {
  defaultRuntimeDirectory, directoryObjectIdentity, discoveryKey, readProtectedRuntimeFile, verifyEngineRuntime,
} from "../../util/localDiscovery.js";

export type LauncherWorkspace = {
  root: string;
  discovery: string;
  generation: string;
};

type WorkspaceRequest = LauncherWorkspace & { workspace: string; expires_at: number };

export async function watchLauncherWorkspace(
  context: vscode.ExtensionContext,
  activateEditor: (request: LauncherWorkspace) => Promise<void>,
  log: (message: string) => void,
): Promise<void> {
  const folders = vscode.workspace.workspaceFolders;
  if (folders?.length !== 1 || folders[0].uri.scheme !== "file") return;

  const workspace = await realpath(folders[0].uri.fsPath);
  const channel = path.join(defaultRuntimeDirectory(), "editor-workspace");
  await mkdir(channel, { recursive: true, mode: 0o700 });
  const metadata = await lstat(channel);
  if (!metadata.isDirectory() || (process.platform !== "win32" &&
      (metadata.uid !== process.getuid?.() || (metadata.mode & 0o077) !== 0))) {
    throw new Error("BriqueEditor workspace requests directory is not owner-protected");
  }

  const requests = new Map<string, string>();
  for (const root of [workspace, path.join(workspace, "root")]) {
    const identity = await directoryObjectIdentity(root).catch(() => undefined);
    if (identity?.rootPath === root) requests.set(discoveryKey(identity.identity) + ".json", root);
  }

  let pending = false;
  let checking = false;
  let disposed = false;
  async function check(): Promise<void> {
    pending = true;
    if (checking) return;
    checking = true;
    try {
      while (pending && !disposed) {
        pending = false;
        if (!vscode.window.state.focused || !vscode.workspace.isTrusted) return;
        for (const [file, root] of requests) {
          const request = await takeRequest(path.join(channel, file), workspace, root);
          if (!request) continue;
          const engine = await verifyEngineRuntime(root, request.discovery).catch(() => undefined);
          if (!disposed && engine?.state === "ready" && engine.generation === request.generation) {
            await activateEditor(request);
          }
        }
      }
    } finally { checking = false; }
  }

  const queue = () => { void check().catch((error: unknown) => log(String(error))); };
  const watcher = watch(channel, (_event, file) => {
    if (!file || requests.has(file)) queue();
  });
  watcher.on("error", (error) => log(String(error)));
  context.subscriptions.push(
    { dispose: () => { disposed = true; watcher.close(); } },
    vscode.window.onDidChangeWindowState((state) => { if (state.focused) queue(); }),
    vscode.workspace.onDidGrantWorkspaceTrust(queue),
  );
  queue();
}

async function takeRequest(filename: string, workspace: string, root: string): Promise<WorkspaceRequest | undefined> {
  const read = async (file: string): Promise<WorkspaceRequest> =>
    JSON.parse(await readProtectedRuntimeFile(file)) as WorkspaceRequest;
  const matches = (request: WorkspaceRequest) => request.workspace === workspace && request.root === root;
  const pending = await read(filename).catch(() => undefined);
  if (!pending || !matches(pending)) return undefined;

  const claimed = filename + "." + randomUUID();
  try {
    await rename(filename, claimed);
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === "ENOENT") return undefined;
    throw error;
  }
  try {
    const request = await read(claimed);
    if (matches(request) && Number.isSafeInteger(request.expires_at) && request.expires_at > Date.now() &&
        typeof request.discovery === "string" && path.isAbsolute(request.discovery) &&
        typeof request.generation === "string") return request;
    return undefined;
  } finally { await unlink(claimed); }
}
