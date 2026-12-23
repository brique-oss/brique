/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// ui_config.frame_origins: the exact https origins one UI may show in a frame (a video player, a map).
// Every host lets those origins in, and only them; an invalid list refuses the UI rather than widening it.

import assert from "node:assert/strict";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { createRequire } from "node:module";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { pathToFileURL } from "node:url";

import { frameOrigins, frameSourceDirective, MAX_FRAME_ORIGINS } from "../core/frameOrigins.js";
import type { SparkProjectionPlan } from "../core/types.js";
import { createRendererPayload } from "../hosts/rendererPayload.js";
import { buildWebviewHtml } from "../hosts/vscode/VsCodeHostRunner.js";
import { publishSparkWeb } from "../hosts/web/WebPublisher.js";

const repository = path.resolve(import.meta.dirname, "..", "..");
const youtube = "https://www.youtube-nocookie.com";

test("a frame origin list keeps exact https origins and refuses anything wider", () => {
  assert.deepEqual(frameOrigins(undefined), []);
  assert.deepEqual(frameOrigins([youtube, "https://maps.example.org:8443"]), [youtube, "https://maps.example.org:8443"]);
  for (const wrong of [
    "http://www.youtube.com", "https://*.youtube.com", "https://www.youtube.com/embed", "https://WWW.youtube.com",
    "https://www.youtube.com:99999", "https://www.youtube.com/", "*", "'self'", "https://a.com https://b.com", "",
  ]) {
    assert.throws(() => frameOrigins([wrong]), undefined, wrong);
  }
  assert.throws(() => frameOrigins([youtube, youtube]));
  assert.throws(() => frameOrigins(youtube));
  assert.throws(() => frameOrigins(Array.from({ length: MAX_FRAME_ORIGINS + 1 }, (_, i) => `https://s${i}.example.org`)));
  assert.equal(frameSourceDirective([]), "");
  assert.equal(frameSourceDirective([youtube]), `; frame-src ${youtube}`);
});

function hostInput(frames: unknown) {
  return {
    contextPath: "/abs/path/context.json",
    context: { brique: { ctx_type: "root", children_list: [], ui_config: { root_view: "EditorRoot", adapter: "react", host: "vscode", name: "ui", frame_origins: frames } } },
    ui: {
      adapter: { name: "react", renderer: { entrypoint: "file:///abs/path/runner.ts", importMap: {} } },
      host: "vscode",
      rootView: { name: "EditorRoot", path: "/abs/path/EditorRoot.tsx" },
    },
    uiTransportUrl: "ws://localhost:9000/ws",
    uiRuntime: { uiName: "ui", uiAddressPrefix: "@ui_ui", rootContextId: "/test", transportUrl: "ws://localhost:9000/ws" },
  };
}

test("the renderer payload carries the declared frame origins and refuses an invalid list", () => {
  assert.deepEqual(createRendererPayload(hostInput([youtube]) as never, (value) => value).frameOrigins, [youtube]);
  assert.deepEqual(createRendererPayload(hostInput(undefined) as never, (value) => value).frameOrigins, []);
  assert.throws(() => createRendererPayload(hostInput(["https://*.example.org"]) as never, (value) => value));
});

function webviewHtml(frames: unknown): string {
  const deps = {
    sparkRoot: "/abs/path",
    createUri: (fsPath: string) => ({ fsPath, toString: () => fsPath }),
    createWebviewPanel: (() => { throw new Error("not used"); }) as never,
  };
  const panel = {
    webview: { html: "", asWebviewUri: (uri: { fsPath: string }) => ({ toString: () => `webview:${uri.fsPath}` }) },
    onDidDispose: () => ({ dispose() {} }),
    dispose() {},
  };
  return buildWebviewHtml(hostInput(frames) as never, panel, deps);
}

test("the VS Code webview frames only the declared origins", () => {
  assert.match(webviewHtml([youtube]), new RegExp(`connect-src 'none'; frame-src ${youtube.replace(/[.]/g, "\\.")};`));
  assert.doesNotMatch(webviewHtml(undefined), /frame-src/);
});

test("the Electron window frames only the declared origins, which may only go full screen", () => {
  const { frameOriginsOf, permissionAllowed } = createRequire(import.meta.url)("../hosts/electron/window.cjs");
  assert.deepEqual(frameOriginsOf({ frameOrigins: [youtube, "https://*.evil.org", 3] }), [youtube]);
  assert.deepEqual(frameOriginsOf({}), []);
  const frames = [youtube];
  assert.equal(permissionAllowed("fullscreen", false, `${youtube}/embed/abc`, frames), true);
  assert.equal(permissionAllowed("fullscreen", false, "https://www.youtube.com/embed/abc", frames), false);
  assert.equal(permissionAllowed("media", false, `${youtube}/embed/abc`, frames), false);
  assert.equal(permissionAllowed("clipboard-sanitized-write", false, `${youtube}/embed/abc`, frames), false);
  assert.equal(permissionAllowed("fullscreen", false, "not a url", frames), false);
  assert.equal(permissionAllowed("clipboard-sanitized-write", true, "brique://app/", frames), true);
  assert.equal(permissionAllowed("fullscreen", true, "brique://app/", frames), false);
});

test("a web publication bootstrap carries the declared frame origins", async () => {
  const temporary = await mkdtemp(path.join(os.tmpdir(), "spark-frame-origins-"));
  try {
    const source = path.join(temporary, "RootView.tsx");
    await writeFile(source, `export function RootView() { return null; }\n`);
    const plan = (frames: unknown): SparkProjectionPlan => ({
      contextPath: path.join(temporary, "root", "context.json"),
      context: { brique: { ctx_type: "root", children_list: [], ui_config: { frame_origins: frames } } } as never,
      ui: {
        rootView: { name: "RootView", path: pathToFileURL(source).href },
        adapter: { name: "react", module: {}, renderer: { entrypoint: pathToFileURL(source).href, styleUrls: [] } },
        host: "web",
      },
      uiRuntime: { uiName: "main", uiAddressPrefix: "@ui_main", rootContextId: "/root", transportUrl: "ws://127.0.0.1:1/ws" },
      uiTransportUrl: "ws://127.0.0.1:1/ws",
    });
    const framed = await publishSparkWeb({ plan: plan([youtube]), sparkRoot: repository, outputDirectory: path.join(temporary, "framed") });
    assert.deepEqual(JSON.parse(await readFile(path.join(framed.directory, "bootstrap.json"), "utf8")).frameOrigins, [youtube]);
    const plain = await publishSparkWeb({ plan: plan(undefined), sparkRoot: repository, outputDirectory: path.join(temporary, "plain") });
    assert.equal("frameOrigins" in JSON.parse(await readFile(path.join(plain.directory, "bootstrap.json"), "utf8")), false);
    await assert.rejects(publishSparkWeb({ plan: plan(["http://www.youtube.com"]), sparkRoot: repository, outputDirectory: path.join(temporary, "wrong") }));
  } finally {
    await rm(temporary, { recursive: true, force: true });
  }
});
