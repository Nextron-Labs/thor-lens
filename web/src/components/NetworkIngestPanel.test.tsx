// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import { theme } from '../theme';
import { NetworkIngestPanel } from './NetworkIngestPanel';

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

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

// The server's message while it retries preparing received records.
const RETRY_MESSAGE = 'THOR Lens could not prepare newly received records for analysis yet; '
  + 'it will retry automatically';
const RETRY_TITLE = 'Newly received records are not ready for analysis';

// GET /api/ingest for an open receive session; 40 of its 120 records are not
// in the live case yet.
function ingestState(projection: Record<string, string>) {
  return {
    enabled: true,
    accepting: true,
    case_name: 'live',
    transport: 'tcp',
    listen_address: '127.0.0.1:9514',
    display_address: 'tcp://127.0.0.1:9514',
    session: {
      session_id: 'session-1',
      case_name: 'live',
      lifecycle: 'open',
      transport: 'idle',
      health: 'healthy',
      completeness: 'partial_unknown',
      coverage: 'unknown',
      records: 120,
      bytes: 4096,
      rejected: 0,
      diagnostics: 0,
      identified_scans: 0,
      reported_complete_scans: 0,
      population_eligible_scans: 0,
      unidentified_records: 120,
      active_connections: 0,
      allow_partial: false,
      sources: [],
      scans: [],
      case_available: true,
      data_revision: 3,
      materialized_records: 80,
      ...projection,
    },
  };
}

// Answers GET /api/ingest with each state in turn and repeats the last one.
function serveIngestStates(...states: unknown[]) {
  let call = 0;
  const fetch = vi.fn(async (input: RequestInfo | URL) => {
    const path = new URL(String(input), window.location.href).pathname;
    if (path !== '/api/ingest') {
      return new Response(JSON.stringify({ error: `no test route for ${path}` }), { status: 404 });
    }
    const state = states[Math.min(call++, states.length - 1)];
    return new Response(JSON.stringify(state), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    });
  });
  vi.stubGlobal('fetch', fetch);
  return fetch;
}

function renderPanel() {
  return render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <NetworkIngestPanel onCasesChanged={() => {}} onOpenCase={async () => {}} />
    </MantineProvider>,
  );
}

describe('NetworkIngestPanel', () => {
  it('shows an orange alert while preparing received records is retrying', async () => {
    const fetch = serveIngestStates(
      ingestState({ projection_status: 'retrying', projection_error: RETRY_MESSAGE }),
      ingestState({ projection_status: 'processing' }),
    );
    renderPanel();

    // Mantine's Alert always has the alert role; the title names it.
    const alert = await screen.findByRole('alert', { name: RETRY_TITLE });
    expect(alert.textContent).toContain(`${RETRY_MESSAGE}. The received data is kept.`);
    expect(alert.getAttribute('style')).toContain('orange');
    expect(screen.getByText('120 received · 40 processing')).toBeTruthy();

    // A projection that is catching up again is not an error.
    fireEvent.click(screen.getByRole('button', { name: 'Refresh received-case status' }));
    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(screen.queryByText(RETRY_TITLE)).toBeNull());
    expect(screen.getByText('120 received · 40 processing')).toBeTruthy();
  });
});
