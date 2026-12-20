/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync } from "node:fs";
import { cp, copyFile, mkdir, mkdtemp, readFile, readdir, rename, rm, writeFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";
import { DEPLOYMENT_PLATFORMS, deploymentRuntimeDirectory } from "./setup.mjs";
import { APP_NAME, iconIcns } from "./shortcut.mjs";
import { removeAbandonedStages } from "./abandoned-stages.mjs";

const repository = fileURLToPath(new URL("../", import.meta.url));
const desktop = path.join(repository, "launcher", "desktop");
const install = path.join(repository, "node_modules", "electron", "dist");
const platform = process.platform;
if (!["darwin", "win32", "linux"].includes(platform)) throw new Error(`Unsupported desktop platform: ${platform}`);
const { values } = parseArgs({ options: {
  output: { type: "string" },
  "app-output": { type: "string" },
  // A runtime package already built from this tree (npm run setup), copied instead of built again.
  runtime: { type: "string" },
  // Package the bin/ and dist/ already built from this tree.
  prebuilt: { type: "boolean" },
} });
const buildTime = new Date().toISOString().replace(/[-:.]/g, "");
const output = path.resolve(values.output || path.join(repository, "runtime", "desktop", `${platform}-${process.arch}-${buildTime}`));
const appOutput = values["app-output"] ? path.resolve(values["app-output"]) : null;
if (appOutput && platform !== "darwin") throw new Error("--app-output is supported only on macOS.");
if (appOutput && values.output) throw new Error("--app-output and --output cannot be used together.");
// Keep staging on the destination filesystem so the final application replacement is atomic.
const parent = path.dirname(appOutput || output);

const run = (binary, args, stdio = "inherit") => execFileSync(binary, args, { cwd: repository, stdio });
const desktopDistribution = { recursive: true, verbatimSymlinks: true };

async function copyTemplates(destination, fingerprint) {
  const relative = "templates/instance/";
  // The working tree as git sees it: tracked and new files, without ignored ones or those deleted but not yet committed.
  const list = (...args) => run("git", ["ls-files", "-z", ...args, "--", relative], ["ignore", "pipe", "inherit"])
    .toString("utf8").split("\0").filter(Boolean);
  const deleted = new Set(list("--deleted"));
  const files = [...list("--cached"), ...list("--others", "--exclude-standard")].filter((file) => !deleted.has(file)).sort();
  if (!files.includes(relative + "root/context.json")) throw new Error("The instance template is missing.");
  for (const file of files) {
    const target = path.join(destination, file);
    await mkdir(path.dirname(target), { recursive: true });
    await copyFile(path.join(repository, file), target);
    fingerprint.update(file + "\0");
    fingerprint.update(createHash("sha256").update(await readFile(target)).digest());
  }
}

function setPlist(file, key, value) {
  run("/usr/bin/plutil", ["-replace", key, "-string", value, file]);
}

await mkdir(parent, { recursive: true });
await removeAbandonedStages(parent, ".brique-desktop-");
const staging = await mkdtemp(path.join(parent, ".brique-desktop-"));
try {
  const distribution = path.join(staging, "distribution");
  await cp(install, distribution, desktopDistribution);
  const mac = platform === "darwin";
  const suffix = platform === "win32" ? ".exe" : "";
  const bundle = path.join(distribution, APP_NAME + ".app");
  const resources = mac ? path.join(bundle, "Contents", "Resources") : path.join(distribution, "resources");
  const application = path.join(resources, "app");
  const support = path.join(resources, "brique");
  const runtime = path.join(support, "runtime", "bundled");

  if (mac) {
    await rename(path.join(distribution, "Electron.app"), bundle);
  } else {
    await rename(path.join(distribution, `electron${suffix}`), path.join(distribution, `brique-launcher${suffix}`));
    if (platform === "win32") {
      await rename(path.join(distribution, "electron_wer.dll"), path.join(distribution, "brique-launcher_wer.dll"))
        .catch((error) => { if (error.code !== "ENOENT") throw error; });
    }
  }

  await mkdir(path.dirname(runtime), { recursive: true });
  if (values.runtime) {
    await cp(path.resolve(values.runtime), runtime, { recursive: true, errorOnExist: true, force: false });
    run(path.join(runtime, "bin", "brique-launcher" + suffix), ["runtime", "inspect", runtime, "--json"], ["ignore", "ignore", "inherit"]);
  } else {
    run(process.execPath, ["scripts/build-runtime.mjs", "--output", runtime, ...(values.prebuilt ? ["--prebuilt"] : [])]);
  }
  const manifest = JSON.parse(await readFile(path.join(runtime, "brique-runtime.json"), "utf8"));
  const goOS = platform === "win32" ? "windows" : platform;
  const goArch = process.arch === "x64" ? "amd64" : process.arch === "ia32" ? "386" : process.arch;
  if (manifest.platform.os !== goOS || manifest.platform.arch !== goArch) {
    throw new Error("The runtime and Electron distribution target different platforms.");
  }
  await writeFile(path.join(support, "runtime", "CURRENT"), "bundled\n");
  // The Linux runtimes a deployment carries to a server (npm run setup builds them), at the same relative place.
  const deploymentRuntimes = [];
  for (const target of DEPLOYMENT_PLATFORMS) {
    const source = deploymentRuntimeDirectory(repository, target);
    if (!existsSync(path.join(source, "brique-runtime.json"))) {
      console.warn(`No ${target} deployment runtime in ${source}: this application cannot deploy to ${target}.`);
      continue;
    }
    const destination = path.join(support, "runtime", target.replace("/", "-"));
    await cp(source, destination, { recursive: true, errorOnExist: true, force: false });
    // Verified like the local runtime (files and inventory), then refused unless built from the same sources.
    run(path.join(runtime, "bin", "brique-launcher" + suffix), ["runtime", "inspect", destination, "--json"], ["ignore", "ignore", "inherit"]);
    const carried = JSON.parse(await readFile(path.join(destination, "brique-runtime.json"), "utf8"));
    for (const field of ["vcs_revision", "vcs_modified", "engine_version"]) {
      if (carried.engine_build?.[field] !== manifest.engine_build?.[field]) {
        throw new Error(`The ${target} deployment runtime was not built from the same sources as this runtime (${field}: ${carried.engine_build?.[field]} against ${manifest.engine_build?.[field]}): run npm run setup.`);
      }
    }
    deploymentRuntimes.push(carried.runtime_id);
  }
  await mkdir(path.join(support, "bin"));
  for (const bin of ["brique-launcher", "brique-sec"]) {
    await copyFile(path.join(runtime, "bin", bin + suffix), path.join(support, "bin", bin + suffix));
  }
  const supportVersion = createHash("sha256").update(manifest.runtime_id);
  for (const id of deploymentRuntimes) supportVersion.update("\0" + id);
  await copyTemplates(support, supportVersion);
  // The template comes from the working tree, so that a local build carries the changes being made; say from what.
  const templateChanges = run("git", ["status", "--porcelain", "--", "templates/instance"], ["ignore", "pipe", "inherit"]).toString("utf8").trim();
  await writeFile(path.join(support, "template-provenance.json"), JSON.stringify({
    vcs_revision: run("git", ["rev-parse", "HEAD"], ["ignore", "pipe", "inherit"]).toString("utf8").trim(),
    vcs_modified: templateChanges !== "",
  }, null, 2) + "\n");
  await writeFile(path.join(support, "version"), supportVersion.digest("hex") + "\n");
  await rm(path.join(resources, "default_app.asar"), { force: true });
  await cp(desktop, application, desktopDistribution);
  const icon = await readFile(path.join(repository, "bin", "brique-launcher.png"));
  await writeFile(path.join(application, "icon.png"), icon);

  if (mac) {
    const plist = path.join(bundle, "Contents", "Info.plist");
    const macOS = path.join(bundle, "Contents", "MacOS");
    await rename(path.join(macOS, "Electron"), path.join(macOS, "Brique Launcher"));
    setPlist(plist, "CFBundleExecutable", "Brique Launcher");
    setPlist(plist, "CFBundleName", APP_NAME);
    setPlist(plist, "CFBundleDisplayName", APP_NAME);
    setPlist(plist, "CFBundleIdentifier", "io.brique.launcher.desktop");
    const frameworks = path.join(bundle, "Contents", "Frameworks");
    for (const helper of (await readdir(frameworks)).filter((name) => name.startsWith("Electron Helper") && name.endsWith(".app"))) {
      const file = path.join(frameworks, helper, "Contents", "Info.plist");
      const variant = helper.match(/\(([^)]+)\)/)?.[1]?.toLowerCase();
      setPlist(file, "CFBundleIdentifier", "io.brique.launcher.desktop.helper" + (variant ? "." + variant : ""));
    }
    await writeFile(path.join(resources, "brique.icns"), iconIcns(icon));
    setPlist(plist, "CFBundleIconFile", "brique.icns");
    run("/usr/bin/codesign", ["--force", "--deep", "--sign", "-", bundle]);
  }

  if (appOutput) {
    await mkdir(path.dirname(appOutput), { recursive: true });
    const previous = path.join(path.dirname(appOutput), `.${path.basename(appOutput)}.previous-${process.pid}`);
    await rm(previous, { recursive: true, force: true });
    let replaced = false;
    try {
      try {
        await rename(appOutput, previous);
        replaced = true;
      } catch (error) {
        if (error.code !== "ENOENT") throw error;
      }
      await rename(bundle, appOutput);
      await rm(previous, { recursive: true, force: true });
    } catch (error) {
      if (replaced && !existsSync(appOutput)) await rename(previous, appOutput);
      throw error;
    }
    console.log(`Brique Launcher: ${appOutput}`);
  } else {
    await rename(distribution, output);
    console.log(`Brique Launcher: ${mac ? path.join(output, APP_NAME + ".app") : path.join(output, `brique-launcher${suffix}`)}`);
  }
} finally { await rm(staging, { recursive: true, force: true }); }
