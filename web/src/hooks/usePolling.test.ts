// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { usePolling, type PollingOptions } from './usePolling';

// Each run of the task waits until the test ends it.
interface Run {
  signal: AbortSignal;
  resolve: (value?: boolean) => void;
  reject: (error: Error) => void;
}

function controlledTask() {
  const runs: Run[] = [];
  const task = (signal: AbortSignal) => new Promise<boolean | void>((resolve, reject) => {
    runs.push({ signal, resolve, reject });
  });
  return { task, runs };
}

let pageHidden = false;

function setPageHidden(hidden: boolean) {
  pageHidden = hidden;
  act(() => {
    document.dispatchEvent(new Event('visibilitychange'));
  });
}

async function settle() {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
}

async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

async function end(run: Run, value?: boolean) {
  run.resolve(value);
  await settle();
}

function mount(
  task: (signal: AbortSignal) => Promise<boolean | void>,
  options: PollingOptions = { baseMs: 1000 },
) {
  return renderHook(
    (props: { task: typeof task; options: PollingOptions }) => usePolling(props.task, props.options),
    { initialProps: { task, options } },
  );
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
  pageHidden = false;
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => pageHidden });
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

describe('usePolling', () => {
  it('runs at once, then one interval after each run ends', async () => {
    const { task, runs } = controlledTask();
    mount(task);
    expect(runs).toHaveLength(1);

    // A slow run: no other run starts while it is in flight.
    await advance(5000);
    expect(runs).toHaveLength(1);

    await end(runs[0]);
    await advance(999);
    expect(runs).toHaveLength(1);
    await advance(1);
    expect(runs).toHaveLength(2);
  });

  it('waits one interval before the first run when not immediate', async () => {
    const { task, runs } = controlledTask();
    mount(task, { baseMs: 1000, immediate: false });
    expect(runs).toHaveLength(0);
    await advance(1000);
    expect(runs).toHaveLength(1);
  });

  it('backs off after failures and returns to the interval after a success', async () => {
    const { task, runs } = controlledTask();
    mount(task, { baseMs: 5000 });

    // Rejected and false runs fail: they wait 5, 10, 20 s and at most 30 s.
    const waits: number[] = [];
    for (let failure = 0; failure < 5; failure += 1) {
      const run = runs[runs.length - 1];
      if (failure % 2 === 0) {
        run.reject(new Error('unavailable'));
        await settle();
      } else {
        await end(run, false);
      }
      const started = runs.length;
      let waited = 0;
      while (runs.length === started) {
        await advance(1000);
        waited += 1000;
      }
      waits.push(waited);
    }
    expect(waits).toEqual([5000, 10_000, 20_000, 30_000, 30_000]);

    await end(runs[runs.length - 1], true);
    await advance(5000);
    expect(runs).toHaveLength(7);
  });

  it('aborts on hide and keeps one chain when shown before the cancelled run settles', async () => {
    const { task, runs } = controlledTask();
    mount(task);
    setPageHidden(true);
    expect(runs[0].signal.aborted).toBe(true);
    await advance(5000);
    expect(runs).toHaveLength(1);

    // Coming back runs at once, although the cancelled run has not settled.
    setPageHidden(false);
    expect(runs).toHaveLength(2);

    // The cancelled run ends late and schedules nothing: the new run stays
    // the only one in flight.
    await end(runs[0]);
    await advance(5000);
    expect(runs).toHaveLength(2);
    await end(runs[1]);
    await advance(1000);
    expect(runs).toHaveLength(3);
  });

  it('starts no second run when the page is shown while a run is in flight', async () => {
    const { task, runs } = controlledTask();
    mount(task);
    setPageHidden(false);
    expect(runs).toHaveLength(1);
    expect(runs[0].signal.aborted).toBe(false);
  });

  it('starts when enabled and aborts when disabled or unmounted', async () => {
    const { task, runs } = controlledTask();
    const hook = mount(task, { baseMs: 1000, enabled: false });
    await advance(5000);
    expect(runs).toHaveLength(0);

    hook.rerender({ task, options: { baseMs: 1000, enabled: true } });
    expect(runs).toHaveLength(1);
    hook.rerender({ task, options: { baseMs: 1000, enabled: false } });
    expect(runs[0].signal.aborted).toBe(true);
    await end(runs[0]);
    await advance(5000);
    expect(runs).toHaveLength(1);

    hook.rerender({ task, options: { baseMs: 1000, enabled: true } });
    expect(runs).toHaveLength(2);
    hook.unmount();
    expect(runs[1].signal.aborted).toBe(true);
    await end(runs[1]);
    await advance(5000);
    expect(runs).toHaveLength(2);
  });

  it('starts over with a new task', async () => {
    const first = controlledTask();
    const second = controlledTask();
    const hook = mount(first.task);
    hook.rerender({ task: second.task, options: { baseMs: 1000 } });
    expect(first.runs[0].signal.aborted).toBe(true);
    expect(second.runs).toHaveLength(1);

    await end(first.runs[0]);
    await end(second.runs[0]);
    await advance(1000);
    expect(first.runs).toHaveLength(1);
    expect(second.runs).toHaveLength(2);
  });
});
