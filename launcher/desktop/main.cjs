/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

const { app, BrowserWindow, Menu, dialog, ipcMain, shell } = require("electron");
const { execFile } = require("node:child_process");
const { existsSync } = require("node:fs");
const { cp, mkdir, mkdtemp, readFile, rename, rm } = require("node:fs/promises");
const path = require("node:path");
const { promisify } = require("node:util");
const { loadWithin } = require("./load_within.cjs");

if (app.commandLine.hasSwitch("brique-editor")) {
  const assets = app.commandLine.getSwitchValue("brique-editor");
  if (!path.isAbsolute(assets)) app.exit(1);
  else require(path.join(assets, "spark", "hosts", "electron", "main.cjs"));
  return;
}

const run = promisify(execFile);
const applicationName = "Brique Launcher";
const launcherName = process.platform === "win32" ? "brique-launcher.exe" : "brique-launcher";
const bundledIcon = path.join(__dirname, "icon.png");
const icon = existsSync(bundledIcon) ? bundledIcon : path.resolve(__dirname, "..", "..", "bin", "brique-launcher.png");
app.setName(applicationName);

let window;
let opening;
let origin;

async function launcherExecutable() {
  const source = path.join(process.resourcesPath, "brique");
  if (!app.isPackaged && !existsSync(source)) return path.resolve(__dirname, "..", "..", "bin", launcherName);

  // A registered instance points to an immutable runtime path. Keep each
  // bundled version in user storage so replacing the app preserves that path.
  const id = (await readFile(path.join(source, "version"), "utf8")).trim();
  if (!/^[a-f0-9]{64}$/.test(id)) {
    throw new Error("The Brique resources bundled with this application have an invalid version.");
  }
  const support = path.join(app.getPath("userData"), "support");
  const version = path.join(support, id);
  const executable = path.join(version, "bin", launcherName);
  if (!existsSync(executable)) {
    await mkdir(support, { recursive: true, mode: 0o700 });
    const staging = await mkdtemp(path.join(support, ".brique-"));
    try {
      await cp(source, staging, { recursive: true, verbatimSymlinks: true });
      await rename(staging, version);
    } finally { await rm(staging, { recursive: true, force: true }); }
  }
  return executable;
}

function controlArguments() {
  const args = [];
  for (const [option, flag] of [
    ["brique-data-dir", "--data-dir"],
    ["brique-runtime-dir", "--runtime-dir"],
    ["brique-control-runtime-dir", "--control-runtime-dir"],
  ]) {
    if (!app.commandLine.hasSwitch(option)) continue;
    const directory = app.commandLine.getSwitchValue(option);
    if (!path.isAbsolute(directory)) throw new Error(`${option} must be an absolute path.`);
    args.push(flag, directory);
  }
  return args;
}

// loginShellPath reads the PATH a terminal of this user has, so that the supervisor and the wrapper builds it
// starts find the same tools (for instance the same cargo, when Homebrew and rustup both provide one) whether
// the app or a terminal started it. An unreadable or slow shell leaves the PATH as it is.
async function loginShellPath() {
  const shell = process.env.SHELL;
  if (process.platform === "win32" || !shell || !path.isAbsolute(shell)) return "";
  const start = "__BRIQUE_PATH_START__", end = "__BRIQUE_PATH_END__";
  try {
    const { stdout } = await run(shell, ["-ilc", `printf '%s%s%s' '${start}' "$PATH" '${end}'`], {
      timeout: 5_000,
      env: { ...process.env, TERM: "dumb" },
    });
    const value = stdout.slice(stdout.lastIndexOf(start) + start.length, stdout.lastIndexOf(end));
    return stdout.includes(start) && stdout.includes(end) && value.includes("/") ? value : "";
  } catch {
    return "";
  }
}

async function managementAddress() {
  const binary = await launcherExecutable();
  const env = { ...process.env };
  env.BRIQUE_EDITOR_ELECTRON = process.execPath;
  env.BRIQUE_EDITOR_PACKAGED = app.isPackaged ? "1" : "0";
  env.BRIQUE_EDITOR_ASSETS = app.isPackaged
    ? path.resolve(path.dirname(binary), "..", "runtime", "bundled", "lib")
    : path.resolve(__dirname, "..", "..", "dist");
  if (process.platform !== "win32") {
    // Finder starts apps with a shorter PATH than a terminal: take the login shell's, then the usual tool folders.
    const entries = [...(await loginShellPath()).split(path.delimiter), ...(env.PATH || "").split(path.delimiter),
      ...(process.platform === "darwin" ? ["/opt/homebrew/bin", "/usr/local/bin", "/usr/local/go/bin"] : [])];
    env.PATH = [...new Set(entries.filter(Boolean))].join(path.delimiter);
  }
  const { stdout } = await run(binary, [...controlArguments(), "ui", "--json", "--ui-addr", "127.0.0.1:0"], {
    windowsHide: true,
    timeout: 25_000,
    env,
  });
  const url = new URL(JSON.parse(stdout).url);
  const loopback = /^127(?:\.\d{1,3}){3}$/.test(url.hostname) || url.hostname === "[::1]";
  if (!loopback || url.protocol !== "http:" || !url.port || url.username || url.password ||
      url.pathname !== "/" || url.search || !/^#token=[A-Za-z0-9_-]{32,}$/.test(url.hash)) {
    throw new Error("The supervisor returned an invalid local management address.");
  }
  return url;
}

function localPanel(window) {
  const contents = window.webContents;
  const trusted = (value) => {
    try { return new URL(value).origin === origin; } catch { return false; }
  };
  const filterNavigation = (event, url) => { if (!trusted(url ?? event.url)) event.preventDefault(); };
  contents.on("will-navigate", filterNavigation);
  contents.on("will-redirect", filterNavigation);
  contents.on("will-attach-webview", (event) => event.preventDefault());
  contents.setWindowOpenHandler(({ url }) => {
    // The local management UI uses a new tab for Open Web UI. Leave that
    // browsing session (and browser extension) with the default browser.
    if (trusted(contents.getURL()) && /^https?:\/\//i.test(url)) {
      void shell.openExternal(url).catch((error) => console.error("Open browser:", error.message));
    }
    return { action: "deny" };
  });
  const { session } = contents;
  const allowed = (permission, url) => permission === "clipboard-sanitized-write" && trusted(url);
  session.setPermissionCheckHandler((_contents, permission, origin) => allowed(permission, origin));
  session.setPermissionRequestHandler((_contents, permission, callback, details) => callback(allowed(permission, details.requestingUrl)));
  return session.setProxy({ mode: "direct" });
}

async function showWindow(reconnect) {
  while (reconnect || !window || window.isDestroyed()) {
    try {
      const address = await managementAddress();
      origin = address.origin;
      if (!window || window.isDestroyed()) {
        const candidate = new BrowserWindow({
          width: 1100, height: 820, minWidth: 420, minHeight: 420,
          title: applicationName, show: false,
          ...(existsSync(icon) ? { icon } : {}),
          webPreferences: {
            sandbox: true, contextIsolation: true, nodeIntegration: false,
            partition: "brique-launcher-panel", preload: path.join(__dirname, "preload.cjs"),
          },
        });
        window = candidate;
        candidate.on("closed", () => { if (window === candidate) window = undefined; });
        await localPanel(candidate);
      }
      await loadWithin(window, address.href);
      window.show();
      break;
    } catch (error) {
      // Preserve the application during startup failures so that it can retry.
      const detail = error.message.replace(/#token=[A-Za-z0-9_-]+/g, "#token=…");
      console.error("Could not open Brique Launcher:", detail);
      const { response } = await dialog.showMessageBox({
        type: "error", title: applicationName, message: "Could not open Brique Launcher",
        detail, buttons: ["Retry", "Quit"], defaultId: 0, cancelId: 1,
      });
      if (response !== 0) { app.quit(); return; }
      reconnect = true;
    }
  }
  if (window.isMinimized()) window.restore();
  window.focus();
}

function openWindow(reconnect = false) {
  if (!opening) opening = showWindow(reconnect).finally(() => {
    opening = undefined;
    if (!window && process.platform !== "darwin") app.quit();
  });
}

if (!app.requestSingleInstanceLock()) {
  app.quit();
} else {
  app.on("second-instance", () => openWindow());
  app.on("activate", () => openWindow());
  app.on("window-all-closed", () => {
    if (process.platform !== "darwin" && !opening) app.quit();
  });

  // The page asks to start the supervisor again after stopping it: only the management page of this window may ask.
  ipcMain.handle("brique:start-supervisor", (event) => {
    let sender;
    try { sender = new URL(event.senderFrame?.url ?? "").origin; } catch { sender = ""; }
    if (!window || window.isDestroyed() || event.sender !== window.webContents || sender !== origin) {
      throw new Error("Refused: not the management page.");
    }
    // Settle once the new page is loaded (or the start abandoned), so the button stays busy meanwhile.
    openWindow(true);
    return opening;
  });

  app.whenReady().then(() => {
    const menu = [
      { role: "editMenu" },
      { label: "View", submenu: [
        { label: "Reconnect", accelerator: "CmdOrCtrl+R", click: () => openWindow(true) },
        { type: "separator" }, { role: "resetZoom" }, { role: "zoomIn" }, { role: "zoomOut" },
      ] },
      { role: "windowMenu" },
    ];
    if (process.platform === "darwin") menu.unshift({ role: "appMenu" });
    else menu.unshift({ label: "File", submenu: [{ role: "quit" }] });
    Menu.setApplicationMenu(Menu.buildFromTemplate(menu));
    if (app.dock && existsSync(icon)) app.dock.setIcon(icon);
    openWindow();
  });
}
