/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import path from "node:path";

// On Windows `npm` is npm.cmd, a batch file that spawn cannot start without a shell (ENOENT, or EINVAL since the
// batch-file hardening). Run npm's JavaScript entry point with the current Node instead: the one npm itself names
// in npm_execpath when the script runs under `npm run`, else the npm bundled next to node.exe. Elsewhere `npm` is
// started from PATH as usual.
export function npmCommand(args, { platform = process.platform, env = process.env, execPath = process.execPath } = {}) {
  if (platform !== "win32") return { command: "npm", args };
  const execpath = env.npm_execpath;
  const cli = execpath && /\.c?js$/i.test(execpath)
    ? execpath
    : path.win32.join(path.win32.dirname(execPath), "node_modules", "npm", "bin", "npm-cli.js");
  return { command: execPath, args: [cli, ...args] };
}
