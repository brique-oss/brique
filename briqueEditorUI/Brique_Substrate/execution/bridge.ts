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

import type { ExecuteInput, ExecuteResult } from "../types/index.js";
import { awaitResponse } from "../../../pulse/runtime/core/awaitResponse.js";

/**
 * How long the editor waits without hearing from a call (review I-03, decision C): the engine's own silence delay
 * (BRIQUE_CALL_SILENCE_MS, 10 s). Until then the caller shows its operation as in progress ("…"), never as an error; a
 * `running` answer starts the delay again.
 */
export const EXECUTION_TIMEOUT_MS = 10_000;

export type PreparedEmit = {
  intentionId: string;
  send(): Promise<void>;
};

export type PulseBridge = {
  /**
   * Prepares an outbound intention synchronously (assigning intentionId
   * before any network write) so the caller can subscribe before calling
   * send() — subscribing after the network write leaves a real window where
   * a fast response arrives and is silently dropped by the subscription
   * registry (no buffering).
   */
  prepare(input: ExecuteInput): PreparedEmit;
  subscribe(
    intentionId: string,
    callback: (message: unknown) => void
  ): () => void;
};

export async function executeThroughBridge(
  bridge: PulseBridge,
  input: ExecuteInput,
  timeoutMs = EXECUTION_TIMEOUT_MS
): Promise<ExecuteResult> {
  const prepared = bridge.prepare(input);

  if (input.awaitResponse === false) {
    await prepared.send();
    return { intentionId: prepared.intentionId, response: undefined };
  }

  const { intentionId } = prepared;

  // The wait is Pulse's own (X7-12, I-12), with the editor's delay.
  const response = await awaitResponse<unknown>({
    subscribe: (onMessage) => bridge.subscribe(intentionId, onMessage),
    send: () => prepared.send(),
    extract: (message) => extractMatchingResponse(message, intentionId),
    isRunning: (answer) => isRecord(answer) && answer.status === "running",
    timeoutMs,
    timeoutError: () => new Error(`BriqueSubstrate execute timed out: no answer to ${input.capability || intentionId} for ${Math.round(timeoutMs / 1000)} s; the operation may still be running`),
  });
  return { intentionId, response };
}

function extractMatchingResponse(
  message: unknown,
  intentionId: string
): unknown {
  if (!isRecord(message)) return undefined;

  const response = message.response;
  if (isRecord(response) && response.intention_id === intentionId) {
    return response;
  }

  if (message.intention_id === intentionId) {
    return message;
  }

  return undefined;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}
