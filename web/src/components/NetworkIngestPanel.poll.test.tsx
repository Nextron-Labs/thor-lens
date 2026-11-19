// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import type { ComponentProps } from 'react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { getHostnameColor, theme } from '../theme';
import { NetworkIngestPanel } from './NetworkIngestPanel';

// The panel polls a fake receiver. Timers and the clock are faked, so a poll
// runs only when a test advances them.

// Each received scan row paints the color swatch of its host once per render,
// so the calls count the rows that rendered.
vi.mock('../theme', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../theme')>();
  return { ...actual, getHostnameColor: vi.fn(actual.getHostnameColor) };
});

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

function json(body: unknown, status = 200, statusText = 'OK'): Response {
  return new Response(JSON.stringify(body), {
    status,
    statusText,
    headers: { 'Content-Type': 'application/json' },
  });
}

// GET /api/ingest for an open, idle receive session of the case "live".
function session(fields: Record<string, unknown> = {}) {
  return {
    enabled: true,
    case_name: 'live',
    transport: 'tcp',
    listen_address: '127.0.0.1:9514',
    session: {
      case_name: 'live',
      lifecycle: 'open',
      health: 'healthy',
      completeness: 'partial_unknown',
      coverage: 'unknown',
      records: 120,
      materialized_records: 80,
      data_revision: 3,
      active_connections: 0,
      scans: [],
      ...fields,
    },
  };
}

// What GET /api/ingest answers: a body or a Response. A held answer waits
// until its request is aborted.
let answer: () => unknown = () => session();
let holdAnswers = false;
let start = 0;
let requests: Array<{ at: number; signal?: AbortSignal | null; ifNoneMatch: string | null }> = [];
let pageHidden = false;

const fakeFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
  const { pathname } = new URL(String(input), window.location.href);
  if ((init?.method ?? 'GET') !== 'GET' || pathname !== '/api/ingest') {
    return json({ error: `no test route for ${pathname}` }, 404, 'Not Found');
  }
  // Like a real fetch, an aborted request is not sent.
  if (init?.signal?.aborted) throw new DOMException('Aborted', 'AbortError');
  requests.push({
    at: Date.now() - start,
    signal: init?.signal,
    ifNoneMatch: new Headers(init?.headers).get('If-None-Match'),
  });
  if (holdAnswers) {
    return new Promise<Response>((_, reject) => {
      init?.signal?.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')));
    });
  }
  const body = answer();
  return body instanceof Response ? body : json(body);
});

// A receiver status named with an ETag, and the answer to a poll that sent
// the ETag of the status that is still current.
function tagged(body: unknown, etag: string): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { 'Content-Type': 'application/json', ETag: etag },
  });
}

function notModified(etag: string): Response {
  return new Response(null, { status: 304, statusText: 'Not Modified', headers: { ETag: etag } });
}

function requestTimes(): number[] {
  return requests.map((request) => request.at);
}

// Lets pending fetches, their JSON bodies and the state updates they cause
// finish.
async function settle() {
  for (let round = 0; round < 3; round += 1) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
  }
}

async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
  await settle();
}

function setPageHidden(hidden: boolean) {
  pageHidden = hidden;
  act(() => {
    document.dispatchEvent(new Event('visibilitychange'));
  });
}

function panel(props: Partial<ComponentProps<typeof NetworkIngestPanel>> = {}) {
  return (
    <MantineProvider theme={theme} defaultColorScheme="dark" env="test">
      <NetworkIngestPanel onCasesChanged={() => {}} onOpenCase={async () => {}} {...props} />
    </MantineProvider>
  );
}

// Advances the clock until the panel polls again.
async function nextPoll() {
  const count = requests.length;
  while (requests.length === count) await advance(500);
}

function announcement(): string {
  return document.querySelector('.mantine-VisuallyHidden-root[aria-live="polite"]')?.textContent ?? '';
}

beforeEach(() => {
  answer = () => session();
  holdAnswers = false;
  requests = [];
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] });
  start = Date.now();
  vi.stubGlobal('fetch', fakeFetch);
  pageHidden = false;
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => pageHidden });
  Object.defineProperty(document, 'visibilityState', {
    configurable: true,
    get: () => (pageHidden ? 'hidden' : 'visible'),
  });
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  delete (navigator as { clipboard?: unknown }).clipboard;
});

describe('NetworkIngestPanel poll', () => {
  it.each([
    { name: 'an idle receive session', state: session(), interval: 5_000 },
    { name: 'a receiver without a session', state: { enabled: true, case_name: 'live' }, interval: 5_000 },
    { name: 'a connected sender', state: session({ active_connections: 1 }), interval: 2_000 },
    { name: 'a case being sealed', state: session({ lifecycle: 'finalizing' }), interval: 2_000 },
    { name: 'a receiver that is off', state: { enabled: false }, interval: 30_000 },
  ])('polls $name every $interval ms', async ({ state, interval }) => {
    answer = () => state;
    render(panel());
    await settle();
    expect(requestTimes()).toEqual([0]);

    await advance(interval - 1);
    expect(requestTimes()).toEqual([0]);
    await advance(1);
    await advance(interval);
    expect(requestTimes()).toEqual([0, interval, 2 * interval]);
  });

  it('sends the ETag of the shown status and keeps showing it while the receiver answers 304', async () => {
    // The status changes after the third poll. Like the server, the fake
    // answers 304 to the ETag of the current status.
    const statuses = [
      { etag: '"a"', body: session({ active_connections: 1 }) },
      { etag: '"b"', body: session({ active_connections: 1, records: 200, materialized_records: 160 }) },
    ];
    answer = () => {
      const current = statuses[requests.length <= 3 ? 0 : 1];
      return requests[requests.length - 1].ifNoneMatch === current.etag
        ? notModified(current.etag)
        : tagged(current.body, current.etag);
    };
    render(panel());
    await settle();
    await advance(2_000);
    await advance(2_000);
    expect(screen.getByText('120 received · 40 processing')).toBeTruthy();
    expect(screen.queryByText(/Updates could not be refreshed/)).toBeNull();

    await advance(2_000);
    await advance(2_000);
    expect(screen.getByText('200 received · 40 processing')).toBeTruthy();
    // A connected sender keeps the 2 s interval through every 304.
    expect(requests.map(({ at, ifNoneMatch }) => [at, ifNoneMatch])).toEqual([
      [0, null],
      [2_000, '"a"'],
      [4_000, '"a"'],
      [6_000, '"a"'],
      [8_000, '"b"'],
    ]);
  });

  it('backs off while polls fail and polls at the interval again after one works', async () => {
    let calls = 0;
    answer = () => {
      calls += 1;
      return calls <= 6 ? json({ error: 'receiver unavailable' }, 503, 'Service Unavailable') : session();
    };
    render(panel());
    await settle();
    await advance(125_000);
    await advance(5_000);

    expect(requestTimes()).toEqual([0, 5_000, 15_000, 35_000, 65_000, 95_000, 125_000, 130_000]);
  });

  it('stops polling while the page is hidden and polls at once when it is shown', async () => {
    render(panel());
    await settle();
    setPageHidden(true);
    await advance(60_000);
    expect(requestTimes()).toEqual([0]);

    setPageHidden(false);
    await settle();
    await advance(5_000);
    expect(requestTimes()).toEqual([0, 60_000, 65_000]);
  });

  it('aborts the poll in flight when the page is hidden', async () => {
    holdAnswers = true;
    render(panel());
    await settle();
    expect(requests.map((request) => request.signal?.aborted)).toEqual([false]);

    setPageHidden(true);
    await settle();
    expect(requests.map((request) => request.signal?.aborted)).toEqual([true]);
    holdAnswers = false;
    setPageHidden(false);
    await settle();
    expect(requestTimes()).toEqual([0, 0]);
    expect(screen.getByText('120 received · 40 processing')).toBeTruthy();
  });

  it('keeps polling when the page is hidden and shown while a failed poll waits to be repeated', async () => {
    render(panel());
    await settle();

    // The poll at 5 s meets a network error, which the client repeats after
    // 150 ms. The page is hidden and shown again before that.
    let networkErrors = 1;
    answer = () => {
      if (networkErrors > 0) {
        networkErrors -= 1;
        throw new TypeError('Failed to fetch');
      }
      return session();
    };
    await advance(5_000);
    await advance(50);
    setPageHidden(true);
    await settle();
    await advance(50);
    setPageHidden(false);
    await settle();
    await advance(5_000);
    expect(requestTimes()).toEqual([0, 5_000, 5_100, 10_100]);
  });

  it('refreshes at once on request and then waits a full interval', async () => {
    render(panel());
    await settle();
    await advance(3_000);
    fireEvent.click(screen.getByRole('button', { name: 'Refresh received-case status' }));
    await settle();
    await advance(4_999);
    expect(requestTimes()).toEqual([0, 3_000]);
    await advance(1);
    expect(requestTimes()).toEqual([0, 3_000, 8_000]);
  });

  it('does not poll while the panel is hidden, and polls at once when it is shown', async () => {
    const view = render(panel({ active: false, initialState: session() as never }));
    await advance(60_000);
    expect(requestTimes()).toEqual([]);
    expect(screen.getByText('120 received · 40 processing')).toBeTruthy();

    view.rerender(panel({ active: true, initialState: session() as never }));
    await settle();
    expect(requestTimes()).toEqual([60_000]);
  });
});

describe('NetworkIngestPanel receiver notifications', () => {
  it('reports new receiver data and a sealed case to the case list', async () => {
    const onCasesChanged = vi.fn();
    const states = [
      session(),
      session(),
      session({ data_revision: 4 }),
      session({ data_revision: 4, materialized_records: 0 }),
      session({ data_revision: 5, materialized_records: 0 }),
      session({ data_revision: 5, lifecycle: 'published' }),
      session({ data_revision: 5, lifecycle: 'published' }),
      session({ data_revision: 6, lifecycle: 'published' }),
    ];
    const calls: number[] = [];
    answer = () => states[Math.min(requests.length - 1, states.length - 1)];
    render(panel({ onCasesChanged }));
    await settle();
    calls.push(onCasesChanged.mock.calls.length);
    for (let poll = 1; poll < states.length; poll += 1) {
      await nextPoll();
      calls.push(onCasesChanged.mock.calls.length);
    }

    // The first answer is new data; a sealed case with new data reports both.
    expect(calls).toEqual([1, 1, 2, 2, 2, 3, 3, 4]);
  });

  it('reports no change for the data the launcher already showed', async () => {
    const onCasesChanged = vi.fn();
    render(panel({ onCasesChanged, initialState: session() as never }));
    await settle();
    expect(requestTimes()).toEqual([0]);
    expect(onCasesChanged).not.toHaveBeenCalled();
  });

  it('follows the launcher state while hidden without showing it', async () => {
    const onCasesChanged = vi.fn();
    const first = session();
    const view = render(panel({ active: false, initialState: first as never, onCasesChanged }));
    await settle();
    expect(onCasesChanged).not.toHaveBeenCalled();

    view.rerender(panel({ active: false, initialState: session() as never, onCasesChanged }));
    await settle();
    expect(onCasesChanged).not.toHaveBeenCalled();
    view.rerender(panel({
      active: false,
      initialState: session({ data_revision: 4, records: 200, materialized_records: 200 }) as never,
      onCasesChanged,
    }));
    await settle();
    expect(onCasesChanged).toHaveBeenCalledTimes(1);
    expect(screen.getByText('120 received · 40 processing')).toBeTruthy();
    view.rerender(panel({
      active: false,
      initialState: session({ data_revision: 4, lifecycle: 'published' }) as never,
      onCasesChanged,
    }));
    await settle();
    expect(onCasesChanged).toHaveBeenCalledTimes(2);
    expect(requestTimes()).toEqual([]);
    expect(screen.getByText('120 received · 40 processing')).toBeTruthy();
    expect(announcement()).toBe('');
  });

  it('announces session changes and moves focus to a final status', async () => {
    const states: Array<{ state: unknown; announced: string; focused: boolean }> = [
      { state: session(), announced: '', focused: false },
      { state: session({ active_connections: 1 }), announced: '', focused: false },
      { state: session({ active_connections: 1, coverage: 'count_consistent' }), announced: 'A THOR sender is connected for live.', focused: false },
      { state: session({ health: 'degraded' }), announced: 'No THOR sender is connected for live.', focused: false },
      { state: session({ lifecycle: 'finalizing' }), announced: 'THOR Lens is sealing the received case for live.', focused: false },
      { state: session({ lifecycle: 'finalization_failed' }), announced: 'THOR Lens could not seal the received case for live.', focused: true },
      { state: session({ lifecycle: 'open' }), announced: 'No THOR sender is connected for live.', focused: false },
      { state: session({ lifecycle: 'receive_failed' }), announced: 'THOR Lens stopped receiving for live.', focused: false },
      { state: session({ lifecycle: 'published', case_name: undefined }), announced: 'The received case is sealed.', focused: true },
    ];
    answer = () => states[Math.min(requests.length - 1, states.length - 1)].state;
    render(panel());
    await settle();
    const seen: Array<{ announced: string; focused: boolean }> = [];
    for (let poll = 0; poll < states.length; poll += 1) {
      if (poll > 0) await nextPoll();
      const status = screen.getByText('Received case').parentElement;
      seen.push({ announced: announcement(), focused: document.activeElement === status });
      (document.activeElement as HTMLElement | null)?.blur();
    }

    expect(seen).toEqual(states.map(({ announced, focused }) => ({ announced, focused })));
  });
});

describe('NetworkIngestPanel launcher summary', () => {
  // The receiver status of /api/app-state, which the setup page passes as
  // initialState: its session leaves out the scan and source lists.
  function summary() {
    const state = session({ identified_scans: 1 });
    delete (state.session as { scans?: unknown }).scans;
    return state;
  }

  const scan = {
    scan_ref: 'scan-a',
    hostname: 'HOST-A',
    scan_id: 'scan-a',
    records: 2,
    first_received_at: '2026-08-24T12:00:00.000Z',
  };

  it('shows the received case only from its own poll, which lists the scans', async () => {
    let polls = 0;
    answer = () => {
      polls += 1;
      return polls === 1
        ? json({ error: 'receiver unavailable' }, 503, 'Service Unavailable')
        : session({ identified_scans: 1, scans: [scan] });
    };
    render(panel({ initialState: summary() as never }));
    expect(screen.queryByText('Loading the received case…')?.closest('[role="status"]')).toBeTruthy();
    expect(screen.queryByText('Received case')).toBeNull();

    // The first poll fails: the panel says so instead of an empty scan list.
    await settle();
    expect(screen.getByText(/Updates could not be refreshed/)).toBeTruthy();
    expect(screen.getByText('The received case appears once THOR Lens can load its scans.')).toBeTruthy();
    expect(screen.queryByText('Received case')).toBeNull();

    await advance(5_000);
    expect(requestTimes()).toEqual([0, 5_000]);
    expect(screen.getByText('Received case')).toBeTruthy();
    expect(screen.getByText('1 scan')).toBeTruthy();
    expect(screen.queryByText(/Loading the received case|appears once THOR Lens can load/)).toBeNull();
  });
});

describe('NetworkIngestPanel copy feedback timing', () => {
  it('shows the copy result for 3 s', async () => {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: vi.fn(async () => {}) },
    });
    render(panel());
    await settle();
    const copy = screen.getByRole('button', { name: 'Copy Linux THOR sender command' });
    fireEvent.click(copy);
    await settle();
    expect(copy.querySelector('.tabler-icon-check')).toBeTruthy();

    await advance(2_999);
    expect(copy.querySelector('.tabler-icon-check')).toBeTruthy();
    await advance(1);
    expect(copy.querySelector('.tabler-icon-copy')).toBeTruthy();
    expect(announcement()).toBe('THOR command copied.');
  });

  it('shows a failed copy for 3 s and restarts the time on another copy', async () => {
    let fail = true;
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: vi.fn(async () => { if (fail) throw new Error('denied'); }) },
    });
    // The section of Operations that shows the address above the command.
    render(panel({ section: 'setup' }));
    await settle();
    fireEvent.click(screen.getByRole('button', { name: 'Copy Linux THOR sender command' }));
    await settle();
    const failure = 'The command could not be copied automatically. Select and copy it manually.';
    expect(screen.queryByText(failure)).toBeTruthy();

    await advance(2_000);
    fail = false;
    fireEvent.click(screen.getByRole('button', { name: 'Copy THOR sender target' }));
    await settle();
    expect(screen.queryByText(failure)).toBeNull();
    const address = screen.getByRole('button', { name: 'Copy THOR sender target' });
    await advance(2_000);
    expect(address.querySelector('.tabler-icon-check')).toBeTruthy();
    await advance(1_000);
    expect(address.querySelector('.tabler-icon-copy')).toBeTruthy();
  });
});

describe('NetworkIngestPanel received scan rows', () => {
  function scan(scanRef: string, hostname: string, fields: Record<string, unknown> = {}) {
    return {
      scan_ref: scanRef,
      hostname,
      scan_id: scanRef,
      records: 2,
      first_received_at: '2026-08-24T12:00:00.000Z',
      ...fields,
    };
  }

  function renderedHosts(): string[] {
    return vi.mocked(getHostnameColor).mock.calls.map(([hostname]) => hostname).sort();
  }

  it('renders only the rows whose scan changed', async () => {
    const steady = [
      scan('scan-a', 'HOST-A'),
      scan('scan-b', 'HOST-B', { first_received_at: '2026-08-24T13:00:00.000Z' }),
      scan('scan-c', 'HOST-C', { first_received_at: '2026-08-24T14:00:00.000Z' }),
    ];
    answer = () => session({ scans: steady });
    vi.mocked(getHostnameColor).mockClear();
    render(panel());
    await settle();
    expect(renderedHosts()).toEqual(['HOST-A', 'HOST-B', 'HOST-C']);

    // A poll that changes one scan renders its row only.
    vi.mocked(getHostnameColor).mockClear();
    answer = () => session({
      scans: steady.map((entry) => (entry.scan_ref === 'scan-b' ? { ...entry, records: 3 } : entry)),
    });
    await nextPoll();
    expect(renderedHosts()).toEqual(['HOST-B']);

    // A poll without a change renders no row.
    vi.mocked(getHostnameColor).mockClear();
    await nextPoll();
    expect(renderedHosts()).toEqual([]);
  });
});
