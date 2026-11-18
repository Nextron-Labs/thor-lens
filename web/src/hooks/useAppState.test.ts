// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type {
  CaseMeta,
  EventDetail,
  EventSummary,
  EventsResponse,
  ExclusionFilter,
  IngestTransportState,
  TimeBucket,
} from '../api/types';
import {
  calculateAutoBucketSize,
  calculateBucketSizeAvailability,
  estimateBucketCount,
  useAppState,
  type AppStateOptions,
  type BucketSizeAvailability,
  type Filters,
} from './useAppState';

describe('bucket size helpers', () => {
  it.each([
    ['minute', '2026-05-01T00:00:00Z', '2026-05-01T01:00:30Z', 61],
    ['hour', '2026-05-01T00:00:00Z', '2026-05-02T00:00:00Z', 24],
    ['day', '2026-05-01T00:00:00Z', '2026-05-03T12:00:00Z', 3],
    ['week', '2026-05-01T00:00:00Z', '2026-05-15T00:00:00Z', 2],
    // Months and years count the calendar units the range touches.
    ['month', '2026-01-31T00:00:00Z', '2026-02-01T00:00:00Z', 2],
    ['month', '2025-11-15T00:00:00Z', '2026-02-15T00:00:00Z', 4],
    ['year', '2025-12-31T00:00:00Z', '2026-01-01T00:00:00Z', 2],
  ] as const)('estimates %s buckets for %s .. %s', (size, from, to, expected) => {
    expect(estimateBucketCount(from, to, size)).toBe(expected);
  });

  it('counts one bucket for an empty, reversed or unreadable range', () => {
    expect(estimateBucketCount('2026-05-01T00:00:00Z', '2026-05-01T00:00:00Z', 'minute')).toBe(1);
    expect(estimateBucketCount('2026-05-02T00:00:00Z', '2026-05-01T00:00:00Z', 'hour')).toBe(1);
    expect(estimateBucketCount('not a date', '2026-05-01T00:00:00Z', 'day')).toBe(1);
  });

  it('offers the sizes that fit the bucket limit', () => {
    expect(calculateBucketSizeAvailability('2026-05-01T00:00:00Z', '2026-05-02T00:00:00Z', 400)).toEqual({
      minute: false,
      hour: true,
      day: true,
      week: true,
      month: true,
      year: true,
    });
    expect(calculateBucketSizeAvailability('2026-05-01T00:00:00Z', '2026-05-02T00:00:00Z', 1440)).toMatchObject({
      minute: true,
    });
  });

  it('offers every size while the range is open', () => {
    const all = { minute: true, hour: true, day: true, week: true, month: true, year: true };
    expect(calculateBucketSizeAvailability(undefined, '2026-05-02T00:00:00Z', 1)).toEqual(all);
    expect(calculateBucketSizeAvailability('2026-05-01T00:00:00Z', undefined, 1)).toEqual(all);
  });

  it('picks the finest available size, and years when nothing fits', () => {
    const none: BucketSizeAvailability = {
      minute: false,
      hour: false,
      day: false,
      week: false,
      month: false,
      year: false,
    };
    expect(calculateAutoBucketSize({ ...none, day: true, month: true })).toBe('day');
    expect(calculateAutoBucketSize({ ...none, week: true })).toBe('week');
    expect(calculateAutoBucketSize(none)).toBe('year');
  });
});

// The hook tests below drive the real API client against a fake `fetch`, so
// they pin the HTTP requests the Timeline sends: path, query parameters and
// order.

type Params = Record<string, string | string[]>;

interface SentRequest {
  method: string;
  path: string;
  params: Params;
  body?: unknown;
}

interface PendingRequest extends SentRequest {
  signal: AbortSignal | null;
  answered: boolean;
  respond(body: unknown, status?: number): void;
  reject(reason: unknown): void;
}

// A route's answer with a status other than 200.
class Reply {
  constructor(readonly status: number, readonly body: unknown) {}
}

type Route = (request: SentRequest) => unknown;

function createServer() {
  const requests: PendingRequest[] = [];
  const routes = new Map<string, Route>();
  const held = new Set<string>();
  let taken = 0;

  // `GET /api/event/*` matches every path below /api/event/.
  const matches = (pattern: string, key: string) => (
    pattern.endsWith('*') ? key.startsWith(pattern.slice(0, -1)) : pattern === key
  );
  const keyOf = (request: SentRequest) => `${request.method} ${request.path}`;
  const isHeld = (key: string) => [...held].some((pattern) => matches(pattern, key));

  const answer = (request: PendingRequest) => {
    const key = keyOf(request);
    const route = [...routes].find(([pattern]) => matches(pattern, key))?.[1];
    try {
      const body = route ? route(request) : {};
      if (body instanceof Reply) {
        request.respond(body.body, body.status);
      } else {
        request.respond(body);
      }
    } catch (error) {
      request.reject(error);
    }
  };

  const server = {
    // Real fetch rejects an aborted request. Turn this off to deliver an
    // answer that was already on its way when the hook aborted the request.
    rejectAborted: true,
    route(pattern: string, handler: Route) {
      routes.set(pattern, handler);
    },
    // Keep matching requests unanswered until the test answers them.
    hold(pattern: string) {
      held.add(pattern);
    },
    // The requests sent since the previous call.
    take(): SentRequest[] {
      const next = requests.slice(taken);
      taken = requests.length;
      return next.map(({ method, path, params, body }) => (
        body === undefined ? { method, path, params } : { method, path, params, body }
      ));
    },
    pending(pattern: string): PendingRequest[] {
      return requests.filter((request) => !request.answered && matches(pattern, keyOf(request)));
    },
    fetch: vi.fn((input: RequestInfo | URL, init: RequestInit = {}) => new Promise<Response>((resolve, reject) => {
      const url = new URL(String(input), 'http://localhost');
      const params: Params = {};
      for (const name of new Set(url.searchParams.keys())) {
        const values = url.searchParams.getAll(name);
        params[name] = values.length === 1 ? values[0] : values;
      }
      const request: PendingRequest = {
        method: (init.method ?? 'GET').toUpperCase(),
        path: url.pathname,
        params,
        body: typeof init.body === 'string' ? JSON.parse(init.body) : undefined,
        signal: init.signal ?? null,
        answered: false,
        respond(body, status = 200) {
          if (request.answered) return;
          request.answered = true;
          resolve({
            ok: status >= 200 && status < 300,
            status,
            statusText: status === 200 ? 'OK' : 'Internal Server Error',
            json: async () => body,
          } as Response);
        },
        reject(reason) {
          if (request.answered) return;
          request.answered = true;
          reject(reason);
        },
      };
      request.signal?.addEventListener('abort', () => {
        if (server.rejectAborted) {
          request.reject(new DOMException('The operation was aborted.', 'AbortError'));
        }
      });
      requests.push(request);
      if (!isHeld(keyOf(request))) {
        queueMicrotask(() => answer(request));
      }
    })),
  };
  return server;
}

const NOW = new Date('2026-06-10T12:00:00Z');
// The same window as the hook's built-in default, so the configuration answer
// changes nothing.
const CONFIG = { timeline_min_date: '2000-01-01T00:00:00Z', timeline_future_days: 7 };
const MIN_DATE = CONFIG.timeline_min_date;
// NOW plus the configured seven future days, without a zone designator.
const MAX_DATE = '2026-06-17T12:00:00';
const META = {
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
} satisfies CaseMeta;

// The default queries: the case's evidence (May 2026) inside the configured
// window fits 400 buckets by day.
const HISTOGRAM_SCOPE = { bucket: 'day', to: MAX_DATE, min_date: MIN_DATE };
const LIST_SCOPE = { min_date: MIN_DATE, max_date: MAX_DATE, include_untimed: 'true' };
const SORT = { sort_by: 'score', sort_direction: 'desc', limit: '100' };

const get = (path: string, params: Params = {}): SentRequest => ({ method: 'GET', path, params });
const histogram = (params: Params) => get('/api/buckets-by-type', params);
const scores = (params: Params) => get('/api/buckets-by-score', params);
const list = (params: Params) => get('/api/events', params);
const counts = (params: Params) => get('/api/filtered-counts', params);
// The newest observed evidence, which the range presets count back from.
const latest = (minDate = MIN_DATE, maxDate = MAX_DATE) => list({
  min_date: minDate,
  max_date: maxDate,
  time_kinds: 'NEXTRUN,UNTIMED',
  time_kind_mode: 'exclude',
  time_bases: 'scheduled,none',
  time_basis_mode: 'exclude',
  sort_by: 'timestamp',
  sort_direction: 'desc',
  limit: '1',
});
const detail = (eventId: string) => get(`/api/event/${eventId}`);
// The case-wide tag counts, with the origin of each tag.
const TAGS = get('/api/tags', { include: 'origin' });
const BOOTSTRAP = [
  get('/api/meta'),
  get('/api/config'),
  TAGS,
  get('/api/exclusion-filters'),
  get('/api/hostname-counts'),
];

function event(id: string, overrides: Partial<EventSummary> = {}): EventSummary {
  return {
    event_id: id,
    ts: '2026-05-10T10:00:00Z',
    ts_precision: 'second',
    object_type: 'file',
    time_kind: 'MODIFIED',
    title: id,
    entity: `C:\\${id}.exe`,
    score: 50,
    ...overrides,
  };
}

function eventDetail(id: string): EventDetail {
  return { ...event(id), object_id: `object-${id}`, raw_object: '{}', raw_reasons: '[]', raw_references: '[]' };
}

function page(events: EventSummary[], extra: Partial<EventsResponse> = {}): EventsResponse {
  return { events, total: events.length, hidden_by_time_range: 0, has_more: false, offset: 0, ...extra };
}

function bucket(name: string, total: number): TimeBucket {
  return { bucket: name, total, type_counts: { file: total }, max_score: 50 };
}

const ids = (events: EventSummary[]) => events.map((item) => item.event_id);

let server: ReturnType<typeof createServer>;

// Lets every answered request reach the hook and React render the result.
// Each round also runs the effects of the previous one.
async function settle() {
  for (let round = 0; round < 5; round += 1) {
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

// Runs a hook action and lets every request it causes finish, except the held
// ones. It does not wait for the action's own promise, which a held request
// keeps pending.
async function run(action: () => unknown) {
  act(() => {
    action();
  });
  await settle();
}

async function answer(request: PendingRequest, body: unknown) {
  act(() => request.respond(body));
  await settle();
}

async function mount(options: Partial<AppStateOptions> = {}) {
  const hook = renderHook((props: AppStateOptions) => useAppState(props), {
    initialProps: { caseName: 'case-a', timelineActive: true, ...options },
  });
  await settle();
  return hook;
}

describe('useAppState requests', () => {
  beforeEach(() => {
    vi.useFakeTimers({
      now: NOW,
      toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'],
    });
    server = createServer();
    server.route('GET /api/meta', () => META);
    server.route('GET /api/config', () => CONFIG);
    server.route('GET /api/tags', () => ({}));
    server.route('GET /api/exclusion-filters', () => []);
    server.route('GET /api/hostname-counts', () => ({}));
    server.route('GET /api/buckets-by-type', () => []);
    server.route('GET /api/buckets-by-score', () => []);
    server.route('GET /api/events', () => page([]));
    server.route('GET /api/filtered-counts', () => ({ object_types: {}, time_kinds: {} }));
    server.route('GET /api/event/*', (request) => eventDetail(request.path.split('/').pop() ?? ''));
    vi.stubGlobal('fetch', server.fetch);
  });

  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
    localStorage.clear();
  });

  describe('opening a case', () => {
    it('loads the case, the event list and the facet counts, then the histogram', async () => {
      const { result } = await mount();

      expect(server.take()).toEqual([
        ...BOOTSTRAP,
        list({ ...LIST_SCOPE, ...SORT }),
        counts(LIST_SCOPE),
        histogram(HISTOGRAM_SCOPE),
        latest(),
      ]);
      expect(result.current.meta).toEqual(META);
      expect(result.current.loading).toBe(false);
      expect(result.current.histogramRangeReady).toBe(true);
      expect(result.current.bucketSize).toBe('day');
    });

    it.each([
      ['an earlier start', { ...CONFIG, timeline_min_date: '2010-01-01T00:00:00Z' }, '2010-01-01T00:00:00Z', MAX_DATE],
      ['no future days', { ...CONFIG, timeline_future_days: 0 }, MIN_DATE, '2026-06-10T12:00:00'],
    ])('reloads the Timeline queries for a configured window with %s', async (_, config, minDate, maxDate) => {
      server.route('GET /api/config', () => config);
      await mount();

      // The histogram waits for the configured window.
      const window = { min_date: minDate, max_date: maxDate };
      expect(server.take()).toEqual([
        ...BOOTSTRAP,
        list({ ...LIST_SCOPE, ...SORT }),
        counts(LIST_SCOPE),
        histogram({ bucket: 'day', to: maxDate, min_date: minDate }),
        list({ ...window, include_untimed: 'true', ...SORT }),
        counts({ ...window, include_untimed: 'true' }),
        latest(minDate, maxDate),
      ]);
    });

    it.each([
      ['a THOR log', 'thor_log', 'observation'],
      ['a standard log', undefined, 'score'],
    ])('waits for metadata before using a stored observation sort (%s)', async (_, sourceFormat, sortBy) => {
      localStorage.setItem('thor-lens:event-sort:v2:case-a', JSON.stringify('observed-desc'));
      server.hold('GET /api/meta');
      const { result } = await mount();

      expect(server.take()).toEqual([...BOOTSTRAP, counts(LIST_SCOPE)]);
      expect(result.current.loading).toBe(true);

      await answer(server.pending('GET /api/meta')[0], { ...META, source_format: sourceFormat });
      expect(server.take()).toEqual([histogram(HISTOGRAM_SCOPE), list({ ...LIST_SCOPE, ...SORT, sort_by: sortBy }), latest()]);
      expect(result.current.loading).toBe(false);
    });

    it.each([
      '/api/config',
      '/api/tags',
      '/api/exclusion-filters',
      '/api/hostname-counts',
    ])('opens the case and keeps the other answers when %s fails', async (path) => {
      vi.spyOn(console, 'error').mockImplementation(() => {});
      vi.spyOn(console, 'warn').mockImplementation(() => {});
      const config = { timeline_min_date: '2010-01-01T00:00:00Z', timeline_future_days: 3 };
      const saved: ExclusionFilter[] = [
        { id: 1, pattern: 'noise.exe', filter_type: 'entity', created_at: '2026-06-01T00:00:00Z' },
      ];
      server.route('GET /api/config', () => config);
      server.route('GET /api/tags', () => ({ t1: 1 }));
      server.route('GET /api/exclusion-filters', () => saved);
      server.route('GET /api/hostname-counts', () => ({ 'host-1': 4 }));
      server.route(`GET ${path}`, () => new Reply(500, { error: 'busy' }));
      // A hidden Timeline sends no facet counts that would replace the
      // case-wide hostname counts.
      const { result } = await mount({ timelineActive: false });

      expect(result.current.meta).toEqual(META);
      expect(result.current.uiConfig).toEqual(path === '/api/config' ? CONFIG : config);
      expect(result.current.allTags).toEqual(path === '/api/tags' ? {} : { t1: 1 });
      expect(result.current.exclusionFilters).toEqual(path === '/api/exclusion-filters' ? [] : saved);
      expect(result.current.hostnameCounts).toEqual(path === '/api/hostname-counts' ? {} : { 'host-1': 4 });
    });

    it('shows the case-wide hostname counts while the Timeline is hidden', async () => {
      server.route('GET /api/hostname-counts', () => ({ 'host-1': 4, 'host-2': 1 }));
      const { result } = await mount({ timelineActive: false });

      expect(result.current.hostnameCounts).toEqual({ 'host-1': 4, 'host-2': 1 });
    });

    it('keeps the filtered hostname counts when the case-wide counts answer later', async () => {
      server.route('GET /api/filtered-counts', () => ({
        object_types: {},
        time_kinds: {},
        hostnames: { 'host-1': 2 },
      }));
      server.hold('GET /api/hostname-counts');
      const { result } = await mount();
      expect(result.current.hostnameCounts).toEqual({ 'host-1': 2 });

      await answer(server.pending('GET /api/hostname-counts')[0], { 'host-1': 5, 'host-2': 3 });
      expect(result.current.meta).toEqual(META);
      expect(result.current.hostnameCounts).toEqual({ 'host-1': 2 });
    });
  });

  describe('the first screen', () => {
    const STORED_SORT_KEYS = () => Object.keys(localStorage).filter((key) => key.includes('event-sort'));

    it('opens on the highest scores and stores nothing while no order was chosen', async () => {
      const { result } = await mount();

      expect(result.current.sortMode).toBe('score-desc');
      expect(server.take()).toContainEqual(list({ ...LIST_SCOPE, sort_by: 'score', sort_direction: 'desc', limit: '100' }));
      expect(STORED_SORT_KEYS()).toEqual([]);
    });

    it('keeps an order the analyst chose, also the time order', async () => {
      const first = await mount();
      await run(() => first.result.current.setSortMode('time-desc'));
      first.unmount();
      server.take();

      const { result } = await mount();

      expect(result.current.sortMode).toBe('time-desc');
      expect(server.take()).toContainEqual(list({ ...LIST_SCOPE, sort_by: 'timestamp', sort_direction: 'desc', limit: '100' }));
    });

    // Earlier versions stored the time order for every case they opened,
    // chosen or not. Any other stored order was a choice.
    it.each<[string, string, Record<string, string>]>([
      ['the time order it stored for every case', 'time-desc', { sort_by: 'score', sort_direction: 'desc' }],
      ['the oldest first it could only store on request', 'time-asc', { sort_by: 'timestamp', sort_direction: 'asc' }],
      ['the lowest scores first', 'score-asc', { sort_by: 'score', sort_direction: 'asc' }],
    ])('reads an earlier version\'s stored order: %s', async (_, stored, query) => {
      localStorage.setItem('thor-lens:event-sort:v2:case-a', JSON.stringify(stored));

      await mount();

      expect(server.take()).toContainEqual(list({ ...LIST_SCOPE, ...query, limit: '100' }));
    });

    describe('fitting the histogram', () => {
      // One day far from the rest holds the axis open: 200 of 201 points
      // lie on two days at the end of the 21 days the bars span.
      const BARS = [bucket('2026-05-01T00:00:00Z', 1), bucket('2026-05-20T00:00:00Z', 100), bucket('2026-05-21T00:00:00Z', 100)];
      const FITTED = { from: '2026-05-20T00:00:00', to: '2026-05-21T23:59:59.999999999' };

      it('asks again for the stretch that holds the evidence, with finer bars', async () => {
        server.route('GET /api/buckets-by-type', () => BARS);
        const { result } = await mount();

        expect(server.take().filter(({ path }) => path === '/api/buckets-by-type')).toEqual([
          histogram(HISTOGRAM_SCOPE),
          histogram({ bucket: 'hour', ...FITTED, min_date: MIN_DATE }),
        ]);
        expect(result.current.bucketSize).toBe('hour');
        expect(result.current.histogramLoading).toBe(false);
      });

      it('fits the filtered result and draws the baseline over the same stretch', async () => {
        const { result } = await mount();
        server.take();
        server.route('GET /api/buckets-by-type', (request) => (request.params.min_score ? BARS : []));

        await run(() => result.current.resetFilters({ minScore: 70 }));

        expect(server.take().filter(({ path }) => path === '/api/buckets-by-type')).toEqual([
          histogram({ ...HISTOGRAM_SCOPE, min_score: '70' }),
          histogram(HISTOGRAM_SCOPE),
          histogram({ bucket: 'hour', ...FITTED, min_score: '70', min_date: MIN_DATE }),
          histogram({ bucket: 'hour', ...FITTED, min_date: MIN_DATE }),
        ]);
      });

      it('fits the score histogram by its timeline points', async () => {
        const { result } = await mount();
        await run(() => result.current.setHistogramMode('score'));
        server.take();
        server.route('GET /api/buckets-by-score', (request) => (
          request.params.min_score
            ? BARS.map(({ bucket: name, total }) => ({ bucket: name, count: total, sum_score: total, max_score: 50 }))
            : []
        ));

        await run(() => result.current.resetFilters({ minScore: 70 }));

        expect(server.take().filter(({ path }) => path === '/api/buckets-by-score').slice(2)).toEqual([
          scores({ bucket: 'hour', ...FITTED, min_score: '70', min_date: MIN_DATE }),
          scores({ bucket: 'hour', ...FITTED, min_date: MIN_DATE }),
        ]);
      });

      it('counts the date window once for what the fitted axis leaves out', async () => {
        server.route('GET /api/buckets-by-type', () => BARS);
        const { result } = await mount();

        expect(result.current.histogramFit).toMatchObject({ ...FITTED, selectedPoints: 201, windowPoints: 201 });
      });

      it('fits again when the saved exclusions change the result', async () => {
        server.route('GET /api/buckets-by-type', () => BARS);
        let saved: ExclusionFilter[] = [];
        server.route('GET /api/exclusion-filters', () => saved);
        server.route('POST /api/exclusion-filters', () => {
          saved = [{ id: 7, pattern: 'x', filter_type: 'entity', created_at: '' }];
          return saved[0];
        });
        const { result } = await mount();
        server.take();

        await run(() => result.current.addExclusionFilter('x', 'entity'));

        expect(server.take().filter(({ path }) => path === '/api/buckets-by-type')).toEqual([
          histogram(HISTOGRAM_SCOPE),
          histogram({ bucket: 'hour', ...FITTED, min_date: MIN_DATE }),
        ]);
      });

      it('leaves the list and a range the analyst set alone', async () => {
        server.route('GET /api/buckets-by-type', () => BARS);
        const { result } = await mount();
        server.take();
        await run(() => result.current.resetFilters({ minScore: 70 }));
        const requests = server.take();
        expect(requests.filter(({ path }) => path === '/api/events').map(({ params }) => params.from)).toEqual([undefined]);

        const range = { from: '2026-05-02T00:00:00', to: '2026-05-03T00:00:00' };
        await run(() => result.current.setFilters((filters) => ({ ...filters, ...range })));

        expect(server.take().filter(({ path }) => path === '/api/buckets-by-type').map(({ params }) => [params.from, params.to]))
          .toEqual([[range.from, range.to], [range.from, range.to]]);
      });

      it('does not fit the bars of a case that is still receiving data', async () => {
        server.route('GET /api/meta', () => ({
          ...META,
          ingestion: { network_received: true, lifecycle: 'open' },
        }));
        server.route('GET /api/buckets-by-type', () => BARS);

        await mount();

        expect(server.take().filter(({ path }) => path === '/api/buckets-by-type')).toEqual([histogram(HISTOGRAM_SCOPE)]);
      });
    });
  });

  describe('filters', () => {
    const ALL_FILTERS: Filters = {
      from: '2026-05-01T00:00:00',
      to: '2026-05-02T00:00:00',
      search: 'mimikatz',
      selectedTypes: ['file', 'process'],
      objectTypeMode: 'exclude',
      selectedTimeKinds: ['MODIFIED'],
      timeKindMode: 'exclude',
      selectedTimeBases: ['event'],
      timeBasisMode: 'exclude',
      selectedRecordKinds: ['finding'],
      detectionBearing: true,
      selectedTags: ['a,b', 'c'],
      tagLogic: 'and',
      bookmarkedBy: ['human'],
      taggedBy: ['agent'],
      commentedBy: ['human', 'agent'],
      minScore: 60,
      selectedHostnames: ['host-1', 'host-2'],
      selectedScanStates: ['complete', 'partial'],
    };
    const ALL_PARAMS = {
      from: '2026-05-01T00:00:00',
      to: '2026-05-02T00:00:00',
      object_types: 'file,process',
      object_type_mode: 'exclude',
      time_kinds: 'MODIFIED',
      time_kind_mode: 'exclude',
      time_bases: 'event',
      time_basis_mode: 'exclude',
      record_kinds: 'finding',
      detection_bearing: 'true',
      q: 'mimikatz',
      tag: ['a,b', 'c'],
      tag_logic: 'and',
      bookmarked_by: 'human',
      tagged_by: 'agent',
      commented_by: 'human,agent',
      min_score: '60',
      hostnames: 'host-1,host-2',
      scan_states: 'complete,partial',
    };

    it.each([
      ['count', histogram],
      ['score', scores],
    ] as const)('sends every filter with the %s histogram, the event list, its pages and the facet counts', async (mode, histogramRequest) => {
      server.route('GET /api/events', (request) => page([event(request.params.offset ? 'e2' : 'e1')], {
        has_more: !request.params.offset,
      }));
      const { result } = await mount();
      await run(() => result.current.setHistogramMode(mode));
      server.take();

      await run(() => result.current.resetFilters(ALL_FILTERS));

      // The range is one day: hourly buckets. The second histogram request is
      // the unfiltered baseline. Search, tags and pins include outliers, so
      // the list drops the configured window.
      expect(server.take()).toEqual([
        histogramRequest({ bucket: 'hour', ...ALL_PARAMS, min_date: MIN_DATE }),
        histogramRequest({ bucket: 'hour', from: ALL_PARAMS.from, to: ALL_PARAMS.to, min_date: MIN_DATE }),
        list({ ...ALL_PARAMS, ...SORT }),
        counts(ALL_PARAMS),
      ]);

      await run(() => result.current.loadMoreEvents());
      expect(server.take()).toEqual([list({ ...ALL_PARAMS, ...SORT, offset: '1' })]);
      expect(ids(result.current.events)).toEqual(['e1', 'e2']);
    });

    it.each(Object.keys(ALL_FILTERS) as (keyof Filters)[])('reloads every query when only %s changes', async (field) => {
      const { result } = await mount();
      server.take();

      await run(() => result.current.resetFilters({ [field]: ALL_FILTERS[field] }));

      const paths = new Set(server.take().map((request) => request.path));
      expect(paths).toEqual(new Set(['/api/buckets-by-type', '/api/events', '/api/filtered-counts']));
    });

    it('keeps the configured window and untimed rows for filters without outliers', async () => {
      const { result } = await mount();
      server.take();

      await run(() => result.current.resetFilters({
        selectedTypes: ['file'],
        selectedTimeKinds: ['CREATED'],
        selectedTimeBases: ['event'],
        selectedHostnames: ['host-1'],
      }));

      const filter = {
        object_types: 'file',
        object_type_mode: 'include',
        time_kinds: 'CREATED',
        time_kind_mode: 'include',
        time_bases: 'event',
        time_basis_mode: 'include',
        hostnames: 'host-1',
      };
      expect(server.take()).toEqual([
        histogram({ ...HISTOGRAM_SCOPE, ...filter }),
        histogram(HISTOGRAM_SCOPE),
        list({ ...LIST_SCOPE, ...filter, ...SORT }),
        counts({ ...LIST_SCOPE, ...filter }),
      ]);
    });

    it.each<[string, Partial<Filters>]>([
      ['search', { search: 'x' }],
      ['tags', { selectedTags: ['t1'] }],
      ['bookmarks', { bookmarkedBy: ['human'] }],
      ['tagged by', { taggedBy: ['agent'] }],
      ['comments', { commentedBy: ['human'] }],
      ['untimed rows', { selectedTimeKinds: ['UNTIMED'] }],
      ['rows whose timestamp cannot be stored', { selectedTimeKinds: ['INVALID_OUT_OF_RANGE'] }],
      ['messages', { selectedRecordKinds: ['message'] }],
      ['detections', { detectionBearing: true }],
      ['rows without a timeline time', { selectedTimeBases: ['none'] }],
    ])('includes outliers for %s', async (_, overrides) => {
      const { result } = await mount();
      server.take();

      await run(() => result.current.resetFilters(overrides));

      const sent = server.take();
      for (const request of sent.filter((item) => item.path !== '/api/buckets-by-type')) {
        expect(request.params).not.toHaveProperty('min_date');
        expect(request.params).not.toHaveProperty('max_date');
        expect(request.params).toHaveProperty('include_untimed', 'true');
      }
      expect(sent.map((item) => item.path)).toEqual([
        '/api/buckets-by-type',
        '/api/buckets-by-type',
        '/api/events',
        '/api/filtered-counts',
      ]);
    });

    it.each<[string, Partial<Filters>]>([
      ['excluded untimed rows', { selectedTimeKinds: ['UNTIMED'], timeKindMode: 'exclude' }],
      ['excluded rows without a timeline time', { selectedTimeBases: ['none'], timeBasisMode: 'exclude' }],
      ['assessments', { selectedRecordKinds: ['assessment'] }],
    ])('keeps the configured window for %s', async (_, overrides) => {
      const { result } = await mount();
      server.take();

      await run(() => result.current.resetFilters(overrides));

      const listRequest = server.take().find((item) => item.path === '/api/events');
      expect(listRequest?.params).toMatchObject(LIST_SCOPE);
    });

    it('applies typed search text after a pause, and Enter at once', async () => {
      const { result } = await mount();
      server.take();

      await run(() => result.current.setFilters((current) => ({ ...current, search: 'cmd' })));
      await advance(299);
      expect(server.take()).toEqual([]);

      await advance(1);
      const searched = { include_untimed: 'true', q: 'cmd' };
      expect(server.take()).toEqual([
        histogram({ ...HISTOGRAM_SCOPE, q: 'cmd' }),
        histogram(HISTOGRAM_SCOPE),
        list({ ...searched, ...SORT }),
        counts(searched),
      ]);

      await run(() => result.current.setFilters((current) => ({ ...current, search: 'cmd.exe' })));
      await run(() => result.current.submitSearch());
      expect(server.take()).toEqual([
        histogram({ ...HISTOGRAM_SCOPE, q: 'cmd.exe' }),
        histogram(HISTOGRAM_SCOPE),
        list({ ...searched, q: 'cmd.exe', ...SORT }),
        counts({ ...searched, q: 'cmd.exe' }),
      ]);
      await advance(300);
      expect(server.take()).toEqual([]);

      // With nothing pending, Enter reruns the event list only.
      await run(() => result.current.submitSearch());
      expect(server.take()).toEqual([list({ ...searched, q: 'cmd.exe', ...SORT })]);
    });

    it('applies a pivot search with the other filters at once', async () => {
      const { result } = await mount();
      server.take();

      await run(() => result.current.applySearch('evil'));

      const searched = { include_untimed: 'true', q: 'evil' };
      expect(server.take()).toEqual([
        histogram({ ...HISTOGRAM_SCOPE, q: 'evil' }),
        histogram(HISTOGRAM_SCOPE),
        list({ ...searched, ...SORT }),
        counts(searched),
      ]);
    });

    it('reloads the event list and the facet counts, not the histogram, for a brush selection', async () => {
      const { result } = await mount();
      server.take();

      const brush = { from: '2026-05-03T00:00:00', to: '2026-05-04T00:00:00' };
      await run(() => result.current.setBrushSelection(brush));
      const window = { ...brush, min_date: MIN_DATE, max_date: MAX_DATE };
      expect(server.take()).toEqual([list({ ...window, ...SORT }), counts(window)]);

      // Moving one edge of the brush is enough.
      await run(() => result.current.setBrushSelection({ ...brush, from: '2026-05-02T00:00:00' }));
      const earlier = { ...window, from: '2026-05-02T00:00:00' };
      expect(server.take()).toEqual([list({ ...earlier, ...SORT }), counts(earlier)]);
      await run(() => result.current.setBrushSelection({ ...brush, from: '2026-05-02T00:00:00', to: '2026-05-05T00:00:00' }));
      const wider = { ...earlier, to: '2026-05-05T00:00:00' };
      expect(server.take()).toEqual([list({ ...wider, ...SORT }), counts(wider)]);

      await run(() => result.current.setBrushSelection(null));
      expect(server.take()).toEqual([list({ ...LIST_SCOPE, ...SORT }), counts(LIST_SCOPE)]);
    });

    it('lets the brush selection override the filter range of the list and the counts', async () => {
      const { result } = await mount();
      server.take();

      const brush = { from: '2026-05-03T00:00:00', to: '2026-05-04T00:00:00' };
      act(() => {
        result.current.setFilters((current) => ({ ...current, from: '2026-05-01T00:00:00', to: '2026-05-08T00:00:00' }));
        result.current.setBrushSelection(brush);
      });
      // The loaded histogram is for another range until the new one answers.
      expect(result.current.histogramRangeReady).toBe(false);
      await settle();
      expect(result.current.histogramRangeReady).toBe(true);

      const window = { ...brush, min_date: MIN_DATE, max_date: MAX_DATE };
      expect(server.take()).toEqual([
        histogram({ bucket: 'hour', from: '2026-05-01T00:00:00', to: '2026-05-08T00:00:00', min_date: MIN_DATE }),
        list({ ...window, ...SORT }),
        counts(window),
      ]);
    });

    it('widens every query to the case bounds when outliers are forced in', async () => {
      const { result } = await mount();
      server.take();

      act(() => result.current.setForceIncludeOutliers(true));
      expect(result.current.histogramRangeReady).toBe(false);
      await settle();
      expect(result.current.histogramRangeReady).toBe(true);

      // 2026-05-01 .. 2026-05-31 fits 400 buckets by day.
      expect(server.take()).toEqual([
        histogram({ bucket: 'day', to: META.max_ts, min_date: META.min_ts }),
        list({ include_untimed: 'true', ...SORT }),
        counts({ include_untimed: 'true' }),
      ]);
      expect(result.current.caseRangeMinDate).toBe(META.min_ts);
      expect(result.current.caseRangeMaxDate).toBe(META.max_ts);
    });

    it('reloads everything when the saved exclusions change', async () => {
      let saved: ExclusionFilter[] = [];
      server.route('GET /api/exclusion-filters', () => saved);
      server.route('POST /api/exclusion-filters', () => {
        saved = [{ id: 7, pattern: 'evil.exe', filter_type: 'entity', created_at: '2026-06-10T12:00:00Z' }];
        return { id: 7, created: true };
      });
      server.route('DELETE /api/exclusion-filters/7', () => {
        saved = [];
        return {};
      });
      const { result } = await mount();
      server.take();

      let added: Promise<ExclusionFilter | undefined> | undefined;
      await run(() => {
        added = result.current.addExclusionFilter(' evil.exe ');
      });
      expect(await added).toEqual(saved[0]);
      expect(server.take()).toEqual([
        { method: 'POST', path: '/api/exclusion-filters', params: {}, body: { pattern: 'evil.exe', filter_type: 'entity' } },
        get('/api/exclusion-filters'),
        histogram(HISTOGRAM_SCOPE),
        list({ ...LIST_SCOPE, ...SORT }),
        counts(LIST_SCOPE),
      ]);

      await run(() => result.current.removeExclusionFilter(7));
      expect(server.take()).toEqual([
        { method: 'DELETE', path: '/api/exclusion-filters/7', params: {} },
        get('/api/exclusion-filters'),
        histogram(HISTOGRAM_SCOPE),
        list({ ...LIST_SCOPE, ...SORT }),
        counts(LIST_SCOPE),
      ]);
    });

    it('resends only the requests a change reaches', async () => {
      const { result } = await mount();
      const brush = { from: '2026-05-03T00:00:00', to: '2026-05-04T00:00:00' };
      await run(() => result.current.setBrushSelection(brush));
      server.take();

      // The brush sets the window of the list and the counts: a new filter
      // range changes the histogram alone.
      await run(() => result.current.setFilters((current) => ({
        ...current,
        from: '2026-05-01T00:00:00',
        to: '2026-05-08T00:00:00',
      })));
      expect(server.take()).toEqual([
        histogram({ bucket: 'hour', from: '2026-05-01T00:00:00', to: '2026-05-08T00:00:00', min_date: MIN_DATE }),
      ]);
    });

    it('sends nothing for a filter update that changes no query', async () => {
      const { result } = await mount();
      server.take();

      await run(() => result.current.setFilters((current) => ({ ...current, selectedTags: [], taggedBy: [] })));
      expect(server.take()).toEqual([]);
    });
  });

  describe('sort and histogram controls', () => {
    it('reloads only the event list when the sort changes', async () => {
      const { result } = await mount();
      server.take();

      await run(() => result.current.setSortMode('score-asc'));
      expect(server.take()).toEqual([
        list({ ...LIST_SCOPE, ...SORT, sort_by: 'score', sort_direction: 'asc' }),
      ]);

      await run(() => result.current.setSortMode('time-asc'));
      expect(server.take()).toEqual([list({ ...LIST_SCOPE, ...SORT, sort_by: 'timestamp', sort_direction: 'asc' })]);

      // A standard-log case has no observation time: the default order applies.
      await run(() => result.current.setSortMode('observed-desc'));
      expect(result.current.sortMode).toBe('score-desc');
      expect(server.take()).toEqual([list({ ...LIST_SCOPE, ...SORT })]);
    });

    it('reloads only the histogram for another bucket size', async () => {
      const { result } = await mount();
      server.take();

      act(() => result.current.setBucketSizeOverride('year'));
      expect(result.current.histogramRangeReady).toBe(false);
      await settle();
      expect(server.take()).toEqual([histogram({ ...HISTOGRAM_SCOPE, bucket: 'year' })]);
      expect(result.current.bucketSize).toBe('year');
      expect(result.current.histogramRangeReady).toBe(true);

      // Minutes do not fit the range: Auto applies at once and nothing reloads
      // for the rejected choice.
      await run(() => result.current.setBucketSizeOverride('minute'));
      expect(result.current.bucketSizeOverride).toBe('auto');
      expect(server.take()).toEqual([histogram(HISTOGRAM_SCOPE)]);

      await run(() => result.current.setHistogramMaxBuckets(10_000));
      expect(server.take()).toEqual([histogram({ ...HISTOGRAM_SCOPE, bucket: 'hour' })]);
    });

    it('loads the score histogram only while it is shown', async () => {
      const scoreBucket = { bucket: '2026-05', max_score: 80, sum_score: 160, count: 2 };
      server.route('GET /api/buckets-by-score', () => [scoreBucket]);
      const { result } = await mount();
      server.take();

      act(() => result.current.setHistogramMode('score'));
      expect(result.current.histogramRangeReady).toBe(false);
      await settle();
      expect(server.take()).toEqual([scores(HISTOGRAM_SCOPE)]);
      expect(result.current.scoreBuckets).toEqual([scoreBucket]);
      expect(result.current.histogramRangeReady).toBe(true);

      await run(() => result.current.resetFilters({ selectedTypes: ['file'] }));
      const filter = { object_types: 'file', object_type_mode: 'include' };
      expect(server.take()).toEqual([
        scores({ ...HISTOGRAM_SCOPE, ...filter }),
        scores(HISTOGRAM_SCOPE),
        list({ ...LIST_SCOPE, ...filter, ...SORT }),
        counts({ ...LIST_SCOPE, ...filter }),
      ]);

      await run(() => result.current.setHistogramMode('count'));
      expect(server.take()).toEqual([
        histogram({ ...HISTOGRAM_SCOPE, ...filter }),
        histogram(HISTOGRAM_SCOPE),
      ]);
    });

    it('marks the histogram ready only for the range it loaded', async () => {
      const { result } = await mount();
      server.take();
      server.hold('GET /api/buckets-by-type');

      const from = '2010-01-01T00:00:00Z';
      act(() => result.current.setFilters((current) => ({ ...current, from })));
      expect(result.current.histogramRangeReady).toBe(false);
      await settle();
      await answer(server.pending('GET /api/buckets-by-type')[0], []);
      expect(result.current.histogramRangeReady).toBe(true);

      const config = { ...CONFIG, timeline_min_date: '2005-01-01T00:00:00Z' };
      await run(() => result.current.saveSettings(config));
      expect(result.current.histogramRangeReady).toBe(false);
      await answer(server.pending('GET /api/buckets-by-type')[0], []);
      expect(result.current.histogramRangeReady).toBe(true);

      // A start date excludes the untimed rows. 2010 .. the end of the
      // evidence fits 400 buckets by month.
      const before = { from, min_date: MIN_DATE, max_date: MAX_DATE };
      const after = { ...before, min_date: config.timeline_min_date };
      expect(server.take()).toEqual([
        histogram({ ...HISTOGRAM_SCOPE, bucket: 'month', from }),
        list({ ...before, ...SORT }),
        counts(before),
        { method: 'POST', path: '/api/config', params: {}, body: config },
        histogram({ ...HISTOGRAM_SCOPE, bucket: 'month', from, min_date: config.timeline_min_date }),
        list({ ...after, ...SORT }),
        counts(after),
        latest(config.timeline_min_date),
      ]);
    });

    it('retries the visible histogram and the facet counts', async () => {
      const { result } = await mount();
      server.take();

      await run(() => result.current.retryHistogram());
      await run(() => result.current.retryFacetCounts());
      await run(() => result.current.setHistogramMode('score'));
      await run(() => result.current.retryHistogram());
      expect(server.take()).toEqual([
        histogram(HISTOGRAM_SCOPE),
        counts(LIST_SCOPE),
        scores(HISTOGRAM_SCOPE),
        scores(HISTOGRAM_SCOPE),
      ]);
    });
  });

  describe('histogram bar size', () => {
    const histogramRequests = () => server.take().filter((request) => request.path === '/api/buckets-by-type');

    it('sizes the bars from the case evidence inside the configured window', async () => {
      const { result } = await mount();

      // The evidence spans May 2026, which fits 400 buckets by day. The
      // configured window from 2000 would need months.
      expect(result.current.bucketSize).toBe('day');
      expect(histogramRequests()).toEqual([histogram({ bucket: 'day', to: MAX_DATE, min_date: MIN_DATE })]);
    });

    it.each([
      // 2000-01-01 .. 2000-01-20 fits days, not hours (456).
      ['starts before the window', '1990-01-01T00:00:00Z', '2000-01-20T00:00:00Z', 'day'],
      // 2026-06-12 .. MAX_DATE fits hours.
      ['ends after the window', '2026-06-12T00:00:00Z', '2099-01-01T00:00:00Z', 'hour'],
      // Nothing to size from inside the window: the window sizes the bars.
      ['lies outside the window', '1995-01-01T00:00:00Z', '1996-01-01T00:00:00Z', 'month'],
    ])('keeps the bars inside the configured window when the evidence %s', async (_, minTs, maxTs, bucketSize) => {
      server.route('GET /api/meta', () => ({ ...META, min_ts: minTs, max_ts: maxTs }));
      const { result } = await mount();

      expect(result.current.bucketSize).toBe(bucketSize);
      expect(histogramRequests()).toEqual([histogram({ bucket: bucketSize, to: MAX_DATE, min_date: MIN_DATE })]);
    });

    it('waits for the case metadata before it loads the histogram', async () => {
      server.hold('GET /api/meta');
      const { result } = await mount();

      expect(server.take()).toEqual([...BOOTSTRAP, list({ ...LIST_SCOPE, ...SORT }), counts(LIST_SCOPE)]);
      expect(result.current.histogramLoading).toBe(true);

      await answer(server.pending('GET /api/meta')[0], META);
      expect(server.take()).toEqual([histogram({ bucket: 'day', to: MAX_DATE, min_date: MIN_DATE }), latest()]);
      expect(result.current.histogramLoading).toBe(false);
    });
  });

  describe('event list', () => {
    it('appends the next page at the loaded offset and stops at the end', async () => {
      server.route('GET /api/events', (request) => (request.params.offset
        ? page([event('e3'), event('e4'), event('e5')], { offset: 3, total: 5 })
        : page([event('e1'), event('e2'), event('e3')], { has_more: true, total: 5 })));
      const { result } = await mount();
      await run(() => result.current.selectEvent(result.current.events[0]));
      server.take();

      await run(() => result.current.loadMoreEvents());

      // A page never carries the selection.
      expect(server.take()).toEqual([list({ ...LIST_SCOPE, ...SORT, offset: '3' })]);
      expect(ids(result.current.events)).toEqual(['e1', 'e2', 'e3', 'e4', 'e5']);
      expect(result.current.hasMore).toBe(false);
      expect(result.current.loadingMore).toBe(false);
      expect(result.current.totalEvents).toBe(5);

      await run(() => result.current.loadMoreEvents());
      expect(server.take()).toEqual([]);
    });

    it('pages on from the offset the server anchored the first page at', async () => {
      const rows = Array.from({ length: 44 }, (_, index) => event(`e${index}`));
      server.route('GET /api/events', (request) => {
        // The first page as the server anchors it on a selected event.
        if (!request.params.offset) return page(rows.slice(40, 42), { offset: 40, has_more: true });
        const offset = Number(request.params.offset);
        const limit = Number(request.params.limit);
        return page(rows.slice(offset, offset + limit), { offset, has_more: offset + limit < rows.length });
      });
      server.route('POST /api/event/*', () => ({ created: true }));
      const { result, rerender } = await mount();
      server.take();

      await run(() => result.current.loadMoreEvents());
      expect(server.take()).toEqual([list({ ...LIST_SCOPE, ...SORT, offset: '42' })]);
      expect(ids(result.current.events)).toEqual(['e40', 'e41', 'e42', 'e43']);

      // A reload reads the loaded rows again from the same offset.
      rerender({ caseName: 'case-a', timelineActive: false });
      await settle();
      await run(() => result.current.addTagToEvent('e1', 'seen'));
      server.take();
      rerender({ caseName: 'case-a', timelineActive: true });
      await settle();
      expect(server.take().filter((request) => request.path === '/api/events')).toEqual([
        list({ ...LIST_SCOPE, ...SORT, offset: '40' }),
      ]);
    });

    it('requests one page at a time', async () => {
      server.route('GET /api/events', () => page([event('e1')], { has_more: true }));
      const { result } = await mount();
      server.take();
      server.hold('GET /api/events');

      await run(() => {
        void result.current.loadMoreEvents();
        void result.current.loadMoreEvents();
      });
      const [nextPage] = server.pending('GET /api/events');
      expect(server.take()).toEqual([list({ ...LIST_SCOPE, ...SORT, offset: '1' })]);
      expect(nextPage.signal?.aborted).toBe(false);
    });

    it('requests no page while the event list loads', async () => {
      server.route('GET /api/events', () => page([event('e1')], { has_more: true }));
      const { result } = await mount();
      server.hold('GET /api/events');
      await run(() => result.current.resetFilters({ minScore: 40 }));
      server.take();

      await run(() => result.current.loadMoreEvents());
      expect(server.take()).toEqual([]);
      expect(result.current.loadingMore).toBe(false);
    });

    it('starts again at the first page after a filter change', async () => {
      server.route('GET /api/events', (request) => (request.params.offset
        ? page([event('e3')], { offset: 2, has_more: true })
        : page([event('e1'), event('e2')], { has_more: true })));
      const { result } = await mount();
      await run(() => result.current.loadMoreEvents());
      server.take();

      await run(() => result.current.resetFilters({ minScore: 40 }));
      await run(() => result.current.loadMoreEvents());

      const requests = server.take().filter((request) => request.path === '/api/events');
      expect(requests.map((request) => request.params.offset)).toEqual([undefined, '2']);
      expect(ids(result.current.events)).toEqual(['e1', 'e2', 'e3']);
    });

    it('keeps the selected event in the list query and drops it when it no longer matches', async () => {
      server.route('GET /api/events', () => page([event('e1'), event('e2')]));
      const { result } = await mount();
      server.take();

      await run(() => result.current.selectEvent(result.current.events[0]));
      expect(server.take()).toEqual([detail('e1')]);
      expect(result.current.selectedEvent?.event_id).toBe('e1');
      expect(result.current.eventDetail?.event_id).toBe('e1');
      expect(result.current.showDetailPanel).toBe(true);

      // A reload refreshes the selected row from the new page.
      server.route('GET /api/events', () => page([event('e1', { tags: ['seen'] }), event('e2')]));
      await run(() => result.current.resetFilters({ minScore: 40 }));
      const selection = { selected_event_id: 'e1', selected_event_ts: '2026-05-10T10:00:00Z' };
      expect(server.take()).toEqual([
        histogram({ ...HISTOGRAM_SCOPE, min_score: '40' }),
        histogram(HISTOGRAM_SCOPE),
        list({ ...LIST_SCOPE, min_score: '40', ...selection, ...SORT }),
        counts({ ...LIST_SCOPE, min_score: '40' }),
      ]);
      expect(result.current.selectedEvent?.tags).toEqual(['seen']);

      server.route('GET /api/events', () => page([event('e2')], { selected_event_matches: false }));
      await run(() => result.current.resetFilters({ minScore: 70 }));
      expect(result.current.selectedEvent).toBeNull();
      expect(result.current.eventDetail).toBeNull();
      expect(result.current.showDetailPanel).toBe(false);
    });

    it('moves the selection with the next and previous rows', async () => {
      server.route('GET /api/events', () => page([event('e1'), event('e2')]));
      const { result } = await mount();
      server.take();

      await run(() => result.current.selectNext());
      await run(() => result.current.selectNext());
      await run(() => result.current.selectNext());
      await run(() => result.current.selectPrev());
      expect(server.take()).toEqual([detail('e1'), detail('e2'), detail('e1')]);
    });
  });

  describe('refreshes', () => {
    it('refreshData reloads every query, the tags, the exclusion filters and the selected event', async () => {
      server.route('GET /api/events', () => page([event('e1')]));
      const { result } = await mount();
      await run(() => result.current.selectEvent(result.current.events[0]));
      server.take();

      await run(() => result.current.refreshData());
      expect(server.take()).toEqual([
        list({ ...LIST_SCOPE, selected_event_id: 'e1', selected_event_ts: '2026-05-10T10:00:00Z', ...SORT }),
        counts(LIST_SCOPE),
        histogram(HISTOGRAM_SCOPE),
        TAGS,
        get('/api/exclusion-filters'),
        detail('e1'),
      ]);
    });

    it('does not query while the Timeline is hidden and, shown again, queries what changed', async () => {
      const { result, rerender } = await mount({ timelineActive: false });
      expect(server.take()).toEqual(BOOTSTRAP);

      await run(() => result.current.resetFilters({ minScore: 40 }));
      expect(server.take()).toEqual([]);

      rerender({ caseName: 'case-a', timelineActive: true });
      await settle();
      expect(server.take()).toEqual([
        histogram({ ...HISTOGRAM_SCOPE, min_score: '40' }),
        histogram(HISTOGRAM_SCOPE),
        list({ ...LIST_SCOPE, min_score: '40', ...SORT }),
        counts({ ...LIST_SCOPE, min_score: '40' }),
        TAGS,
        latest(),
      ]);

      // Nothing changed while it was hidden: it keeps its rows and pages, and
      // only the tag facet, which other views change, reloads.
      rerender({ caseName: 'case-a', timelineActive: false });
      await settle();
      rerender({ caseName: 'case-a', timelineActive: true });
      await settle();
      expect(server.take()).toEqual([TAGS]);
    });

    it('reloads a hidden live Timeline once when it is shown after new data arrived', async () => {
      let revision = 1;
      server.route('GET /api/meta', () => ({
        ...META,
        ingestion: { network_received: true, lifecycle: 'open', data_revision: revision },
      }));
      const { rerender } = await mount();
      server.take();

      rerender({ caseName: 'case-a', timelineActive: false });
      await settle();
      revision = 2;
      await advance(5_000);
      revision = 3;
      await advance(5_000);
      expect(server.take()).toEqual([get('/api/meta'), get('/api/meta')]);

      rerender({ caseName: 'case-a', timelineActive: true });
      await settle();
      expect(server.take()).toEqual([
        histogram(HISTOGRAM_SCOPE),
        list({ ...LIST_SCOPE, ...SORT }),
        counts(LIST_SCOPE),
        TAGS,
        latest(),
      ]);
    });

    it('reloads the rows a hidden Timeline loaded once after annotations changed', async () => {
      const rows = Array.from({ length: 120 }, (_, index) => event(`e${index}`));
      server.route('GET /api/events', (request) => {
        const offset = Number(request.params.offset || 0);
        const limit = Number(request.params.limit);
        return page(rows.slice(offset, offset + limit), {
          total: rows.length,
          offset,
          has_more: offset + limit < rows.length,
        });
      });
      server.route('POST /api/event/*', () => ({ created: true }));
      const { result, rerender } = await mount();
      await run(() => result.current.loadMoreEvents());
      expect(result.current.events).toHaveLength(120);

      rerender({ caseName: 'case-a', timelineActive: false });
      await settle();
      await run(() => result.current.addTagToEvent('e1', 'seen'));
      await run(() => result.current.addTagToEvent('e2', 'seen'));
      rows[1] = event('e1', { tags: ['seen'] });
      server.take();

      // The loaded rows, in one request; the facet counts and the histogram
      // do not show annotations while no annotation filter is active.
      rerender({ caseName: 'case-a', timelineActive: true });
      await settle();
      expect(server.take()).toEqual([
        list({ ...LIST_SCOPE, ...SORT, limit: '120' }),
        TAGS,
      ]);
      expect(result.current.events).toHaveLength(120);
      expect(result.current.events[1].tags).toEqual(['seen']);
      expect(result.current.hasMore).toBe(false);
    });

    it('reloads the rows when tags changed outside this page while the Timeline was hidden', async () => {
      let tags: Record<string, number> = {};
      server.route('GET /api/tags', () => tags);
      const { rerender } = await mount();
      server.take();

      rerender({ caseName: 'case-a', timelineActive: false });
      await settle();
      // An MCP client or a background agent run tags an event.
      tags = { reviewed: 1 };
      rerender({ caseName: 'case-a', timelineActive: true });
      await settle();
      expect(server.take()).toEqual([TAGS, list({ ...LIST_SCOPE, ...SORT })]);
    });

    it('also reloads the counts and the histogram of a hidden Timeline with an annotation filter', async () => {
      const { result, rerender } = await mount();
      server.take();
      await run(() => result.current.resetFilters({ bookmarkedBy: ['human'] }));
      const filtered = server.take();
      expect(filtered.map(({ path }) => path)).toEqual([
        '/api/buckets-by-type',
        '/api/buckets-by-type',
        '/api/events',
        '/api/filtered-counts',
      ]);

      rerender({ caseName: 'case-a', timelineActive: false });
      await settle();
      await run(() => result.current.setHumanBookmark('e1', true));
      server.take();

      rerender({ caseName: 'case-a', timelineActive: true });
      await settle();
      expect(server.take()).toEqual([...filtered, TAGS]);
    });

    it('reloads nothing for a live metadata update without new data', async () => {
      let received = '2026-06-10T12:00:00Z';
      let timeBases = { event: 3 };
      server.route('GET /api/meta', () => ({
        ...META,
        time_basis_counts: timeBases,
        record_kind_counts: { finding: 3 },
        ingestion: { network_received: true, lifecycle: 'open', data_revision: 1, last_received_at: received },
      }));
      const { result } = await mount();
      // Counts without these facets (older servers) fall back to the metadata.
      await run(() => result.current.retryFacetCounts());
      expect(result.current.allTimeBases).toEqual({ event: 3 });
      expect(result.current.allRecordKinds).toEqual({ finding: 3 });
      server.take();

      received = '2026-06-10T12:00:05Z';
      timeBases = { event: 4 };
      await advance(5_000);
      expect(result.current.meta?.ingestion?.last_received_at).toBe(received);
      expect(server.take()).toEqual([get('/api/meta')]);

      // The next counts load falls back to the updated metadata.
      await run(() => result.current.retryFacetCounts());
      expect(result.current.allTimeBases).toEqual({ event: 4 });
    });

    it('reloads a live case when its data revision changes and keeps the histogram on screen', async () => {
      let revision = 1;
      server.route('GET /api/meta', () => ({
        ...META,
        ingestion: { network_received: true, lifecycle: 'open', data_revision: revision },
      }));
      server.route('GET /api/buckets-by-type', () => [bucket('2026-05', revision)]);
      server.route('GET /api/events', () => page([event('e1')]));
      const { result } = await mount();
      await run(() => result.current.selectEvent(result.current.events[0]));
      server.take();

      // Same revision: only the metadata poll.
      await advance(5_000);
      expect(server.take()).toEqual([get('/api/meta')]);

      revision = 2;
      server.hold('GET /api/buckets-by-type');
      await advance(5_000);
      expect(server.take()).toEqual([
        get('/api/meta'),
        list({ ...LIST_SCOPE, selected_event_id: 'e1', selected_event_ts: '2026-05-10T10:00:00Z', ...SORT }),
        counts(LIST_SCOPE),
        histogram(HISTOGRAM_SCOPE),
        detail('e1'),
        latest(),
      ]);
      expect(result.current.buckets).toEqual([bucket('2026-05', 1)]);
      expect(result.current.histogramLoading).toBe(true);

      await answer(server.pending('GET /api/buckets-by-type')[0], [bucket('2026-05', 2)]);
      expect(result.current.buckets).toEqual([bucket('2026-05', 2)]);
      expect(result.current.histogramLoading).toBe(false);
    });
  });

  describe('clearing tags', () => {
    it('reloads the list itself when no tag filter changes', async () => {
      server.route('GET /api/events', () => page([event('e1')]));
      const { result } = await mount();
      await run(() => result.current.selectEvent(result.current.events[0]));
      server.take();

      await run(() => result.current.clearAllTags());
      expect(server.take()).toEqual([
        { method: 'DELETE', path: '/api/tags', params: {} },
        TAGS,
        detail('e1'),
        list({ ...LIST_SCOPE, selected_event_id: 'e1', selected_event_ts: '2026-05-10T10:00:00Z', ...SORT }),
      ]);
    });

    it('drops the tag filter and reloads once without it', async () => {
      server.route('GET /api/events', () => page([event('e1')]));
      const { result } = await mount();
      await run(() => result.current.resetFilters({ selectedTags: ['t1'], taggedBy: ['human'] }));
      await run(() => result.current.selectEvent(result.current.events[0]));
      server.take();

      await run(() => result.current.clearAllTags());

      const sent = server.take();
      const lists = sent.filter((request) => request.path === '/api/events');
      expect(lists).toEqual([
        list({ ...LIST_SCOPE, selected_event_id: 'e1', selected_event_ts: '2026-05-10T10:00:00Z', ...SORT }),
      ]);
      expect(sent.slice(0, 2)).toEqual([{ method: 'DELETE', path: '/api/tags', params: {} }, TAGS]);
      expect(result.current.filters.selectedTags).toEqual([]);
      expect(result.current.filters.taggedBy).toEqual([]);
      expect(ids(result.current.events)).toEqual(['e1']);
    });
  });

  describe('failures', () => {
    beforeEach(() => {
      vi.spyOn(console, 'error').mockImplementation(() => {});
    });

    it('reports a failed event list and clears it', async () => {
      server.route('GET /api/events', () => page([event('e1')], { has_more: true }));
      const { result } = await mount();

      server.route('GET /api/events', () => new Reply(500, { error: 'disk full' }));
      await run(() => result.current.resetFilters({ minScore: 40 }));
      expect(result.current.eventLoadError).toBe('API error: 500 Internal Server Error: disk full');
      expect(result.current.events).toEqual([]);
      expect(result.current.totalEvents).toBeNull();
      expect(result.current.hasMore).toBe(false);
      expect(result.current.loading).toBe(false);
    });

    it.each([
      ['count', '/api/buckets-by-type', 'Timeline counts could not be loaded.'],
      ['score', '/api/buckets-by-score', 'Timeline scores could not be loaded.'],
    ] as const)('reports a failed %s histogram and clears it', async (mode, path, fallback) => {
      server.route(`GET ${path}`, () => [bucket('2026-05', 1)]);
      const { result } = await mount();
      await run(() => result.current.setHistogramMode(mode));
      const loaded = mode === 'count' ? () => result.current.buckets : () => result.current.scoreBuckets;
      expect(loaded()).toHaveLength(1);

      server.route(`GET ${path}`, () => new Reply(500, { error: 'busy' }));
      await run(() => result.current.resetFilters({ minScore: 40 }));
      expect(result.current.histogramLoadError).toBe('API error: 500 Internal Server Error: busy');
      expect(loaded()).toEqual([]);
      expect(result.current.histogramRangeReady).toBe(false);
      expect(result.current.histogramLoading).toBe(false);

      // A rejection that is not an Error gets the mode's own message.
      server.route(`GET ${path}`, () => {
        throw 'offline';
      });
      await run(() => result.current.retryHistogram());
      expect(result.current.histogramLoadError).toBe(fallback);

      server.route(`GET ${path}`, () => [bucket('2026-05', 2)]);
      await run(() => result.current.retryHistogram());
      expect(result.current.histogramLoadError).toBeNull();
      expect(loaded()).toEqual([bucket('2026-05', 2)]);
      expect(result.current.histogramRangeReady).toBe(true);
    });

    it('zeroes the facet counts when they fail', async () => {
      server.route('GET /api/filtered-counts', () => ({
        object_types: { file: 3 },
        time_kinds: { MODIFIED: 2 },
        hostnames: { 'host-1': 3 },
      }));
      // The case-wide hostname counts of the first load agree with the facet.
      server.route('GET /api/hostname-counts', () => ({ 'host-1': 3 }));
      const { result } = await mount();
      expect(result.current.objectTypeCounts).toEqual({ file: 3 });
      expect(result.current.hostnameCounts).toEqual({ 'host-1': 3 });

      server.route('GET /api/filtered-counts', () => new Reply(500, { error: 'busy' }));
      await run(() => result.current.retryFacetCounts());
      expect(result.current.objectTypeCounts).toEqual({ file: 0 });
      expect(result.current.allTimeKinds).toEqual({ MODIFIED: 0 });
      expect(result.current.hostnameCounts).toEqual({ 'host-1': 0 });
      expect(result.current.facetCountsLoadError).toBe('API error: 500 Internal Server Error: busy');
      expect(result.current.objectTypeCountsReady).toBe(true);
    });

    it('reports a failed metadata load and loads the case again on retry', async () => {
      server.route('GET /api/meta', () => new Reply(500, { error: 'database is locked' }));
      const { result } = await mount({ timelineActive: false });
      expect(result.current.meta).toBeNull();
      expect(result.current.bootstrapError).toBe(
        'Could not load the case metadata: API error: 500 Internal Server Error: database is locked',
      );
      server.take();

      server.route('GET /api/meta', () => META);
      act(() => result.current.retryBootstrap());
      expect(result.current.bootstrapError).toBeNull();
      await settle();
      expect(server.take()).toEqual(BOOTSTRAP);
      expect(result.current.meta).toEqual(META);
      expect(result.current.bootstrapError).toBeNull();
    });

    it.each<[string[], string | null]>([
      [['/api/config'], 'Could not load the Timeline settings: API error: 500 Internal Server Error: busy'],
      [['/api/exclusion-filters'], 'Could not load the saved exclusion filters: API error: 500 Internal Server Error: busy'],
      [
        ['/api/meta', '/api/config', '/api/exclusion-filters'],
        'Could not load the case metadata, the Timeline settings and the saved exclusion filters: API error: 500 Internal Server Error: busy',
      ],
      // The Timeline reloads both, so their defaults mislead no one for long.
      [['/api/tags', '/api/hostname-counts'], null],
    ])('reports the failed parts of the case load: %j', async (paths, expected) => {
      for (const path of paths) server.route(`GET ${path}`, () => new Reply(500, { error: 'busy' }));
      const { result } = await mount({ timelineActive: false });

      expect(result.current.bootstrapError).toBe(expected);
    });

    it('keeps the answers of an earlier attempt when a retry fails', async () => {
      const saved: ExclusionFilter[] = [
        { id: 1, pattern: 'noise.exe', filter_type: 'entity', created_at: '2026-06-01T00:00:00Z' },
      ];
      server.route('GET /api/meta', () => new Reply(500, { error: 'busy' }));
      server.route('GET /api/exclusion-filters', () => saved);
      const { result } = await mount({ timelineActive: false });
      expect(result.current.exclusionFilters).toEqual(saved);

      server.route('GET /api/meta', () => META);
      server.route('GET /api/exclusion-filters', () => new Reply(500, { error: 'busy' }));
      await run(() => result.current.retryBootstrap());
      expect(result.current.meta).toEqual(META);
      expect(result.current.exclusionFilters).toEqual(saved);
      expect(result.current.bootstrapError).toBe(
        'Could not load the saved exclusion filters: API error: 500 Internal Server Error: busy',
      );
    });

    it('loads the count and the origin of each tag, and keeps both current', async () => {
      let tags: Record<string, unknown> = { t1: { count: 2, human: 0, agent: 2 } };
      server.route('GET /api/tags', () => tags);
      server.route('POST /api/event/*', () => ({ created: true }));
      const { result } = await mount();
      expect(result.current.allTags).toEqual({ t1: 2 });
      expect(result.current.tagOrigins).toEqual({ t1: 'agent' });

      // An analyst adds the agent's tag to an event that carries it.
      tags = { t1: { count: 2, human: 1, agent: 2 } };
      await run(() => result.current.addTagToEvent('e1', 't1'));
      expect(result.current.allTags).toEqual({ t1: 2 });
      expect(result.current.tagOrigins).toEqual({ t1: 'both' });
    });

    it('keeps the tag counts when a tag refresh fails, and the refresh still resolves', async () => {
      vi.spyOn(console, 'warn').mockImplementation(() => {});
      server.route('GET /api/tags', () => ({ t1: 1 }));
      server.route('POST /api/event/*', () => ({ created: true }));
      const { result } = await mount();
      expect(result.current.allTags).toEqual({ t1: 1 });

      server.route('GET /api/tags', () => new Reply(500, { error: 'busy' }));
      // The tag was added: a failed facet reload must not report the write as failed.
      let added: Promise<unknown> | undefined;
      await run(() => {
        added = result.current.addTagToEvent('e1', 'evil').catch((error: unknown) => error);
      });
      expect(await added).toBe(true);

      // The Refresh button does not handle a rejection.
      let refreshed: Promise<unknown> | undefined;
      await run(() => {
        refreshed = result.current.refreshData().catch((error: unknown) => error);
      });
      expect(await refreshed).toBeUndefined();
      expect(result.current.allTags).toEqual({ t1: 1 });
    });
  });

  describe('superseded requests', () => {
    async function twoFilterChanges(result: { current: ReturnType<typeof useAppState> }) {
      await run(() => result.current.resetFilters({ selectedTypes: ['file'] }));
      await run(() => result.current.resetFilters({ selectedTypes: ['process'] }));
    }

    it('aborts a superseded event list without reporting an error', async () => {
      const { result } = await mount();
      server.hold('GET /api/events');

      await twoFilterChanges(result);
      const pending = server.pending('GET /api/events');
      expect(pending).toHaveLength(1);
      const [current] = pending;
      expect(current.params.object_types).toBe('process');
      expect(result.current.eventLoadError).toBeNull();
      expect(result.current.loading).toBe(true);

      await answer(current, page([event('b')]));
      expect(ids(result.current.events)).toEqual(['b']);
      expect(result.current.loading).toBe(false);
    });

    it.each(['before', 'after'])('ignores a superseded event list answered %s the current one', async (order) => {
      const { result } = await mount();
      server.rejectAborted = false;
      server.hold('GET /api/events');

      await twoFilterChanges(result);
      const [stale, current] = server.pending('GET /api/events');
      expect(stale.signal?.aborted).toBe(true);

      if (order === 'before') {
        await answer(stale, page([event('a')]));
        expect(result.current.events).toEqual([]);
        expect(result.current.loading).toBe(true);
      }
      await answer(current, page([event('b')]));
      if (order === 'after') {
        await answer(stale, page([event('a')]));
      }
      expect(ids(result.current.events)).toEqual(['b']);
      expect(result.current.loading).toBe(false);
    });

    it('ignores a superseded histogram', async () => {
      const { result } = await mount();
      server.rejectAborted = false;
      server.hold('GET /api/buckets-by-type');

      await twoFilterChanges(result);
      const [staleActive, staleBaseline, active, baseline] = server.pending('GET /api/buckets-by-type');
      expect(staleActive.params.object_types).toBe('file');
      expect(active.params.object_types).toBe('process');

      await answer(active, [bucket('2026-05', 2)]);
      await answer(baseline, [bucket('2026-05', 9)]);
      await answer(staleActive, [bucket('2026-05', 1)]);
      await answer(staleBaseline, [bucket('2026-05', 8)]);
      expect(result.current.buckets).toEqual([bucket('2026-05', 2)]);
      expect(result.current.baselineBuckets).toEqual([bucket('2026-05', 9)]);
      expect(result.current.histogramLoading).toBe(false);
    });

    it('ignores superseded facet counts', async () => {
      const { result } = await mount();
      server.rejectAborted = false;
      server.hold('GET /api/filtered-counts');

      await twoFilterChanges(result);
      const [stale, current] = server.pending('GET /api/filtered-counts');

      await answer(current, { object_types: { process: 2 }, time_kinds: {} });
      await answer(stale, { object_types: { file: 1 }, time_kinds: {} });
      expect(result.current.objectTypeCounts).toEqual({ process: 2 });
      expect(result.current.objectTypeCountsReady).toBe(true);
    });

    it('drops a page that was loading when the filters changed', async () => {
      server.route('GET /api/events', () => page([event('e1')], { has_more: true }));
      const { result } = await mount();
      server.rejectAborted = false;
      server.hold('GET /api/events');

      await run(() => result.current.loadMoreEvents());
      await run(() => result.current.resetFilters({ minScore: 40 }));
      const [stalePage, current] = server.pending('GET /api/events');
      expect(stalePage.params.offset).toBe('1');
      expect(stalePage.signal?.aborted).toBe(true);

      await answer(current, page([event('x')]));
      await answer(stalePage, page([event('y')], { offset: 1 }));
      expect(ids(result.current.events)).toEqual(['x']);
      expect(result.current.loadingMore).toBe(false);
    });

    it('shows the detail of the last selected event', async () => {
      server.route('GET /api/events', () => page([event('e1'), event('e2')]));
      const { result } = await mount();
      server.rejectAborted = false;
      server.hold('GET /api/event/*');

      await run(() => result.current.selectEvent(result.current.events[0]));
      await run(() => result.current.selectEvent(result.current.events[1]));
      const [stale, current] = server.pending('GET /api/event/*');
      expect(stale.signal?.aborted).toBe(true);

      await answer(current, eventDetail('e2'));
      await answer(stale, eventDetail('e1'));
      expect(result.current.selectedEvent?.event_id).toBe('e2');
      expect(result.current.eventDetail?.event_id).toBe('e2');
    });

    it('aborts a superseded tag refresh and keeps the newer counts', async () => {
      const { result } = await mount();
      server.rejectAborted = false;
      server.hold('GET /api/tags');

      await run(() => result.current.refreshTags());
      await run(() => result.current.refreshTags());
      const [stale, current] = server.pending('GET /api/tags');
      expect(stale.signal?.aborted).toBe(true);

      await answer(current, { b: 2 });
      await answer(stale, { a: 1 });
      expect(result.current.allTags).toEqual({ b: 2 });
    });

    it('aborts the case requests when it unmounts', async () => {
      for (const request of BOOTSTRAP) server.hold(`GET ${request.path}`);
      const { unmount } = await mount({ timelineActive: false });
      const pending = BOOTSTRAP.map((request) => server.pending(`GET ${request.path}`)[0]);
      expect(pending).toHaveLength(5);

      unmount();
      expect(pending.map((request) => request.signal?.aborted)).toEqual([true, true, true, true, true]);
    });
  });

  describe('members', () => {
    it('returns the members App reads', async () => {
      const { result } = await mount();

      expect(Object.keys(result.current).sort()).toEqual([
        'addExclusionFilter',
        'addTagToEvent',
        'allRecordKinds',
        'allTags',
        'allTimeBases',
        'allTimeKinds',
        'applySearch',
        'baselineBuckets',
        'baselineScoreBuckets',
        'bootstrapError',
        'brushSelection',
        'bucketSize',
        'bucketSizeAvailability',
        'bucketSizeOverride',
        'buckets',
        'caseRangeMaxDate',
        'caseRangeMinDate',
        'chosenSortMode',
        'clearAllTags',
        'configuredMaxDate',
        'configuredMinDate',
        'debouncedSearch',
        'eventDetail',
        'eventDetailLoadError',
        'eventLoadError',
        'events',
        'exclusionFilters',
        'facetCountsLoadError',
        'filters',
        'forceIncludeOutliers',
        'hasEarlierEvents',
        'hasMore',
        'hiddenEventsCount',
        'histogramFit',
        'histogramFitEnabled',
        'histogramFitOffered',
        'histogramLoadError',
        'histogramLoading',
        'histogramMode',
        'histogramRangeReady',
        'hostnameCounts',
        'latestEvidence',
        'loadEarlierEvents',
        'loadEventDetail',
        'loadMoreEvents',
        'loading',
        'loadingEarlier',
        'loadingMore',
        'mergeTags',
        'meta',
        'noteAnnotationsChanged',
        'noteExclusionFiltersVersion',
        'objectTypeCounts',
        'objectTypeCountsReady',
        'observationTimeAvailable',
        'refreshData',
        'refreshTags',
        'removeExclusionFilter',
        'removeFilter',
        'removeTagFromEvent',
        'resetFilters',
        'retryBootstrap',
        'retryFacetCounts',
        'retryHistogram',
        'saveSettings',
        'scanStateCounts',
        'scoreBuckets',
        'selectEvent',
        'selectNext',
        'selectPrev',
        'selectedEvent',
        'setBrushSelection',
        'setBucketSizeOverride',
        'setEventCommentCount',
        'setFilters',
        'setForceIncludeOutliers',
        'setHistogramFitEnabled',
        'setHistogramMaxBuckets',
        'setHistogramMode',
        'setHumanBookmark',
        'setShowDetailPanel',
        'setShowSettings',
        'setSortMode',
        'showAddressedFilters',
        'showDetailPanel',
        'showEventDetail',
        'showSettings',
        'showTimelineView',
        'sortMode',
        'submitSearch',
        'tagOrigins',
        'timelineView',
        'toggleBookmark',
        'totalEvents',
        'uiConfig',
        'undoTagMerge',
      ]);
    });

    it('keeps every member while nothing changes', async () => {
      server.route('GET /api/events', () => page([event('e1')]));
      const { result, rerender } = await mount();
      await run(() => result.current.selectEvent(result.current.events[0]));
      const before = result.current;

      rerender({ caseName: 'case-a', timelineActive: true });
      await settle();

      const changed = (Object.keys(before) as (keyof typeof before)[])
        .filter((key) => !Object.is(before[key], result.current[key]));
      expect(changed).toEqual([]);
    });

    it('shows the total and the rows the time range hides', async () => {
      vi.spyOn(console, 'error').mockImplementation(() => {});
      server.route('GET /api/events', () => page([event('e1')], { total: 7, hidden_by_time_range: 3 }));
      const { result } = await mount();
      expect(result.current.totalEvents).toBe(7);
      expect(result.current.hiddenEventsCount).toBe(3);

      server.route('GET /api/events', () => new Reply(500, { error: 'busy' }));
      await run(() => result.current.resetFilters({ minScore: 40 }));
      expect(result.current.totalEvents).toBeNull();
      expect(result.current.hiddenEventsCount).toBe(0);
    });

    it.each<[string, Partial<CaseMeta>, boolean]>([
      ['a standard log', {}, false],
      ['a THOR log', { source_format: 'thor_log' }, true],
      ['a mixed case', { source_format: 'mixed' }, true],
      ['observation-only rows', { observation_only_rows: 2 }, true],
    ])('offers the observation sort for %s: %s', async (_, extra, available) => {
      server.route('GET /api/meta', () => ({ ...META, ...extra }));
      const { result } = await mount();
      expect(result.current.observationTimeAvailable).toBe(available);

      await run(() => result.current.setSortMode('observed-asc'));
      expect(result.current.sortMode).toBe(available ? 'observed-asc' : 'score-desc');
    });

    it('offers the bar sizes the histogram has room for', async () => {
      const { result } = await mount();
      // The evidence spans 30 days: 720 hours do not fit 400 bars.
      expect(result.current.bucketSizeAvailability).toEqual({
        minute: false,
        hour: false,
        day: true,
        week: true,
        month: true,
        year: true,
      });

      await run(() => result.current.setHistogramMaxBuckets(1_000));
      expect(result.current.bucketSizeAvailability).toMatchObject({ minute: false, hour: true });
    });
  });

  describe('annotation actions', () => {
    // The caller reloads the event's detail (App's refreshAnnotatedEvent), so
    // that a write fetches it once.
    it('adds and removes a tag, and reloads the tag counts but not the detail of the selected event', async () => {
      let created = true;
      server.route('GET /api/events', () => page([event('e1'), event('e2')]));
      server.route('POST /api/event/*', () => ({ created }));
      server.route('DELETE /api/event/*', () => ({}));
      const { result } = await mount();
      await run(() => result.current.selectEvent(result.current.events[0]));
      server.take();

      // A shown Timeline does not reload its rows for it.
      let added: Promise<boolean> | undefined;
      await run(() => {
        added = result.current.addTagToEvent('e1', ' seen ');
      });
      expect(await added).toBe(true);
      expect(server.take()).toEqual([
        { method: 'POST', path: '/api/event/e1/tags', params: {}, body: { tag: 'seen' } },
        TAGS,
      ]);

      created = false;
      await run(() => {
        added = result.current.addTagToEvent('e2', 'seen');
      });
      expect(await added).toBe(false);
      expect(server.take()).toEqual([
        { method: 'POST', path: '/api/event/e2/tags', params: {}, body: { tag: 'seen' } },
        TAGS,
      ]);

      await run(() => {
        added = result.current.addTagToEvent('e1', '  ');
      });
      expect(await added).toBe(false);
      expect(server.take()).toEqual([]);

      await run(() => result.current.removeTagFromEvent('e1', 'a b'));
      expect(server.take()).toEqual([
        { method: 'DELETE', path: '/api/event/e1/tags/a%20b', params: {} },
        TAGS,
      ]);
    });

    it('sets and clears the human bookmark of a row in place', async () => {
      server.route('GET /api/events', () => page([
        event('e1', { bookmarked: true, bookmark_categories: ['agent'] }),
        event('e2'),
      ]));
      server.route('PUT /api/event/*', () => ({}));
      server.route('DELETE /api/event/*', () => ({}));
      const { result } = await mount();
      server.take();

      await run(() => result.current.setHumanBookmark('e1', true));
      expect(result.current.events[0]).toMatchObject({ bookmarked: true, bookmark_categories: ['agent', 'human'] });
      await run(() => result.current.setHumanBookmark('e1', false));
      expect(result.current.events[0]).toMatchObject({ bookmarked: true, bookmark_categories: ['agent'] });
      await run(() => result.current.setHumanBookmark('e2', true));
      expect(result.current.events[1]).toMatchObject({ bookmarked: true, bookmark_categories: ['human'] });
      await run(() => result.current.setHumanBookmark('e2', false));
      expect(result.current.events[1]).toMatchObject({ bookmarked: false, bookmark_categories: [] });

      // Nothing is selected, so no detail reloads, and no row reloads.
      expect(server.take()).toEqual([
        { method: 'PUT', path: '/api/event/e1/bookmark', params: {}, body: {} },
        { method: 'DELETE', path: '/api/event/e1/bookmark', params: {} },
        { method: 'PUT', path: '/api/event/e2/bookmark', params: {}, body: {} },
        { method: 'DELETE', path: '/api/event/e2/bookmark', params: {} },
      ]);
    });

    it('toggles the bookmark the detail of the selected event shows', async () => {
      server.route('GET /api/events', () => page([event('e1')]));
      server.route('GET /api/event/*', () => ({ ...eventDetail('e1'), bookmarked: true, bookmark_categories: ['human'] }));
      server.route('DELETE /api/event/*', () => ({}));
      const { result } = await mount();
      server.take();

      let toggled: Promise<unknown> | undefined;
      await run(() => {
        toggled = result.current.toggleBookmark();
      });
      expect(await toggled).toBeUndefined();
      expect(server.take()).toEqual([]);

      // The loaded detail knows the bookmark; the row does not.
      await run(() => result.current.selectEvent(result.current.events[0]));
      server.take();
      await run(() => {
        toggled = result.current.toggleBookmark();
      });
      expect(await toggled).toEqual({ eventId: 'e1', previousState: true, nextState: false });
      expect(server.take()).toEqual([
        { method: 'DELETE', path: '/api/event/e1/bookmark', params: {} },
      ]);
    });

    it('toggles the bookmark of the selected row while its detail loads', async () => {
      server.route('GET /api/events', () => page([event('e1', { bookmarked: true, bookmark_categories: ['human'] })]));
      server.route('DELETE /api/event/*', () => ({}));
      const { result } = await mount();
      server.hold('GET /api/event/*');
      await run(() => result.current.selectEvent(result.current.events[0]));
      server.take();

      let toggled: Promise<unknown> | undefined;
      await run(() => {
        toggled = result.current.toggleBookmark();
      });
      expect(server.take()).toEqual([
        { method: 'DELETE', path: '/api/event/e1/bookmark', params: {} },
      ]);
      expect(await toggled).toEqual({ eventId: 'e1', previousState: true, nextState: false });
    });

    // The detail App loads after a write replaces the one still loading,
    // which may predate the write; another event's detail changes nothing.
    it('shows a detail loaded after a write in place of the one loading', async () => {
      server.route('GET /api/events', () => page([event('e1'), event('e2')]));
      const { result } = await mount();
      server.rejectAborted = false;
      server.hold('GET /api/event/*');
      await run(() => result.current.selectEvent(result.current.events[0]));
      const [loading] = server.pending('GET /api/event/*');

      const written = { ...eventDetail('e1'), tags: ['seen'] };
      act(() => result.current.showEventDetail(eventDetail('e2')));
      expect(result.current.eventDetail).toBeNull();
      act(() => result.current.showEventDetail(written));
      expect(loading.signal?.aborted).toBe(true);

      await answer(loading, eventDetail('e1'));
      expect(result.current.eventDetail).toBe(written);
    });

    it('returns only the exclusion filter a call created, and the one it removed', async () => {
      const saved: ExclusionFilter[] = [
        { id: 3, pattern: 'noise.exe', filter_type: 'path', created_at: '2026-06-01T00:00:00Z' },
      ];
      server.route('GET /api/exclusion-filters', () => saved);
      server.route('POST /api/exclusion-filters', () => ({ id: 3, created: false }));
      server.route('DELETE /api/exclusion-filters/3', () => ({}));
      const { result } = await mount();
      server.take();

      // The pattern was saved already: there is nothing to undo, and the
      // unchanged list reloads nothing.
      let added: Promise<ExclusionFilter | undefined> | undefined;
      await run(() => {
        added = result.current.addExclusionFilter('noise.exe', 'path');
      });
      expect(await added).toBeUndefined();
      expect(server.take()).toEqual([
        { method: 'POST', path: '/api/exclusion-filters', params: {}, body: { pattern: 'noise.exe', filter_type: 'path' } },
        get('/api/exclusion-filters'),
      ]);

      await run(() => {
        added = result.current.addExclusionFilter('   ');
      });
      expect(await added).toBeUndefined();
      expect(server.take()).toEqual([]);

      let removed: Promise<ExclusionFilter | undefined> | undefined;
      await run(() => {
        removed = result.current.removeExclusionFilter(3);
      });
      expect(await removed).toEqual(saved[0]);
    });

    it('saves the Timeline settings and closes them, and keeps them open when saving fails', async () => {
      const { result } = await mount();
      act(() => result.current.setShowSettings(true));
      expect(result.current.showSettings).toBe(true);

      const config = { ...CONFIG, timeline_future_days: 3 };
      server.route('POST /api/config', () => new Reply(500, { error: 'read-only' }));
      let saved: Promise<unknown> | undefined;
      await run(() => {
        saved = result.current.saveSettings(config).catch((error: unknown) => error);
      });
      expect(await saved).toEqual(new Error('API error: 500 Internal Server Error: read-only'));
      expect(result.current.showSettings).toBe(true);
      expect(result.current.uiConfig).toEqual(CONFIG);

      server.route('POST /api/config', () => ({}));
      await run(() => result.current.saveSettings(config));
      expect(result.current.showSettings).toBe(false);
      expect(result.current.uiConfig).toEqual(config);
    });

    it('reloads the rows once a hidden Timeline is shown after an annotation change elsewhere', async () => {
      const { result, rerender } = await mount();
      server.take();

      // A shown Timeline already shows its own changes.
      await run(() => result.current.noteAnnotationsChanged());
      expect(server.take()).toEqual([]);

      rerender({ caseName: 'case-a', timelineActive: false });
      await settle();
      await run(() => result.current.noteAnnotationsChanged());
      await run(() => result.current.noteAnnotationsChanged());
      rerender({ caseName: 'case-a', timelineActive: true });
      await settle();
      expect(server.take()).toEqual([list({ ...LIST_SCOPE, ...SORT }), TAGS]);
    });
  });

  describe('event detail', () => {
    it('reports a failed detail and clears the error with the next one', async () => {
      vi.spyOn(console, 'error').mockImplementation(() => {});
      server.route('GET /api/events', () => page([event('e1'), event('e2')]));
      server.route('GET /api/event/*', (request) => (request.path.endsWith('/e1')
        ? new Reply(500, { error: 'gone' })
        : eventDetail('e2')));
      const { result } = await mount();

      await run(() => result.current.selectEvent(result.current.events[0]));
      expect(result.current.selectedEvent?.event_id).toBe('e1');
      expect(result.current.eventDetail).toBeNull();
      expect(result.current.eventDetailLoadError).toBe('API error: 500 Internal Server Error: gone');
      expect(result.current.showDetailPanel).toBe(true);

      await run(() => result.current.selectEvent(result.current.events[1]));
      expect(result.current.eventDetail?.event_id).toBe('e2');
      expect(result.current.eventDetailLoadError).toBeNull();

      // Hiding the pane keeps the selection.
      act(() => result.current.setShowDetailPanel(false));
      expect(result.current.showDetailPanel).toBe(false);
      expect(result.current.selectedEvent?.event_id).toBe('e2');
    });

    it('loads the detail of another event without selecting it', async () => {
      server.route('GET /api/events', () => page([event('e1')]));
      const { result } = await mount();
      server.take();

      await run(() => result.current.loadEventDetail('e7'));
      expect(server.take()).toEqual([detail('e7')]);
      expect(result.current.eventDetail?.event_id).toBe('e7');
      expect(result.current.selectedEvent).toBeNull();
      expect(result.current.showDetailPanel).toBe(false);
    });

    it('reloads the detail of the selected event when a hidden Timeline is shown again', async () => {
      server.route('GET /api/events', () => page([event('e1')]));
      const { result, rerender } = await mount();
      await run(() => result.current.selectEvent(result.current.events[0]));
      rerender({ caseName: 'case-a', timelineActive: false });
      await settle();
      server.take();

      rerender({ caseName: 'case-a', timelineActive: true });
      await settle();
      expect(server.take()).toEqual([TAGS, detail('e1')]);
    });
  });

  describe('live case polling', () => {
    const live = (lifecycle: IngestTransportState, revision = 1) => ({
      ...META,
      ingestion: { network_received: true, lifecycle, data_revision: revision },
    });

    it('does not poll a case that receives no scans', async () => {
      await mount();
      server.take();

      await advance(20_000);
      expect(server.take()).toEqual([]);
    });

    it('polls an open and a finalizing case every 5 s, and stops once it is published', async () => {
      let lifecycle: IngestTransportState = 'open';
      server.route('GET /api/meta', () => live(lifecycle));
      const { result } = await mount();
      server.take();

      await advance(4_999);
      expect(server.take()).toEqual([]);
      lifecycle = 'finalizing';
      await advance(1);
      expect(server.take()).toEqual([get('/api/meta')]);
      expect(result.current.meta?.ingestion?.lifecycle).toBe('finalizing');

      // A published case has stopped growing: its histogram may fit now.
      lifecycle = 'published';
      await advance(5_000);
      expect(server.take()).toEqual([get('/api/meta'), histogram(HISTOGRAM_SCOPE)]);
      expect(result.current.meta?.ingestion?.lifecycle).toBe('published');

      await advance(20_000);
      expect(server.take()).toEqual([]);
    });

    it('polls again 5 s after a failed poll', async () => {
      vi.spyOn(console, 'warn').mockImplementation(() => {});
      server.route('GET /api/meta', () => live('open'));
      await mount();
      server.take();

      server.route('GET /api/meta', () => new Reply(500, { error: 'busy' }));
      await advance(5_000);
      expect(server.take()).toEqual([get('/api/meta')]);

      server.route('GET /api/meta', () => live('open'));
      await advance(4_999);
      expect(server.take()).toEqual([]);
      await advance(1);
      expect(server.take()).toEqual([get('/api/meta')]);
    });

    it('pauses while the page is hidden and polls at once when it is shown', async () => {
      let hidden = false;
      vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
      server.route('GET /api/meta', () => live('open'));
      await mount();
      server.take();
      server.hold('GET /api/meta');
      await advance(5_000);
      const [poll] = server.pending('GET /api/meta');
      expect(server.take()).toEqual([get('/api/meta')]);

      hidden = true;
      act(() => {
        document.dispatchEvent(new Event('visibilitychange'));
      });
      expect(poll.signal?.aborted).toBe(true);
      await advance(20_000);
      expect(server.take()).toEqual([]);

      hidden = false;
      act(() => {
        document.dispatchEvent(new Event('visibilitychange'));
      });
      await settle();
      expect(server.take()).toEqual([get('/api/meta')]);
    });

    it('reloads only the selected event of a hidden Timeline when new data arrives', async () => {
      let revision = 1;
      server.route('GET /api/meta', () => live('open', revision));
      server.route('GET /api/events', () => page([event('e1')]));
      const { result, rerender } = await mount();
      await run(() => result.current.selectEvent(result.current.events[0]));
      rerender({ caseName: 'case-a', timelineActive: false });
      await settle();
      server.take();

      revision = 2;
      await advance(5_000);
      expect(server.take()).toEqual([get('/api/meta'), detail('e1')]);
    });
  });

  describe('mounting and unmounting', () => {
    it('sends the aborted queries again when StrictMode mounts it a second time', async () => {
      const { result } = renderHook((props: AppStateOptions) => useAppState(props), {
        initialProps: { caseName: 'case-a', timelineActive: true },
        reactStrictMode: true,
      });
      await settle();

      expect(server.take()).toEqual([
        ...BOOTSTRAP,
        list({ ...LIST_SCOPE, ...SORT }),
        counts(LIST_SCOPE),
        ...BOOTSTRAP,
        list({ ...LIST_SCOPE, ...SORT }),
        counts(LIST_SCOPE),
        histogram(HISTOGRAM_SCOPE),
        latest(),
      ]);
      expect(result.current.meta).toEqual(META);
      expect(result.current.loading).toBe(false);
      expect(result.current.objectTypeCountsReady).toBe(true);
      expect(result.current.histogramRangeReady).toBe(true);
    });

    it('aborts every running Timeline request when it unmounts', async () => {
      server.route('GET /api/meta', () => ({
        ...META,
        ingestion: { network_received: true, lifecycle: 'open', data_revision: 1 },
      }));
      server.route('GET /api/events', () => page([event('e1')]));
      const { result, unmount } = await mount();
      const held = [
        'GET /api/buckets-by-type',
        'GET /api/events',
        'GET /api/filtered-counts',
        'GET /api/tags',
        'GET /api/event/*',
        'GET /api/meta',
      ];
      for (const pattern of held) server.hold(pattern);
      await run(() => result.current.refreshData());
      await run(() => result.current.selectEvent(result.current.events[0]));
      await advance(5_000);
      const pending = held.map((pattern) => server.pending(pattern));
      expect(pending.map((requests) => requests.length)).toEqual([1, 1, 1, 1, 1, 1]);

      unmount();
      expect(pending.map(([request]) => request.signal?.aborted)).toEqual([true, true, true, true, true, true]);
    });
  });
});
