/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// Cmd+Enter in Inspect writes the meaning of an element: only the changes made to that element's own
// meaning, and only once the windows show that element.
import assert from "node:assert/strict";
import test from "node:test";

import { canWriteMeaning, meaningPatches } from "./inspectMeaning.ts";
import type { SemanticWindowConfig } from "../Projection/Semantic/contracts.ts";

const window = (id: string, path: string[], valueLevel = true): SemanticWindowConfig => ({
  id, path, pos: { x: 0, y: 0 }, size: { width: 1, height: 1 }, valueLevel, defaultKeys: [], defaultCombinator: "OR",
});

test("only what changed from the element's meaning is written", () => {
  const windows = [window("w1", ["domain", "area"]), window("w2", ["status", "level"])];
  const base = { w1: { selectedKeys: ["billing", "sales"], combinator: "OR" as const }, w2: { selectedKeys: ["draft"], combinator: "OR" as const } };
  const now = { w1: { selectedKeys: ["billing", "support"], combinator: "OR" as const }, w2: { selectedKeys: ["draft"], combinator: "OR" as const } };
  assert.deepEqual(meaningPatches(windows, now, base), [
    { path: ["domain", "area"], valueLevel: true, add: ["support"], remove: ["sales"] },
  ]);
  assert.deepEqual(meaningPatches(windows, base, base), []);
});

test("windows that are not value windows, or too shallow, write nothing", () => {
  const selections = { w1: { selectedKeys: ["x"], combinator: "OR" as const }, w2: { selectedKeys: ["y"], combinator: "OR" as const } };
  assert.deepEqual(meaningPatches([window("w1", ["domain", "area"], false), window("w2", ["domain"])], selections, {}), []);
});

const elementA = { context: "/root/a", elementKind: "matter", elementName: "a" };
const elementB = { context: "/root/b", elementKind: "matter", elementName: "b" };

test("the meaning is written only to the element whose meaning the windows show", () => {
  assert.ok(canWriteMeaning({ target: elementA, seeded: elementA, writing: false, semanticShown: true }));
  // B was selected while the windows still show A (B loading, or its read failed): writing would give A's
  // meaning to B.
  assert.ok(!canWriteMeaning({ target: elementB, seeded: elementA, writing: false, semanticShown: true }));
  assert.ok(!canWriteMeaning({ target: elementB, seeded: undefined, writing: false, semanticShown: true }));
  // The same element selected again is another target until its meaning is read again.
  assert.ok(!canWriteMeaning({ target: { ...elementA }, seeded: elementA, writing: false, semanticShown: true }));
});

test("no meaning is written while another write is under way, outside the Semantic projection, or to a native capacity", () => {
  assert.ok(!canWriteMeaning({ target: elementA, seeded: elementA, writing: true, semanticShown: true }));
  assert.ok(!canWriteMeaning({ target: elementA, seeded: elementA, writing: false, semanticShown: false }));
  const native = { context: "/root", elementKind: "capacity", elementName: "read", capacitySource: "native" as const };
  assert.ok(!canWriteMeaning({ target: native, seeded: native, writing: false, semanticShown: true }));
  assert.ok(!canWriteMeaning({ target: undefined, seeded: undefined, writing: false, semanticShown: true }));
});
