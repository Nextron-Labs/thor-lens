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
function ingestState(projection: Record<string, unknown>) {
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

// The server's limits on a seal: it removes at most 256 scans, and it keeps
// the confirmation tokens of the 256 newest removal previews.
const SEAL_CLEANUP_LIMIT = 256;

// GET /api/ingest for an open session whose one host has a successful scan
// and `failed` earlier failed attempts, the seal review's cleanup candidates.
function sessionWithFailedAttempts(failed: number) {
  const attempts = Array.from({ length: failed }, (_, index) => ({
    scan_ref: `scan-failed-${index}`,
    hostname: 'HOST-A',
    scan_id: `failed-${index}`,
    records: 2,
    first_received_at: new Date(Date.UTC(2026, 7, 24, 12, 0, index)).toISOString(),
    finish_observed: false,
    population_eligible: false,
  }));
  return ingestState({
    records: 2 * failed + 5,
    materialized_records: 2 * failed + 5,
    identified_scans: failed + 1,
    reported_complete_scans: 1,
    population_eligible_scans: 1,
    unidentified_records: 0,
    scans: [...attempts, {
      scan_ref: 'scan-retry',
      hostname: 'HOST-A',
      scan_id: 'successful-retry',
      records: 5,
      first_received_at: '2026-08-24T13:00:00.000Z',
      finish_observed: true,
      population_eligible: true,
    }],
  });
}

// A fake receiver for the seal review. A removal preview answers after a
// timer tick, so overlapping previews are counted, and held previews once the
// test releases them. The seal answers as the server does for too many
// cleanup scans (400) or an evicted token (412).
function serveSealReview(state: unknown, { holdPreviews = false } = {}) {
  let releasePreviews = () => {};
  const previewsReleased = holdPreviews
    ? new Promise<void>((resolve) => { releasePreviews = resolve; })
    : Promise.resolve();
  const server = {
    previews: 0,
    previewsInFlight: 0,
    maxPreviewsInFlight: 0,
    seals: [] as Array<{ status: number; cleanupScans: number }>,
    releasePreviews: () => releasePreviews(),
  };
  const tokens: string[] = [];
  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = new URL(String(input), window.location.href).pathname;
    if (path === '/api/ingest') return json(state);
    const preview = /^\/api\/ingest\/scans\/([^/]+)\/removal-preview$/.exec(path);
    if (preview) {
      server.previews += 1;
      server.previewsInFlight += 1;
      server.maxPreviewsInFlight = Math.max(server.maxPreviewsInFlight, server.previewsInFlight);
      await previewsReleased;
      await new Promise((resolve) => setTimeout(resolve, 0));
      server.previewsInFlight -= 1;
      const token = `token-${server.previews}`;
      tokens.push(token);
      if (tokens.length > SEAL_CLEANUP_LIMIT) tokens.shift();
      return json({
        scan: { scan_ref: decodeURIComponent(preview[1]), hostname: 'HOST-A' },
        removable: true,
        affected_events: 2,
        confirmation_token: token,
      });
    }
    if (path === '/api/ingest/finalize') {
      const cleanupScans: Array<{ confirmation_token: string }> = JSON.parse(String(init?.body)).cleanup_scans ?? [];
      const status = cleanupScans.length > SEAL_CLEANUP_LIMIT
        ? 400
        : cleanupScans.every((scan) => tokens.includes(scan.confirmation_token)) ? 200 : 412;
      server.seals.push({ status, cleanupScans: cleanupScans.length });
      return status === 200 ? json(state) : json({ error: 'seal refused' }, status);
    }
    return json({ error: `no test route for ${path}` }, 404);
  }));
  return server;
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

  it('checks at most 256 cleanup candidates, 4 at a time, and seals with them', async () => {
    const server = serveSealReview(sessionWithFailedAttempts(300));
    renderPanel();

    fireEvent.click(await screen.findByRole('button', { name: 'Stop receiving and seal case live' }));
    // The button appears once every removal check has answered. Over the long
    // review a query takes most of a second, and a failing one in waitFor
    // prints the whole document, so wait and find attempts with selectors.
    await waitFor(() => expect([...document.querySelectorAll('button')].some(
      (button) => button.textContent === 'Select cleanup candidates',
    )).toBe(true), { timeout: 10_000 });
    fireEvent.click(screen.getByRole('button', { name: 'Select cleanup candidates' }));
    // The review lists the attempts oldest first.
    const attemptSelected = (index: number) => document.querySelector<HTMLInputElement>(
      `input[aria-label="Remove scan attempt failed-${index} from HOST-A before sealing"]`,
    )?.checked;
    const review = {
      limitShown: screen.queryByText(/^Removal is checked for the first 256 of 300 cleanup candidates/) !== null,
      selected: [0, 255, 256, 299].map(attemptSelected),
    };
    fireEvent.click(screen.getByRole('button', { name: /^Remove \d+ and seal$/ }));
    await waitFor(() => expect(server.seals).toHaveLength(1));

    expect({
      review,
      seals: server.seals,
      previews: server.previews,
      maxPreviewsInFlight: server.maxPreviewsInFlight,
    }).toEqual({
      review: { limitShown: true, selected: [true, true, false, false] },
      seals: [{ status: 200, cleanupScans: 256 }],
      previews: 256,
      maxPreviewsInFlight: 4,
    });
  }, 30_000);

  it('starts no more removal checks once the seal review is closed', async () => {
    const server = serveSealReview(sessionWithFailedAttempts(300), { holdPreviews: true });
    renderPanel();

    fireEvent.click(await screen.findByRole('button', { name: 'Stop receiving and seal case live' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Keep receiving' }));
    server.releasePreviews();
    await waitFor(() => expect(server.previewsInFlight).toBe(0));
    expect(server.previews).toBe(4);
  }, 30_000);
});
