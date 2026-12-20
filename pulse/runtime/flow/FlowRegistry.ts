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

import {
  isIntentionMessage,
  isResponseMessage,
  type CirculationMessage,
} from "../circulation/index.js";
import type { IntentionId } from "../core/types.js";
import type { KeyedRuntimeStore } from "../store/types.js";
import { TERMINAL_STATUSES, isFailureStatus, isSuccessStatus } from "./responseStatus.js";

export type Flow = {
  messages: CirculationMessage[];
  lastMessage?: CirculationMessage;
};

export type FlowStatus =
  | "idle"
  | "accepted"
  | "running"
  | "success"
  | "error";

export type FlowSnapshot = {
  intentionId: IntentionId | null;
  status: FlowStatus;
  message: CirculationMessage | null;
  messages: readonly CirculationMessage[];
  payload: unknown;
  error: unknown;
  terminal: boolean;
};

// A flow is cleaned once it reaches a terminal status (one list: responseStatus.ts).
const DEFAULT_TERMINAL_TTL_MS = 60_000;
const IDLE_FLOW_SNAPSHOT: FlowSnapshot = Object.freeze({
  intentionId: null,
  status: "idle",
  message: null,
  messages: Object.freeze([]),
  payload: null,
  error: null,
  terminal: false,
});

function isTerminalMessage(message: CirculationMessage): boolean {
  return (
    isResponseMessage(message) &&
    TERMINAL_STATUSES.has(message.response.status)
  );
}

// An intention nobody answers (a Matter event, a file result) never gets a terminal response:
// its flow is cleaned after the same delay, unless a response arrives meanwhile (I-07).
function isUnansweredIntention(message: CirculationMessage): boolean {
  return isIntentionMessage(message) && message.intention.await_response !== true;
}

export class FlowRegistry
  implements KeyedRuntimeStore<IntentionId, FlowSnapshot>
{
  private readonly flows: Map<IntentionId, Flow> = new Map();
  private readonly pendingCleanup: Map<IntentionId, ReturnType<typeof setTimeout>> = new Map();
  private readonly listeners: Map<IntentionId, Set<() => void>> = new Map();
  private readonly snapshots: Map<IntentionId, FlowSnapshot> = new Map();
  // Flows a UI path shows: never cleaned while shown (usePathFlow reads them).
  private readonly pinned: Map<IntentionId, number> = new Map();
  private readonly maxMessagesPerFlow: number;
  private readonly terminalTtlMs: number;

  constructor(maxMessagesPerFlow = 100, terminalTtlMs = DEFAULT_TERMINAL_TTL_MS) {
    this.maxMessagesPerFlow = maxMessagesPerFlow;
    this.terminalTtlMs = terminalTtlMs;
  }

  update(intentionId: IntentionId, message: CirculationMessage): void {
    let flow = this.flows.get(intentionId);

    if (!flow) {
      flow = { messages: [] };
      this.flows.set(intentionId, flow);
    }

    flow.messages.push(message);
    if (flow.messages.length > this.maxMessagesPerFlow) {
      flow.messages.splice(0, flow.messages.length - this.maxMessagesPerFlow);
    }

    flow.lastMessage = message;
    this.snapshots.delete(intentionId);

    if (this.isFinished(flow) && !this.pinned.has(intentionId)) {
      this.scheduleCleanup(intentionId);
    } else {
      this.cancelCleanup(intentionId);
    }

    this.notify(intentionId);
  }

  /** Keeps the flow while a UI path shows it (counted: several paths may show one flow). */
  pin(intentionId: IntentionId): void {
    this.pinned.set(intentionId, (this.pinned.get(intentionId) ?? 0) + 1);
    this.cancelCleanup(intentionId);
  }

  /** The path no longer shows it: a finished flow is cleaned after the usual delay. */
  unpin(intentionId: IntentionId): void {
    const count = this.pinned.get(intentionId) ?? 0;
    if (count > 1) {
      this.pinned.set(intentionId, count - 1);
      return;
    }
    this.pinned.delete(intentionId);
    const flow = this.flows.get(intentionId);
    if (flow && this.isFinished(flow)) this.scheduleCleanup(intentionId);
  }

  private isFinished(flow: Flow): boolean {
    const last = flow.lastMessage;
    return last !== undefined && (isTerminalMessage(last) || isUnansweredIntention(last));
  }

  get(intentionId: IntentionId): Flow | undefined {
    return this.flows.get(intentionId);
  }

  has(intentionId: IntentionId): boolean {
    return this.flows.has(intentionId);
  }

  delete(intentionId: IntentionId): void {
    this.cancelCleanup(intentionId);
    const hadFlow = this.flows.delete(intentionId);
    const hadSnapshot = this.snapshots.delete(intentionId);

    if (hadFlow || hadSnapshot) {
      this.notify(intentionId);
    }
  }

  clear(): void {
    const intentionIds = new Set([
      ...this.flows.keys(),
      ...this.snapshots.keys(),
    ]);

    for (const intentionId of this.pendingCleanup.keys()) {
      this.cancelCleanup(intentionId);
    }

    this.flows.clear();
    this.snapshots.clear();
    this.pinned.clear();

    for (const intentionId of intentionIds) {
      this.notify(intentionId);
    }
  }

  clearListeners(): void {
    this.listeners.clear();
  }

  getSnapshot(intentionId: IntentionId | null): FlowSnapshot {
    if (!intentionId) return IDLE_FLOW_SNAPSHOT;

    const cached = this.snapshots.get(intentionId);
    if (cached) return cached;

    const flow = this.flows.get(intentionId);
    if (!flow) return IDLE_FLOW_SNAPSHOT;

    const snapshot = createFlowSnapshot(intentionId, flow);
    this.snapshots.set(intentionId, snapshot);
    return snapshot;
  }

  subscribe(intentionId: IntentionId, listener: () => void): () => void {
    let set = this.listeners.get(intentionId);
    if (!set) {
      set = new Set();
      this.listeners.set(intentionId, set);
    }

    set.add(listener);

    return () => {
      const current = this.listeners.get(intentionId);
      if (!current) return;

      current.delete(listener);

      if (current.size === 0) {
        this.listeners.delete(intentionId);
      }
    };
  }

  private scheduleCleanup(intentionId: IntentionId): void {
    this.cancelCleanup(intentionId);

    const timer = setTimeout(() => {
      this.pendingCleanup.delete(intentionId);
      this.delete(intentionId);
    }, this.terminalTtlMs);
    // A cleanup is housekeeping: it never keeps a Node process alive.
    (timer as { unref?: () => void }).unref?.();

    this.pendingCleanup.set(intentionId, timer);
  }

  private cancelCleanup(intentionId: IntentionId): void {
    const timer = this.pendingCleanup.get(intentionId);

    if (timer !== undefined) {
      clearTimeout(timer);
      this.pendingCleanup.delete(intentionId);
    }
  }

  private notify(intentionId: IntentionId): void {
    const listeners = this.listeners.get(intentionId);
    if (!listeners) return;

    for (const listener of listeners) {
      listener();
    }
  }
}

function createFlowSnapshot(
  intentionId: IntentionId,
  flow: Flow
): FlowSnapshot {
  const message = flow.lastMessage ?? null;
  const status = deriveFlowStatus(message);
  const messages = Object.freeze([...flow.messages]);

  return Object.freeze({
    intentionId,
    status,
    message,
    messages,
    payload: extractPayload(message),
    error: extractError(message, status),
    terminal: status === "success" || status === "error",
  });
}

function deriveFlowStatus(message: CirculationMessage | null): FlowStatus {
  if (!message) return "idle";

  if (isIntentionMessage(message)) {
    return "accepted";
  }

  if (isResponseMessage(message)) {
    const status = message.response.status;
    if (isSuccessStatus(status)) return "success";
    if (isFailureStatus(status)) return "error";
    if (status === "accepted") return "accepted";
    // running, deferred, progress and any status not known yet: still going.
    return "running";
  }

  return "running";
}

function extractPayload(message: CirculationMessage | null): unknown {
  if (message && isResponseMessage(message)) {
    return message.response.payload ?? null;
  }

  return null;
}

function extractError(
  message: CirculationMessage | null,
  status: FlowStatus
): unknown {
  if (status === "error" && message && isResponseMessage(message)) {
    return message.response.error ?? null;
  }

  return null;
}
