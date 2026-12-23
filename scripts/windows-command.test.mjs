/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import assert from "node:assert/strict";
import test from "node:test";
import { quoteWindowsArgument, spawnCommand } from "./windows-command.mjs";
import { startable } from "./setup.mjs";

test("outside Windows, and for an .exe, a command is started as it is", () => {
  assert.deepEqual(spawnCommand("/usr/bin/code", ["--install-extension", "/a b/x.vsix"], { platform: "darwin" }),
    { command: "/usr/bin/code", args: ["--install-extension", "/a b/x.vsix"], options: {} });
  assert.deepEqual(spawnCommand("C:\\Go\\bin\\go.exe", ["version"], { platform: "win32", env: {} }).options, {});
});

test("on Windows a .cmd goes through cmd.exe with every argument quoted, spaces and cmd characters included", () => {
  const started = spawnCommand("C:\\Program Files\\Microsoft VS Code\\bin\\code.cmd",
    ["--install-extension", "C:\\Users\\Jean Dupont\\brique & co\\x.vsix"], { platform: "win32", env: { ComSpec: "C:\\Windows\\system32\\cmd.exe" } });
  assert.equal(started.command, "C:\\Windows\\system32\\cmd.exe");
  assert.deepEqual(started.args.slice(0, 3), ["/d", "/s", "/c"]);
  assert.equal(started.options.windowsVerbatimArguments, true);
  const line = started.args[3];
  // The space of the program path and of the argument cannot split them; & is not a command separator.
  assert.match(line, /code\.cmd \^"--install-extension\^" /);
  assert.ok(line.includes('^"C:\\Users\\Jean^ Dupont\\brique^ ^&^ co\\x.vsix^"'), line);
});

test("an argument keeps its quotes and trailing backslashes for the program", () => {
  assert.equal(quoteWindowsArgument('say "hi"'), '^"say^ \\^"hi\\^"^"');
  assert.equal(quoteWindowsArgument("C:\\dir\\"), '^"C:\\dir\\\\^"');
});

test("setup never relies on shell: true: npm through node, code.cmd through quoted cmd.exe", () => {
  const npm = startable("npm", ["run", "build"], "win32");
  assert.match(npm.args[0], /npm-cli\.js$/);
  assert.deepEqual(npm.args.slice(1), ["run", "build"]);
  const schtasks = startable("schtasks", ["/TR", '"C:\\Users\\Jean Dupont\\bin\\brique-launcher.exe" serve'], "win32");
  assert.deepEqual(schtasks, { command: "schtasks", args: ["/TR", '"C:\\Users\\Jean Dupont\\bin\\brique-launcher.exe" serve'], options: {} });
  assert.deepEqual(startable("npm", ["ci"], "linux"), { command: "npm", args: ["ci"], options: {} });
});
