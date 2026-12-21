/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// What the portal makes of the engine's answer to ui.list: the list, a refusal of the policy, or no answer yet.
export type PortalAnswer = { kind: "listed"; result: unknown[] } | { kind: "refused" } | { kind: "unanswered" };

export function portalAnswer(response: unknown): PortalAnswer {
  const answer = response as { status?: string; payload?: { result?: unknown }; error?: { code?: string } } | undefined;
  if (answer?.status === "ok" && Array.isArray(answer.payload?.result)) return { kind: "listed", result: answer.payload.result };
  if (answer?.status === "error" && answer.error?.code === "unauthorized") return { kind: "refused" };
  return { kind: "unanswered" };
}

// Unanswered attempts after which a page served by a server instance says why it may stay unanswered.
export const SERVER_PATIENCE = 3;

export const REFUSED_TEXT = "This instance offers no application to public visitors.";

// What the page says while the engine does not answer. A page served over HTTPS comes from a server instance: an
// instance not opened to public visitors closes their connection without a word, which the page cannot tell from a
// restart. A local page is answered through the browser associated with the instance.
export function waitingText(unanswered: number, servedOverHttps: boolean): string {
  if (!servedOverHttps) {
    return "Connecting to the instance… If this continues, open the Web UI in the browser associated with this instance in Brique Launcher.";
  }
  if (unanswered < SERVER_PATIENCE) return "Connecting to the instance…";
  return "This instance does not answer public visitors: either its owner has not opened it to the public, or it is restarting. This page keeps trying.";
}
