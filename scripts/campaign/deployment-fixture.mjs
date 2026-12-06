/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import { spawnSync } from "node:child_process";
import { cp, mkdir, readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const repository = fileURLToPath(new URL("../../", import.meta.url));
const sdk = path.join(repository, "templates/instance/wrapper");
const imageRoot = "/opt/brique/wrappers";
export const matterID = "m_qualification";
export const matterBytes = 2 << 20;
export const fixtureMessage = "qualification";
export const expectedEcho = `${fixtureMessage} via Python`;
export const qualificationContext = "/root/qualification";

const wrappers = [
  { name: "q_go", mode: "compiled", capacity: "go.echo", command: [`${imageRoot}/q_go`] },
  { name: "q_python", mode: "interpreted", capacity: "python.echo",
    command: [`${imageRoot}/python.sh`, `${imageRoot}/python/main.py`] },
];

export async function writeQualificationWorkload(root, descriptor) {
  const childName = "qualification";
  const child = path.join(root, childName);
  await mkdir(child, { recursive: true });
  descriptor.brique.children_list.push(childName);
  await json(path.join(root, "context.json"), descriptor);

  const communication = {};
  const execution = {};
  communication.wrapper_boundary = wrappers.map(({ name }) => name);
  communication.interfaces = wrappers.map(({ name }) => ({
    name, type: "wrapper", driver: "ws",
    config: { ingress_enabled: true, egress_enabled: true, path: `/wrapper/${name}` },
  }));
  execution.wrappers = wrappers.map(({ name, mode }) => ({
    wrapper_name: name, mode, ready_timeout_ms: 10000, stop_timeout_ms: 2000,
    ...(mode === "compiled" ? { build: {
      shell: false, timeout_ms: 90000, artifact: "q_go", artifact_kind: "file",
      cmd: ["go", "build", "-mod=readonly", "-trimpath", "-o", "../../build/q_go/q_go", "."],
    } } : {}),
    run: { shell: false, cmd: mode === "compiled" ? ["./q_go"] : ["python3", "-B", "-S", "main.py"],
      env: { BRIQUE_WRAPPER_NAME: name }, log: { enabled: true } },
  }));
  await json(path.join(child, "context.json"), {
    objective: { name: childName, description: "Go and Python qualification capacities" },
    functional: { role: "Qualification workload" }, subjective: {},
    brique: { ctx_name: childName, ctx_ext_name: childName, ctx_version: "1", engine_version: "0.0.1",
      children_list: [], engine_config: { communication, execution, reflexive: {}, trace: descriptor.brique.engine_config.trace } },
  });

  const go = path.join(child, "code/q_go");
  await mkdir(go, { recursive: true });
  for (const name of ["main.go", "bindings.go", "go.sum"]) {
    await cp(path.join(sdk, "go/code", name), path.join(go, name));
  }
  const goModule = await readFile(path.join(sdk, "go/code/go.mod"), "utf8");
  await writeFile(path.join(go, "go.mod"), goModule.replace("=> ../../../wrapper/go/lib", "=> ../../../../wrapper/go/lib"));
  await cp(path.join(sdk, "go/lib"), path.resolve(root, "../wrapper/go/lib"), { recursive: true });

  const python = path.join(child, "code/q_python");
  await mkdir(python, { recursive: true });
  await cp(path.join(sdk, "python/lib/wrapper"), path.join(python, "wrapper"), {
    recursive: true, filter: (file) => !/(?:^|\/)__pycache__(?:\/|$)|\.pyc$/u.test(file),
  });
  await writeFile(path.join(python, "main.py"), [
    "import asyncio",
    "from wrapper.runtime import WrapperRuntime",
    "raise SystemExit(asyncio.run(WrapperRuntime().run()))",
    "",
  ].join("\n"));
  await writeFile(path.join(python, "bindings.py"), [
    "def echo(params):",
    '    return {"echo": params["message"] + " via Python"}',
    "",
    "def build_bindings(_):",
    '    return {"capacities": {("", "python.echo"): echo}}',
    "",
  ].join("\n"));

  const capacityDir = path.join(child, "capacity");
  await mkdir(capacityDir, { recursive: true });
  const saveCapacity = (name, kind, runtime, resolution) => json(path.join(capacityDir, `${name}.json`), {
    brique: { cap_name: name, kind, wrapper: runtime, lang: kind === "dsl" ? "brique_dsl" : "" },
    objective: { name, description: "Deterministic deployment qualification workload" },
    functional: { "#root": {
      role: "Transform a test message",
      inputs: { params: { message: { type: "string" } } },
      outputs: { payload: { echo: { type: "string" } } },
      transformation_contract: { morphing: "The test message becomes an echo annotated by the fixture." },
      ...(resolution ? { resolution } : {}),
    } },
    subjective: {},
  });
  for (const { name, capacity, mode } of wrappers) await saveCapacity(capacity, mode, name);
  await saveCapacity("qualification.compose", "dsl", "", { ">sequence": { items: [
    { invoke: { "@capacity": `${qualificationContext}/go.echo`, as: "go", with: { message: "$input.message" } } },
    { invoke: { "@capacity": `${qualificationContext}/python.echo`, as: "python", with: { message: "$go.payload.echo" } } },
    { output: { echo: "$python.payload.echo" } },
  ] } });

  const matter = path.join(root, "matter");
  await mkdir(matter, { recursive: true });
  await json(path.join(matter, `${matterID}.matter.json`), {
    brique: { kind: "matter", revision: 1, substance_mode: "brique", wrapper_name: "" },
    objective: { name: matterID, description: "Deterministic 2 MiB transfer" },
    functional: { format: "text" }, subjective: {},
  });
  await writeFile(path.join(matter, `${matterID}.text`), Buffer.alloc(matterBytes, "Q"));
}

async function prepare(output, platform, runtime) {
  if (!/^linux\/(arm64|amd64)$/u.test(platform)) throw new Error("expected linux/amd64 or linux/arm64");
  await mkdir(output, { mode: 0o700 });
  const root = path.join(output, "instance/root");
  await mkdir(root, { recursive: true });
  await writeQualificationWorkload(root, {
    objective: { name: "root", description: "Docker deployment qualification" },
    functional: { role: "Qualification fixture" }, subjective: {},
    brique: {
      ctx_ext_name: "root", ctx_name: "root", ctx_type: "root", ctx_version: "1",
      type: "local", engine_version: "0.0.1", children_list: [],
      ui_config: { name: "main", root_view: "RootView", adapter: "react" },
      engine_config: {
        communication: { websocket_listener: { addr: "127.0.0.1:1" } },
        execution: {}, reflexive: {}, trace: {},
      },
    },
  });

  const view = path.join(repository, "scripts/campaign/fixtures/qualification-view.tsx");
  await cp(view, path.join(root, "RootView.tsx"));
  const generation = run(process.execPath, ["--experimental-strip-types", "--loader",
    "./spark/test/ts-resolve-loader.mjs", "./spark/test/publish-browser-e2e.ts",
    view, path.join(root, "context.json"), path.join(output, "publication"), repository]).trim();

  const artifacts = path.join(output, "wrapper-artifacts");
  await mkdir(artifacts);
  run("go", ["build", "-mod=readonly", "-trimpath", "-o", path.join(artifacts, "q_go"), "."], {
    cwd: path.join(root, "qualification/code/q_go"),
    env: { ...process.env, GOOS: "linux", GOARCH: platform.split("/")[1], CGO_ENABLED: "0" },
  });
  await cp(path.join(root, "qualification/code/q_python"), path.join(artifacts, "python"), { recursive: true });
  await writeFile(path.join(artifacts, "python.sh"), '#!/bin/sh\nexec /usr/local/bin/python3 -B -S "$@"\n', { mode: 0o755 });

  const plan = path.join(output, "wrapper-plan.json");
  await json(plan, { format: "brique.deployment.wrappers", version: "1", platform,
    wrappers: wrappers.map(({ name, mode, command, capacity }) => ({
      name, mode, context: qualificationContext, command, bindings: [{ context: qualificationContext, capacity }],
    })) });
  const manifestDir = path.join(output, "wrapper-manifest");
  await mkdir(manifestDir);
  const launcher = path.join(runtime, "bin/brique-launcher");
  const manifest = run(launcher, ["deployment", "seal-wrappers", root, plan, artifacts]);
  await writeFile(path.join(manifestDir, "wrappers.json"), manifest);
  console.log(JSON.stringify({ platform, publication: generation, directory: output }));
}

function json(file, value) {
  return writeFile(file, `${JSON.stringify(value, null, 2)}\n`);
}

function run(command, args, options = {}) {
  const result = spawnSync(command, args, { cwd: repository, encoding: "utf8", ...options });
  if (result.status !== 0) throw new Error(result.error?.message || result.stderr || result.stdout);
  return result.stdout;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [output, platform, runtime, ...extra] = process.argv.slice(2);
  if (!output || !platform || !runtime || extra.length) {
    throw new Error("usage: deployment-fixture.mjs <new-directory> <linux/amd64|linux/arm64> <native-runtime-package>");
  }
  await prepare(path.resolve(output), platform, path.resolve(runtime));
}
