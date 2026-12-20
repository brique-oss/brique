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

import { existsSync, realpathSync } from "fs";
import { mkdir } from "fs/promises";
import { createRequire } from "module";
import path from "path";
import { pathToFileURL } from "url";

type Plugin = {
  name: string;
  setup(buildApi: {
    onResolve(
      options: { filter: RegExp },
      callback: (args: {
        importer?: string;
        path: string;
      }) => { path: string; external?: boolean } | undefined
    ): void;
    onLoad(
      options: { filter: RegExp; namespace: string },
      callback: (args: { path: string }) => { errors: Array<{ text: string }> } | undefined
    ): void;
  }): void;
};

export type ContextUIBuildInput = {
  contextPath: string;
  contextDir: string;
  rootViewName: string;
  adapterName: string;
  sparkRoot: string;
  rootViewSourcePath: string;
  instanceRootDir?: string;
  confineSources?: boolean;
};

export type ContextUIBuildOutput = {
  rootViewSourcePath: string;
  rootViewBuiltPath: string;
  rootViewBuiltUrl: string;
  outputDir: string;
  /**
   * The source files this UI was built from, as absolute paths (dependencies installed under
   * node_modules are left out). A change to any of them makes the UI out of date, including a file
   * imported from another folder. Absent when the UI is not built here.
   */
  inputs?: string[];
};

export async function buildContextUI(
  input: ContextUIBuildInput
): Promise<ContextUIBuildOutput> {
  if (isSparkOwnedUI(input.rootViewSourcePath, input.sparkRoot)) {
    return {
      rootViewSourcePath: input.rootViewSourcePath,
      rootViewBuiltPath: input.rootViewSourcePath,
      rootViewBuiltUrl: pathToFileURL(input.rootViewSourcePath).href,
      outputDir: path.dirname(input.rootViewSourcePath),
    };
  }

  switch (input.adapterName) {
    case "react":
      return buildReactContextUI(input);
    default:
      throw new Error(`No UI builder registered for adapter: ${input.adapterName}`);
  }
}

async function buildReactContextUI(
  input: ContextUIBuildInput
): Promise<ContextUIBuildOutput> {
  const outputDir = path.resolve(input.contextDir, ".spark", "dist", "ui");
  const rootViewBuiltPath = path.join(outputDir, `${input.rootViewName}.js`);
  // H-08: the output stays in .spark/dist/ui, whatever the caller passed as root view.
  if (path.dirname(rootViewBuiltPath) !== outputDir) {
    throw new Error("The root view must be a plain component name.");
  }

  await mkdir(outputDir, { recursive: true });

  let inputs: string[] = [];
  try {
    const esbuild = await loadEsbuild(input.sparkRoot);
    const result = await esbuild.build({
      entryPoints: [input.rootViewSourcePath],
      outfile: rootViewBuiltPath,
      bundle: true,
      format: "esm",
      platform: "browser",
      target: "es2020",
      jsx: "automatic",
      sourcemap: true,
      metafile: true,
      absWorkingDir: input.contextDir,
      external: [
        "react",
        "react/jsx-runtime",
        "react/jsx-dev-runtime",
        "react-dom/client",
        "@spark/pulse/react",
        "@spark/pulse/runtime",
      ],
      plugins: [
        ...(input.confineSources ? [confineContextSources(input)] : []),
        sparkPulseReactAliasPlugin(input.sparkRoot),
        typescriptSourceResolvePlugin(),
      ],
      logLevel: "silent",
    }) as { metafile?: { inputs: Record<string, unknown> } };
    inputs = sourceInputs(result.metafile, input.contextDir);
  } catch (err) {
    throw new Error(
      [
        "Failed to build context UI",
        `context: ${input.contextPath}`,
        `root_view: ${input.rootViewName}`,
        `source: ${input.rootViewSourcePath}`,
        `adapter: ${input.adapterName}`,
        `error: ${formatBuildError(err)}`,
      ].join("\n")
    );
  }

  return {
    rootViewSourcePath: input.rootViewSourcePath,
    rootViewBuiltPath,
    rootViewBuiltUrl: pathToFileURL(rootViewBuiltPath).href,
    outputDir,
    inputs,
  };
}

// sourceInputs turns esbuild's metafile into the absolute, sorted list of the files that are the
// instance's own sources: what lives under node_modules and what is not a real file is skipped.
function sourceInputs(metafile: { inputs: Record<string, unknown> } | undefined, contextDir: string): string[] {
  if (!metafile) return [];
  const result = new Set<string>();
  for (const relative of Object.keys(metafile.inputs)) {
    if (relative.includes(":")) continue; // a plugin namespace, not a file
    const absolute = path.resolve(contextDir, relative);
    if (absolute.split(path.sep).includes("node_modules")) continue;
    if (existsSync(absolute)) result.add(absolute);
  }
  return [...result].sort();
}

// Opening a projection from a privileged editor must not turn a source
// import into a read of arbitrary files on the machine.
function confineContextSources(input: ContextUIBuildInput): Plugin {
  const instance = input.instanceRootDir ?? input.contextDir;
  const roots = [instance, path.resolve(instance, "..", "node_modules"), path.join(input.sparkRoot, "node_modules")]
    .filter((directory) => existsSync(directory) && realpathSync(directory) === directory);
  return {
    name: "spark-confine-context-sources",
    setup(buildApi) {
      buildApi.onLoad({ filter: /.*/, namespace: "file" }, ({ path: filename }) => {
        const real = realpathSync(filename);
        const permitted = roots.some((root) => {
          const relative = path.relative(root, real);
          return relative !== ".." && !relative.startsWith(".." + path.sep) && !path.isAbsolute(relative) &&
            !relative.split(path.sep).some((part) => part === ".git" || part === ".brique");
        });
        if (!permitted) return { errors: [{ text: "A Context UI import is outside its instance and Spark dependencies." }] };
      });
    },
  };
}

async function loadEsbuild(packageRoot: string): Promise<{
  build(options: unknown): Promise<unknown>;
}> {
  const esbuildUrl = resolveEsbuildUrl(packageRoot);
  const dynamicImport = Function("specifier", "return import(specifier)") as (
    specifier: string
  ) => Promise<unknown>;
  const mod = await dynamicImport(esbuildUrl) as {
    build?: (options: unknown) => Promise<unknown>;
  };
  if (typeof mod.build !== "function") {
    throw new Error(`esbuild module does not export build: ${esbuildUrl}`);
  }
  return { build: mod.build };
}

function resolveEsbuildUrl(packageRoot: string): string {
  const requireFromPackageRoot = createRequire(path.join(packageRoot, "package.json"));
  try {
    return pathToFileURL(requireFromPackageRoot.resolve("esbuild")).href;
  } catch {
    // The VS Code extension ships the platform-independent compiler.
    try {
      return pathToFileURL(requireFromPackageRoot.resolve("esbuild-wasm")).href;
    } catch (err) {
      throw new Error(`Cannot resolve the Spark UI compiler under ${packageRoot}: ${formatBuildError(err)}`);
    }
  }
}

function sparkPulseReactAliasPlugin(sparkRoot: string): Plugin {
  const reactAdapterIndex = path.resolve(
    sparkRoot,
    "pulse",
    "adapters",
    "react",
    "index.ts"
  );

  const pulseRuntimeIndex = path.resolve(
    sparkRoot,
    "pulse",
    "runtime",
    "index.ts"
  );

  const pulseRuntimeDir = path.resolve(sparkRoot, "pulse", "runtime");

  return {
    name: "spark-pulse-alias",
    setup(buildApi) {
      buildApi.onResolve({ filter: /^@spark\/pulse\/react$/ }, () => ({
        path: "@spark/pulse/react",
        external: true,
      }));

      buildApi.onResolve({ filter: /^@spark\/pulse\/runtime$/ }, () => ({
        path: "@spark/pulse/runtime",
        external: true,
      }));

      buildApi.onResolve({ filter: /.*/ }, (args) => {
        if (!args.importer || !args.path.startsWith(".")) return undefined;

        const candidate = path.resolve(path.dirname(args.importer), args.path);
        const normalizedCandidate = normalizeTsPath(candidate);

        if (normalizedCandidate === reactAdapterIndex) {
          return { path: "@spark/pulse/react", external: true };
        }

        if (
          normalizedCandidate === pulseRuntimeIndex ||
          normalizedCandidate.startsWith(pulseRuntimeDir + path.sep)
        ) {
          return { path: "@spark/pulse/runtime", external: true };
        }

        return undefined;
      });
    },
  };
}

function typescriptSourceResolvePlugin(): Plugin {
  return {
    name: "spark-typescript-source-resolve",
    setup(buildApi) {
      buildApi.onResolve({ filter: /^\./ }, (args) => {
        if (!args.importer) return undefined;

        const basePath = path.resolve(path.dirname(args.importer), args.path);
        for (const candidate of sourceCandidates(basePath, args.path)) {
          if (existsSync(candidate)) return { path: candidate };
        }

        return undefined;
      });
    },
  };
}

function sourceCandidates(basePath: string, importPath: string): string[] {
  if (importPath.endsWith(".js")) {
    const withoutJs = basePath.slice(0, -3);
    return [`${withoutJs}.ts`, `${withoutJs}.tsx`, basePath];
  }

  return [
    basePath,
    `${basePath}.ts`,
    `${basePath}.tsx`,
    path.join(basePath, "index.ts"),
    path.join(basePath, "index.tsx"),
  ];
}

function normalizeTsPath(candidate: string): string {
  if (candidate.endsWith(".js")) {
    return `${candidate.slice(0, -3)}.ts`;
  }
  if (candidate.endsWith(".ts")) {
    return candidate;
  }
  return path.join(candidate, "index.ts");
}

function isSparkOwnedUI(rootViewSourcePath: string, sparkRoot: string): boolean {
  const relativePath = path.relative(
    path.resolve(sparkRoot, "briqueEditorUI"),
    rootViewSourcePath
  );

  return !relativePath.startsWith("..") && !path.isAbsolute(relativePath);
}

function formatBuildError(err: unknown): string {
  if (err instanceof Error) return err.message;
  return String(err);
}
