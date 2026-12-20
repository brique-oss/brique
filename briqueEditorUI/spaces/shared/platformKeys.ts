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

/*
 * Platform modifier keys. The "Mod" key is ⌘ on macOS and Ctrl on Windows and
 * Linux, where the Meta (Windows / Super) key is taken by the system. Gestures
 * and the Help dialog both read the platform from here so they stay in step.
 */

export type ModifierToken = "Mod" | "Alt" | "Shift" | "Ctrl";

type NavigatorWithUAData = Navigator & { userAgentData?: { platform?: string } };

export function detectMacPlatform(nav: { platform?: string; userAgentData?: { platform?: string } } | undefined): boolean {
  if (!nav) return false;
  const platform = nav.userAgentData?.platform || nav.platform || "";
  return /mac|iphone|ipad|ipod/i.test(platform);
}

export const IS_MAC_PLATFORM: boolean = detectMacPlatform(
  typeof navigator === "undefined" ? undefined : (navigator as NavigatorWithUAData)
);

/** True when the Mod key (⌘ on macOS, Ctrl elsewhere) is held during the event. */
export function isModKey(e: { metaKey: boolean; ctrlKey: boolean }, isMac: boolean = IS_MAC_PLATFORM): boolean {
  return isMac ? e.metaKey : e.ctrlKey;
}

const MAC_LABELS: Record<ModifierToken, string> = { Mod: "⌘", Alt: "⌥", Shift: "⇧", Ctrl: "Ctrl" };
const PC_LABELS: Record<ModifierToken, string> = { Mod: "Ctrl", Alt: "Alt", Shift: "Shift", Ctrl: "Ctrl" };

/** Replaces the {Mod} {Alt} {Shift} {Ctrl} tokens of a gesture with the platform's key names. */
export function formatGesture(gesture: string, isMac: boolean = IS_MAC_PLATFORM): string {
  const labels = isMac ? MAC_LABELS : PC_LABELS;
  return gesture.replace(/\{(Mod|Alt|Shift|Ctrl)\}/g, (_, token: ModifierToken) => labels[token]);
}
