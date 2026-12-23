/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// The external origins a UI may show in a frame (ui_config.frame_origins): none by default. The same rule is checked by
// the web host on a publication (contracts/publication, FrameOriginsValid).

export const MAX_FRAME_ORIGINS = 16;

const FRAME_ORIGIN = /^https:\/\/[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*(?::[1-9][0-9]{0,4})?$/;

/** The frame origins declared by a ui_config, checked: exact lowercase https origins, at most 16, no duplicate. */
export function frameOrigins(value: unknown): string[] {
  if (value === undefined || value === null) return [];
  if (!Array.isArray(value) || value.length > MAX_FRAME_ORIGINS) {
    throw new Error(`ui_config.frame_origins must be a list of at most ${MAX_FRAME_ORIGINS} https origins`);
  }
  const seen = new Set<string>();
  for (const origin of value) {
    if (typeof origin !== "string" || !FRAME_ORIGIN.test(origin) || Number(origin.split(":")[2] ?? "443") > 65535 || seen.has(origin)) {
      throw new Error(`ui_config.frame_origins has an invalid origin: ${JSON.stringify(origin)} (an exact https origin, lowercase, without path)`);
    }
    seen.add(origin);
  }
  return [...seen];
}

/** The frame-src directive of a Content Security Policy, empty when no origin is declared. */
export function frameSourceDirective(origins: readonly string[]): string {
  return origins.length ? `; frame-src ${origins.join(" ")}` : "";
}
