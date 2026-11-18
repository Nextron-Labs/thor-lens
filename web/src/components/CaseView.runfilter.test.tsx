// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { CaseEvent } from '../api/types';
import { theme } from '../theme';
import { CaseView } from './CaseView';

beforeAll(() => {
  // Mantine needs browser APIs that jsdom does not implement.
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    value: (query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    }),
  });
  window.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
});

function caseEvent(eventId: string, title: string): CaseEvent {
  return {
    event_id: eventId,
    object_id: `object-${eventId}`,
    ts: '2024-03-01T12:00:00Z',
    ts_precision: 'second',
    object_type: 'file',
    time_kind: 'MODIFIED',
    title,
    entity: `C:\\Temp\\${eventId}.exe`,
    score: 60,
  };
}

const RUN_ITEM = caseEvent('00000000000000a1', 'Found by the run');
const OTHER_ITEM = caseEvent('00000000000000b2', 'Found by another run');

let queries: URLSearchParams[];

beforeEach(() => {
  window.localStorage.clear();
  queries = [];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), window.location.origin);
    if (url.pathname !== '/api/case-events') {
      return new Response(JSON.stringify({ error: 'not found' }), { status: 404 });
    }
    queries.push(url.searchParams);
    const filtered = url.searchParams.get('run_id') === 'run-7';
    const events = filtered ? [RUN_ITEM] : [RUN_ITEM, OTHER_ITEM];
    return new Response(JSON.stringify({
      events,
      total: events.length,
      has_more: false,
      offset: 0,
      lane_totals: filtered
        ? { actionable: 1, needs_review: 0, ai_cleared: 3, dismissed: 0 }
        : { actionable: 2, needs_review: 5, ai_cleared: 9, dismissed: 1 },
    }), { status: 200, headers: { 'Content-Type': 'application/json' } });
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function caseView(runFilter: { runId: string; label: string } | null, onClearRunFilter = vi.fn()) {
  return (
    <MantineProvider theme={theme} env="test">
      <CaseView
        selectedEventId={null}
        refreshVersion={0}
        onSelectEvent={() => {}}
        runFilter={runFilter}
        onClearRunFilter={onClearRunFilter}
      />
    </MantineProvider>
  );
}

describe('CaseView run filter', { timeout: 15_000 }, () => {
  // WCAG 2.5.8 asks for 24 px. jsdom lays nothing out, so the height is the
  // one the button declares.
  it('gives Show all items a 24 px target', async () => {
    render(caseView({ runId: 'run-7', label: 'Persistence sweep triage' }, vi.fn()));
    const filter = await screen.findByRole('status', { name: 'Agent run filter' });
    expect(within(filter).getByRole('button', { name: 'Show all items' }).style.getPropertyValue('--button-height'))
      .toBe('24px');
  });

  it('shows only the run’s items, names the filter and clears it', async () => {
    const onClearRunFilter = vi.fn();
    const { rerender } = render(caseView({ runId: 'run-7', label: 'Persistence sweep triage' }, onClearRunFilter));

    await screen.findByRole('button', { name: 'Open case event Found by the run' });
    expect(screen.queryByRole('button', { name: 'Open case event Found by another run' })).toBeNull();
    expect(queries[queries.length - 1]?.get('run_id')).toBe('run-7');
    // The lane counts are the run's.
    expect(screen.getByRole('radio', { name: 'Actionable (1)' })).toBeTruthy();
    expect(screen.getByRole('radio', { name: 'AI-cleared (3)' })).toBeTruthy();

    const filter = screen.getByRole('status', { name: 'Agent run filter' });
    expect(within(filter).getByText('Agent run: Persistence sweep triage')).toBeTruthy();
    fireEvent.click(within(filter).getByRole('button', { name: 'Show all items' }));
    expect(onClearRunFilter).toHaveBeenCalledTimes(1);

    // Cleared: every item again, without the filter.
    rerender(caseView(null, onClearRunFilter));
    await screen.findByRole('button', { name: 'Open case event Found by another run' });
    expect(queries[queries.length - 1]?.get('run_id')).toBeNull();
    expect(screen.queryByRole('status', { name: 'Agent run filter' })).toBeNull();
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Actionable (2)' })).toBeTruthy());
  });
});
