// What the person reads about a conversation: the labels of its state and its unread messages. The labels are in one place so that they can be validated.
import type { ViewItem } from "./journal.ts";

export const STATE_LABELS = {
  idle: "idle",
  running: "running",
  waiting: "waiting for a tool",
  suspended: "suspended",
  stranded: "interrupted",
  superseded: "superseded by the rest of the conversation",
} as const;

export type StateKey = keyof typeof STATE_LABELS;

/** The state of a conversation as shown: `stranded` (a run that died and does not restart by itself, shown "interrupted") wins over what the runtime says. */
export function stateOf(runtimeStatus: string | undefined, options: { stranded?: boolean; superseded?: boolean } = {}): StateKey {
  if (options.superseded) return "superseded";
  if (options.stranded) return "stranded";
  return runtimeStatus === "running" || runtimeStatus === "waiting" || runtimeStatus === "suspended" ? runtimeStatus : "idle";
}

/** The continuities to ask `continuity.stranded` about: those whose runtime says a run is in progress (a run that died leaves `running` or
 *  `waiting` behind), and the one the person is looking at (an idle one can hold work that no run takes). Sorted, without repeats. */
export function strandedCandidates(runtimes: Array<{ head: string; status?: string }>, selectedHead: string | null): string[] {
  const heads = new Set(runtimes.filter((r) => r.status === "running" || r.status === "waiting").map((r) => r.head));
  if (selectedHead) heads.add(selectedHead);
  return [...heads].sort();
}

/** New messages: what the pilot or a daughter said to the person, and the alerts, written after the line the person has read up to. */
export function unreadCount(items: ViewItem[], cursorSeq: number): number {
  return items.filter((item) => item.seq > cursorSeq && ((item.type === "pilot" && item.recipient === null) || item.type === "daughter" || item.type === "alert")).length;
}

export function lastSeq(items: ViewItem[]): number {
  return items.reduce((max, item) => Math.max(max, item.seq), 0);
}
