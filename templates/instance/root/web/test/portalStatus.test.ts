/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import assert from "node:assert/strict";
import test from "node:test";

import { REFUSED_TEXT, SERVER_PATIENCE, portalAnswer, waitingText } from "../ui/portalStatus";

test("the list of applications is taken from an ok answer", () => {
  assert.deepEqual(portalAnswer({ status: "ok", payload: { result: [] } }), { kind: "listed", result: [] });
});

test("a refusal of the policy is final, any other failure is waited out", () => {
  assert.deepEqual(portalAnswer({ status: "error", error: { code: "unauthorized" } }), { kind: "refused" });
  assert.deepEqual(portalAnswer({ status: "error", error: { code: "timeout" } }), { kind: "unanswered" });
  assert.deepEqual(portalAnswer(new Error("runtime closed")), { kind: "unanswered" });
  assert.deepEqual(portalAnswer({ status: "ok", payload: {} }), { kind: "unanswered" });
  assert.match(REFUSED_TEXT, /public visitors/);
});

test("a page served by a server explains, after a while, why it may stay unanswered", () => {
  assert.equal(waitingText(1, true), "Connecting to the instance…");
  assert.match(waitingText(SERVER_PATIENCE, true), /not opened it to the public/);
  assert.match(waitingText(SERVER_PATIENCE + 5, false), /browser associated with this instance/);
});
