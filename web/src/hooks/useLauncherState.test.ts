// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import * as api from '../api/client';
import type { ImportStatus, ServerAppState } from '../api/types';
import { useLauncherState } from './useLauncherState';

vi.mock('../api/client', () => ({
  getAppState: vi.fn(),
  bindCaseAPIToAppState: vi.fn(),
}));

const getAppState = vi.mocked(api.getAppState);

const setup: ServerAppState = { mode: 'setup' };
const ready = (name: string, bindingMode?: 'receiver' | 'manual'): ServerAppState => ({
  mode: 'ready',
  active_case: { name },
  ...(bindingMode ? { mcp: { binding_mode: bindingMode } as ServerAppState['mcp'] } : {}),
});

async function poll() {
  await act(async () => {
    vi.advanceTimersByTime(5_000);
  });
}

function renderLauncher(importStatus?: ImportStatus) {
  const onReady = vi.fn();
  const hook = renderHook(
    ({ status }: { status?: ImportStatus }) => useLauncherState({ importStatus: status, onReady }),
    { initialProps: { status: importStatus } },
  );
  return { ...hook, onReady };
}

describe('useLauncherState', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    getAppState.mockReset();
  });

  afterEach(() => {
    cleanup();
    vi.useRealTimers();
  });

  it('reports a case that became active once per activation', async () => {
    getAppState.mockResolvedValue(setup);
    const { result, onReady } = renderLauncher();
    await act(async () => {});
    expect(getAppState).toHaveBeenCalledTimes(1);
    expect(result.current.activeServiceCase).toBeNull();

    getAppState.mockResolvedValue(ready('alpha'));
    await poll();
    await poll();
    expect(onReady.mock.calls).toEqual([['alpha', 'timeline']]);
    expect(result.current.activeServiceCase).toEqual({ name: 'alpha' });

    // Back in setup, a later activation is reported again; a receiver-bound
    // case opens on Operations.
    getAppState.mockResolvedValue(setup);
    await poll();
    getAppState.mockResolvedValue(ready('bravo', 'receiver'));
    await poll();
    expect(onReady.mock.calls).toEqual([['alpha', 'timeline'], ['bravo', 'operations']]);
  });

  it('stays while the page shows an import', async () => {
    getAppState.mockResolvedValue(ready('alpha'));
    const { onReady, rerender } = renderLauncher('completed');
    await act(async () => {});
    await poll();
    expect(onReady).not.toHaveBeenCalled();

    rerender({ status: undefined });
    await poll();
    expect(onReady).toHaveBeenCalledWith('alpha', 'timeline');
  });

  it('keeps the last state and shows the error when a read fails', async () => {
    getAppState.mockResolvedValue(ready('alpha'));
    const { result } = renderLauncher('importing');
    await act(async () => {});

    getAppState.mockRejectedValue(new Error('API error: 503 Service Unavailable'));
    await poll();
    expect(result.current.launcherStateError).toBe('API error: 503 Service Unavailable');
    expect(result.current.activeServiceCase).toEqual({ name: 'alpha' });

    getAppState.mockResolvedValue(setup);
    await act(async () => {
      window.dispatchEvent(new Event('focus'));
    });
    expect(result.current.launcherStateError).toBeNull();
    expect(result.current.activeServiceCase).toBeNull();
  });

  it('shows a state it is given without reading the service again', async () => {
    getAppState.mockResolvedValue(ready('alpha'));
    const { result } = renderLauncher('importing');
    await act(async () => {});

    act(() => result.current.applyAppState({ mode: 'setup', ingestion: { enabled: false } }));
    expect(result.current.activeServiceCase).toBeNull();
    expect(result.current.ingestionInfo).toEqual({ enabled: false });
    expect(getAppState).toHaveBeenCalledTimes(1);
  });

  it('cancels its read and stops polling when unmounted', async () => {
    getAppState.mockReturnValue(new Promise(() => {}));
    const { unmount } = renderLauncher();
    const signal = getAppState.mock.calls[0][0];
    expect(signal?.aborted).toBe(false);

    unmount();
    expect(signal?.aborted).toBe(true);
    await poll();
    window.dispatchEvent(new Event('focus'));
    expect(getAppState).toHaveBeenCalledTimes(1);
  });
});
