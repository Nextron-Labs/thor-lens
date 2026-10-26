// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { act, cleanup, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { CaseMeta, NetworkIngestResponse, OperationsResponse } from '../api/types';
import { theme } from '../theme';
import { ServiceOperationsView } from './ServiceOperationsView';

// The view polls a fake server: every fetch goes to a route the test defines.
// Timers are faked, so a poll runs only when a test advances the clock.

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
  Element.prototype.scrollTo = () => {};
  Element.prototype.scrollIntoView = () => {};
});

// A handler answers with a body or a Response; one that throws is a network
// error.
type Handler = () => unknown;

let routes = new Map<string, Handler>();
let requests: string[] = [];
let unrouted: string[] = [];

function route(key: string, handler: Handler) {
  routes.set(key, handler);
}

function requestsTo(key: string): number {
  return requests.filter((request) => request === key).length;
}

function json(body: unknown, status = 200, statusText = 'OK'): Response {
  return new Response(JSON.stringify(body), {
    status,
    statusText,
    headers: { 'Content-Type': 'application/json' },
  });
}

function abortError(): DOMException {
  return new DOMException('The operation was aborted.', 'AbortError');
}

// Like the browser's fetch, an aborted request rejects at once.
async function fakeFetch(input: RequestInfo | URL, init: RequestInit = {}): Promise<Response> {
  const url = new URL(String(input), window.location.href);
  const key = `${(init.method ?? 'GET').toUpperCase()} ${url.pathname}`;
  requests.push(key);
  const { signal } = init;
  if (signal?.aborted) throw abortError();
  const handler = routes.get(key);
  if (!handler) {
    unrouted.push(key);
    return json({ error: `no test route for ${key}` }, 404, 'Not Found');
  }
  const body = handler();
  const reply = Promise.resolve(body instanceof Response ? body : json(body));
  if (!signal) return reply;
  return new Promise((resolve, reject) => {
    signal.addEventListener('abort', () => reject(abortError()), { once: true });
    reply.then(resolve, reject);
  });
}

const meta: CaseMeta = {
  case_name: 'case-a',
  source_file: 'case-a.jsonl',
  import_time: '2026-06-01T00:00:00Z',
  tool_version: 'test',
  input_lines: 10,
  parse_errors: 0,
  timeline_rows: 10,
  min_ts: '2026-05-01T00:00:00Z',
  max_ts: '2026-05-31T00:00:00Z',
  object_type_counts: {},
};

const operations: OperationsResponse = {
  case_name: 'case-a',
  case_storage_bytes: 2048,
  input_bytes: 1024,
  measured_at: '2026-06-01T00:00:00Z',
};

const receiver: NetworkIngestResponse = { enabled: false };

function serverError(): Response {
  return json({ error: 'service unavailable' }, 503, 'Service Unavailable');
}

function renderView() {
  render(
    <MantineProvider theme={theme} env="test">
      <ServiceOperationsView meta={meta} />
    </MantineProvider>,
  );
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

let pageHidden = false;

function setPageHidden(hidden: boolean) {
  pageHidden = hidden;
  act(() => {
    document.dispatchEvent(new Event('visibilitychange'));
  });
}

beforeEach(() => {
  routes = new Map();
  requests = [];
  unrouted = [];
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] });
  vi.stubGlobal('fetch', fakeFetch);
  pageHidden = false;
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => pageHidden });
  Object.defineProperty(document, 'visibilityState', {
    configurable: true,
    get: () => (pageHidden ? 'hidden' : 'visible'),
  });
  route('GET /api/operations', () => operations);
  route('GET /api/ingest', () => receiver);
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  expect(unrouted).toEqual([]);
});

describe('ServiceOperationsView case figures', () => {
  // Metadata from before timeline_timed_rows counts the timed rows as the
  // expanded rows minus the untimed ones.
  it.each([
    { name: 'the timed rows the case reports', counts: { timeline_timed_rows: 7, untimed_rows: 2 }, shown: '7' },
    { name: 'the rows older metadata has a time for', counts: { untimed_rows: 2 }, shown: '8' },
    { name: 'every row when older metadata reports no untimed rows', counts: {}, shown: '10' },
  ])('shows $name as timeline points', async ({ counts, shown }) => {
    render(
      <MantineProvider theme={theme} env="test">
        <ServiceOperationsView meta={{ ...meta, ...counts }} />
      </MantineProvider>,
    );
    await settle();
    expect(screen.getByText('Timeline points').nextElementSibling?.textContent).toBe(shown);
  });
});

describe('ServiceOperationsView poll', () => {
  it('polls once per interval after the page is hidden and shown while a request waits', async () => {
    renderView();
    await settle();
    expect(requestsTo('GET /api/operations')).toBe(1);

    // The next poll meets a network error, which the client retries after
    // 150 ms. The page is hidden and shown again before the retry.
    let networkErrors = 1;
    route('GET /api/operations', () => {
      if (networkErrors > 0) {
        networkErrors -= 1;
        throw new TypeError('Failed to fetch');
      }
      return operations;
    });
    await advance(5000);
    expect(requestsTo('GET /api/operations')).toBe(2);
    setPageHidden(true);
    await settle();
    setPageHidden(false);
    await settle();
    await advance(150);

    const polls = requestsTo('GET /api/operations');
    await advance(5000);
    expect(requestsTo('GET /api/operations') - polls).toBe(1);
    await advance(5000);
    expect(requestsTo('GET /api/operations') - polls).toBe(2);
  });

  it('backs off while no dashboard request is answered', async () => {
    route('GET /api/operations', () => serverError());
    route('GET /api/ingest', () => serverError());
    renderView();
    await settle();
    expect(requestsTo('GET /api/operations')).toBe(1);

    // After the first failure the poll waits 5 s, then 10, 20 and at most
    // 30 s.
    await advance(5000);
    expect(requestsTo('GET /api/operations')).toBe(2);
    await advance(9999);
    expect(requestsTo('GET /api/operations')).toBe(2);
    await advance(1);
    expect(requestsTo('GET /api/operations')).toBe(3);
    await advance(20_000);
    expect(requestsTo('GET /api/operations')).toBe(4);
    await advance(29_999);
    expect(requestsTo('GET /api/operations')).toBe(4);
    await advance(1);
    expect(requestsTo('GET /api/operations')).toBe(5);

    // An answer ends the back-off.
    route('GET /api/operations', () => operations);
    route('GET /api/ingest', () => receiver);
    await advance(30_000);
    expect(requestsTo('GET /api/operations')).toBe(6);
    await advance(5000);
    expect(requestsTo('GET /api/operations')).toBe(7);
  });
});

describe('ServiceOperationsView receiver status', () => {
  it('labels a receive failure Receiving stopped instead of Not accepting', async () => {
    route('GET /api/ingest', () => ({
      enabled: true,
      accepting: false,
      case_name: 'case-a',
      session: { case_name: 'case-a', lifecycle: 'receive_failed', active_connections: 0 },
    } satisfies NetworkIngestResponse));
    const view = render(
      <MantineProvider theme={theme} env="test">
        <ServiceOperationsView meta={meta} />
      </MantineProvider>,
    );
    await settle();

    const section = view.getByRole('region', { name: 'Network receiver' });
    expect(section.textContent).toContain('Receiving stopped');
    expect(section.textContent).not.toContain('Not accepting');
  });
});
