/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

const fs = require("node:fs/promises");
const { constants } = require("node:fs");
const path = require("node:path");

function within(root, candidate) {
  const relative = path.relative(root, candidate);
  return relative !== ".." && !relative.startsWith(".." + path.sep) && !path.isAbsolute(relative);
}

async function editorPath(root, input) {
  if (typeof input !== "string" || input.length > 4096 || input.includes("\0") ||
      !path.isAbsolute(input) || !within(root, path.resolve(input))) {
    throw new Error("Choose a path inside the opened Brique instance.");
  }
  const real = await fs.realpath(input);
  const relative = path.relative(root, real);
  if (!within(root, real) || relative.split(path.sep).some((part) => part === ".git" || part === ".brique")) {
    throw new Error("The referenced file is outside the accessible instance files.");
  }
  const info = await fs.stat(real);
  if (!info.isFile() && !info.isDirectory()) throw new Error("The reference is not a regular file or directory.");
  return { real, info };
}

async function contextDescriptor(root, input) {
  const target = await editorPath(root, input);
  if (!target.info.isFile() || target.info.size > 1 << 20 ||
      path.basename(target.real) !== "context.json" || path.resolve(input) !== target.real) {
    throw new Error("Choose a Context descriptor inside the opened instance.");
  }
  const relative = path.relative(root, path.dirname(target.real));
  let directory = root;
  if (relative) {
    for (const child of relative.split(path.sep)) {
      const current = await readContext(directory);
      if (!current.includes(child)) throw new Error("The Context is outside the declared Context tree.");
      directory = path.join(directory, child);
    }
  }
  return target.real;
}

async function readContext(directory) {
  const file = path.join(directory, "context.json");
  const info = await fs.lstat(file);
  if (!info.isFile() || info.size > 1 << 20) throw new Error("Invalid Context descriptor.");
  const metadata = JSON.parse(await fs.readFile(file, "utf8"));
  if (!metadata?.brique) throw new Error("Invalid Context descriptor.");
  return Array.isArray(metadata.brique.children_list)
    ? metadata.brique.children_list.filter((name) =>
      typeof name === "string" && name !== "" && name !== "." && name !== ".." && !/[\\/\0]/.test(name))
    : [];
}

async function clearEditorTraces(root, input, clearTraceSegments) {
  if (!input || !Array.isArray(input.contextDirs) || input.contextDirs.length > 1024 ||
      (input.recursive !== undefined && typeof input.recursive !== "boolean")) {
    throw new Error("Invalid Context selection for trace clearing.");
  }
  const pending = [...input.contextDirs];
  const visited = new Set();
  const traces = [];
  for (let index = 0; index < pending.length; index++) {
    const dir = pending[index];
    if (typeof dir !== "string" || !path.isAbsolute(dir)) throw new Error("Invalid Context directory.");
    const descriptor = await contextDescriptor(root, path.join(dir, "context.json"));
    const context = path.dirname(descriptor);
    if (visited.has(context)) continue;
    if (visited.size >= 4096) throw new Error("Too many Contexts selected.");
    visited.add(context);
    const traceDir = path.join(context, "trace");
    const info = await fs.lstat(traceDir).catch((error) => {
      if (error.code !== "ENOENT") throw error;
    });
    if (info) {
      if (!info.isDirectory() || await fs.realpath(traceDir) !== traceDir) {
        throw new Error("The Context trace directory is not a regular directory.");
      }
      traces.push(traceDir);
    }
    if (input.recursive) {
      for (const child of await readContext(context)) pending.push(path.join(context, child));
    }
  }

  let deletedCount = 0;
  for (const traceDir of traces) {
    deletedCount += await clearTraceSegments(traceDir, {
      readdir: fs.readdir,
      truncate: async (target) => {
        if (await fs.realpath(traceDir) !== traceDir) throw new Error("The trace directory moved.");
        const info = await fs.lstat(target);
        if (!info.isFile() || info.nlink !== 1) throw new Error("Only regular trace segments can be cleared.");
        const file = await fs.open(target, constants.O_WRONLY | (constants.O_NOFOLLOW || 0));
        try {
          const opened = await file.stat();
          if (!opened.isFile() || opened.nlink !== 1 || opened.ino !== info.ino || opened.dev !== info.dev ||
              await fs.realpath(target) !== target) throw new Error("The trace file moved.");
          await file.truncate(0);
        } finally { await file.close(); }
      },
    }, path);
  }
  return { contextDirs: [...visited], deletedCount };
}

// What the operating system runs, installs or follows when asked to open it, rather than showing it (H-06/H-08).
// The editor opens documents and folders with the OS; these are refused on every platform…
const EXECUTABLE_EVERYWHERE = [
  ".app", ".exe", ".com", ".bat", ".cmd", ".command", ".desktop", ".lnk", ".msi", ".scr", ".url",
  ".appimage", ".run", ".jar", ".pkg", ".mpkg", ".dmg", ".tool", ".terminal", ".workflow", ".action",
  ".webloc", ".inetloc", ".fileloc", ".pif", ".hta", ".cpl", ".msc", ".msp", ".reg", ".appref-ms",
  ".application", ".gadget", ".scf", ".xbap",
];
// …and these where Windows runs them through its script host on a double click (documents elsewhere).
const EXECUTABLE_ON_WINDOWS = [".js", ".jse", ".vbs", ".vbe", ".wsf", ".wsh", ".ws", ".ps1", ".psm1"];

function assertOpenableWithOS(file, platform = process.platform) {
  const extension = path.extname(file.real).toLowerCase();
  const refused = EXECUTABLE_EVERYWHERE.includes(extension) ||
    (platform === "win32" && EXECUTABLE_ON_WINDOWS.includes(extension)) ||
    (file.info.isFile() && extension === "" && (file.info.mode & 0o111) !== 0);
  if (refused) throw new Error("Select a document or folder to open with the operating system.");
}

module.exports = { within, editorPath, contextDescriptor, clearEditorTraces, assertOpenableWithOS };
