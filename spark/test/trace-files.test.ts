/*
 * Copyright 2026 Nicolas Cassan
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

import assert from "node:assert/strict";
import * as fs from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { clearTraceSegments } from "../traceFiles.js";

test("clearing trace segments preserves an open writer path", async () => {
  const directory = await fs.mkdtemp(path.join(os.tmpdir(), "brique-trace-clear-"));
  const current = path.join(directory, "trace-current.jsonl");
  const previous = path.join(directory, "trace-previous.jsonl");
  const unrelated = path.join(directory, "notes.txt");
  await fs.writeFile(current, "old current\n");
  await fs.writeFile(previous, "old previous\n");
  await fs.writeFile(unrelated, "keep\n");
  const writer = await fs.open(current, "a");
  try {
    assert.equal(await clearTraceSegments(directory, fs, path), 2);
    await writer.write("new event\n");
    await writer.sync();
    assert.equal(await fs.readFile(current, "utf8"), "new event\n");
    assert.equal(await fs.readFile(previous, "utf8"), "");
    assert.equal(await fs.readFile(unrelated, "utf8"), "keep\n");
  } finally {
    await writer.close();
    await fs.rm(directory, { recursive: true, force: true });
  }
});
