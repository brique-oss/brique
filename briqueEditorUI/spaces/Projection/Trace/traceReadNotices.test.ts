/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import assert from "node:assert/strict";
import test from "node:test";
import type { TraceEvent } from "../../../Brique_Substrate/capability/typed.js";
import { traceFlowRootMissing, traceListFooter, traceSearchNotice } from "./traceExplorerModel.js";

test("an instance search that stopped on its budget is not announced as the entire instance (E-02)", () => {
  assert.equal(traceSearchNotice(true, true, { resource_truncated: false }), "Entire instance searched without time window");
  const partial = traceSearchNotice(true, true, { resource_truncated: true, trace_folders_unscanned: 41, trace_folders_truncated: 1 });
  assert.equal(partial, "Partial read: trace budget reached (41 Contexts not read, 1 read in part); older events may be missing");
  assert.match(traceSearchNotice(false, false, { segments_truncated: true }) ?? "", /^Partial read/);
  assert.equal(traceSearchNotice(false, false, {}), undefined);
});

test("a flow whose root intention was not read is partial (I-10)", () => {
  const event = (intention_id: string, msg_kind: string) => ({ intention_id, msg_kind, root_intention_id: "root" }) as TraceEvent;
  assert.equal(traceFlowRootMissing([event("child", "intention"), event("root", "response")], "root"), true);
  assert.equal(traceFlowRootMissing([event("root", "intention"), event("child", "intention")], "root"), false);
});

test("older events are offered by a button while they remain, scrolling or not (I-04)", () => {
  assert.equal(traceListFooter({ hasMore: true, loadingMore: false }, 2), "older");
  assert.equal(traceListFooter({ hasMore: true, loadingMore: false }, 0), "older");
  assert.equal(traceListFooter({ hasMore: true, loadingMore: true }, 2), "loading");
  assert.equal(traceListFooter({ hasMore: true, loadingMore: false, loadMoreError: "x" }, 2), "error");
  assert.equal(traceListFooter({ hasMore: false, loadingMore: false }, 2), "beginning");
  assert.equal(traceListFooter({ hasMore: false, loadingMore: false }, 0), "none");
});
