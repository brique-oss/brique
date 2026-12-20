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

/**
 * The one wait for an answer (X7-12, I-12): Pulse's emitIntentionAndWait and
 * the editor's bridge both use it, each with its own delay.
 *
 * - The caller subscribes before the write: a fast answer is never missed.
 * - A "running" answer starts the delay again: only silence longer than
 *   timeoutMs rejects.
 * - afterSend may tie the wait to the connection (fail on loss); its return
 *   value is called when the wait ends.
 */
export type AwaitResponseOptions<R> = {
  subscribe(onMessage: (message: unknown) => void): () => void;
  send(): Promise<void>;
  extract(message: unknown): R | undefined;
  isRunning(response: R): boolean;
  timeoutMs: number;
  timeoutError(): Error;
  afterSend?(fail: (error: Error) => void): (() => void) | void;
};

export function awaitResponse<R>(options: AwaitResponseOptions<R>): Promise<R> {
  return new Promise<R>((resolve, reject) => {
    let settled = false;
    let timeout: ReturnType<typeof setTimeout> | null = null;
    let release: (() => void) | void;

    const settle = (fn: () => void) => {
      if (settled) return;
      settled = true;
      unsubscribe();
      if (timeout) clearTimeout(timeout);
      timeout = null;
      if (release) release();
      fn();
    };
    const fail = (error: Error) => settle(() => reject(error));

    const armTimeout = () => {
      if (timeout) clearTimeout(timeout);
      timeout = setTimeout(() => fail(options.timeoutError()), options.timeoutMs);
    };

    const unsubscribe = options.subscribe((message) => {
      const response = options.extract(message);
      if (response === undefined) return;
      if (options.isRunning(response)) {
        armTimeout();
        return;
      }
      settle(() => resolve(response));
    });

    armTimeout();

    options.send().then(() => {
      if (settled) return;
      release = options.afterSend?.(fail);
      if (settled && release) release();
    }, fail);
  });
}
