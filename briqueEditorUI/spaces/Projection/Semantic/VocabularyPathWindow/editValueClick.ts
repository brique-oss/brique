/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

/**
 * A click on a value of a window in Edit. With Default on it adds or removes a default value (the values
 * selected when the view is used); with Default off it marks or unmarks the value for the vocabulary
 * actions (remove), leaving the default values as they are.
 */
export function editValueClick(
  defaultsActive: boolean,
  key: string,
  defaults: readonly string[],
  marked: ReadonlySet<string>
): { defaults: string[] | null; marked: Set<string> } {
  if (defaultsActive) {
    const next = defaults.includes(key) ? defaults.filter((k) => k !== key) : [...defaults, key];
    return { defaults: next, marked: new Set(marked) };
  }
  const next = new Set(marked);
  if (next.has(key)) next.delete(key);
  else next.add(key);
  return { defaults: null, marked: next };
}

/**
 * A click on an entry of a window in Use. While an element is inspected, the selection is that element's meaning:
 * a value is added to it or removed from it, but a key is not part of a meaning, so the click is refused (and the
 * window says why) instead of looking selected without ever being applied. Otherwise, a click selects or
 * unselects the entry for Browse.
 */
export function selectionClick(inspecting: boolean, valueLevel: boolean): "toggle" | "refuse" {
  return inspecting && !valueLevel ? "refuse" : "toggle";
}
