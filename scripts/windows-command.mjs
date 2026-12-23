/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// Windows starts an .exe directly, but a .cmd or .bat (code.cmd, a node_modules/.bin shim) only through cmd.exe.
// `shell: true` joins the arguments with spaces without quoting them: a path with a space (C:\Program Files\…,
// C:\Users\Jean Dupont\…) is cut in two, and & | ^ % in an argument are read by cmd. spawnCommand quotes every
// argument for the program (backslashes and quotes) and then for cmd.exe (^ before its special characters), as
// cross-spawn does, and passes the line verbatim. Elsewhere, and for an .exe, the command is started as it is.
const CMD_SPECIAL = /([()\][%!^"`<>&|;, *?])/g;

export function quoteWindowsArgument(argument) {
  let quoted = `"${String(argument).replace(/(\\*)"/g, '$1$1\\"').replace(/(\\*)$/, "$1$1")}"`;
  return quoted.replace(CMD_SPECIAL, "^$1");
}

export function spawnCommand(command, args, { platform = process.platform, env = process.env } = {}) {
  if (platform !== "win32" || !/\.(cmd|bat)$/i.test(command)) return { command, args, options: {} };
  const line = [command.replace(CMD_SPECIAL, "^$1"), ...args.map(quoteWindowsArgument)].join(" ");
  return {
    command: env.ComSpec || env.COMSPEC || "cmd.exe",
    args: ["/d", "/s", "/c", `"${line}"`],
    options: { windowsVerbatimArguments: true },
  };
}
