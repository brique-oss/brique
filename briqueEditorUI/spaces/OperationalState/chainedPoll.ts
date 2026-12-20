/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

/**
 * A poll that never overlaps itself (review I-01): the next read starts one period after the previous one ended, so a read
 * slower than the period is applied instead of being dropped by the next one, and every failure is seen. Stopping it (a
 * change of Context, a closed panel) drops whatever a read still in flight answers.
 */
export function startChainedPoll<T>(options: {
  read: () => Promise<T>;
  onResult: (result: T) => void;
  onError: (error: unknown) => void;
  periodMs: number;
  sleep?: (ms: number) => Promise<void>;
}): () => void {
  const sleep = options.sleep ?? ((ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms)));
  let stopped = false;
  void (async () => {
    while (!stopped) {
      try {
        const result = await options.read();
        if (stopped) return;
        options.onResult(result);
      } catch (error) {
        if (stopped) return;
        options.onError(error);
      }
      await sleep(options.periodMs);
    }
  })();
  return () => { stopped = true; };
}
