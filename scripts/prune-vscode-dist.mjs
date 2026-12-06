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

import { rm } from "node:fs/promises";
import { pathToFileURL } from "node:url";

// Built into dist/ for the runtime package, but resolved outside the VS Code extension.
export const externalRuntimeArtifacts = [
  "dist/spark/hosts/HostResolver.js",
];

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  for (const target of externalRuntimeArtifacts) {
    await rm(target, { recursive: true, force: true });
  }
  console.log("Pruned external UI runtime artifacts from VSCode extension dist.");
}
