/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import assert from "node:assert/strict";
import fs from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import { createRequire } from "node:module";
import { pathToFileURL } from "node:url";
import test from "node:test";

import { clearTraceSegments } from "../traceFiles.js";
import { buildContextUI } from "../ui/build/ContextUIBuilder.js";

const { clearEditorTraces, editorPath, contextDescriptor } = createRequire(import.meta.url)("../hosts/electron/editorPaths.cjs");

async function fixture(t: { after: (callback: () => Promise<void>) => void }) {
  const work = await fs.realpath(await fs.mkdtemp(path.join(os.tmpdir(), "spark-electron-test-")));
  t.after(() => fs.rm(work, { recursive: true, force: true }));
  const root = path.join(work, "root");
  const child = path.join(root, "agentic");
  await fs.mkdir(path.join(child, "trace"), { recursive: true });
  await fs.writeFile(path.join(root, "context.json"), JSON.stringify({ brique: { children_list: ["agentic"] } }));
  await fs.writeFile(path.join(child, "context.json"), JSON.stringify({ brique: { children_list: [] } }));
  return { work, root, child };
}

test("Electron permits declared Contexts and in-instance files", async (t) => {
  const { work, root, child } = await fixture(t);
  const local = path.join(child, "example.txt");
  const outside = path.join(work, "outside.txt");
  await fs.writeFile(local, "inside");
  await fs.writeFile(outside, "outside");
  assert.equal((await editorPath(root, local)).real, local);
  await assert.rejects(editorPath(root, outside), /inside the opened Brique instance/);
  const undeclared = path.join(root, "undeclared");
  await fs.mkdir(undeclared);
  await fs.writeFile(path.join(undeclared, "context.json"), JSON.stringify({ brique: {} }));
  assert.equal(await contextDescriptor(root, path.join(child, "context.json")), path.join(child, "context.json"));
  await assert.rejects(contextDescriptor(root, path.join(undeclared, "context.json")), /declared Context tree/);
});

test("Electron clears only regular trace segments without deleting or following links", async (t) => {
  const { work, root, child } = await fixture(t);
  const trace = path.join(child, "trace");
  const preserve = path.join(trace, "preserve.txt");
  const segment = path.join(trace, "trace-20260101.jsonl");
  const outside = path.join(work, "outside.jsonl");
  await fs.writeFile(preserve, "preserve");
  await fs.writeFile(segment, "event\n");
  await fs.writeFile(outside, "outside\n");
  await fs.link(outside, path.join(trace, "linked.jsonl"));
  await assert.rejects(clearEditorTraces(root, { contextDirs: [work, child] }, clearTraceSegments));
  assert.equal(await fs.readFile(segment, "utf8"), "event\n");
  await assert.rejects(clearEditorTraces(root, { contextDirs: [child] }, clearTraceSegments), /regular trace segments/);
  assert.equal(await fs.readFile(outside, "utf8"), "outside\n");
  await fs.unlink(path.join(trace, "linked.jsonl"));
  await fs.symlink(outside, path.join(trace, "symlink.jsonl")).catch((error) => {
    if (process.platform !== "win32" || error.code !== "EPERM") throw error;
  });
  const result = await clearEditorTraces(root, { contextDirs: [root], recursive: true }, clearTraceSegments);
  assert.deepEqual(result, { contextDirs: [root, child], deletedCount: 1 });
  assert.equal((await fs.stat(segment)).size, 0);
  assert.equal(await fs.readFile(outside, "utf8"), "outside\n");
  assert.equal(await fs.readFile(preserve, "utf8"), "preserve");
});

test("building a Context UI in the standalone editor confines source imports", async (t) => {
  const { work, root, child } = await fixture(t);
  await fs.writeFile(path.join(work, "outside.json"), '{"test":1}\n');
  await fs.writeFile(path.join(root, "shared.json"), '{"test":2}\n');
  const source = path.join(child, "projection.tsx");
  await fs.writeFile(source, 'import data from "../shared.json"; export default () => data.test;');
  const options = {
    contextPath: path.join(child, "context.json"), contextDir: child, rootViewName: "projection",
    adapterName: "react", sparkRoot: process.cwd(), rootViewSourcePath: source,
    instanceRootDir: root, confineSources: true,
  };
  const build = await buildContextUI(options);
  assert.equal(build.rootViewBuiltUrl, pathToFileURL(path.join(child, ".spark/dist/ui/projection.js")).href);
  await fs.writeFile(source, 'import data from "../../outside.json"; export default () => data.test;');
  await assert.rejects(buildContextUI(options), /outside its instance and Spark dependencies/);
});
