/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// In Edit, the Default button of a window decides what a click on a value does.
import assert from "node:assert/strict";
import test from "node:test";

import { editValueClick, selectionClick } from "./editValueClick.ts";

test("with Default on, a click adds or removes a default value", () => {
  assert.deepEqual(editValueClick(true, "billing", ["sales"], new Set()).defaults, ["sales", "billing"]);
  assert.deepEqual(editValueClick(true, "sales", ["sales", "billing"], new Set()).defaults, ["billing"]);
});

test("with Default off, a click marks a value and leaves the default values alone", () => {
  const marked = editValueClick(false, "billing", ["sales"], new Set());
  assert.equal(marked.defaults, null);
  assert.deepEqual([...marked.marked], ["billing"]);
  assert.deepEqual([...editValueClick(false, "billing", ["sales"], marked.marked).marked], []);
});

test("while an element is inspected, a key is refused and a value toggles; Browse toggles both", () => {
  assert.equal(selectionClick(true, false), "refuse");
  assert.equal(selectionClick(true, true), "toggle");
  assert.equal(selectionClick(false, false), "toggle");
  assert.equal(selectionClick(false, true), "toggle");
});
