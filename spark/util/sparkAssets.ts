/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import { existsSync } from "node:fs";
import path from "node:path";

export function sparkAssetsDirectory(sparkRoot: string): string {
  const dist = path.resolve(sparkRoot, "dist");
  const lib = path.resolve(sparkRoot, "lib");
  return !existsSync(dist) && existsSync(path.join(lib, "spark")) ? lib : dist;
}
