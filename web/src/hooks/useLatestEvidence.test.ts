// @vitest-environment jsdom
import { cleanup, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import * as api from '../api/client';
import type { EventsResponse, EventSummary } from '../api/types';
import { useLatestEvidence } from './useLatestEvidence';

vi.mock('../api/client', () => ({ getEvents: vi.fn() }));

const getEvents = vi.mocked(api.getEvents);

function response(ts?: string): EventsResponse {
  return {
    events: ts ? [{ ts } as EventSummary] : [],
    hidden_by_time_range: 0,
    has_more: false,
    offset: 0,
  };
}

type Props = Parameters<typeof useLatestEvidence>[0];

const PROPS: Props = {
  active: true,
  minDate: '2000-01-01T00:00:00Z',
  maxDate: '2026-11-15T00:00:00',
  dataKey: 'rows-1',
};

function renderLatest(props: Partial<Props> = {}) {
  return renderHook((current: Props) => useLatestEvidence(current), {
    initialProps: { ...PROPS, ...props },
  });
}

describe('useLatestEvidence', () => {
  beforeEach(() => {
    getEvents.mockReset();
    getEvents.mockResolvedValue(response('2026-08-06T15:05:26Z'));
  });

  afterEach(cleanup);

  it('asks for the newest observed evidence in the configured window', async () => {
    const { result } = renderLatest();

    await waitFor(() => expect(result.current).toBe('2026-08-06T15:05:26Z'));
    expect(getEvents).toHaveBeenCalledTimes(1);
    expect(getEvents.mock.calls[0][0]).toEqual({
      minDate: PROPS.minDate,
      maxDate: PROPS.maxDate,
      timeKinds: ['NEXTRUN', 'UNTIMED'],
      timeKindMode: 'exclude',
      timeBases: ['scheduled', 'none'],
      timeBasisMode: 'exclude',
      sortBy: 'timestamp',
      sortDescending: true,
      limit: 1,
    });
  });

  it('is null when the window holds no observed evidence', async () => {
    getEvents.mockResolvedValue(response());
    const { result } = renderLatest();

    await waitFor(() => expect(getEvents).toHaveBeenCalled());
    await getEvents.mock.results[0].value;
    expect(result.current).toBeNull();
  });

  it('is null when the request fails', async () => {
    getEvents.mockRejectedValue(new Error('unavailable'));
    const { result, rerender } = renderLatest();

    await waitFor(() => expect(getEvents).toHaveBeenCalledTimes(1));
    await getEvents.mock.results[0].value.catch(() => {});
    expect(result.current).toBeNull();

    // A failed load counts as not loaded: new data asks again.
    getEvents.mockResolvedValue(response('2026-08-06T15:05:26Z'));
    rerender({ ...PROPS, dataKey: 'rows-2' });
    await waitFor(() => expect(result.current).toBe('2026-08-06T15:05:26Z'));
  });

  it('waits for the case data and for the Timeline', async () => {
    const { result, rerender } = renderLatest({ dataKey: null });
    rerender({ ...PROPS, active: false });
    expect(getEvents).not.toHaveBeenCalled();

    rerender(PROPS);
    await waitFor(() => expect(result.current).toBe('2026-08-06T15:05:26Z'));
  });

  it('does not load again on returning to the Timeline with the same data', async () => {
    const { result, rerender } = renderLatest();
    await waitFor(() => expect(result.current).not.toBeNull());

    rerender({ ...PROPS, active: false });
    rerender(PROPS);

    expect(getEvents).toHaveBeenCalledTimes(1);
    expect(result.current).toBe('2026-08-06T15:05:26Z');
  });

  it('loads again when the data or the window changes', async () => {
    const { result, rerender } = renderLatest();
    await waitFor(() => expect(result.current).not.toBeNull());

    getEvents.mockResolvedValue(response('2026-08-07T00:00:00Z'));
    rerender({ ...PROPS, dataKey: 'rows-2' });
    await waitFor(() => expect(result.current).toBe('2026-08-07T00:00:00Z'));

    getEvents.mockResolvedValue(response('2026-08-08T00:00:00Z'));
    rerender({ ...PROPS, dataKey: 'rows-2', maxDate: undefined });
    await waitFor(() => expect(result.current).toBe('2026-08-08T00:00:00Z'));
    expect(getEvents.mock.calls[2][0].maxDate).toBeUndefined();
  });

  it('forgets the evidence when the case data goes away', async () => {
    const { result, rerender } = renderLatest();
    await waitFor(() => expect(result.current).not.toBeNull());

    rerender({ ...PROPS, dataKey: null });
    await waitFor(() => expect(result.current).toBeNull());
  });

  it('cancels a request that is no longer wanted', async () => {
    getEvents.mockReturnValue(new Promise(() => {}));
    const { unmount } = renderLatest();
    await waitFor(() => expect(getEvents).toHaveBeenCalled());

    unmount();

    expect(getEvents.mock.calls[0][1]?.aborted).toBe(true);
  });
});
