/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import assert from "node:assert/strict";
import { test } from "node:test";
import { refusalText } from "./refusal.js";

// A refused action is shown with the engine's code and reason, and the reason of each child that failed (review X3-14).
test("a refusal is shown with its code, its reason and the children that failed", () => {
  assert.equal(refusalText({ status: "ok", payload: {} }), undefined);
  assert.equal(refusalText(undefined), undefined);
  assert.equal(
    refusalText({ status: "error", error: { code: "unauthorized", message: "capability denied", details: { reason: "capability_denied" } } }),
    "unauthorized (capability_denied): capability denied",
  );
  assert.equal(
    refusalText({ status: "error", error: { code: "refused", message: "one or more children did not complete", details: {
      result: [{ child: "a", ok: true }, { child: "b", ok: false, reason: "child not found" }],
    } } }),
    "refused: one or more children did not complete; b: child not found",
  );
});
