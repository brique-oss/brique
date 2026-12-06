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

const { app, dialog, protocol, shell } = require("electron");
const fs = require("node:fs/promises");
const { mkdirSync, realpathSync, statSync } = require("node:fs");
const { createHash } = require("node:crypto");
const path = require("node:path");
const { pathToFileURL } = require("node:url");
const { scheme, installIPC, openSparkWindow, focusEditorWindow } = require("./window.cjs");
const { editorPath, contextDescriptor, clearEditorTraces } = require("./editorPaths.cjs");

protocol.registerSchemesAsPrivileged([{
  scheme, privileges: { standard: true, secure: true, supportFetchAPI: true, corsEnabled: true },
}]);

const isEditor = app.commandLine.hasSwitch("brique-editor");
app.setName(isEditor ? "Brique Editor" : "Spark");
app.on("window-all-closed", () => app.quit());

const moduleAt = (relative) => import(pathToFileURL(path.resolve(__dirname, relative)).href);

function reportFailure(error, terminate = false) {
  const message = error instanceof Error ? error.message : "The Spark window could not open.";
  if (isEditor) {
    // The launcher consumes only these status lines. The renderer is never logged.
    process.stdout.write("BRIQUE_EDITOR_ERROR " + JSON.stringify(message.slice(0, 2048)) + "\n", () => {
      if (terminate) app.exit(1);
    });
  } else {
    dialog.showErrorBox("Spark", message);
    if (terminate) app.exit(1);
  }
}

async function startEditor(assets) {
  const rootArg = app.commandLine.getSwitchValue("brique-root");
  const discovery = app.commandLine.getSwitchValue("brique-discovery");
  const generation = app.commandLine.getSwitchValue("brique-generation");
  if (!path.isAbsolute(rootArg) || !path.isAbsolute(discovery) || !generation) {
    throw new Error("Open this editor from Brique Launcher to select a running instance.");
  }
  const root = await fs.realpath(rootArg);
  const contextPath = await contextDescriptor(root, path.join(root, "context.json"));
  const sparkRoot = path.dirname(assets);
  const [{ startSpark, resolveLocalUIWebSocketUrl }, { createRendererPayload, toBuiltFileUrl },
    { verifyEngineRuntime, directoryObjectKey }, { launchSparkContextUI }, { clearTraceSegments }] = await Promise.all([
    moduleAt("../../core/SparkRuntime.js"), moduleAt("../rendererPayload.js"),
    moduleAt("../../util/localDiscovery.js"), moduleAt("../../core/ContextUILauncher.js"), moduleAt("../../traceFiles.js"),
  ]);
  const original = await verifyEngineRuntime(root, discovery);
  if (original.state !== "ready" || original.generation !== generation) {
    throw new Error("The Launcher engine changed before Brique Editor opened.");
  }
  const readEngine = async () => {
    const engine = await verifyEngineRuntime(root, discovery);
    if (engine.state !== "ready" || directoryObjectKey(engine.root_object) !== directoryObjectKey(original.root_object)) {
      throw new Error("The original Brique instance is not ready.");
    }
    return engine;
  };

  function show(input, options = {}) {
    const route = new URL(input.uiTransportUrl).pathname;
    return openSparkWindow({
      payload: createRendererPayload(input, (file) => toBuiltFileUrl(file, sparkRoot)),
      assets, renderer: path.join(__dirname, "renderer", "index.html"),
      title: options.editor ? "Brique Editor · " + path.basename(path.basename(root) === "root" ? path.dirname(root) : root) : input.ui.rootView.name,
      reconnect: async () => {
        const engine = await readEngine();
        if (!engine.ui_websocket_address) throw new Error("The engine UI listener is not ready.");
        return resolveLocalUIWebSocketUrl(engine.ui_websocket_address, route);
      },
      ...options,
    });
  }

  const editor = {
    "open-path": async (input) => {
      const file = await editorPath(root, input?.path);
      if (/(?:\.app|\.exe|\.com|\.bat|\.cmd|\.command|\.desktop|\.lnk|\.msi|\.scr|\.url)$/i.test(file.real) ||
          (file.info.isFile() && path.extname(file.real) === "" && (file.info.mode & 0o111) !== 0)) {
        throw new Error("Select a document or folder to open with the operating system.");
      }
      const error = await shell.openPath(file.real);
      if (error) throw new Error(error);
    },
    drag: async (input, contents) => {
      const file = await editorPath(root, input?.path);
      if (!file.info.isFile()) throw new Error("Select a file to drag.");
      const icon = await app.getFileIcon(file.real, { size: "small" });
      if (!contents.isDestroyed()) contents.startDrag({ file: file.real, icon });
    },
    "clear-trace": (input) => clearEditorTraces(root, input, clearTraceSegments),
    "launch-ui": async (input) => {
      const selected = await contextDescriptor(root, input);
      await launchSparkContextUI({
        contextPath: selected,
        editorContextPath: contextPath,
        editorRootContextId: runtime.uiRuntime.rootContextId,
        sparkRoot,
        runtimeDirectory: discovery,
        startElectron: (projection) => show(projection),
      });
    },
  };
  const runtime = await startSpark({
    contextPath,
    runtimeDirectory: discovery,
    sparkRoot,
    uiConfig: { root_view: "BriqueEditorRoot", adapter: "react", host: "electron" },
    host: "electron",
  }, {
    launchBrique: () => { throw new Error("The Launcher engine is unavailable."); },
    findEngineRuntime: async () => {
      const engine = await readEngine();
      if (engine.generation !== generation) throw new Error("The Launcher engine changed; open the editor again.");
      return engine;
    },
    startHost: (input) => show(input, {
      editor,
      ready: () => process.stdout.write("BRIQUE_EDITOR_READY\n"),
      failed: () => reportFailure(new Error("The editor renderer did not start."), true),
    }),
  });
  runtime.host.onExit(() => runtime.stop());
}

function lockEditorProfile() {
  const root = realpathSync(app.commandLine.getSwitchValue("brique-root"));
  const file = statSync(root, { bigint: true });
  const fingerprint = createHash("sha256").update(root + ":" + file.dev + ":" + file.ino).digest("hex").slice(0, 24);
  const base = app.commandLine.getSwitchValue("user-data-dir") || app.getPath("appData");
  const directory = path.join(base, "Brique Editor", fingerprint);
  mkdirSync(directory, { recursive: true, mode: 0o700 });
  app.setPath("userData", directory);
  app.on("second-instance", focusEditorWindow);
  return app.requestSingleInstanceLock();
}

async function main() {
  if (isEditor && !lockEditorProfile()) {
    process.stdout.write("BRIQUE_EDITOR_READY\n", () => app.quit());
    return;
  }
  await app.whenReady();
  installIPC();
  const assets = path.resolve(__dirname, "../../..");
  if (isEditor) {
    await startEditor(assets);
    return;
  }
  if (!process.env.SPARK_RENDERER_PAYLOAD) throw new Error("Missing Spark renderer configuration.");
  await openSparkWindow({
    payload: JSON.parse(process.env.SPARK_RENDERER_PAYLOAD),
    assets,
    renderer: process.env.SPARK_RENDERER_ENTRYPOINT || path.join(__dirname, "renderer", "index.html"),
    title: process.env.SPARK_WINDOW_TITLE || "Spark",
  });
}

main().catch((error) => reportFailure(error, true));
