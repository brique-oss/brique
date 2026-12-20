import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import vm from "node:vm";

// H-09: on pagehide the relay closes itself and tells the page. H-11: when the
// descriptor retries are spent, the page gets open-result false and asks again.

const plain = (value: unknown) => JSON.parse(JSON.stringify(value));
const relaySource = readFileSync(new URL("../hosts/browser/extension/content-relay.js", import.meta.url), "utf8");
const pageSource = readFileSync(new URL("../hosts/browser/extension/page-bridge.js", import.meta.url), "utf8");

function relay() {
  const listeners: Record<string, Array<(event: any) => void>> = {};
  const toNative: any[] = [];
  const toPage: any[] = [];
  let disconnected = 0;
  const port = { postMessage: (message: any) => toNative.push(message), disconnect() { disconnected += 1; }, onMessage: { addListener() {} }, onDisconnect: { addListener() {} } };
  const window: any = { postMessage: (message: any) => toPage.push(message.message) };
  const sandbox: any = {
    chrome: { runtime: { connect: () => port } }, window, location: { origin: "http://127.0.0.1:1" }, Date,
    addEventListener: (type: string, listener: (event: any) => void) => { (listeners[type] ??= []).push(listener); },
  };
  vm.runInNewContext(relaySource, sandbox);
  const fromPage = (message: any) => listeners.message.forEach((listener) => listener({ source: window, origin: "http://127.0.0.1:1", data: { marker: "brique.browser.page/1", direction: "page", message } }));
  const fire = (type: string) => listeners[type]?.forEach((listener) => listener({}));
  return { fromPage, fire, toNative, toPage, disconnected: () => disconnected };
}

test("pagehide closes the relay and tells the page before the port goes", () => {
  const r = relay();
  r.toPage.splice(0);
  r.fire("pagehide");
  assert.deepEqual(plain(r.toPage), [{ kind: "disconnected" }]);
  assert.equal(r.disconnected(), 1);
  r.fromPage({ kind: "open", uiName: "web", descriptorB64: "X" });
  assert.equal(r.toNative.length, 0, "a closed relay opens nothing");
});

function page() {
  const listeners: Record<string, Array<(event: any) => void>> = {};
  const toExtension: any[] = [];
  const timers: Array<() => void> = [];
  const window: any = { postMessage: (message: any) => toExtension.push(message.message) };
  const sandbox: any = {
    window, location: { origin: "http://127.0.0.1:1", href: "http://127.0.0.1:1/" },
    document: {
      documentElement: { dataset: { briqueUiName: "web" } },
      querySelector: (selector: string) => (selector.startsWith("link") ? { href: "/brique/descriptor" } : null),
    },
    setTimeout: (fn: () => void) => { timers.push(fn); return timers.length; },
    addEventListener: (type: string, listener: (event: any) => void) => { (listeners[type] ??= []).push(listener); },
    URL, TextDecoder, Uint8Array, atob, btoa,
  };
  sandbox.globalThis = sandbox;
  vm.runInNewContext(pageSource, sandbox);
  const fromExtension = (message: any) => listeners.message.forEach((listener) => listener({ source: window, origin: "http://127.0.0.1:1", data: { marker: "brique.browser.page/1", direction: "extension", message } }));
  return { bridge: sandbox.__SPARK_TRANSPORT_BRIDGE__, fromExtension, toExtension, timers };
}

const flush = () => new Promise((resolve) => setImmediate(resolve));

test("a page whose open failed on a late descriptor asks again, a bounded number of times", async () => {
  const p = page();
  p.bridge.open();
  p.fromExtension({ kind: "relay-ready" });
  await flush();
  const opens = () => p.toExtension.filter((message) => message.kind === "open").length;
  assert.equal(opens(), 1);

  for (let retry = 1; retry <= 2; retry++) {
    p.fromExtension({ kind: "open-result", ok: false, reason: "descriptor_late" });
    assert.equal(p.timers.length, retry);
    p.timers[retry - 1]();
    await flush();
    assert.equal(opens(), 1 + retry);
  }
  p.fromExtension({ kind: "open-result", ok: false, reason: "descriptor_late" });
  assert.equal(p.timers.length, 2, "no third retry");
});
