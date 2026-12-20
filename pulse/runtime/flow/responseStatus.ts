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

// The one list of response statuses that end an intention (X7-12): the flow
// view, the flow cleanup and the Matter reads all read it from here.
export const SUCCESS_STATUSES: ReadonlySet<string> = new Set(["ok", "result", "success"]);
export const FAILURE_STATUSES: ReadonlySet<string> = new Set(["error", "refused"]);
export const TERMINAL_STATUSES: ReadonlySet<string> = new Set([...SUCCESS_STATUSES, ...FAILURE_STATUSES]);

export function isSuccessStatus(status: string): boolean {
  return SUCCESS_STATUSES.has(status);
}

export function isFailureStatus(status: string): boolean {
  return FAILURE_STATUSES.has(status);
}
