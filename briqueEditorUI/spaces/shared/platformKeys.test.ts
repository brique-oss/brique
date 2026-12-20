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
import test from "node:test";
import { detectMacPlatform, formatGesture, isModKey } from "./platformKeys.ts";

test("detectMacPlatform reads userAgentData first, then platform", () => {
  assert.equal(detectMacPlatform({ userAgentData: { platform: "macOS" } }), true);
  assert.equal(detectMacPlatform({ platform: "MacIntel" }), true);
  assert.equal(detectMacPlatform({ userAgentData: { platform: "Windows" }, platform: "MacIntel" }), false);
  assert.equal(detectMacPlatform({ platform: "Win32" }), false);
  assert.equal(detectMacPlatform({ platform: "Linux x86_64" }), false);
  assert.equal(detectMacPlatform(undefined), false);
});

test("isModKey is Meta on macOS and Ctrl on Windows and Linux", () => {
  assert.equal(isModKey({ metaKey: true, ctrlKey: false }, true), true);
  assert.equal(isModKey({ metaKey: false, ctrlKey: true }, true), false);
  assert.equal(isModKey({ metaKey: false, ctrlKey: true }, false), true);
  assert.equal(isModKey({ metaKey: true, ctrlKey: false }, false), false);
});

test("formatGesture renders modifier tokens per platform", () => {
  assert.equal(formatGesture("{Mod} + click", true), "⌘ + click");
  assert.equal(formatGesture("{Mod} + click", false), "Ctrl + click");
  assert.equal(formatGesture("{Shift} + click", true), "⇧ + click");
  assert.equal(formatGesture("{Shift} + click", false), "Shift + click");
  assert.equal(formatGesture("Hold {Ctrl} + hover", true), "Hold Ctrl + hover");
  assert.equal(formatGesture("Middle-click", false), "Middle-click");
});
