/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import assert from "node:assert/strict";
import test from "node:test";
import { installReplacedNotice, REPLACED_NOTICE_TEXT } from "../hosts/replacedNotice.js";

// Decision A (H-10): a replaced Spark view says so and offers to take the route back.

type FakeElement = {
  tag: string; attrs: Record<string, string>; style: { cssText: string }; textContent: string; type?: string;
  children: FakeElement[]; listeners: Record<string, () => void>; removed: boolean;
  setAttribute(name: string, value: string): void; appendChild(child: FakeElement): void;
  addEventListener(name: string, fn: () => void): void; remove(): void;
};

function fakeDocument() {
  const make = (tag: string): FakeElement => ({
    tag, attrs: {}, style: { cssText: "" }, textContent: "", children: [], listeners: {}, removed: false,
    setAttribute(name, value) { this.attrs[name] = value; },
    appendChild(child) { this.children.push(child); },
    addEventListener(name, fn) { this.listeners[name] = fn; },
    remove() { this.removed = true; },
  });
  const body = make("body");
  return { body, createElement: make } as unknown as Document & { body: FakeElement };
}

function fakePulse() {
  let listener: (state: string) => void = () => {};
  const pulse = {
    reconnects: 0,
    subscribeToConnectionState(callback: (state: never) => void) { listener = callback as never; return () => {}; },
    reconnect() { pulse.reconnects += 1; },
    emit(state: string) { listener(state); },
  };
  return pulse;
}

test("a replaced view shows the notice, and its button takes the route back", () => {
  const doc = fakeDocument();
  const pulse = fakePulse();
  installReplacedNotice(pulse, doc, "Dashboard");
  pulse.emit("connected");
  assert.equal(doc.body.children.length, 0);

  pulse.emit("replaced");
  const banner = doc.body.children[0];
  assert.match(banner.textContent, new RegExp(REPLACED_NOTICE_TEXT.slice(0, 30)));
  banner.children[0].listeners.click();
  assert.equal(pulse.reconnects, 1);

  pulse.emit("connected");
  assert.equal(banner.removed, true);
});

test("the editor keeps its own banner", () => {
  const doc = fakeDocument();
  const pulse = fakePulse();
  installReplacedNotice(pulse, doc, "BriqueEditorRoot");
  pulse.emit("replaced");
  assert.equal(doc.body.children.length, 0);
});
