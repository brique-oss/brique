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

// What the person is told when the engine refused or failed an action (review X3-14): the code and the reason the
// engine gave, then its message; for a control operation on several children, the reason of each child that failed.
// undefined when the response is not an error.

function record(value: unknown): Record<string, unknown> | undefined {
  return value !== null && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : undefined;
}

export function refusalText(response: unknown): string | undefined {
  const raw = record(response);
  if (!raw || raw.status !== "error") return undefined;
  const error = record(raw.error) ?? {};
  const details = record(error.details) ?? {};
  const code = typeof error.code === "string" ? error.code : "error";
  const reason = typeof details.reason === "string" ? details.reason : "";
  const message = typeof error.message === "string" ? error.message : "";
  const children = Array.isArray(details.result)
    ? details.result
      .map(record)
      .filter((entry): entry is Record<string, unknown> => !!entry && entry.ok === false)
      .map((entry) => `${String(entry.child ?? "?")}: ${String(entry.reason ?? "failed")}`)
    : [];
  const head = reason ? `${code} (${reason})` : code;
  return [message ? `${head}: ${message}` : head, ...children].join("; ");
}
