import { useEffect } from 'react';

// The longest wait after a failed run.
const MAX_BACKOFF_MS = 30_000;

export interface PollingOptions {
  // The wait after a run that worked. Consecutive failures wait 1, 2, 4 and
  // then 8 times as long, at most 30 s.
  baseMs: number;
  // Polls only while true.
  enabled?: boolean;
  // Runs the task as soon as polling starts. When false, the first run waits
  // baseMs, for a caller that has just loaded the data itself.
  immediate?: boolean;
}

/**
 * Runs task repeatedly while enabled and the page is visible, with one timer
 * and at most one run at a time: the next run starts baseMs after the
 * previous one ended. A run fails when task rejects or resolves to false.
 * Hiding the page, disabling, unmounting or a new task aborts the run in
 * flight through its signal and stops the timer; showing the page runs the
 * task at once. Pass a memoized task: a new task starts polling over.
 */
export function usePolling(
  task: (signal: AbortSignal) => Promise<boolean | void>,
  { baseMs, enabled = true, immediate = true }: PollingOptions,
): void {
  useEffect(() => {
    if (!enabled) return undefined;
    let stopped = false;
    let timer: number | undefined;
    // The run in flight. A cancelled run is no longer in flight: it ends
    // without scheduling, and the next run may start before it settles.
    let controller: AbortController | null = null;
    let failures = 0;

    const clearTimer = () => {
      if (timer !== undefined) window.clearTimeout(timer);
      timer = undefined;
    };
    const cancelRun = () => {
      controller?.abort();
      controller = null;
    };
    const schedule = (delay: number) => {
      clearTimer();
      if (stopped || document.hidden) return;
      timer = window.setTimeout(() => {
        timer = undefined;
        void run();
      }, delay);
    };
    const run = async () => {
      if (stopped || controller || document.hidden) return;
      const current = new AbortController();
      controller = current;
      let succeeded: boolean;
      try {
        succeeded = (await task(current.signal)) !== false;
      } catch {
        succeeded = false;
      }
      if (current.signal.aborted) return;
      controller = null;
      failures = succeeded ? 0 : failures + 1;
      schedule(failures === 0
        ? baseMs
        : Math.min(MAX_BACKOFF_MS, baseMs * 2 ** Math.min(failures - 1, 3)));
    };
    const handleVisibilityChange = () => {
      clearTimer();
      if (document.hidden) cancelRun();
      else void run();
    };

    document.addEventListener('visibilitychange', handleVisibilityChange);
    if (immediate) void run();
    else schedule(baseMs);
    return () => {
      stopped = true;
      clearTimer();
      cancelRun();
      document.removeEventListener('visibilitychange', handleVisibilityChange);
    };
  }, [task, baseMs, enabled, immediate]);
}
