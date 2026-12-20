/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// Types of editorPaths.cjs: the one path module of the Electron and VS Code hosts (H-06).
import type { Stats } from "node:fs";

export type EditorPathTarget = { real: string; info: Stats };

export function within(root: string, candidate: string): boolean;
export function editorPath(root: string, input: unknown): Promise<EditorPathTarget>;
export function contextDescriptor(root: string, input: unknown): Promise<string>;
export function clearEditorTraces(
  root: string,
  input: unknown,
  clearTraceSegments: (traceDir: string, fs: unknown, path: unknown) => Promise<number>,
): Promise<{ contextDirs: string[]; deletedCount: number }>;
export function assertOpenableWithOS(target: EditorPathTarget, platform?: string): void;
