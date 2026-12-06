/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import { existsSync } from "node:fs";
import { readFile, realpath } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const repository = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const assets = existsSync(path.join(repository, "dist", "spark", "index.js")) ? "dist" : "lib";
const options = parseArgs(process.argv.slice(2));
const contextPath = path.resolve(options.context);
const instanceRoot = await realpath(path.dirname(contextPath));

const [{ resolveUI }, { buildContextUI }, { publishSparkWeb }] = await Promise.all([
  import(pathToModule(`${assets}/spark/ui/UIResolver.js`)),
  import(pathToModule(`${assets}/spark/ui/build/ContextUIBuilder.js`)),
  import(pathToModule(`${assets}/spark/hosts/web/WebPublisher.js`)),
]);
const plans = await discoverWebPlans(contextPath, "/root", options.webRoot !== undefined);
// The web root is the UI the visitor lands on. By default it is the instance root; an instance whose
// root UI is the editor (never published) names a child with --web-root, and every other publishable
// UI of the tree is published next to it, so one publication covers the whole instance.
let primary = plans[0];
let others = plans.slice(1);
if (options.webRoot !== undefined) {
  const chosen = plans.find((plan) => plan.uiRuntime.rootContextId === options.webRoot);
  if (!chosen) throw new Error(`--web-root ${options.webRoot} is not a context with a publishable web UI`);
  primary = chosen;
  others = plans.filter((plan) => plan !== chosen);
}
if (!primary || primary.ui.rootView.name === "BriqueEditorRoot") {
  throw new Error("Root context has no publishable web UI");
}
const publication = await publishSparkWeb({
  sparkRoot: repository,
  outputDirectory: path.resolve(options.output),
  plan: primary,
  additionalPlans: others,
});
process.stdout.write(`${JSON.stringify({
  directory: publication.directory,
  publication_id: publication.manifest.publication_id,
  files: publication.manifest.files.length,
  uis: publication.catalog.entries.length,
  interfaces: [primary, ...others].map((plan) => ({
    context_path: plan.uiRuntime.rootContextId,
    ui_name: plan.uiRuntime.uiName,
    inputs: plan.buildInputs ?? [],
  })),
}, null, 2)}\n`);

async function discoverWebPlans(rootContextPath, rootContextId, editorRootAllowed = false) {
  const result = [];
  await visit(rootContextPath, rootContextId, true);
  return result;

  async function visit(candidatePath, logicalPath, isRoot) {
    const canonicalPath = await realpath(candidatePath);
    const relative = path.relative(instanceRoot, canonicalPath);
    if (relative.startsWith("..") || path.isAbsolute(relative)) {
      throw new Error(`Context escapes instance root: ${candidatePath}`);
    }
    const context = JSON.parse(await readFile(canonicalPath, "utf8"));
    if (!context?.brique || typeof context.brique !== "object") {
      throw new Error(`Context has no brique object: ${canonicalPath}`);
    }
    const uiConfig = context.brique.ui_config;
    const publishable = uiConfig && uiConfig.root_view !== "BriqueEditorRoot" && uiConfig.adapter === "react";
    if (isRoot && uiConfig && !publishable && !(editorRootAllowed && uiConfig.root_view === "BriqueEditorRoot")) {
      throw new Error("Root context UI is internal or not compatible with the web publisher");
    }
    if (publishable) {
      const plan = await buildPlan(canonicalPath, logicalPath, context, uiConfig);
      if (isRoot) result.unshift(plan);
      else result.push(plan);
    } else if (isRoot && !editorRootAllowed) {
      throw new Error("Root context has no brique.ui_config");
    }
    const children = context.brique.children_list ?? [];
    if (!Array.isArray(children)) throw new Error(`children_list is not an array: ${logicalPath}`);
    const seen = new Set();
    for (const child of [...children].sort()) {
      if (!validChild(child) || seen.has(child)) throw new Error(`Invalid or duplicate child context: ${String(child)}`);
      seen.add(child);
      await visit(path.join(path.dirname(canonicalPath), child, "context.json"), `${logicalPath}/${child}`, false);
    }
  }
}

async function buildPlan(candidatePath, logicalPath, context, uiConfig) {
  const contextDir = path.dirname(candidatePath);
  const ui = await resolveUI(uiConfig, contextDir, repository);
  const built = await buildContextUI({
    contextPath: candidatePath,
    contextDir,
    rootViewName: ui.rootView.name,
    adapterName: ui.adapter.name,
    sparkRoot: repository,
    rootViewSourcePath: fileURLToPath(ui.rootView.path),
    instanceRootDir: instanceRoot,
  });
  const uiName = typeof uiConfig.name === "string" && uiConfig.name.trim() !== "" ? uiConfig.name.trim() : "main";
  return {
    contextPath: candidatePath,
    context,
    ui: { ...ui, rootView: { ...ui.rootView, path: built.rootViewBuiltUrl } },
    uiRuntime: { uiName, uiAddressPrefix: `@ui_${uiName}`, rootContextId: logicalPath, transportUrl: "" },
    uiTransportUrl: "",
    // The source files this UI was built from: the launcher records them to tell, later, which
    // interface of the instance changed since the publication.
    buildInputs: built.inputs ?? [],
  };
}

function validChild(value) {
  return typeof value === "string" && value !== "" && value !== "." && value !== ".." &&
    !value.includes("/") && !value.includes("\\") && !/[\x00\r\n]/u.test(value);
}

function pathToModule(relative) {
  return new URL(`../${relative}`, import.meta.url).href;
}

function parseArgs(args) {
  let context;
  let output;
  let webRoot;
  for (let index = 0; index < args.length; index++) {
    const value = args[index];
    if (value === "--context") context = args[++index];
    else if (value === "--output") output = args[++index];
    else if (value === "--web-root") webRoot = args[++index];
    else throw new Error(`Unknown argument: ${value}`);
  }
  if (!context || !output) throw new Error("Usage: publish-spark-web --context <context.json> --output <new-directory> [--web-root </root/child>]");
  if (webRoot !== undefined && !/^\/root(\/[A-Za-z0-9_.-]+)+$/u.test(webRoot)) throw new Error(`Invalid --web-root: ${webRoot}`);
  return { context, output, webRoot };
}
