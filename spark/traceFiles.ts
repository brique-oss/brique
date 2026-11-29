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

type TraceFileSystem = Pick<typeof import("node:fs/promises"), "readdir" | "truncate">;
type PathTools = Pick<typeof import("node:path"), "join">;

/** Keep a running writer's current inode reachable while clearing its content. */
export async function clearTraceSegments(traceDir: string, fs: TraceFileSystem, path: PathTools): Promise<number> {
  let entries;
  try {
    entries = await fs.readdir(traceDir, { withFileTypes: true });
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === "ENOENT") return 0;
    throw error;
  }
  const targets = entries
    .filter((entry) => entry.isFile() && entry.name.endsWith(".jsonl"))
    .map((entry) => path.join(traceDir, entry.name));
  await Promise.all(targets.map((target) => fs.truncate(target, 0)));
  return targets.length;
}
