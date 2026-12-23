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

// One command after a clone: install the dependencies, build every binary (the launcher
// included, with its management page embedded) and the VS Code extension for this OS, install
// and print how to start the launcher. The setup is for a clone or a rebuild; day to day, only
// `npm run launcher` is needed. With --service the launcher is also installed as a login service
// (launchd, systemd user unit or scheduled task), so it is already running when the session opens.
//
//   node scripts/setup.mjs [--no-extension] [--no-runtime] [--no-shortcut] [--shortcut-only] [--service] [--no-open] [--dry-run] [--uninstall]
//
// --dry-run prints what would be done and the service definition, and changes nothing.

import { spawnSync } from "node:child_process";
import { npmCommand } from "./npm-command.mjs";
import { spawnCommand } from "./windows-command.mjs";
import { closeSync, existsSync, fsyncSync, mkdirSync, openSync, readFileSync, renameSync, rmSync, writeFileSync, writeSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { externalRuntimeArtifacts } from "./prune-vscode-dist.mjs";
import { APP_NAME, installShortcut, removeShortcut } from "./shortcut.mjs";
import { desktopInvocation } from "./start-launcher.mjs";

export const SERVICE_NAME = "brique-launcher";
export const MAC_LABEL = "io.brique.launcher";
export const WINDOWS_TASK = "BriqueLauncher";

export function launcherBinary(rootDir, platform = process.platform) {
  return path.join(rootDir, "bin", platform === "win32" ? "brique-launcher.exe" : "brique-launcher");
}

function xml(value) {
  return value.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}

// serviceDefinition describes how this OS starts the launcher supervisor at login: the file to
// write (if any) and the commands that install, restart and remove it. Pure: nothing is run.
export function serviceDefinition({ platform, binary, home, uid = 0 }) {
  if (platform === "darwin") {
    const file = path.join(home, "Library", "LaunchAgents", `${MAC_LABEL}.plist`);
    const log = path.join(home, "Library", "Logs", "brique-launcher.log");
    const content = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>${MAC_LABEL}</string>
  <key>ProgramArguments</key><array><string>${xml(binary)}</string><string>serve</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
  <key>StandardOutPath</key><string>${xml(log)}</string>
  <key>StandardErrorPath</key><string>${xml(log)}</string>
</dict>
</plist>
`;
    const domain = `gui/${uid}`;
    return {
      kind: "launchd",
      file,
      content,
      stop: [["launchctl", ["bootout", `${domain}/${MAC_LABEL}`]]],
      start: [["launchctl", ["bootstrap", domain, file]]],
      remove: [["launchctl", ["bootout", `${domain}/${MAC_LABEL}`]]],
    };
  }
  if (platform === "win32") {
    return {
      kind: "task-scheduler",
      file: null,
      content: `schtasks task ${WINDOWS_TASK}: "${binary}" serve, at logon`,
      stop: [["schtasks", ["/End", "/TN", WINDOWS_TASK]]],
      start: [
        ["schtasks", ["/Create", "/F", "/TN", WINDOWS_TASK, "/SC", "ONLOGON", "/TR", `"${binary}" serve`]],
        ["schtasks", ["/Run", "/TN", WINDOWS_TASK]],
      ],
      remove: [
        ["schtasks", ["/End", "/TN", WINDOWS_TASK]],
        ["schtasks", ["/Delete", "/F", "/TN", WINDOWS_TASK]],
      ],
    };
  }
  const file = path.join(home, ".config", "systemd", "user", `${SERVICE_NAME}.service`);
  const content = `[Unit]
Description=Brique launcher supervisor

[Service]
ExecStart="${binary}" serve
Restart=on-failure

[Install]
WantedBy=default.target
`;
  return {
    kind: "systemd-user",
    file,
    content,
    stop: [["systemctl", ["--user", "stop", SERVICE_NAME]]],
    start: [
      ["systemctl", ["--user", "daemon-reload"]],
      ["systemctl", ["--user", "enable", "--now", SERVICE_NAME]],
    ],
    remove: [
      ["systemctl", ["--user", "disable", "--now", SERVICE_NAME]],
    ],
  };
}

export const RUNTIME_DIRECTORY = "runtime";
export const RUNTIME_POINTER = "CURRENT";

// writeFileDurable replaces file with content so that it survives a crash (review L-09, decision C): written beside,
// flushed, renamed over it, then its folder flushed (Windows cannot flush a folder).
export function writeFileDurable(file, content, { fsync = fsyncSync } = {}) {
  const temporary = `${file}.new`;
  const fd = openSync(temporary, "w");
  try {
    writeSync(fd, content);
    fsync(fd);
  } finally {
    closeSync(fd);
  }
  renameSync(temporary, file);
  if (process.platform === "win32") return;
  const folder = openSync(path.dirname(file), "r");
  try {
    fsync(folder);
  } finally {
    closeSync(folder);
  }
}
// The platforms a deployment can target, and where the Linux runtime of each lives: runtime/linux-<arch>, next to the
// launcher's own runtime in the repository and in the installed application alike.
export const DEPLOYMENT_PLATFORMS = ["linux/amd64", "linux/arm64"];
export function deploymentRuntimeDirectory(rootDir, target) {
  return path.join(rootDir, RUNTIME_DIRECTORY, target.replace("/", "-"));
}

export function macApplicationPath(home = os.homedir()) {
  return path.join(home, "Applications", `${APP_NAME}.app`);
}

// runtimeName names a new runtime package directory after the build time: a package is never
// overwritten (build:runtime refuses an existing directory), and instances keep the one they use.
export function runtimeName(date = new Date()) {
  return date.toISOString().replace(/[-:]/g, "").replace(/\..*$/, "Z").toLowerCase();
}

export function runtimePaths(rootDir, name) {
  const parent = path.join(rootDir, RUNTIME_DIRECTORY);
  return { parent, directory: path.join(parent, name), pointer: path.join(parent, RUNTIME_POINTER) };
}

export function currentRuntime(rootDir) {
  const { parent, pointer } = runtimePaths(rootDir, "");
  try {
    const name = readFileSync(pointer, "utf8").trim();
    return /^[0-9a-z]+$/.test(name) ? path.join(parent, name) : null;
  } catch {
    return null;
  }
}

export function parseArgs(args) {
  const options = { extension: true, runtime: true, shortcut: true, shortcutOnly: false, service: false, open: true, dryRun: false, uninstall: false };
  for (const arg of args) {
    if (arg === "--no-extension") options.extension = false;
    else if (arg === "--service") options.service = true;
    else if (arg === "--no-shortcut") options.shortcut = false;
    else if (arg === "--no-runtime") options.runtime = false;
    else if (arg === "--shortcut-only") options.shortcutOnly = true;
    else if (arg === "--no-open") options.open = false;
    else if (arg === "--dry-run") options.dryRun = true;
    else if (arg === "--uninstall") options.uninstall = true;
    else throw new Error(`Unknown option: ${arg}`);
  }
  return options;
}

// How a command of this script is started: npm through node on Windows (npm.cmd needs cmd.exe), a .cmd or .bat
// through cmd.exe with its arguments quoted, everything else directly. Never `shell: true`, which cuts a path with
// a space in two on Windows.
export function startable(command, args, platform = process.platform) {
  if (command === "npm") {
    const npm = npmCommand(args, { platform });
    return { command: npm.command, args: npm.args, options: {} };
  }
  return spawnCommand(command, args, { platform });
}

function main() {
  const rootDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
  const options = parseArgs(process.argv.slice(2));
  const binary = launcherBinary(rootDir);
  const uid = typeof process.getuid === "function" ? process.getuid() : 0;
  const service = serviceDefinition({ platform: process.platform, binary, home: os.homedir(), uid });
  const macApplication = macApplicationPath();

  const run = (command, args, { allowFailure = false, cwd = rootDir } = {}) => {
    console.log(`$ ${command} ${args.join(" ")}`);
    if (options.dryRun) return 0;
    const started = startable(command, args);
    const result = spawnSync(started.command, started.args, { cwd, stdio: "inherit", ...started.options });
    if (result.status !== 0 && !allowFailure) {
      console.error(`Failed: ${command} ${args.join(" ")}`);
      process.exit(result.status ?? 1);
    }
    return result.status ?? 1;
  };

  if (options.uninstall) {
    console.log("Removing the double-clickable shortcut.");
    if (!options.dryRun) removeShortcut({ binary });
    console.log(`Removing the ${service.kind} service of the launcher.`);
    for (const [command, args] of service.remove) run(command, args, { allowFailure: true });
    if (service.file && !options.dryRun) rmSync(service.file, { force: true });
    console.log("Done. Registered instances and the launcher data are untouched.");
    return;
  }

  if (options.shortcutOnly) {
    if (process.platform === "darwin") {
      run("node", ["scripts/package-launcher.mjs", "--app-output", macApplication]);
      console.log("Application launcher:", macApplication + (options.dryRun ? " (dry run)" : ""));
    } else {
      console.log("Creating the shortcut:", options.dryRun ? "(dry run)" : installShortcut(desktopInvocation()));
    }
    return;
  }

  for (const tool of ["go", "node", "npm"]) {
    const started = startable(tool, ["--version"]);
    if (spawnSync(started.command, started.args, { stdio: "ignore", ...started.options }).error) {
      console.error(`${tool} is required.`);
      process.exit(1);
    }
  }

  if (!existsSync(path.join(rootDir, "node_modules"))) run("npm", ["ci"]);

  // One build for everything that follows: the binaries for this OS (the launcher included) and dist/.
  // The runtime package, the desktop application and the VS Code extension package this same build.
  run("npm", ["run", "clean"]);
  run("node", ["scripts/build-brique.mjs", "--release"]);
  run("npm", ["run", "build"]);

  // The runtime package: every binary and the web libraries in one verified directory. An instance that
  // serves a web page must run from such a package, so the launcher uses the current one by default.
  let runtimeDirectory = null;
  if (options.runtime) {
    const { parent, directory, pointer } = runtimePaths(rootDir, runtimeName());
    run("node", ["scripts/build-runtime.mjs", "--output", directory, "--prebuilt"]);
    if (!options.dryRun) {
      mkdirSync(parent, { recursive: true });
      // Written beside, flushed, then renamed: a reader never sees a half-written pointer, even after a crash.
      writeFileDurable(pointer, `${path.basename(directory)}\n`);
    }
    runtimeDirectory = directory;
    console.log(`Runtime package: ${directory}`);

    // The Linux runtimes a deployment carries to a server, cross-compiled from the same sources (engine/README.md,
    // "Deploy from Brique Launcher"). All are built first; only then is each previous one replaced, by renames, and
    // put back if a replacement fails: a failed build or swap leaves the previous runtimes as they were.
    const deployments = DEPLOYMENT_PLATFORMS.map((target) => {
      const final = deploymentRuntimeDirectory(rootDir, target);
      return { target, final, fresh: `${final}.new`, previous: `${final}.previous` };
    });
    for (const { target, fresh } of deployments) {
      if (!options.dryRun) rmSync(fresh, { recursive: true, force: true });
      run("node", ["scripts/build-runtime.mjs", "--output", fresh, "--prebuilt", "--target", target]);
    }
    if (!options.dryRun) {
      const swapped = [];
      try {
        for (const deployment of deployments) {
          rmSync(deployment.previous, { recursive: true, force: true });
          swapped.push(deployment); // from here on, a failure must put this one back too
          if (existsSync(deployment.final)) renameSync(deployment.final, deployment.previous);
          renameSync(deployment.fresh, deployment.final);
        }
      } catch (error) {
        for (const { final, previous } of swapped.reverse()) {
          if (!existsSync(previous)) continue; // nothing was moved aside for this one
          rmSync(final, { recursive: true, force: true });
          renameSync(previous, final);
        }
        throw error;
      }
      for (const { previous } of deployments) rmSync(previous, { recursive: true, force: true });
    }
    for (const { target, final } of deployments) console.log(`Deployment runtime (${target}): ${final}`);
  }

  if (options.shortcut) {
    if (process.platform === "darwin") {
      const source = runtimeDirectory ? ["--runtime", runtimeDirectory] : ["--prebuilt"];
      run("node", ["scripts/package-launcher.mjs", "--app-output", macApplication, ...source]);
      console.log("Double-clickable launcher:", macApplication + (options.dryRun ? " (dry run)" : ""));
    } else {
      console.log("Double-clickable launcher:", options.dryRun ? "(dry run)" : installShortcut(desktopInvocation()));
    }
  }

  // Last, as packaging the extension prunes from dist/ files the runtime needs; they are put back afterwards.
  if (options.extension) {
    const pruned = options.dryRun ? [] : externalRuntimeArtifacts
      .map((file) => path.join(rootDir, file)).filter((file) => existsSync(file))
      .map((file) => [file, readFileSync(file)]);
    const packaged = run("npm", ["run", "vscode:package:prebuilt"], { allowFailure: true });
    for (const [file, content] of pruned) writeFileSync(file, content);
    if (packaged !== 0) {
      console.error("Failed: npm run vscode:package:prebuilt");
      process.exit(packaged);
    }
    if (run("npm", ["run", "vscode:install"], { allowFailure: true }) !== 0) {
      console.warn("The VS Code extension could not be installed (is the 'code' command available?). Continuing.");
    }
  }

  if (options.service) {
    console.log(`Installing the launcher service (${service.kind}).`);
    if (service.file) {
      console.log(`  ${service.file}`);
      if (options.dryRun) console.log(service.content);
      else {
        mkdirSync(path.dirname(service.file), { recursive: true });
        if (process.platform === "darwin") mkdirSync(path.join(os.homedir(), "Library", "Logs"), { recursive: true });
        writeFileSync(service.file, service.content);
      }
    }
    for (const [command, args] of service.stop) run(command, args, { allowFailure: true });
    for (const [command, args] of service.start) {
      if (run(command, args, { allowFailure: true }) !== 0) {
      console.warn("The service could not be started. The desktop app starts the supervisor when needed.");
      }
    }
  }

  // A launcher that is already running keeps serving the page and the code it was built with.
  // Replace it by the new one, unless it manages running engines (stopping it would stop them).
  if (run(binary, ["shutdown", "--if-idle"], { allowFailure: true }) !== 0) {
    console.warn("\nThe current supervisor is still serving its previous interface.\n" +
      "Stop its managed instances, then restart the supervisor to load the new version.");
  }

  if (options.open && process.platform === "darwin" && options.shortcut) run("/usr/bin/open", [macApplication]);
  else if (options.open) run("node", ["scripts/start-launcher.mjs", "--detach"]);
  else run(binary, ["ui", "--no-open"]);
  if (process.platform === "darwin" && options.shortcut) {
    console.log(`Next times, open "${macApplication}".`);
  } else {
    console.log("Next times, double-click the \"Brique Launcher\" shortcut (or run: npm run launcher).");
  }
  if (!options.service) console.log("To have it start at login: npm run setup -- --service");
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) main();
