/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// The state of every dependency of the repository and of the instance template, to redo regularly
// (docs/dependencies.md): what is behind, what a compatible update would take, what needs a new major version, and
// what has a known vulnerability. It changes nothing.
//
//   npm run deps:status                      report on stdout
//   npm run deps:status -- --write           report written to docs/dependencies-status.md (kept in Git: the trace)
//   npm run deps:status -- --no-network      only what the local tools know (no registry, no vulnerability base)
//
// Only package names and versions leave this machine (npm registry, Go proxy, crates.io, PyPI, osv.dev).

import { spawnSync } from "node:child_process";
import { existsSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { npmCommand } from "./npm-command.mjs";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const args = new Set(process.argv.slice(2));
const network = !args.has("--no-network");
const SKIP = new Set(["node_modules", "runtime", "dist", "target", "venv", ".git", "review", "build", "out"]);

export function findManifests(directory, names, found = []) {
  for (const entry of readdirSync(directory, { withFileTypes: true })) {
    if (entry.isDirectory()) {
      if (!SKIP.has(entry.name) && !entry.name.startsWith(".")) findManifests(path.join(directory, entry.name), names, found);
    } else if (names.some((name) => (name instanceof RegExp ? name.test(entry.name) : entry.name === name))) {
      found.push(path.join(directory, entry.name));
    }
  }
  return found;
}

function run(command, commandArgs, cwd, env = {}) {
  const started = command === "npm" ? npmCommand(commandArgs) : { command, args: commandArgs };
  const result = spawnSync(started.command, started.args, { cwd, encoding: "utf8", maxBuffer: 64 << 20, env: { ...process.env, ...env } });
  return { ok: result.status === 0 && !result.error, stdout: result.stdout || "", stderr: result.stderr || "", error: result.error };
}

async function json(url, body) {
  const response = await fetch(url, body ? { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify(body) } : {
    headers: { "user-agent": "brique-dependency-status" },
  });
  if (!response.ok) throw new Error(`${url}: ${response.status}`);
  return response.json();
}

const relative = (file) => path.relative(root, file) || ".";
const major = (version) => {
  const parts = String(version).replace(/^v/, "").split(".").map(Number);
  return parts[0] === 0 ? `0.${parts[1]}` : String(parts[0]);
};

// ---- npm -----------------------------------------------------------------------------------------------------------

function npmSection(lines) {
  lines.push("## npm", "");
  for (const manifest of findManifests(root, ["package.json"])) {
    const directory = path.dirname(manifest);
    const pkg = JSON.parse(readFileSync(manifest, "utf8"));
    if (!pkg.dependencies && !pkg.devDependencies) continue;
    if (!existsSync(path.join(directory, "package-lock.json"))) continue;
    lines.push(`### ${relative(directory)}`, "");
    const outdated = run("npm", ["outdated", "--json"], directory);
    let table = {};
    try { table = JSON.parse(outdated.stdout || "{}"); } catch { /* npm printed no JSON */ }
    const rows = Object.entries(table).map(([name, item]) => {
      const kind = item.current === undefined ? "not installed"
        : item.current !== item.wanted ? "compatible"
          : major(item.current) !== major(item.latest) ? "major" : "current";
      return `| ${name} | ${item.current ?? "-"} | ${item.wanted} | ${item.latest} | ${kind} |`;
    });
    lines.push(...(rows.length ? ["| Package | Installed | Compatible | Latest | Update |", "|---|---|---|---|---|", ...rows] : ["All up to date."]), "");
    const audit = run("npm", ["audit", "--json"], directory);
    try {
      const counts = JSON.parse(audit.stdout).metadata.vulnerabilities;
      const known = Object.entries(counts).filter(([level, count]) => level !== "total" && count > 0).map(([level, count]) => `${count} ${level}`);
      lines.push(`Known vulnerabilities (npm audit): ${known.length ? known.join(", ") : "none"}.`, "");
    } catch {
      lines.push("Known vulnerabilities (npm audit): not available.", "");
    }
  }
}

// ---- Go ------------------------------------------------------------------------------------------------------------

function goSection(lines) {
  lines.push("## Go", "");
  for (const manifest of findManifests(root, ["go.mod"])) {
    const directory = path.dirname(manifest);
    const declared = (readFileSync(manifest, "utf8").match(/^go (\S+)/m) || [])[1];
    lines.push(`### ${relative(directory)} (go ${declared})`, "");
    const listed = run("go", ["list", "-m", "-u", "-json", "all"], directory);
    if (!listed.ok) {
      lines.push(`Not available: ${listed.stderr.trim().split("\n")[0] || "go list failed"}.`, "");
      continue;
    }
    const modules = listed.stdout.split(/\n(?=\{)/).filter((text) => text.trim()).map((text) => JSON.parse(text));
    const rows = modules.filter((module) => !module.Main && module.Update).map((module) =>
      `| ${module.Path}${module.Indirect ? " (indirect)" : ""} | ${module.Version} | ${module.Update.Version} | ${major(module.Version) === major(module.Update.Version) ? "same major" : "major"} |`);
    lines.push(...(rows.length ? ["| Module | Used | Latest | Update |", "|---|---|---|---|", ...rows] : ["All up to date."]), "");
    if (network) {
      const vuln = run("go", ["run", "golang.org/x/vuln/cmd/govulncheck@latest", "./..."], directory);
      const affected = /No vulnerabilities found/.test(vuln.stdout) ? "0" : (vuln.stdout.match(/Your code is affected by (\d+) vulnerabilit/) || [])[1];
      lines.push(`Known vulnerabilities reached by the code (govulncheck): ${affected === undefined ? "not available" : affected === "0" ? "none" : affected}.`, "");
    }
  }
}

// ---- Rust ----------------------------------------------------------------------------------------------------------

async function rustSection(lines) {
  lines.push("## Rust", "");
  for (const manifest of findManifests(root, ["Cargo.toml"])) {
    const directory = path.dirname(manifest);
    lines.push(`### ${relative(directory)}`, "");
    const dry = run("cargo", ["update", "--dry-run"], directory);
    const compatible = `${dry.stdout}${dry.stderr}`.split("\n").filter((line) => /^\s*Updating \S+ v/.test(line)).map((line) => line.trim().replace(/^Updating /, ""));
    lines.push(`Compatible updates (cargo update): ${compatible.length ? compatible.join("; ") : "none"}.`, "");
    const text = readFileSync(manifest, "utf8");
    const section = (text.split(/^\[dependencies\]\s*$/m)[1] || "").split(/^\[/m)[0];
    const declared = [...section.matchAll(/^([A-Za-z0-9_-]+)\s*=\s*(?:"([^"]+)"|\{[^}]*version\s*=\s*"([^"]+)")/gm)].map((match) => [match[1], match[2] || match[3]]);
    if (network && declared.length) {
      const rows = [];
      for (const [name, requirement] of declared) {
        try {
          const latest = (await json(`https://crates.io/api/v1/crates/${name}`)).crate.max_stable_version;
          const wanted = requirement.replace(/^[=^~]/, "");
          if (major(wanted) !== major(latest)) rows.push(`| ${name} | ${requirement} | ${latest} | major |`);
        } catch { rows.push(`| ${name} | ${requirement} | ? | not available |`); }
      }
      lines.push(...(rows.length ? ["| Crate | Required | Latest | Update |", "|---|---|---|---|", ...rows] : ["No new major version."]), "");
    }
    const lock = path.join(directory, "Cargo.lock");
    if (network && existsSync(lock)) {
      const packages = [...readFileSync(lock, "utf8").matchAll(/name = "([^"]+)"\nversion = "([^"]+)"/g)].map((match) => [match[1], match[2]]);
      // Cargo.lock also lists optional dependencies whose feature is off: only the graph cargo builds is compiled.
      const tree = run("cargo", ["tree", "--locked", "--target", "all", "--edges", "normal,build,dev", "--prefix", "none", "--format", "{p}"], directory);
      const compiled = tree.ok ? compiledCrates(tree.stdout) : undefined;
      lines.push(`Known vulnerabilities and unmaintained crates (osv.dev): ${describeFindings(await osv(packages, "crates.io"), compiled)}.`, "");
    }
  }
}

/** The crates of a `cargo tree --prefix none --format {p}` output, as "name version". */
export function compiledCrates(text) {
  return new Set(text.split("\n").map((line) => line.match(/^(\S+) v(\S+)/)).filter(Boolean).map((match) => `${match[1]} ${match[2]}`));
}

/** The osv.dev findings; with the compiled crates of a Cargo.lock, those not compiled apart (no graph: all count). */
export function describeFindings(result, compiled) {
  if (result.error) return `not available (${result.error})`;
  const label = (finding) => `${finding.name} ${finding.version} (${finding.ids.join(", ")})`;
  const built = result.found.filter((finding) => !compiled || compiled.has(`${finding.name} ${finding.version}`));
  const unbuilt = result.found.filter((finding) => !built.includes(finding));
  const parts = [built.length ? built.map(label).join("; ") : "none"];
  if (unbuilt.length) parts.push(`only in Cargo.lock, not compiled (optional dependency whose feature is off): ${unbuilt.map(label).join("; ")}`);
  return parts.join("; ");
}

// ---- Python --------------------------------------------------------------------------------------------------------

export function parseRequirement(line) {
  const text = line.split("#")[0].trim();
  if (!text || text.startsWith("-")) return undefined;
  const [requirement, marker] = text.split(";").map((part) => part.trim());
  const match = requirement.match(/^([A-Za-z0-9_.-]+)(\[[^\]]*\])?\s*(.*)$/);
  if (!match) return undefined;
  const spec = match[3].replace(/\s+/g, "");
  const upper = (spec.match(/<([0-9][0-9.]*)/) || [])[1];
  const pinned = (spec.match(/^==([0-9][^,]*)$/) || [])[1];
  return { name: match[1], spec, upper, pinned, marker };
}

const versionTuple = (version) => version.split(".").map((part) => Number.parseInt(part, 10) || 0);
const lessThan = (a, b) => {
  const [x, y] = [versionTuple(a), versionTuple(b)];
  for (let index = 0; index < Math.max(x.length, y.length); index++) if ((x[index] || 0) !== (y[index] || 0)) return (x[index] || 0) < (y[index] || 0);
  return false;
};

async function pythonSection(lines) {
  lines.push("## Python", "");
  const requirements = new Map();
  for (const file of findManifests(root, [/^requirements.*\.txt$/])) {
    for (const line of readFileSync(file, "utf8").split("\n")) {
      const parsed = parseRequirement(line);
      if (!parsed) continue;
      const key = `${parsed.name}${parsed.spec}${parsed.marker ? "; " + parsed.marker : ""}`;
      if (!requirements.has(key)) requirements.set(key, { ...parsed, files: [] });
      requirements.get(key).files.push(relative(file));
    }
  }
  const rows = [];
  const pinned = [];
  for (const requirement of requirements.values()) {
    let latest = "?";
    if (network) { try { latest = (await json(`https://pypi.org/pypi/${requirement.name}/json`)).info.version; } catch { /* unavailable */ } }
    const allowed = latest === "?" ? "?" : requirement.pinned ? (requirement.pinned === latest ? "yes" : "pinned") : requirement.upper && !lessThan(latest, requirement.upper) ? "no: above the range" : "yes";
    rows.push(`| ${requirement.name} | ${requirement.spec}${requirement.marker ? ` (${requirement.marker})` : ""} | ${latest} | ${allowed} | ${requirement.files.length} |`);
    if (requirement.pinned) pinned.push([requirement.name, requirement.pinned]);
  }
  lines.push("| Package | Range | Latest | Latest allowed | Files |", "|---|---|---|---|---|", ...rows, "");
  if (network && pinned.length) lines.push(`Known vulnerabilities of the pinned versions (osv.dev): ${describeFindings(await osv(pinned, "PyPI"))}.`, "");
}

// ---- osv.dev -------------------------------------------------------------------------------------------------------

async function osv(packages, ecosystem) {
  try {
    const found = [];
    for (let start = 0; start < packages.length; start += 500) {
      const chunk = packages.slice(start, start + 500);
      const { results } = await json("https://api.osv.dev/v1/querybatch", { queries: chunk.map(([name, version]) => ({ package: { name, ecosystem }, version })) });
      results.forEach((result, index) => {
        if (result.vulns?.length) found.push({ name: chunk[index][0], version: chunk[index][1], ids: result.vulns.map((vuln) => vuln.id) });
      });
    }
    return { found };
  } catch (error) {
    return { found: [], error: error.message };
  }
}

// ---- report --------------------------------------------------------------------------------------------------------

async function main() {
  const lines = [
    "# Dependency status",
    "",
    `Generated on ${new Date().toISOString().slice(0, 10)} by \`npm run deps:status -- --write\` (see docs/dependencies.md).`,
    `Toolchains: ${run("node", ["--version"], root).stdout.trim()}, ${run("go", ["version"], root).stdout.trim()}, ${run("cargo", ["--version"], root).stdout.trim() || "cargo not found"}.`,
    "",
  ];
  npmSection(lines);
  goSection(lines);
  await rustSection(lines);
  await pythonSection(lines);
  const report = lines.join("\n");
  if (args.has("--write")) {
    writeFileSync(path.join(root, "docs", "dependencies-status.md"), report);
    console.log("docs/dependencies-status.md written");
  } else {
    console.log(report);
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) await main();
