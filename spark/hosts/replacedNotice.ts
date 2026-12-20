/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import type { TransportConnectionState } from "../../pulse/runtime/index.js";

// Decision A (H-10, B-10): one client per route, no multiplexing. A window
// whose route was taken by another says so and offers to take it back. The
// editor shows its own banner; every other Spark view gets this one.

export const EDITOR_ROOT_VIEW = "BriqueEditorRoot";
export const REPLACED_NOTICE_TEXT = "This view was opened in another window; this one no longer receives the engine.";

type ConnectionSource = {
  subscribeToConnectionState(callback: (state: TransportConnectionState) => void): () => void;
  reconnect(): void;
};

export function installReplacedNotice(pulse: ConnectionSource, doc: Document, rootViewName: string): () => void {
  if (rootViewName === EDITOR_ROOT_VIEW) return () => {};
  let banner: HTMLElement | undefined;
  const unsubscribe = pulse.subscribeToConnectionState((state) => {
    if (state !== "replaced") {
      banner?.remove();
      banner = undefined;
      return;
    }
    if (banner) return;
    banner = doc.createElement("div");
    banner.setAttribute("role", "status");
    banner.setAttribute("data-spark-replaced", "");
    banner.style.cssText = "position:fixed;top:0;left:0;right:0;z-index:2147483647;padding:6px 12px;font:12px system-ui,sans-serif;text-align:center;background:#3a2f00;color:#ffe08a;border-bottom:1px solid #ffe08a";
    banner.textContent = REPLACED_NOTICE_TEXT + " ";
    const button = doc.createElement("button");
    button.type = "button";
    button.textContent = "Take back control";
    button.style.cssText = "margin-left:12px;font:inherit;cursor:pointer";
    button.addEventListener("click", () => pulse.reconnect());
    banner.appendChild(button);
    doc.body.appendChild(banner);
  });
  return () => {
    unsubscribe();
    banner?.remove();
  };
}
