/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

const { BrowserWindow, dialog, ipcMain, net, session } = require("electron");
const { createHash, randomBytes, randomUUID } = require("node:crypto");
const fs = require("node:fs/promises");
const path = require("node:path");
const { fileURLToPath, pathToFileURL } = require("node:url");
const { within } = require("./editorPaths.cjs");

const scheme = "brique-spark";
const origin = scheme + "://view";
const page = origin + "/";
const windows = new Map();
const localUI = /^(127(?:\.\d{1,3}){3}|localhost|\[::1\])$/i;
const assetTypes = new Map([
  [".js", "text/javascript; charset=utf-8"], [".css", "text/css; charset=utf-8"],
  [".svg", "image/svg+xml"], [".png", "image/png"], [".webp", "image/webp"],
  [".jpg", "image/jpeg"], [".woff2", "font/woff2"], [".map", "application/json"],
]);

function fromTrustedPage(event) {
  const view = windows.get(event.sender.id);
  if (!view || event.senderFrame !== event.sender.mainFrame || event.senderFrame?.url !== page) {
    throw new Error("Untrusted Spark IPC sender.");
  }
  return view;
}

function handle(channel, run) {
  ipcMain.handle("spark:" + channel, (event, arg) => run(fromTrustedPage(event), arg));
}

function listen(channel, run) {
  ipcMain.on("spark:" + channel, (event) => {
    let view;
    try { view = fromTrustedPage(event); } catch { return; }
    run(view);
  });
}

function installIPC() {
  handle("payload", (view) => view.payload);
  handle("transport:send", (view, data) => {
    if (typeof data !== "string") throw new Error("Invalid Spark transport frame.");
    return view.relay().send(data);
  });
  listen("transport:open", (view) => view.relay().open());
  listen("transport:reconnect", (view) => view.relay().reconnect());
  listen("transport:close", (view) => view.closeRelay());
  listen("ready", (view) => view.ready());
  listen("failed", (view) => view.failed());
  for (const operation of ["launch-ui", "open-path", "drag", "clear-trace"]) {
    handle("editor:" + operation, async (view, arg) => {
      const action = view.editor?.[operation];
      if (!action) throw new Error("The Spark projection has no editor host access.");
      try { return await action(arg, view.win.webContents); }
      catch (error) {
        if (operation === "clear-trace") throw error;
        if (!view.win.isDestroyed()) {
          await dialog.showMessageBox(view.win, {
            type: "error", message: {
              "launch-ui": "Could not open the Context UI",
              drag: "Could not drag the file",
              "open-path": "Could not open the file",
            }[operation],
            detail: error instanceof Error ? error.message : "The requested file is unavailable.",
          });
        }
      }
    });
  }
}

function toAssetURL(roots, source) {
  const file = path.resolve(fileURLToPath(source));
  for (const [prefix, directory] of roots) {
    if (within(directory, file)) {
      return origin + "/" + prefix + "/" + path.relative(directory, file).split(path.sep).map(encodeURIComponent).join("/");
    }
  }
  throw new Error("A Spark renderer asset is outside its compiled asset directories.");
}

function parseLeaseURL(source) {
  try {
    const url = new URL(source);
    if (url.protocol === "http:" && localUI.test(url.hostname) && url.port && !url.search && !url.hash &&
        !url.username && !url.password && /^\/substance\/[A-Za-z0-9_-]+$/.test(url.pathname)) return url;
  } catch { /* An invalid lease is not granted to the renderer. */ }
}

function rememberLease(message, leases, extractHTTPLease, extractHTTPWriteLease) {
  try {
    const response = JSON.parse(message);
    if (response.kind !== "response" || response.response?.status !== "ok") return;
    const payload = response.response.payload;
    for (const [method, lease] of [["GET", extractHTTPLease(payload)], ["PUT", extractHTTPWriteLease(payload)]]) {
      if (!lease || typeof lease.token !== "string" || !/^[A-Za-z0-9_-]{16,256}$/.test(lease.token)) continue;
      const url = parseLeaseURL(lease.url);
      if (!url) continue;
      leases.set(method + " " + url.href, "Bearer " + lease.token);
      if (leases.size > 512) leases.delete(leases.keys().next().value);
    }
  } catch { /* Relay still delivers the frame to Pulse. */ }
}

async function serveLease(request, requested, leases) {
  const url = parseLeaseURL(requested.searchParams.get("url") || "");
  const key = request.method + " " + url?.href;
  const authorization = request.headers.get("authorization");
  if (!url || !authorization || authorization !== leases.get(key)) return new Response(null, { status: 403 });
  if (request.method === "PUT") leases.delete(key);
  try {
    const response = await net.fetch(url.href, {
      method: request.method, headers: { Authorization: authorization },
      ...(request.body ? { body: request.body, duplex: "half" } : {}),
      redirect: "error", credentials: "omit", signal: request.signal,
    });
    const headers = new Headers({ "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff" });
    const contentType = response.headers.get("content-type");
    if (contentType) headers.set("Content-Type", contentType);
    // A renderer fetch can read the lease, but a navigation cannot turn its contents into a Spark page.
    headers.set("Content-Security-Policy", "default-src 'none'; sandbox");
    return new Response(response.body, { status: response.status, headers });
  } catch { return new Response(null, { status: 502 }); }
}

function serveAssets(windowSession, roots, html, csp, leases) {
  windowSession.protocol.handle(scheme, async (request) => {
    const url = new URL(request.url);
    if (url.hostname !== "view" || (request.mode === "navigate" && url.pathname !== "/")) {
      return new Response(null, { status: 403 });
    }
    if (url.pathname === "/lease") return serveLease(request, url, leases);
    if (request.method !== "GET") return new Response(null, { status: 405 });
    if (url.pathname === "/") {
      return new Response(html, { headers: {
        "Content-Type": "text/html; charset=utf-8", "Content-Security-Policy": csp,
      } });
    }
    const parts = url.pathname.split("/");
    const root = roots.get(parts[1]);
    if (root) {
      try {
        const name = decodeURIComponent(parts.slice(2).join("/"));
        const candidate = path.resolve(root, name);
        const type = assetTypes.get(path.extname(candidate));
        if (type && within(root, candidate)) {
          const real = await fs.realpath(candidate);
          const info = await fs.stat(real);
          if (within(root, real) && info.isFile() && info.size <= 32 << 20) {
            return new Response(await fs.readFile(real), { headers: {
              "Content-Type": type, "X-Content-Type-Options": "nosniff",
            } });
          }
        }
      } catch { /* A missing or unreadable asset is reported as not found. */ }
    }
    return new Response(null, { status: 404 });
  });
}

async function openSparkWindow({ payload, assets, renderer, title, editor, reconnect, ready, failed }) {
  const [{ LocalWebSocketRelay }, { extractHTTPLease, extractHTTPWriteLease }] = await Promise.all([
    import(pathToFileURL(path.join(assets, "spark/hosts/LocalWebSocketRelay.js")).href),
    import(pathToFileURL(path.join(assets, "pulse/runtime/matter/MatterRuntime.js")).href),
  ]);
  const transportURL = new URL(payload.uiTransportUrl);
  if (transportURL.protocol !== "ws:" || !localUI.test(transportURL.hostname) || transportURL.username || transportURL.password) {
    throw new Error("The Spark transport must be a local engine WebSocket.");
  }

  const roots = new Map([["assets", await fs.realpath(assets)]]);
  const rootView = fileURLToPath(payload.rootViewPath);
  if (!within(assets, rootView)) {
    const built = path.resolve(path.dirname(payload.contextPath), ".spark", "dist");
    const buildRoot = await fs.realpath(built);
    if (buildRoot !== built || !within(buildRoot, await fs.realpath(rootView))) {
      throw new Error("The Context UI must be compiled under its Context directory.");
    }
    roots.set("context", buildRoot);
  }
  const asset = (url) => toAssetURL(roots, url);
  const converted = {
    ...payload, rootViewPath: asset(payload.rootViewPath), adapterRendererPath: asset(payload.adapterRendererPath),
    adapterStyleUrls: payload.adapterStyleUrls.map(asset),
    adapterImportMap: Object.fromEntries(Object.entries(payload.adapterImportMap).map(([name, url]) => [name, asset(url)])),
  };
  if (!within(assets, await fs.realpath(renderer))) throw new Error("Invalid Spark renderer entry point.");
  const template = await fs.readFile(renderer, "utf8");
  const nonce = randomBytes(18).toString("base64");
  const html = template.replace("<!-- spark:assets -->", [
    ...converted.adapterStyleUrls.map((url) => '<link rel="stylesheet" href="' + url + '">'),
    `<script type="importmap" nonce="${nonce}">${JSON.stringify({ imports: converted.adapterImportMap }).replace(/</g, "\\u003c")}</script>`,
    `<script type="module" src="${asset(pathToFileURL(path.join(path.dirname(renderer), "main.js")).href)}"></script>`,
  ].join("\n"));
  const frames = frameOriginsOf(payload);
  const csp = `default-src 'none'; script-src 'self' 'nonce-${nonce}'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'` +
    (frames.length ? `; frame-src ${frames.join(" ")}` : "");
  const partition = editor
    ? "persist:brique-editor-" + createHash("sha256").update(payload.contextPath).digest("hex").slice(0, 24)
    : "spark-projection-" + randomUUID();
  const windowSession = session.fromPartition(partition);
  const leases = new Map();
  serveAssets(windowSession, roots, html, csp, leases);
  await windowSession.setProxy({ mode: "direct" });

  const win = new BrowserWindow({
    title, width: 1300, height: 850, show: false,
    webPreferences: {
      session: windowSession, preload: path.join(__dirname, "preload.cjs"),
      additionalArguments: editor ? ["--spark-editor-window"] : [],
      nodeIntegration: false, contextIsolation: true, sandbox: true,
      navigateOnDragDrop: false, spellcheck: false,
    },
  });
  const contents = win.webContents;
  const send = (channel, value) => { if (!contents.isDestroyed()) contents.send(channel, value); };
  windowSession.setPermissionRequestHandler((source, permission, callback, details) => {
    callback(source === contents && permissionAllowed(permission, details.isMainFrame, details.requestingUrl, frames));
  });
  windowSession.setPermissionCheckHandler((source, permission, requestingOrigin, details) =>
    source === contents && permissionAllowed(permission, details?.isMainFrame ?? true, requestingOrigin, frames));
  for (const event of ["will-navigate", "will-redirect", "will-attach-webview"]) {
    contents.on(event, (event) => event.preventDefault());
  }
  contents.setWindowOpenHandler(() => ({ action: "deny" }));
  contents.on("page-title-updated", (event) => event.preventDefault());

  let relay;
  let completed = false;
  const view = {
    win, payload: converted, editor,
    relay() {
      if (!relay) {
        relay = new LocalWebSocketRelay(payload.uiTransportUrl, { resolveReconnectUrl: reconnect });
        relay.subscribe((frame) => {
          rememberLease(frame, leases, extractHTTPLease, extractHTTPWriteLease);
          send("spark:transport:message", frame);
        });
        relay.subscribeToConnectionState((value) => send("spark:transport:state", value));
      }
      return relay;
    },
    closeRelay() { relay?.close(); relay = undefined; leases.clear(); },
    ready() {
      win.show();
      if (completed) return;
      completed = true;
      ready?.();
    },
    failed() {
      win.show();
      if (completed) return;
      completed = true;
      failed?.();
    },
  };
  const id = contents.id;
  windows.set(id, view);
  const listeners = new Set();
  win.on("closed", () => {
    windows.delete(id);
    windowSession.protocol.unhandle(scheme);
    view.closeRelay();
    for (const callback of listeners) callback();
    listeners.clear();
  });
  contents.on("render-process-gone", () => view.failed());
  try { await win.loadURL(page); }
  catch (error) { win.destroy(); throw error; }
  return {
    stop: () => { if (!win.isDestroyed()) win.close(); },
    onExit: (callback) => { if (win.isDestroyed()) queueMicrotask(callback); else listeners.add(callback); },
  };
}

function focusEditorWindow() {
  const editor = [...windows.values()].find((view) => view.editor);
  if (!editor || editor.win.isDestroyed()) return;
  if (editor.win.isMinimized()) editor.win.restore();
  editor.win.show();
  editor.win.focus();
}

// The frame origins the UI declares (ui_config.frame_origins, checked when the payload was made): exact https origins only.
function frameOriginsOf(payload) {
  const origins = Array.isArray(payload.frameOrigins) ? payload.frameOrigins : [];
  return origins.filter((origin) => typeof origin === "string" && /^https:\/\/[a-z0-9.-]+(?::[0-9]{1,5})?$/.test(origin));
}

// The page itself may only write to the clipboard; a frame of a declared origin may only go full screen (a video player).
function permissionAllowed(permission, isMainFrame, requesting, frames) {
  if (isMainFrame) return permission === "clipboard-sanitized-write";
  let origin = "";
  try { origin = new URL(requesting).origin; } catch { return false; }
  return permission === "fullscreen" && frames.includes(origin);
}

module.exports = { scheme, installIPC, openSparkWindow, focusEditorWindow, frameOriginsOf, permissionAllowed };
