// @vitest-environment jsdom
import type { ComponentProps } from 'react';
import { act, cleanup, fireEvent, isInaccessible, render, screen, waitFor, within } from '@testing-library/react';
import { MantineProvider } from '@mantine/core';
import { DatesProvider } from '@mantine/dates';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import App from './App';
import RootApp from './RootApp';
import { theme } from './theme';
import { SEEN_TOURS_KEY } from './tour/seenTours';
import { stubLayout } from './tour/tourTestLayout';
import type {
  AgentRun,
  AgentRunOutcome,
  CaseEvent,
  CaseIngestionMeta,
  CaseMeta,
  CaseSummary,
  EventSummary,
  ExclusionFilter,
  FilteredCounts,
  MCPInfo,
  ServerAppState,
  TagOriginCounts,
} from './api/types';

// These tests render the whole App against a fake API and pin each view's
// page structure, the case warnings and the filter presets. They query by
// role and text so that moving markup between components keeps them green.

// A whole-App test takes up to 2 s alone and over 12 s on a busy machine,
// such as one that runs the Go suite at the same time, so each may take 30 s.
vi.setConfig({ testTimeout: 30_000 });

const CASE_NAME = 'case1';
const SORT_STORAGE_KEY = `thor-lens:event-sort:v3:${CASE_NAME}`;

const MCP_INFO: MCPInfo = {
  enabled: true,
  available: true,
  endpoint: 'http://127.0.0.1:8080/mcp',
  transport: 'http',
  local_only: true,
  authentication: 'none',
  server_name: 'thor-lens',
  version: '1',
  tool_count: 1,
  resource_count: 0,
  active_case: CASE_NAME,
  case_activation_id: 'act-1',
  binding_mode: 'manual',
};

function makeEvents(count: number): EventSummary[] {
  return Array.from({ length: count }, (_, index) => ({
    event_id: index.toString(16).padStart(16, '0'),
    ts: new Date(Date.UTC(2024, 0, 10, 12, index)).toISOString(),
    ts_precision: 'second',
    object_type: 'file',
    time_kind: 'MODIFIED',
    title: `Event ${index} title`,
    entity: `C:\\Users\\Admin\\file${index}.exe`,
    score: 50 + index,
    hostname: 'host1',
  }));
}

function makeCaseEvents(count: number): CaseEvent[] {
  return makeEvents(count).map((event, index) => ({
    ...event,
    title: `Case event ${index}`,
    object_id: `object-${event.event_id}`,
  }));
}

function caseMeta(overrides: Partial<CaseMeta> = {}): CaseMeta {
  return {
    case_name: CASE_NAME,
    source_file: 'audit.jsonl',
    import_time: '2026-01-01T00:00:00Z',
    tool_version: '11.0.0',
    input_lines: 3,
    parse_errors: 0,
    timeline_rows: 3,
    timeline_timed_rows: 3,
    min_ts: '2024-01-01T00:00:00Z',
    max_ts: '2024-02-01T00:00:00Z',
    object_type_counts: { file: 3 },
    hostnames: ['host1'],
    source_format: 'audit_trail',
    ...overrides,
  };
}

interface FakeServer {
  appState: ServerAppState;
  meta: CaseMeta;
  // Holds /api/meta back until it resolves.
  metaGate: Promise<void> | null;
  metaFails: boolean;
  events: EventSummary[];
  // Lists server.events as the real server does: oldest first when asked to,
  // newest first otherwise, and a first page in the oldest-first order centered
  // on the selected event.
  ordersEventsByTime: boolean;
  hiddenByTimeRange: number;
  eventsFail: boolean;
  filteredCounts: FilteredCounts;
  exclusionFilters: ExclusionFilter[];
  // What GET /api/exclusion-filters/preview answers for any pattern, and
  // what GET /api/exclusion-filters/hidden answers for the saved filters.
  exclusionPreview: ExclusionCounts;
  exclusionHidden: ExclusionCounts;
  // The case's tags, as GET /api/tags?include=origin answers them.
  tags: Record<string, TagOriginCounts>;
  // The Case view's actionable lane, newest first; dismissing moves an event
  // to the dismissed lane.
  caseEvents: CaseEvent[];
  dismissedCaseEvents: Set<string>;
  // The tags added to an event, by event ID.
  eventTags: Map<string, string[]>;
  // The object an event's details reference, by event ID. A reference
  // resolves to the events whose object ID is its target.
  references: Map<string, string>;
  // Holds an event's details back until the promise resolves, by event ID.
  detailGates: Map<string, Promise<void>>;
  // The agent runs and what each left in the case, by run ID.
  agentRuns: AgentRun[];
  agentOutcomes: Map<string, AgentRunOutcome>;
  requests: Array<{ method: string; url: URL }>;
}

// The rows an exclusion pattern, or the saved filters together, hide.
interface ExclusionCounts {
  hidden_events: number;
  total_events: number;
  hidden_max_score: number | null;
}

let server: FakeServer;

function json(body: unknown, status = 200, statusText = 'OK'): Response {
  return new Response(JSON.stringify(body), {
    status,
    statusText,
    headers: { 'Content-Type': 'application/json' },
  });
}

function withTags(event: EventSummary): EventSummary {
  const tags = server.eventTags.get(event.event_id);
  return tags ? { ...event, tags } : event;
}

async function respond(method: string, url: URL, body?: string): Promise<Response> {
  const path = url.pathname;
  if (method === 'GET') {
    switch (path) {
      case '/api/app-state':
        return json(server.appState);
      case '/api/meta':
        if (server.metaGate) await server.metaGate;
        if (server.metaFails) {
          return json({ error: 'database is locked' }, 500, 'Internal Server Error');
        }
        return json(server.meta);
      case '/api/config':
        return json({ timeline_min_date: '2000-01-01T00:00:00Z', timeline_future_days: 7 });
      case '/api/tags':
        return json(server.tags);
      case '/api/exclusion-filters':
        return json(server.exclusionFilters);
      case '/api/exclusion-filters/preview':
        return json({ pattern: url.searchParams.get('pattern'), ...server.exclusionPreview, count_basis: 'timeline_rows' });
      case '/api/exclusion-filters/hidden':
        return json({ ...server.exclusionHidden, count_basis: 'timeline_rows' });
      case '/api/hostname-counts':
        return json({ host1: server.events.length });
      case '/api/filtered-counts':
        return json(server.filteredCounts);
      case '/api/buckets-by-type':
      case '/api/buckets-by-score':
        return json([]);
      case '/api/events': {
        if (server.eventsFail) {
          return json({ error: 'database is locked' }, 500, 'Internal Server Error');
        }
        let offset = Number(url.searchParams.get('offset') || 0);
        const limit = Number(url.searchParams.get('limit') || 100);
        const oldestFirst = url.searchParams.get('sort_by') === 'timestamp'
          && url.searchParams.get('sort_direction') === 'asc';
        const events = server.ordersEventsByTime && !oldestFirst
          ? [...server.events].reverse()
          : server.events;
        const selected = events.findIndex((event) => event.event_id === url.searchParams.get('selected_event_id'));
        if (server.ordersEventsByTime && oldestFirst && selected >= 0) {
          offset = Math.max(0, Math.min(selected - Math.floor(limit / 2), events.length - limit));
        }
        return json({
          events: events.slice(offset, offset + limit).map(withTags),
          total: events.length,
          hidden_by_time_range: server.hiddenByTimeRange,
          has_more: offset + limit < events.length,
          offset,
        });
      }
      case '/api/case-events': {
        const lane = url.searchParams.get('lane');
        const offset = Number(url.searchParams.get('offset') || 0);
        const limit = Number(url.searchParams.get('limit') || 50);
        // The server's page limit.
        if (limit > 200) {
          return json({ error: 'limit must be an integer between 1 and 200' }, 400, 'Bad Request');
        }
        const dismissed = server.caseEvents.filter((event) => server.dismissedCaseEvents.has(event.event_id));
        const actionable = server.caseEvents.filter((event) => !server.dismissedCaseEvents.has(event.event_id));
        const laneEvents = lane === 'dismissed' ? dismissed : lane === 'actionable' ? actionable : [];
        const ordered = url.searchParams.get('sort_direction') === 'asc' ? [...laneEvents].reverse() : laneEvents;
        return json({
          events: ordered.slice(offset, offset + limit).map((event) => ({ ...event, case_lane: lane })),
          total: ordered.length,
          has_more: offset + limit < ordered.length,
          offset,
          lane_totals: { actionable: actionable.length, needs_review: 0, ai_cleared: 0, dismissed: dismissed.length },
        });
      }
      case '/api/operations':
        return json({
          case_name: CASE_NAME,
          case_storage_bytes: 1024,
          input_bytes: 2048,
          measured_at: '2026-01-01T00:00:00Z',
        });
      case '/api/agents/runs':
        return json(server.agentRuns);
      case '/api/muted-reasons':
        return json({ reasons: [], paused: false });
      case '/api/rules':
        return json({
          rules: [{
            kind: 'Sigma Rule', name: 'Noisy rule', objects: 3, rows: 3, hosts: 0, score: 50, score_min: 50,
            bands: { alert: 0, warning: 0, notice: 3, info: 0, low: 0 }, only_rule: 3, scored: 3, muted: [],
          }],
          truncated: false, objects: 3, scored: 3, hosts: [], paused: false,
        });
      case '/api/rules/detail':
        return json({ status: 404 }, 404, 'Not Found');
      case '/api/rules/objects':
        return json({ objects: [], total: 0, offset: 0, has_more: false });
      case '/api/reference-targets': {
        const target = url.searchParams.get('target_id');
        return json({
          target_id: target,
          events: server.events
            .filter((event) => `object-${event.event_id}` === target)
            .map((event) => ({ ...withTags(event), object_id: `object-${event.event_id}` })),
          has_more: false,
        });
      }
    }
    const outcome = server.agentOutcomes.get(path.match(/^\/api\/agents\/runs\/([^/]+)\/outcome$/)?.[1] ?? '');
    if (outcome) return json(outcome);
    // The Agents page loads the outcomes of its runs in one request.
    if (path === '/api/agents/run-outcomes') {
      const runIDs = url.searchParams.getAll('run_id');
      return json({
        outcomes: runIDs.flatMap((runID) => server.agentOutcomes.get(runID) ?? []),
        not_found: runIDs.filter((runID) => !server.agentOutcomes.has(runID)),
      });
    }
    const detail = path.match(/^\/api\/event\/([0-9a-f]{16})$/);
    if (detail) {
      await server.detailGates.get(detail[1]);
      const event = server.events.find((candidate) => candidate.event_id === detail[1]);
      if (event) {
        return json({
          ...withTags(event),
          object_id: `object-${event.event_id}`,
          raw_object: '{}',
          raw_reasons: '[]',
          raw_references: server.references.has(event.event_id)
            ? JSON.stringify([{ target_id: server.references.get(event.event_id), relation_name: 'drops' }])
            : '[]',
        });
      }
    }
  }
  if (/^\/api\/event\/[0-9a-f]{16}\/bookmark$/.test(path)) {
    return json({ status: 'ok' });
  }
  const tags = path.match(/^\/api\/event\/([0-9a-f]{16})\/tags$/);
  if (method === 'POST' && tags) {
    const { tag } = JSON.parse(body || '{}') as { tag: string };
    server.eventTags.set(tags[1], [...(server.eventTags.get(tags[1]) || []), tag]);
    return json({ status: 'ok', created: true });
  }
  const disposition = path.match(/^\/api\/event\/([0-9a-f]{16})\/case-disposition$/);
  if (disposition && (method === 'PUT' || method === 'DELETE')) {
    if (method === 'PUT') server.dismissedCaseEvents.add(disposition[1]);
    else server.dismissedCaseEvents.delete(disposition[1]);
    return json({ status: 'ok' });
  }
  // The Case view decides its items with POST /api/case-dispositions.
  if (method === 'POST' && path === '/api/case-dispositions') {
    const { decisions } = JSON.parse(body || '{}') as {
      decisions: Array<{ disposition: string; event_ids: string[] }>;
    };
    const results = decisions.flatMap(({ disposition: decided, event_ids: eventIds }) => eventIds.map((eventId) => {
      const previous = server.dismissedCaseEvents.has(eventId)
        ? { event_id: eventId, disposition: 'dismissed', reason: 'false_positive' }
        : null;
      if (decided === 'dismissed') server.dismissedCaseEvents.add(eventId);
      else server.dismissedCaseEvents.delete(eventId);
      return { event_id: eventId, points: [{ event_id: eventId, previous, changed: true }] };
    }));
    return json({ results, changed: results.length });
  }
  if (method === 'POST' && path === '/api/config') return json({ status: 'ok' });
  if (method === 'POST' && path === '/api/exclusion-filters') return json({ id: 1, created: false });
  if (method === 'DELETE' && path === '/api/tags') return json({ status: 'ok' });
  const exclusion = path.match(/^\/api\/exclusion-filters\/(\d+)$/);
  if (method === 'DELETE' && exclusion) {
    server.exclusionFilters = server.exclusionFilters.filter((filter) => filter.id !== Number(exclusion[1]));
    return json({ status: 'ok' });
  }
  return json({ error: `API endpoint not found: ${path}` }, 404, 'Not Found');
}

beforeAll(() => {
  // jsdom has no layout: Mantine and the timeline need these to mount.
  window.matchMedia = (query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  });
  window.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
  Element.prototype.scrollIntoView = () => {};
  Element.prototype.scrollTo = () => {};
});

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
  // The case's address: each test opens the page at /.
  window.history.replaceState(null, '', '/');
  server = {
    appState: { mode: 'ready', active_case: { name: CASE_NAME }, mcp: MCP_INFO },
    meta: caseMeta(),
    metaGate: null,
    metaFails: false,
    events: makeEvents(3),
    ordersEventsByTime: false,
    hiddenByTimeRange: 0,
    eventsFail: false,
    filteredCounts: { object_types: { file: 3 }, time_kinds: { MODIFIED: 3 } },
    exclusionFilters: [],
    exclusionPreview: { hidden_events: 1, total_events: 3, hidden_max_score: 52 },
    exclusionHidden: { hidden_events: 0, total_events: 3, hidden_max_score: null },
    tags: {},
    caseEvents: [],
    dismissedCaseEvents: new Set(),
    eventTags: new Map(),
    references: new Map(),
    detailGates: new Map(),
    agentRuns: [],
    agentOutcomes: new Map(),
    requests: [],
  };
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(input instanceof Request ? input.url : String(input), window.location.origin);
    const method = (init?.method || 'GET').toUpperCase();
    server.requests.push({ method, url });
    const abortIfRequested = () => {
      if (init?.signal?.aborted) throw new DOMException('Aborted', 'AbortError');
    };
    abortIfRequested();
    const response = await respond(method, url, typeof init?.body === 'string' ? init.body : undefined);
    abortIfRequested();
    return response;
  }));
  // Failed requests are logged by the app; keep the test output readable.
  vi.spyOn(console, 'error').mockImplementation(() => {});
  vi.spyOn(console, 'warn').mockImplementation(() => {});
});

afterEach(() => {
  // Vitest globals are off, so Testing Library cannot register its own
  // cleanup. Unmount first so no request outlives the fake API.
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

function renderApp(props: Partial<ComponentProps<typeof App>> = {}) {
  return render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <DatesProvider settings={{ firstDayOfWeek: 1, timezone: 'UTC' }}>
        <App
          activeCaseName={CASE_NAME}
          caseActivationID="act-1"
          onCloseCase={async () => {}}
          onSwitchCase={async () => {}}
          onServiceCaseChanged={() => {}}
          {...props}
        />
      </DatesProvider>
    </MantineProvider>,
  );
}

async function renderTimeline() {
  renderApp();
  await screen.findByText('Event 0 title');
}

type ViewName = 'Timeline' | 'Case' | 'Rules' | 'Agents' | 'Operations';

const navButton = (view: ViewName) => screen.getByRole('button', { name: view });

async function navigate(view: ViewName) {
  fireEvent.click(navButton(view));
  await waitFor(() => expect(navButton(view).getAttribute('aria-current')).toBe('page'));
}

function currentViews(): ViewName[] {
  return (['Timeline', 'Case', 'Agents', 'Operations'] as const)
    .filter((view) => navButton(view).getAttribute('aria-current') === 'page');
}

// Whether any of the elements is shown. A view that is not shown may stay
// mounted, hidden.
const anyShown = (elements: HTMLElement[]) => elements.some((element) => !isInaccessible(element));

// The Timeline is the only view with the histogram, the filters panel, the
// event table and the keyboard hints.
function timelineParts() {
  return {
    histogram: Boolean(screen.queryByRole('button', { name: 'Back to previous selection' })),
    filters: anyShown(screen.queryAllByLabelText('Search evidence')),
    table: anyShown(screen.queryAllByLabelText('Sort evidence')),
    keyboardHints: Boolean(screen.queryByRole('button', { name: 'Collapse keyboard shortcuts' })),
  };
}

const NO_TIMELINE_PARTS = { histogram: false, filters: false, table: false, keyboardHints: false };
const ALL_TIMELINE_PARTS = { histogram: true, filters: true, table: true, keyboardHints: true };

async function openSettings() {
  fireEvent.click(screen.getByRole('button', { name: 'Settings' }));
  return screen.findByRole('dialog', { name: 'Settings' });
}

// Deletes the human tags from the open settings: the danger zone's button
// opens the confirmation, whose button `confirm` names the count.
async function deleteHumanTags(confirm: string) {
  fireEvent.click(screen.getByRole('tab', { name: 'Danger zone' }));
  fireEvent.click(screen.getByRole('button', { name: 'Delete human tags…' }));
  const dialog = await screen.findByRole('dialog', { name: 'Delete all human tags?' });
  fireEvent.click(await within(dialog).findByRole('button', { name: confirm }));
}

async function closeSettings() {
  fireEvent.click(screen.getByRole('button', { name: 'Close settings' }));
  await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Settings' })).toBeNull());
}

async function showUndoToast() {
  fireEvent.click(screen.getByText('Event 0 title'));
  await screen.findByRole('button', { name: 'Close evidence details' });
  fireEvent.keyDown(document.body, { key: 'b' });
  return screen.findByText('Analyst bookmark added');
}

// The text a reader sees: block elements (paragraphs, buttons, layout boxes)
// are separated by a space, inline elements are not.
const INLINE_TAGS = new Set(['A', 'B', 'EM', 'I', 'SPAN', 'STRONG']);

function readableText(node: Node | null): string {
  const collect = (current: Node): string => {
    if (current.nodeType === Node.TEXT_NODE) return current.textContent || '';
    const inner = [...current.childNodes].map(collect).join('');
    return current instanceof Element && !INLINE_TAGS.has(current.tagName) ? ` ${inner} ` : inner;
  };
  return node ? collect(node).replace(/\s+/g, ' ').trim() : '';
}

function alertWithTitle(title: string): HTMLElement | null {
  return screen.queryByRole('alert', { name: title });
}

const requestsTo = (method: string, path: string) => server.requests
  .filter((request) => request.method === method && request.url.pathname === path);

function eventQueries(): Array<Record<string, string>> {
  return server.requests
    .filter(({ url }) => url.pathname === '/api/events' && !url.searchParams.has('offset'))
    .map(({ url }) => Object.fromEntries(url.searchParams));
}

// max_date is left out: it follows the clock (today plus the future days).
// min_date is set exactly when max_date is.
const FILTER_PARAMS = [
  'from',
  'to',
  'min_date',
  'include_untimed',
  'object_types',
  'object_type_mode',
  'time_kinds',
  'time_kind_mode',
  'record_kinds',
  'detection_bearing',
  'q',
  'sort_by',
  'sort_direction',
];

// The filter, date window and sort parameters of the newest event list query.
function latestEventQuery(): Record<string, string> {
  const queries = eventQueries();
  const query = queries[queries.length - 1] || {};
  return Object.fromEntries(FILTER_PARAMS.filter((key) => key in query).map((key) => [key, query[key]]));
}

describe('App page shell', () => {
  it('shows the Timeline inside the shared header', async () => {
    await renderTimeline();

    expect(currentViews()).toEqual(['Timeline']);
    expect(screen.getByRole('button', { name: `Current case ${CASE_NAME}. Show case actions` })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Settings' })).toBeTruthy();
    expect(timelineParts()).toEqual(ALL_TIMELINE_PARTS);
    expect(screen.getByText('3 table results')).toBeTruthy();
    // A case without network ingestion has no live status bar.
    expect(screen.queryByRole('region', { name: 'Live case status' })).toBeNull();
  });

  // The header says "current case" and "Close case", not "service case" and
  // "Deactivate", and the dialog still says what closing stops.
  it('names the current case in the header and closes it from its menu', async () => {
    const onCloseCase = vi.fn(async () => {});
    renderApp({ onCloseCase });
    await screen.findByText('Event 0 title');
    expect(screen.getByText('Current case:')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: `Current case ${CASE_NAME}. Show case actions` }));
    const menu = await screen.findByRole('menu');
    expect(readableText(menu)).toBe('Current case Switch case… Close case…');
    fireEvent.click(within(menu).getByRole('menuitem', { name: 'Close case…' }));

    const dialog = await screen.findByRole('dialog', { name: 'Close this case?' });
    expect(readableText(dialog)).toContain(`Current case ${CASE_NAME}`);
    expect(readableText(dialog)).toContain(
      'MCP will become unavailable for this case, current MCP requests will be interrupted, '
        + 'and running AI workers for this case will be stopped.',
    );
    expect(readableText(dialog)).not.toMatch(/service case|deactivat/i);
    expect(within(dialog).getByRole('button', { name: 'Keep case open' })).toBeTruthy();

    onCloseCase.mockRejectedValueOnce(new Error('the case is busy'));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close case' }));
    const failure = await within(dialog).findByText('The case could not be closed: the case is busy');
    expect(failure.closest('[role="alert"]')).toBeTruthy();

    fireEvent.click(within(dialog).getByRole('button', { name: 'Close case' }));
    await waitFor(() => expect(onCloseCase).toHaveBeenCalledTimes(2));
    expect(onCloseCase).toHaveBeenLastCalledWith('act-1');
  });

  it('shows the Case view without the Timeline parts', async () => {
    await renderTimeline();
    await navigate('Case');

    expect(await screen.findByRole('button', { name: 'Refresh case view' })).toBeTruthy();
    expect(screen.getByLabelText('Case assessment lane')).toBeTruthy();
    expect(currentViews()).toEqual(['Case']);
    expect(timelineParts()).toEqual(NO_TIMELINE_PARTS);
  });

  it('shows the Agents view without the Timeline parts', async () => {
    await renderTimeline();
    await navigate('Agents');

    expect(await screen.findByText('Agent Management')).toBeTruthy();
    expect(timelineParts()).toEqual(NO_TIMELINE_PARTS);
  });

  // A screen reader jumps between the filters, the evidence and its details
  // by landmark, and finds each view and its parts by heading.
  it('names the regions of each view and heads them', async () => {
    await renderTimeline();
    const timeline = screen.getByRole('main', { name: `Timeline: ${CASE_NAME}` });
    expect(within(timeline).getByRole('complementary', { name: 'Filters' })).toBeTruthy();
    expect(within(timeline).getByRole('heading', { level: 2, name: 'Evidence over time' })).toBeTruthy();
    expect(screen.queryByRole('complementary', { name: 'Evidence details' })).toBeNull();

    fireEvent.click(screen.getByText('Event 0 title'));
    const details = await screen.findByRole('complementary', { name: 'Evidence details' });
    expect(within(details).getByRole('heading', { level: 2, name: 'Event 0 title' })).toBeTruthy();

    await navigate('Case');
    expect(screen.getByRole('main', { name: `Case: ${CASE_NAME}` })).toBeTruthy();

    await navigate('Agents');
    const agents = screen.getByRole('main', { name: `Agents: ${CASE_NAME}` });
    expect(await within(agents).findByRole('heading', { level: 2, name: 'Agent Management' })).toBeTruthy();
  });

  it('shows the Operations view without the Timeline parts', async () => {
    await renderTimeline();
    await navigate('Operations');

    expect(await screen.findByRole('heading', { name: 'Operations' })).toBeTruthy();
    expect(timelineParts()).toEqual(NO_TIMELINE_PARTS);
  });

  it('opens on the Operations view when asked to', async () => {
    renderApp({ initialView: 'operations' });

    expect(await screen.findByRole('heading', { name: 'Operations' })).toBeTruthy();
    expect(currentViews()).toEqual(['Operations']);
    expect(timelineParts()).toEqual(NO_TIMELINE_PARTS);
    expect(server.requests.some(({ url }) => url.pathname === '/api/events')).toBe(false);
  });

  // The Timeline and the Case view mount when first shown and then stay
  // mounted, hidden; Agents and Operations mount only while shown.
  it('mounts each view when first shown and keeps only the Timeline and the Case view', async () => {
    const mounted = () => ({
      timeline: screen.queryAllByLabelText('Search evidence').length,
      case: screen.queryAllByLabelText('Case assessment lane').length,
      agents: screen.queryAllByText('Agent Management').length,
      operations: screen.queryAllByRole('heading', { name: 'Operations', hidden: true }).length,
    });
    renderApp({ initialView: 'operations' });
    await screen.findByRole('heading', { name: 'Operations' });
    expect(mounted()).toEqual({ timeline: 0, case: 0, agents: 0, operations: 1 });

    await navigate('Timeline');
    await screen.findByText('Event 0 title');
    expect(mounted()).toEqual({ timeline: 1, case: 0, agents: 0, operations: 0 });

    await navigate('Case');
    await screen.findByLabelText('Case assessment lane');
    expect(mounted()).toEqual({ timeline: 1, case: 1, agents: 0, operations: 0 });

    await navigate('Agents');
    await screen.findByText('Agent Management');
    expect(mounted()).toEqual({ timeline: 1, case: 1, agents: 1, operations: 0 });

    await navigate('Operations');
    await screen.findByRole('heading', { name: 'Operations' });
    expect(mounted()).toEqual({ timeline: 1, case: 1, agents: 0, operations: 1 });
  });

  it('returns to the Timeline from every view', async () => {
    await renderTimeline();
    for (const view of ['Case', 'Agents', 'Operations'] as const) {
      await navigate(view);
      await navigate('Timeline');
      expect(await screen.findByText('Event 0 title')).toBeTruthy();
      expect(timelineParts()).toEqual(ALL_TIMELINE_PARTS);
    }
  });

  it('closes the evidence details when the Case view opens', async () => {
    await renderTimeline();
    fireEvent.click(screen.getByText('Event 0 title'));
    await screen.findByRole('button', { name: 'Close evidence details' });

    await navigate('Case');
    expect(screen.queryByRole('button', { name: 'Close evidence details' })).toBeNull();
  });

  it('shows a loading case name until the metadata arrives', async () => {
    let releaseMeta = () => {};
    server.metaGate = new Promise((resolve) => { releaseMeta = resolve; });
    renderApp();

    const caseButton = await screen.findByRole('button', { name: 'Current case Loading.... Show case actions' });
    expect(caseButton.hasAttribute('disabled')).toBe(true);

    releaseMeta();
    const loadedButton = await screen.findByRole('button', { name: `Current case ${CASE_NAME}. Show case actions` });
    expect(loadedButton.hasAttribute('disabled')).toBe(false);
  });

  it.each<[ViewName, Partial<ComponentProps<typeof App>>]>([
    ['Timeline', {}],
    ['Operations', { initialView: 'operations' }],
  ])('reports case metadata that did not load in the %s view and loads it on retry', async (_, props) => {
    server.metaFails = true;
    renderApp(props);

    const alert = await screen.findByRole('alert', { name: 'Case details could not be loaded' });
    expect(readableText(alert)).toContain('API error: 500 Internal Server Error: database is locked');
    expect(screen.getByRole('button', { name: 'Current case Loading.... Show case actions' })).toBeTruthy();

    server.metaFails = false;
    fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }));
    const loadedButton = await screen.findByRole('button', { name: `Current case ${CASE_NAME}. Show case actions` });
    expect(loadedButton.hasAttribute('disabled')).toBe(false);
    expect(alertWithTitle('Case details could not be loaded')).toBeNull();
  });

  it('keeps the header mounted across view switches', async () => {
    await renderTimeline();
    const settingsButton = screen.getByRole('button', { name: 'Settings' });

    for (const view of ['Case', 'Agents', 'Operations', 'Timeline'] as const) {
      await navigate(view);
      expect(screen.getByRole('button', { name: 'Settings' })).toBe(settingsButton);
    }
  });

  it('opens the settings from the header in every view', async () => {
    await renderTimeline();

    for (const view of ['Timeline', 'Case', 'Agents', 'Operations'] as const) {
      await navigate(view);
      const dialog = await openSettings();
      expect(dialog.textContent).toContain('General');
      await closeSettings();
    }
  });

  it('saves the settings from every view', async () => {
    await renderTimeline();

    for (const [index, view] of (['Timeline', 'Case', 'Agents', 'Operations'] as const).entries()) {
      await navigate(view);
      await openSettings();
      fireEvent.click(screen.getByRole('button', { name: 'Save Settings' }));
      await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Settings' })).toBeNull());
      expect(requestsTo('POST', '/api/config')).toHaveLength(index + 1);
    }
  });

  it('removes exclusions and clears tags from the settings outside the Timeline', async () => {
    server.exclusionFilters = [
      { id: 7, pattern: 'C:\\Temp\\', filter_type: 'path', created_at: '2026-01-01T00:00:00Z' },
    ];
    server.tags = { dropper: { count: 2, human: 2, agent: 0 } };
    const confirm = vi.spyOn(window, 'confirm');
    await renderTimeline();
    await navigate('Agents');
    await openSettings();

    await deleteHumanTags('Delete 2 human tags');
    await waitFor(() => expect(requestsTo('DELETE', '/api/tags')).toHaveLength(1));
    expect(confirm).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole('tab', { name: /Exclusions/ }));
    fireEvent.click(await screen.findByRole('button', { name: 'Remove exclusion C:\\Temp\\' }));
    await waitFor(() => expect(requestsTo('DELETE', '/api/exclusion-filters/7')).toHaveLength(1));
    expect(await screen.findByText('Exclusion removed')).toBeTruthy();
  });

  it('keeps the live case status in every view and opens Operations from it', async () => {
    const ingestion: CaseIngestionMeta = { network_received: true, lifecycle: 'open' };
    server.meta = caseMeta({ ingestion });
    await renderTimeline();
    const liveStatus = await screen.findByRole('region', { name: 'Live case status' });

    for (const view of ['Case', 'Agents', 'Timeline'] as const) {
      await navigate(view);
      expect(screen.getByRole('region', { name: 'Live case status' })).toBe(liveStatus);
    }

    fireEvent.click(screen.getByRole('button', { name: 'Receiver operations' }));
    await waitFor(() => expect(currentViews()).toEqual(['Operations']));
  });

  it('keeps the undo toast visible across a view switch', async () => {
    await renderTimeline();
    await showUndoToast();

    await navigate('Case');
    expect(screen.getByText('Analyst bookmark added')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Undo' })).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Dismiss notification' }));
    expect(screen.queryByText('Analyst bookmark added')).toBeNull();
  });

  // The shell stays mounted across view switches: the undo toast keeps its
  // countdown and the settings keep their tab.
  it('keeps the undo toast mounted across a view switch', async () => {
    await renderTimeline();
    const toast = await showUndoToast();

    await navigate('Case');
    expect(screen.getByText('Analyst bookmark added')).toBe(toast);
  });

  it('keeps the settings tab across a view switch', async () => {
    await renderTimeline();
    await openSettings();
    fireEvent.click(screen.getByRole('tab', { name: 'Shortcuts' }));
    await closeSettings();

    await navigate('Case');
    await openSettings();
    expect(screen.getByRole('tab', { name: 'Shortcuts' }).getAttribute('aria-selected')).toBe('true');
  });
});

describe('RootApp', () => {
  function renderRoot() {
    return render(
      <MantineProvider theme={theme} defaultColorScheme="dark">
        <RootApp />
      </MantineProvider>,
    );
  }

  it('shows the setup page and no case shell without an active case', async () => {
    server.appState = { mode: 'setup', mcp: MCP_INFO };
    renderRoot();

    expect(await screen.findByRole('tablist')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Timeline' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Settings' })).toBeNull();
  });

  it('shows the case shell for an active case', async () => {
    renderRoot();

    expect(await screen.findByText('Event 0 title')).toBeTruthy();
    expect(currentViews()).toEqual(['Timeline']);
  });
});

// Switch case… in the header's case menu closes the current case with its
// activation ID and then opens the other one, through the routes the close
// dialog and the setup page use.
describe('RootApp case switching', () => {
  const OTHER = 'case2';
  let storedCases: CaseSummary[];
  let switchRequests: Array<{ method: string; path: string; ifMatch: string | null }>;
  let closeReply: () => Response;
  let activateReply: (name: string) => Response;

  function renderRoot() {
    return render(
      <MantineProvider theme={theme} defaultColorScheme="dark">
        <RootApp />
      </MantineProvider>,
    );
  }

  beforeEach(() => {
    storedCases = [
      { name: CASE_NAME, source_records: 3, import_time: '2026-11-01T10:00:00Z', last_opened: '2026-11-11T09:00:00Z' },
      { name: 'never-opened', source_records: 10, import_time: '2026-09-01T10:00:00Z' },
      { name: OTHER, source_records: 764_338, import_time: '2026-08-28T09:11:57Z', last_opened: '2026-11-10T08:30:00Z' },
    ] as CaseSummary[];
    switchRequests = [];
    closeReply = () => json({
      mode: 'setup',
      mcp: { ...MCP_INFO, available: false, active_case: '', case_activation_id: undefined, status_reason: 'deactivated' },
    });
    activateReply = (name) => json({
      mode: 'ready',
      active_case: { name },
      mcp: { ...MCP_INFO, active_case: name, case_activation_id: `act-${name}` },
    });
    const caseAPI = globalThis.fetch;
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(input instanceof Request ? input.url : String(input), window.location.origin);
      const method = (init?.method || 'GET').toUpperCase();
      const record = () => switchRequests.push({
        method,
        path: url.pathname,
        ifMatch: new Headers(init?.headers).get('If-Match'),
      });
      if (method === 'GET' && url.pathname === '/api/cases') return json(storedCases);
      if (method === 'POST' && url.pathname === '/api/case/close') {
        record();
        const reply = closeReply();
        if (reply.ok) server.appState = await reply.clone().json() as ServerAppState;
        return reply;
      }
      const activation = url.pathname.match(/^\/api\/cases\/([^/]+)\/activate$/);
      if (method === 'POST' && activation) {
        record();
        const name = decodeURIComponent(activation[1]);
        const reply = activateReply(name);
        if (reply.ok) {
          server.appState = await reply.clone().json() as ServerAppState;
          server.meta = caseMeta({ case_name: name });
        }
        return reply;
      }
      return caseAPI(input, init);
    }));
  });

  async function openSwitchDialog(): Promise<HTMLElement> {
    renderRoot();
    // The header names the case once its metadata is loaded; a receiver case
    // opens on Operations.
    fireEvent.click(await screen.findByRole('button', { name: `Current case ${CASE_NAME}. Show case actions` }));
    const menu = await screen.findByRole('menu');
    expect(readableText(menu)).toBe('Current case Switch case… Close case…');
    fireEvent.click(within(menu).getByRole('menuitem', { name: 'Switch case…' }));
    return screen.findByRole('dialog', { name: 'Switch case' });
  }

  function switchButtons(list: HTMLElement): string[] {
    return within(list).getAllByRole('listitem')
      .map((item) => within(item).getByRole('button').getAttribute('aria-label') ?? '');
  }

  it('lists the other cases, says what switching stops and switches in one step', async () => {
    const dialog = await openSwitchDialog();
    // What switching stops, in the close dialog's words.
    expect(readableText(dialog)).toContain(`Current case ${CASE_NAME}`);
    expect(readableText(dialog)).toContain(
      'MCP will become unavailable for this case, current MCP requests will be interrupted, '
        + 'and running AI workers for this case will be stopped. Other browser tabs will also '
        + 'leave the active analysis.',
    );
    // The other stored cases, the most recently opened first.
    const list = await within(dialog).findByRole('list', { name: 'Other cases' });
    expect(switchButtons(list)).toEqual([`Switch to case ${OTHER}`, 'Switch to case never-opened']);
    expect(readableText(list)).toContain(`${OTHER} 764,338 records · Last opened 2026-11-10 08:30 UTC`);
    expect(readableText(list)).toContain('never-opened 10 records · Created 2026-09-01 10:00 UTC');
    expect(switchRequests).toEqual([]);

    fireEvent.click(within(dialog).getByRole('button', { name: `Switch to case ${OTHER}` }));
    expect(await screen.findByRole('button', { name: `Current case ${OTHER}. Show case actions` })).toBeTruthy();
    expect(switchRequests).toEqual([
      { method: 'POST', path: '/api/case/close', ifMatch: '"act-1"' },
      { method: 'POST', path: `/api/cases/${OTHER}/activate`, ifMatch: null },
    ]);
    expect(screen.queryByRole('dialog', { name: 'Switch case' })).toBeNull();
    expect(currentViews()).toEqual(['Timeline']);
  });

  it('keeps the current case open when it cannot be closed', async () => {
    closeReply = () => json(
      { error: 'the current case changed after confirmation; refresh the service state and confirm again' },
      412,
      'Precondition Failed',
    );
    const dialog = await openSwitchDialog();
    await within(dialog).findByRole('list', { name: 'Other cases' });
    fireEvent.click(within(dialog).getByRole('button', { name: `Switch to case ${OTHER}` }));

    const failure = await within(dialog).findByText(/^The case could not be switched: .*the current case changed after confirmation/);
    expect(failure.closest('[role="alert"]')).toBeTruthy();
    expect(switchRequests.map((request) => request.path)).toEqual(['/api/case/close']);
    expect(screen.getByRole('button', { name: `Current case ${CASE_NAME}. Show case actions` })).toBeTruthy();
  });

  it('opens the case list with the reason when the other case does not open', async () => {
    activateReply = () => json({ error: `could not open case ${OTHER}` }, 500, 'Internal Server Error');
    const dialog = await openSwitchDialog();
    await within(dialog).findByRole('list', { name: 'Other cases' });
    fireEvent.click(within(dialog).getByRole('button', { name: `Switch to case ${OTHER}` }));

    const notice = await screen.findByText(
      new RegExp(`^Case “${CASE_NAME}” was closed, but case “${OTHER}” could not be opened: .*could not open case ${OTHER}`),
    );
    expect(notice.closest('[role="status"]')).toBeTruthy();
    expect(screen.getByRole('tab', { name: /Open case/ }).getAttribute('aria-selected')).toBe('true');
    expect(screen.queryByRole('button', { name: 'Timeline' })).toBeNull();
    expect(switchRequests.map((request) => request.path)).toEqual(['/api/case/close', `/api/cases/${OTHER}/activate`]);
  });

  it('marks the network receiver case among the other cases', async () => {
    server.appState = {
      ...server.appState,
      mcp: { ...MCP_INFO, status_reason: 'blocked_by_active_case' },
      ingestion: { enabled: true, case_name: OTHER },
    };
    const dialog = await openSwitchDialog();
    const list = await within(dialog).findByRole('list', { name: 'Other cases' });
    const receiverRow = within(list).getByRole('button', { name: `Switch to case ${OTHER}` }).closest('li');
    expect(readableText(receiverRow)).toContain('Network receiver');
    expect(readableText(dialog)).not.toContain('is not reopened automatically');
  });

  it('says that the network receiver does not reopen its case after a switch', async () => {
    server.appState = {
      ...server.appState,
      mcp: { ...MCP_INFO, binding_mode: 'receiver' },
      ingestion: { enabled: true, case_name: CASE_NAME },
    };
    const dialog = await openSwitchDialog();
    await within(dialog).findByRole('list', { name: 'Other cases' });
    expect(readableText(dialog)).toContain(
      'The network receiver keeps collecting into this case, but it is not reopened automatically '
        + 'until the service restarts. Switch back to it here.',
    );
  });
});

// View in Case on an agent run opens the Case view on the run's items with the
// lane and filters that show them, whatever the analyst left the view on.
describe('App View in Case', () => {
  it('opens the Case view on the run in the default lane with every annotation shown', { timeout: 15_000 }, async () => {
    server.caseEvents = makeCaseEvents(2);
    server.agentRuns = [{
      run_id: 'run-1',
      scenario_name: 'Persistence sweep',
      scenario_path: 'built-in/persistence-sweep.yaml',
      status: 'completed',
      started_at: '2026-01-01T10:00:00Z',
      completed_at: '2026-01-01T10:30:00Z',
      dry_run: false,
    }];
    server.agentOutcomes.set('run-1', {
      run_id: 'run-1',
      verdicts: { malicious: 1, suspicious: 0, benign: 0, unknown: 0 },
      annotated_events: 1,
      case_events: 1,
      decisions: { open: 1, confirmed: 0, dismissed: 0 },
      top: [],
    });
    await renderTimeline();

    // The analyst leaves the Case view on the Dismissed lane, AI items hidden.
    await navigate('Case');
    fireEvent.click(await screen.findByRole('radio', { name: /^Dismissed/ }));
    fireEvent.click(screen.getByRole('button', { name: 'AI' }));
    await waitFor(() => expect(screen.getByRole('button', { name: 'AI' }).getAttribute('aria-pressed')).toBe('false'));

    await navigate('Agents');
    fireEvent.click(await screen.findByRole('tab', { name: /Finished/ }));
    fireEvent.click(await screen.findByRole('button', { name: 'View in Case' }));

    await waitFor(() => expect(navButton('Case').getAttribute('aria-current')).toBe('page'));
    expect(await screen.findByRole('status', { name: 'Agent run filter' })).toBeTruthy();
    expect(screen.getByRole<HTMLInputElement>('radio', { name: /^Actionable/ }).checked).toBe(true);
    expect(screen.getByRole('button', { name: 'AI' }).getAttribute('aria-pressed')).toBe('true');
    expect(screen.getByRole('button', { name: 'Human' }).getAttribute('aria-pressed')).toBe('true');
    await waitFor(() => {
      const query = [...server.requests].reverse().find(({ url }) => url.pathname === '/api/case-events')?.url.searchParams;
      expect(query?.get('run_id')).toBe('run-1');
      expect(query?.get('lane')).toBe('actionable');
      expect(query?.get('categories')?.split(',').sort()).toEqual(['agent', 'human']);
    });
  });
});

describe('App case warnings', () => {
  const NETWORK_TITLE = 'Network receiver diagnostics need review';
  const IMPORT_TITLE = 'Import completed with warnings';
  const LEGACY_TITLE = 'This legacy import may have lost source records';
  const SKIPPED_TEXT = /input file\(s\) were skipped/;

  it('shows no warning for a clean case', async () => {
    await renderTimeline();

    expect(alertWithTitle(NETWORK_TITLE)).toBeNull();
    expect(alertWithTitle(IMPORT_TITLE)).toBeNull();
    expect(alertWithTitle(LEGACY_TITLE)).toBeNull();
    expect(screen.queryByText(SKIPPED_TEXT)).toBeNull();
    expect(screen.queryAllByRole('alert')).toEqual([]);
  });

  it.each<[string, CaseIngestionMeta, string | null]>([
    [
      'a degraded receiver with rejected records',
      { network_received: true, lifecycle: 'published', health: 'degraded', rejected: 3 },
      'Some received records need attention. 3 received records need review.',
    ],
    [
      'a failed receiver',
      { network_received: true, lifecycle: 'published', health: 'failed', rejected: 1 },
      'THOR Lens recorded a receiver error while collecting this case. 1 received record needs review.',
    ],
    [
      'rejected records without a health value',
      { network_received: true, lifecycle: 'receive_failed', rejected: 2 },
      'Receiver health could not be verified. 2 received records need review.',
    ],
    [
      'a healthy receiver with rejected records',
      { network_received: true, lifecycle: 'published', health: 'healthy', rejected: 4 },
      '4 received records need review.',
    ],
    [
      'a healthy receiver without rejected records',
      { network_received: true, lifecycle: 'published', health: 'healthy', rejected: 0 },
      null,
    ],
    [
      'an open receiver',
      { network_received: true, lifecycle: 'open', health: 'failed', rejected: 5 },
      null,
    ],
    [
      'an imported case',
      { network_received: false, lifecycle: 'published', health: 'failed', rejected: 5 },
      null,
    ],
  ])('network receiver warning for %s', async (_, ingestion, expectedText) => {
    server.meta = caseMeta({ ingestion });
    await renderTimeline();

    const alert = alertWithTitle(NETWORK_TITLE);
    if (expectedText === null) {
      expect(alert).toBeNull();
      return;
    }
    expect(readableText(alert)).toBe(`${NETWORK_TITLE} ${expectedText}`);

    fireEvent.click(screen.getByRole('button', { name: 'Dismiss network ingestion warning' }));
    await waitFor(() => expect(alertWithTitle(NETWORK_TITLE)).toBeNull());
  });

  it.each<[string, Partial<CaseMeta>, string]>([
    [
      'unparsed records and records with warnings',
      { fallback_lines: 2, import_diagnostics: 5, parse_error_report: 'import_diagnostics.jsonl' },
      '5 records need review. 2 records could not be parsed, but their raw content was preserved as “Unparsed input records”. 3 records were imported with missing or invalid fields. No source records were discarded. Review import_diagnostics.jsonl for details.',
    ],
    [
      'one unparsed record',
      { fallback_lines: 1 },
      '1 record needs review. 1 record could not be parsed, but its raw content was preserved as an “Unparsed input record”. No source records were discarded. Review import_diagnostics.jsonl for details.',
    ],
    [
      'one record with warnings',
      { import_diagnostics: 1, parse_error_report: 'diag.jsonl' },
      '1 record needs review. 1 record was imported with missing or invalid fields. No source records were discarded. Review diag.jsonl for details.',
    ],
  ])('import warning for %s', async (_, metaOverrides, expectedText) => {
    server.meta = caseMeta(metaOverrides);
    await renderTimeline();

    const alert = alertWithTitle(IMPORT_TITLE);
    const hasUnparsed = Boolean(metaOverrides.fallback_lines);
    expect(readableText(alert)).toBe(
      `${IMPORT_TITLE} ${expectedText}${hasUnparsed ? ' Show unparsed records' : ''}`,
    );
    expect(Boolean(screen.queryByRole('button', { name: 'Show unparsed records' }))).toBe(hasUnparsed);
    expect(alertWithTitle(LEGACY_TITLE)).toBeNull();
  });

  it.each<[Partial<CaseMeta>, string]>([
    [{ parse_errors: 4 }, '4 source records were not imported or preserved. Review parse_errors.jsonl before relying on this legacy case.'],
    [{ parse_errors: 1, parse_error_report: 'errors.jsonl' }, '1 source record was not imported or preserved. Review errors.jsonl before relying on this legacy case.'],
  ])('legacy import warning for %j', async (metaOverrides, expectedText) => {
    server.meta = caseMeta(metaOverrides);
    await renderTimeline();

    expect(readableText(alertWithTitle(LEGACY_TITLE))).toBe(`${LEGACY_TITLE} ${expectedText}`);
    expect(alertWithTitle(IMPORT_TITLE)).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Dismiss legacy import warning' }));
    await waitFor(() => expect(alertWithTitle(LEGACY_TITLE)).toBeNull());
  });

  it('prefers the import warning over the legacy warning', async () => {
    server.meta = caseMeta({ parse_errors: 4, import_diagnostics: 2 });
    await renderTimeline();

    expect(alertWithTitle(IMPORT_TITLE)).not.toBeNull();
    expect(alertWithTitle(LEGACY_TITLE)).toBeNull();
  });

  it('lists skipped input files', async () => {
    server.meta = caseMeta({ skipped_files: ['a.bin', 'b.bin'] });
    await renderTimeline();

    expect(readableText(screen.getByText(SKIPPED_TEXT).closest('[role="alert"]'))).toBe(
      '2 input file(s) were skipped because their format could not be detected.',
    );
  });

  it('keeps the case warnings in order above the evidence', async () => {
    server.meta = caseMeta({
      ingestion: { network_received: true, lifecycle: 'published', health: 'degraded' },
      import_diagnostics: 2,
      skipped_files: ['a.bin'],
    });
    server.hiddenByTimeRange = 2;
    await renderTimeline();

    const alerts = screen.getAllByRole('alert');
    expect(alerts.map((alert) => readableText(alert).slice(0, 40))).toEqual([
      'Network receiver diagnostics need review',
      'Import completed with warnings 2 records',
      '1 input file(s) were skipped because the',
      '2 evidence row(s) match your search but ',
    ]);
    const scopeBar = screen.getByText('3 table results');
    for (const alert of alerts) {
      expect(alert.compareDocumentPosition(scopeBar) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    }
  });

  it('keeps dismissed warnings dismissed across view switches', async () => {
    server.meta = caseMeta({
      ingestion: { network_received: true, lifecycle: 'published', health: 'degraded' },
      import_diagnostics: 2,
    });
    await renderTimeline();

    fireEvent.click(screen.getByRole('button', { name: 'Dismiss import warning' }));
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss network ingestion warning' }));
    await waitFor(() => expect(alertWithTitle(IMPORT_TITLE)).toBeNull());
    await waitFor(() => expect(alertWithTitle(NETWORK_TITLE)).toBeNull());

    await navigate('Case');
    await navigate('Timeline');
    await screen.findByText('Event 0 title');
    expect(alertWithTitle(IMPORT_TITLE)).toBeNull();
    expect(alertWithTitle(NETWORK_TITLE)).toBeNull();
  });

  it('shows an event load error', async () => {
    server.eventsFail = true;
    renderApp();

    const message = await screen.findByText('API error: 500 Internal Server Error: database is locked');
    expect(message.closest('[role="alert"]')).not.toBeNull();
  });

  it('offers the hidden events and the settings when the date window hides results', async () => {
    server.hiddenByTimeRange = 7;
    await renderTimeline();

    const alert = screen.getByText(/match your search but are hidden/).closest('[role="alert"]');
    expect(readableText(alert)).toBe(
      '7 evidence row(s) match your search but are hidden due to time range settings. Show These Events Change Settings',
    );
    expect(latestEventQuery().min_date).toBe('2000-01-01T00:00:00Z');

    fireEvent.click(screen.getByRole('button', { name: 'Show These Events' }));
    await waitFor(() => expect(latestEventQuery().min_date).toBeUndefined());
    expect(screen.getByRole('button', { name: 'Back to previous selection' }).hasAttribute('disabled')).toBe(false);

    fireEvent.click(screen.getByRole('button', { name: 'Change Settings' }));
    expect(await screen.findByRole('dialog', { name: 'Settings' })).toBeTruthy();
  });
});

describe('App first screen', () => {
  const bucketQueries = () => requestsTo('GET', '/api/buckets-by-type')
    .map(({ url }) => Object.fromEntries(url.searchParams));
  const latestBucketQuery = () => bucketQueries()[bucketQueries().length - 1];
  // The event table's newest query: the query for the latest evidence that
  // the range presets count back from has a limit of one row.
  const latestTableQuery = () => eventQueries().filter((query) => query.limit !== '1').pop();
  // One month of bars, all inside the configured window. The case's metadata
  // knows one more timeline point: it lies before the window.
  const BARS = [
    { bucket: '2024-01-10T00:00:00Z', total: 2, type_counts: { file: 2 }, max_score: 50 },
    { bucket: '2024-01-11T00:00:00Z', total: 2, type_counts: { file: 2 }, max_score: 50 },
  ];
  const WIDE_META = caseMeta({
    timeline_rows: 8,
    source_records: 4,
    timeline_timed_rows: 5,
    untimed_rows: 3,
    fully_untimed_rows: 3,
    min_ts: '1899-12-30T00:00:00Z',
    max_ts: '2106-01-21T05:21:39Z',
  });

  beforeEach(() => {
    server.meta = WIDE_META;
    const fakeApi = globalThis.fetch;
    vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(input instanceof Request ? input.url : String(input), window.location.origin);
      if (url.pathname === '/api/buckets-by-type') {
        await fakeApi(input, init);
        return json(BARS);
      }
      return fakeApi(input, init);
    });
  });

  it('fits the axis to the evidence until "Case range" asks for the whole window', async () => {
    const outlierBars = [
      { bucket: '2012-02-01T00:00:00Z', total: 1, type_counts: { file: 1 }, max_score: 50 },
      { bucket: '2024-01-01T00:00:00Z', total: 99, type_counts: { file: 99 }, max_score: 50 },
    ];
    const fakeApi = globalThis.fetch;
    vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(input instanceof Request ? input.url : String(input), window.location.origin);
      if (url.pathname === '/api/buckets-by-type') {
        await fakeApi(input, init);
        if (url.searchParams.get('bucket') === 'month' && !url.searchParams.has('from')) return json(outlierBars);
        return json([{ bucket: '2024-01-10T00:00:00Z', total: 2, type_counts: { file: 2 }, max_score: 50 }]);
      }
      return fakeApi(input, init);
    });
    await renderTimeline();

    // 1 of the 100 points lies years before the others.
    const status = await screen.findByRole('button', { name: /^Fitted axis, 2024-01-01 to 2024-01-31/ });
    expect(latestBucketQuery()).toMatchObject({ from: '2024-01-01T00:00:00', to: '2024-01-31T23:59:59.999999999' });
    expect(screen.queryByText('Fit axis to evidence')).toBeNull();

    fireEvent.click(status);

    expect(await screen.findByRole('button', { name: 'Fit axis to evidence' })).toBeTruthy();
    expect(latestBucketQuery().from).toBeUndefined();
    expect(screen.queryByRole('button', { name: /^Fitted axis/ })).toBeNull();

    const queriesBefore = bucketQueries().length;
    fireEvent.click(screen.getByRole('button', { name: 'Fit axis to evidence' }));

    await screen.findByRole('button', { name: /^Fitted axis, 2024-01-01 to 2024-01-31/ });
    expect(latestBucketQuery()).toMatchObject({ from: '2024-01-01T00:00:00' });
    // The fit it found is still good: only the fitted bars load again.
    expect(bucketQueries().length).toBe(queriesBefore + 1);
  });

  it('sorts by the highest score until the analyst chooses another order', async () => {
    await renderTimeline();

    expect(latestTableQuery()).toMatchObject({ sort_by: 'score', sort_direction: 'desc' });
    expect(screen.getByDisplayValue('Score · highest first')).toBeTruthy();
  });

  it('"Case range" shows the configured date window, without the outliers', async () => {
    await renderTimeline();
    await waitFor(() => expect(bucketQueries().length).toBeGreaterThan(0));

    fireEvent.click(screen.getByRole('button', { name: /^Show the configured date window/ }));

    await waitFor(() => expect(latestBucketQuery()).toMatchObject({ min_date: '2000-01-01T00:00:00Z' }));
    expect(latestBucketQuery().to).not.toBe('2106-01-21T05:21:39Z');
    expect(latestTableQuery()).toMatchObject({ min_date: '2000-01-01T00:00:00Z', include_untimed: 'true' });
    expect(screen.queryByText('Full case range')).toBeNull();
  });

  it('"Show full case" is what includes the outliers', async () => {
    await renderTimeline();

    fireEvent.click(await screen.findByRole('button', { name: /outside the configured date window\. Show full case range\.$/ }));

    await waitFor(() => expect(latestBucketQuery()).toMatchObject({
      min_date: '1899-12-30T00:00:00Z',
      to: '2106-01-21T05:21:39Z',
    }));
    expect(await screen.findByText('Full case range')).toBeTruthy();
  });

  it('shows one count on the first screen and breaks it down on request', async () => {
    server.filteredCounts = {
      ...server.filteredCounts,
      time_kinds: { MODIFIED: 2, UNTIMED: 1 },
    };
    await renderTimeline();

    expect(screen.getByText('3 table results')).toBeTruthy();
    expect(screen.queryByText(/records →/)).toBeNull();
    expect(screen.queryByText(/^\d[\d,]* timeline points?$/)).toBeNull();
    expect(screen.getByText('Evidence over time').parentElement!.textContent).not.toMatch(/timeline point/);

    fireEvent.click(screen.getByRole('button', { name: 'Open case summary' }));
    const summary = within(await screen.findByRole('dialog'));
    const value = (label: string) => summary.getByText(label).parentElement!.lastElementChild!.textContent;
    expect({
      results: value('Table results'),
      onTimeline: value('On the timeline'),
      untimedInView: value('Without timeline time'),
      records: value('Source records'),
      rows: value('Rows'),
      points: value('Timeline points'),
      untimed: value('No timeline time'),
    }).toEqual({
      results: '3',
      onTimeline: '2',
      untimedInView: '1',
      records: '4',
      rows: '8',
      points: '5',
      untimed: '3',
    });
  });

  it('"No timeline time" lists every row it stands for', async () => {
    await renderTimeline();

    fireEvent.click(screen.getByRole('button', { name: 'No timeline time' }));

    await waitFor(() => expect(latestEventQuery()).toMatchObject({
      time_kinds: 'UNTIMED,INVALID_OUT_OF_RANGE',
      time_kind_mode: 'include',
    }));
  });
});

describe('App filter presets', () => {
  const PRESET_META = caseMeta({
    record_kind_counts: { assessment: 10, message: 5 },
    assessment_source_records: 10,
    timed_assessment_records: 6,
    detection_bearing_source_records: 3,
    observation_only_rows: 5,
    fully_untimed_rows: 4,
    fallback_lines: 2,
    import_diagnostics: 2,
  });

  // A pivot from the context menu sets a date range, a brush selection, a
  // selection history entry and the full case range. Every preset starts
  // from the default filters, without a brush (which also leaves the full
  // case range for the configured date window) and with a fresh history.
  async function pivotToEventTime() {
    await renderTimeline();
    fireEvent.contextMenu(screen.getByText('Event 0 title'));
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Based on time' }));
    await waitFor(() => expect(latestEventQuery().from).toBe('2024-01-10T11:30:00'));
    expect(screen.getByRole('button', { name: 'Clear Selection' })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Back to previous selection' }).hasAttribute('disabled')).toBe(false);
  }

  async function expectPresetApplied(expectedQuery: Record<string, string>, expectedSort: string) {
    await waitFor(() => expect(latestEventQuery()).toEqual(expectedQuery));
    expect(screen.queryByRole('button', { name: 'Clear Selection' })).toBeNull();
    expect(screen.getByRole('button', { name: 'Back to previous selection' }).hasAttribute('disabled')).toBe(true);
    expect(JSON.parse(window.localStorage.getItem(SORT_STORAGE_KEY) || 'null')).toBe(expectedSort);
  }

  beforeEach(() => {
    server.meta = PRESET_META;
    window.localStorage.setItem(SORT_STORAGE_KEY, JSON.stringify('score-asc'));
  });

  it('starts from the stored sort and pivots to the event time', async () => {
    await pivotToEventTime();

    expect(latestEventQuery()).toEqual({
      from: '2024-01-10T11:30:00',
      to: '2024-01-10T12:30:00',
      sort_by: 'timestamp',
      sort_direction: 'asc',
    });
    expect(eventQueries()[0]).toMatchObject({ sort_by: 'score', sort_direction: 'asc', min_date: '2000-01-01T00:00:00Z' });
  });

  it.each<[string, Record<string, string>, string]>([
    [
      'Assessments',
      { min_date: '2000-01-01T00:00:00Z', include_untimed: 'true', record_kinds: 'assessment', sort_by: 'timestamp', sort_direction: 'desc' },
      'time-desc',
    ],
    [
      'Detection-bearing',
      { include_untimed: 'true', record_kinds: 'assessment', detection_bearing: 'true', sort_by: 'score', sort_direction: 'desc' },
      'score-desc',
    ],
    [
      'No timeline time',
      { include_untimed: 'true', time_kinds: 'UNTIMED,INVALID_OUT_OF_RANGE', time_kind_mode: 'include', record_kinds: 'assessment', sort_by: 'observation', sort_direction: 'desc' },
      'observed-desc',
    ],
    [
      'Scan messages',
      { include_untimed: 'true', record_kinds: 'message', sort_by: 'observation', sort_direction: 'desc' },
      'observed-desc',
    ],
    [
      'Show unparsed records',
      { include_untimed: 'true', object_types: 'unparsed record', object_type_mode: 'include', time_kinds: 'UNTIMED', time_kind_mode: 'include', sort_by: 'score', sort_direction: 'asc' },
      'score-asc',
    ],
    [
      'Reset table filters',
      { min_date: '2000-01-01T00:00:00Z', include_untimed: 'true', sort_by: 'score', sort_direction: 'asc' },
      'score-asc',
    ],
  ])('"%s" applies its filters and sort', async (buttonName, expectedQuery, expectedSort) => {
    await pivotToEventTime();

    fireEvent.click(screen.getByRole('button', { name: buttonName }));
    await expectPresetApplied(expectedQuery, expectedSort);
  });

  it('"Reset table filters" leaves an observation sort for the default sort', async () => {
    window.localStorage.setItem(SORT_STORAGE_KEY, JSON.stringify('observed-asc'));
    await pivotToEventTime();

    fireEvent.click(screen.getByRole('button', { name: 'Reset table filters' }));
    await expectPresetApplied(
      { min_date: '2000-01-01T00:00:00Z', include_untimed: 'true', sort_by: 'score', sort_direction: 'desc' },
      'score-desc',
    );
  });

  it('untimed evidence without record roles or observation times sorts by score', async () => {
    server.meta = caseMeta({ fully_untimed_rows: 4 });
    await pivotToEventTime();

    fireEvent.click(screen.getByRole('button', { name: 'No timeline time' }));
    await expectPresetApplied(
      { include_untimed: 'true', time_kinds: 'UNTIMED,INVALID_OUT_OF_RANGE', time_kind_mode: 'include', sort_by: 'score', sort_direction: 'desc' },
      'score-desc',
    );
  });
});

// The active-filter chips above the table each remove their own filter, in
// the state the filters panel shows.
describe('App filter chips', () => {
  // The newest event list query, without the page and the end of the date
  // window, which follows the clock.
  function shownQuery(): Record<string, string> {
    const queries = eventQueries();
    return Object.fromEntries(Object.entries(queries[queries.length - 1] || {})
      .filter(([key]) => !['limit', 'max_date', 'selected_event_id', 'selected_event_ts'].includes(key)));
  }

  const removeControls = () => screen.queryAllByRole('button', { name: /^Remove filter: / })
    .map((button) => button.getAttribute('aria-label'));
  const searchBox = () => screen.getByLabelText<HTMLInputElement>('Search evidence');

  it('removes only the filter of its chip, and the panel and the table follow', async () => {
    await renderTimeline();
    fireEvent.change(searchBox(), { target: { value: 'payload' } });
    fireEvent.keyDown(searchBox(), { key: 'Enter' });
    fireEvent.click(screen.getByRole('button', { name: /^Minimum score 60\+/ }));
    fireEvent.click(screen.getByRole('checkbox', { name: 'Tagged (AI)' }));
    await waitFor(() => expect(shownQuery()).toMatchObject({ q: 'payload', min_score: '60', tagged_by: 'agent' }));
    expect(removeControls()).toEqual([
      'Remove filter: Search: “payload”',
      'Remove filter: Minimum score: 60+ (Warning)',
      'Remove filter: Tagged by: AI',
    ]);

    fireEvent.click(screen.getByRole('button', { name: 'Remove filter: Minimum score: 60+ (Warning)' }));

    await waitFor(() => expect(shownQuery().min_score).toBeUndefined());
    expect(shownQuery()).toMatchObject({ q: 'payload', tagged_by: 'agent' });
    expect(removeControls()).toEqual(['Remove filter: Search: “payload”', 'Remove filter: Tagged by: AI']);
    expect(screen.getByRole('button', { name: /^Minimum score 0\+/ }).getAttribute('aria-pressed')).toBe('true');
    expect(screen.getByRole<HTMLInputElement>('checkbox', { name: 'Tagged (AI)' }).checked).toBe(true);
    expect(searchBox().value).toBe('payload');

    fireEvent.click(screen.getByRole('button', { name: 'Remove filter: Search: “payload”' }));

    await waitFor(() => expect(shownQuery().q).toBeUndefined());
    expect(shownQuery().tagged_by).toBe('agent');
    expect(searchBox().value).toBe('');
    expect(removeControls()).toEqual(['Remove filter: Tagged by: AI']);
  });

  // Detection-bearing evidence is assessment evidence: the panel keeps the
  // assessment role while the scope is on.
  it('keeps the assessment role without the detection-bearing scope, and not the scope without the role', async () => {
    server.meta = caseMeta({
      record_kind_counts: { assessment: 10 },
      assessment_source_records: 10,
      detection_bearing_source_records: 3,
    });
    await renderTimeline();
    const showDetections = async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Detection-bearing' }));
      await waitFor(() => expect(shownQuery()).toMatchObject({ record_kinds: 'assessment', detection_bearing: 'true' }));
    };

    await showDetections();
    fireEvent.click(screen.getByRole('button', { name: 'Remove filter: Evidence: Detection-bearing assessments' }));

    await waitFor(() => expect(shownQuery().detection_bearing).toBeUndefined());
    expect(shownQuery().record_kinds).toBe('assessment');
    expect(removeControls()).toEqual(['Remove filter: Record role: Assessment evidence']);

    await showDetections();
    fireEvent.click(screen.getByRole('button', { name: 'Remove filter: Record role: Assessment evidence' }));

    await waitFor(() => expect(shownQuery().record_kinds).toBeUndefined());
    expect(shownQuery().detection_bearing).toBeUndefined();
    expect(removeControls()).toEqual([]);
  });

  it('shows the times of a 1-hour range, removes it as Clear Selection does, and Back returns to it', async () => {
    await renderTimeline();
    fireEvent.contextMenu(screen.getByText('Event 0 title'));
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Based on time' }));
    await waitFor(() => expect(shownQuery()).toMatchObject({ from: '2024-01-10T11:30:00', to: '2024-01-10T12:30:00' }));
    expect(removeControls()).toEqual(['Remove filter: Range: 2024-01-10 11:30 → 12:30 UTC']);

    fireEvent.click(screen.getByRole('button', { name: 'Remove filter: Range: 2024-01-10 11:30 → 12:30 UTC' }));

    await waitFor(() => expect(shownQuery().from).toBeUndefined());
    expect(shownQuery().to).toBeUndefined();
    // The pivot's whole case stays, as after Clear Selection.
    expect(shownQuery().min_date).toBeUndefined();
    expect(screen.queryByRole('button', { name: 'Clear Selection' })).toBeNull();
    expect(removeControls()).toEqual([]);

    fireEvent.click(screen.getByRole('button', { name: 'Back to previous selection' }));

    await waitFor(() => expect(shownQuery()).toMatchObject({ from: '2024-01-10T11:30:00', to: '2024-01-10T12:30:00' }));
    expect(removeControls()).toEqual(['Remove filter: Range: 2024-01-10 11:30 → 12:30 UTC']);
  });

  // Exclusions are saved with the case and removed one at a time in the
  // panel, with an undo; Reset table filters leaves them too.
  it('leaves the saved exclusions to the filters panel', async () => {
    server.exclusionFilters = [{ id: 1, pattern: 'C:\\Temp', filter_type: 'path', created_at: '2026-01-01T00:00:00Z' }];
    await renderTimeline();

    await screen.findByText('Excluded patterns: C:\\Temp');
    expect(removeControls()).toEqual([]);
  });
});

// Another tab or an MCP client can save or remove an exclusion while this
// tab is open. The tab must show it, or rows vanish without a visible cause.
describe('App exclusions saved elsewhere', () => {
  const agentFilter = {
    id: 3, pattern: 'C:\\Temp', filter_type: 'path', created_at: '2026-01-01T00:00:00Z', origin: 'agent', client: 'claude-code',
  } as ExclusionFilter;
  const countRequests = () => ({
    filters: requestsTo('GET', '/api/exclusion-filters').length,
    events: requestsTo('GET', '/api/events').length,
    counts: requestsTo('GET', '/api/filtered-counts').length,
  });

  it('loads the exclusions again when the polled filter-set version changes', async () => {
    server.appState = { ...server.appState, exclusion_filters_version: '0-0' } as ServerAppState;
    await renderTimeline();
    await waitFor(() => expect(requestsTo('GET', '/api/app-state').length).toBeGreaterThan(0));
    const before = countRequests();

    server.exclusionFilters = [agentFilter];
    server.appState = { ...server.appState, exclusion_filters_version: '1-3' } as ServerAppState;
    // The app state is polled every 5 s and when the window gains focus.
    fireEvent.focus(window);

    await screen.findByText('Excluded patterns: C:\\Temp');
    await waitFor(() => {
      const after = countRequests();
      expect(after.filters).toBeGreaterThan(before.filters);
      expect(after.events).toBeGreaterThan(before.events);
      expect(after.counts).toBeGreaterThan(before.counts);
    });
  });

  it('loads the exclusions again on Refresh', async () => {
    await renderTimeline();
    server.exclusionFilters = [agentFilter];

    fireEvent.click(screen.getByRole('button', { name: 'Refresh evidence and annotations' }));

    await screen.findByText('Excluded patterns: C:\\Temp');
  });
});

describe('App untimed evidence shortcut', () => {
  function row(index: number, title: string, recordKind: string, objectType: string, timeKind: string): EventSummary {
    const untimed = timeKind === 'UNTIMED';
    return {
      event_id: (0x100 + index).toString(16).padStart(16, '0'),
      ts: untimed ? '1970-01-01T00:00:00Z' : new Date(Date.UTC(2024, 0, 10, 12, index)).toISOString(),
      ts_precision: untimed ? 'none' : 'second',
      object_type: objectType,
      time_kind: timeKind,
      record_kind: recordKind,
      title,
      entity: `/evidence/${index}`,
      score: 50,
      hostname: 'host1',
      ...(recordKind === 'message' ? { observed_at: '2024-01-10T12:00:00Z' } : {}),
    };
  }

  // An audit trail as the importer stores it: two timed and three untimed
  // assessment records, two unparsed input lines and three scan messages
  // with an observation time. A row without a timeline time is UNTIMED.
  const ROWS = [
    row(0, 'Timed assessment 1', 'assessment', 'file', 'MODIFIED'),
    row(1, 'Timed assessment 2', 'assessment', 'file', 'MODIFIED'),
    row(2, 'Untimed assessment 1', 'assessment', 'named pipe', 'UNTIMED'),
    row(3, 'Untimed assessment 2', 'assessment', 'named pipe', 'UNTIMED'),
    row(4, 'Untimed assessment 3', 'assessment', 'named pipe', 'UNTIMED'),
    row(5, 'Unparsed input record 1', 'diagnostic', 'unparsed record', 'UNTIMED'),
    row(6, 'Unparsed input record 2', 'diagnostic', 'unparsed record', 'UNTIMED'),
    row(7, 'Scan message 1', 'message', 'message', 'UNTIMED'),
    row(8, 'Scan message 2', 'message', 'message', 'UNTIMED'),
    row(9, 'Scan message 3', 'message', 'message', 'UNTIMED'),
  ];

  // The importer's counts for these rows: fully_untimed_rows is every
  // untimed row except the scan messages with an observation time.
  const META = caseMeta({
    input_lines: 10,
    source_records: 10,
    timeline_rows: 10,
    timeline_timed_rows: 2,
    untimed_rows: 8,
    observation_only_rows: 3,
    fully_untimed_rows: 5,
    assessment_source_records: 5,
    timed_assessment_records: 2,
    fallback_lines: 2,
    parse_errors: 2,
    import_diagnostics: 2,
    record_kind_counts: { assessment: 5, diagnostic: 2, message: 3 },
    object_type_counts: { file: 2, 'named pipe': 3, 'unparsed record': 2, message: 3 },
  });

  // A legacy audit trail (records without the audit record envelope) has no
  // record roles: one timed and two untimed records. The diagnostic role of
  // its one unparsed input line is the only role of the case.
  const LEGACY_ROWS = [
    row(0, 'Timed legacy record', '', 'file', 'MODIFIED'),
    row(1, 'Untimed legacy record 1', '', 'named pipe', 'UNTIMED'),
    row(2, 'Untimed legacy record 2', '', 'named pipe', 'UNTIMED'),
    row(3, 'Unparsed input record', 'diagnostic', 'unparsed record', 'UNTIMED'),
  ];

  const LEGACY_META = caseMeta({
    input_lines: 4,
    source_records: 4,
    timeline_rows: 4,
    timeline_timed_rows: 1,
    untimed_rows: 3,
    observation_only_rows: 0,
    fully_untimed_rows: 3,
    assessment_source_records: 0,
    timed_assessment_records: 0,
    detection_bearing_source_records: 0,
    fallback_lines: 1,
    import_diagnostics: 1,
    record_kind_counts: { diagnostic: 1 },
    object_type_counts: { file: 1, 'named pipe': 2, 'unparsed record': 1 },
  });

  let rows: EventSummary[];

  beforeEach(() => {
    rows = ROWS;
    server.meta = META;
    server.events = ROWS;
    // The fake API answers every event query with server.events. Filter
    // them by record role and time kind first, as the server does.
    const fakeApi = globalThis.fetch;
    vi.stubGlobal('fetch', (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(input instanceof Request ? input.url : String(input), window.location.origin);
      if (url.pathname === '/api/events') {
        const recordKinds = url.searchParams.get('record_kinds')?.split(',');
        const timeKinds = url.searchParams.get('time_kinds')?.split(',');
        const includeTimeKinds = url.searchParams.get('time_kind_mode') !== 'exclude';
        server.events = rows.filter((event) => (
          (!recordKinds || recordKinds.includes(event.record_kind || ''))
          && (!timeKinds || timeKinds.includes(event.time_kind) === includeTimeKinds)
        ));
      }
      return fakeApi(input, init);
    });
  });

  const tableResults = () => Number(screen.getByText(/^\d+ table results?$/).textContent!.split(' ')[0]);

  it('counts the rows that its click shows', async () => {
    renderApp();
    await screen.findByText('Timed assessment 1');
    const shortcut = screen.getByRole('button', { name: 'No timeline time' });
    fireEvent.mouseEnter(shortcut);
    const counted = Number((await screen.findByRole('tooltip')).textContent!.match(/: (\d+) rows/)![1]);

    fireEvent.click(shortcut);

    await waitFor(() => expect(screen.queryByText('Timed assessment 1')).toBeNull());
    expect({ counted, shown: tableResults() }).toEqual({ counted: 3, shown: 3 });
  });

  // Without record roles the shortcut shows every untimed row, the unparsed
  // line included.
  it('shows every untimed row of a legacy audit trail with an unparsed line', async () => {
    rows = LEGACY_ROWS;
    server.meta = LEGACY_META;
    server.events = LEGACY_ROWS;
    renderApp();
    await screen.findByText('Timed legacy record');
    expect(screen.queryAllByRole('button', { name: /No timeline time$/ }).map((button) => button.textContent))
      .toEqual(['No timeline time']);

    fireEvent.click(screen.getByRole('button', { name: 'No timeline time' }));

    await waitFor(() => expect(screen.queryByText('Timed legacy record')).toBeNull());
    expect({ shown: tableResults(), query: latestEventQuery() }).toEqual({
      shown: 3,
      query: { include_untimed: 'true', time_kinds: 'UNTIMED,INVALID_OUT_OF_RANGE', time_kind_mode: 'include', sort_by: 'score', sort_direction: 'desc' },
    });
  });
});

describe('App details column', () => {
  let matchMedia: typeof window.matchMedia;
  beforeEach(() => {
    matchMedia = window.matchMedia;
  });
  afterEach(() => {
    window.matchMedia = matchMedia;
  });

  const columnWithBoth = (first: Element, second: Element) => {
    let column = first.parentElement!;
    while (!column.contains(second)) column = column.parentElement!;
    return column;
  };

  it.each([
    ['takes the full height on a wide screen', '(min-width: 90em)', false],
    ['starts below the histogram on a narrower screen', '', true],
  ])('%s and keeps the stored widths', async (_, matchingQuery, belowHistogram) => {
    window.matchMedia = (query: string) => ({ ...matchMedia(query), matches: query === matchingQuery });
    window.localStorage.setItem('thor-lens:left-panel-width:v1', '300');
    window.localStorage.setItem('thor-lens:right-panel-width:v1', '500');
    await renderTimeline();

    fireEvent.click(screen.getByText('Event 0 title'));
    const details = await screen.findByPlaceholderText('Add tag...');
    const filtersHandle = screen.getByRole('separator', { name: 'Resize filters panel' });

    expect(columnWithBoth(screen.getByText('Evidence over time'), filtersHandle).contains(details)).toBe(belowHistogram);
    expect(filtersHandle.getAttribute('aria-valuenow')).toBe('300');
    expect(screen.getByRole('separator', { name: 'Resize evidence detail panel' }).getAttribute('aria-valuenow')).toBe('500');
  });
});

describe('App right-click menus', () => {
  afterEach(() => {
    window.getSelection()?.removeAllRanges();
  });

  function select(element: Element) {
    const range = document.createRange();
    range.selectNodeContents(element);
    const selection = window.getSelection()!;
    selection.removeAllRanges();
    selection.addRange(range);
  }

  // The event menu offers the related-event pivots; the selection menu
  // copies the selected text.
  const openMenus = () => screen.queryAllByRole('menu').map((menu) => (
    within(menu).queryByRole('menuitem', { name: 'Copy string' }) ? 'selection' : 'event'
  ));

  it('opens only the event menu on a table row while text is selected', async () => {
    await renderTimeline();
    select(screen.getByText('Event 1 title'));

    fireEvent.contextMenu(screen.getByText('Event 0 title'));

    await screen.findByRole('menuitem', { name: 'Based on time' });
    expect(openMenus()).toEqual(['event']);
  });

  it('opens only the event menu on selected text in the evidence details', async () => {
    await renderTimeline();
    fireEvent.click(screen.getByText('Event 0 title'));
    await screen.findByRole('tab', { name: 'Overview' });
    // The title in the details header; the other one is in the table row.
    const title = screen.getAllByText('Event 0 title').find((node) => !node.closest('tr'))!;
    select(title);

    fireEvent.contextMenu(title);

    await screen.findByRole('menuitem', { name: 'Based on time' });
    expect(openMenus()).toEqual(['event']);
  });

  it('opens the selection menu on selected text outside the evidence', async () => {
    await renderTimeline();
    const resultCount = screen.getByText('3 table results');
    select(resultCount);

    fireEvent.contextMenu(resultCount);

    await screen.findByRole('menuitem', { name: 'Copy string' });
    expect(openMenus()).toEqual(['selection']);
  });
});

// The event menu acts on the row it opened on, which need not be the
// selected one, and does there what that row's shortcut does: the same
// writes, the same notice, the same Undo.
describe('App event menu actions', () => {
  const id = (index: number) => server.events[index].event_id;
  const row = (index: number) => screen.getAllByRole('row')
    .find((candidate) => within(candidate).queryByText(`Event ${index} title`))!;
  const selectedTitles = () => screen.getAllByRole('row')
    .filter((candidate) => candidate.getAttribute('aria-current') === 'true')
    .map((candidate) => within(candidate).getByText(/^Event \d+ title$/).textContent);
  // The event the details show: its title outside the table and the menu.
  const shownInDetails = () => screen.queryAllByText(/^Event \d+ title$/)
    .filter((node) => !node.closest('tr, [role="menu"]'))
    .map((node) => node.textContent);
  // The writes since the call numbered `from`: method, path and body.
  const writesSince = (from: number) => vi.mocked(fetch).mock.calls.slice(from)
    .filter(([, init]) => (init?.method || 'GET') !== 'GET')
    .map(([input, init]) => [
      init?.method,
      new URL(String(input), window.location.origin).pathname,
      init?.body ?? null,
    ]);
  const callCount = () => vi.mocked(fetch).mock.calls.length;
  // An item as a reader sees it: its label, and its key in brackets.
  const describeItem = (item: HTMLElement) => {
    const key = item.getAttribute('aria-keyshortcuts');
    const text = item.textContent || '';
    const label = key ? text.slice(0, -key.length) : text;
    return `${label}${key ? ` [${key}]` : ''}${item.hasAttribute('data-disabled') ? ' (disabled)' : ''}`;
  };

  // The fake API saves an exclusion, so that its Undo removes it.
  beforeEach(() => {
    const answerBefore = vi.mocked(fetch).getMockImplementation()!;
    vi.mocked(fetch).mockImplementation(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(input instanceof Request ? input.url : String(input), window.location.origin);
      if ((init?.method || 'GET') !== 'POST' || url.pathname !== '/api/exclusion-filters') {
        return answerBefore(input, init);
      }
      server.requests.push({ method: 'POST', url });
      const { pattern, filter_type: filterType } = JSON.parse(String(init?.body)) as {
        pattern: string;
        filter_type: 'entity' | 'path';
      };
      const filterId = server.exclusionFilters.length + 1;
      server.exclusionFilters = [
        ...server.exclusionFilters,
        { id: filterId, pattern, filter_type: filterType, created_at: '2026-01-01T00:00:00Z' },
      ];
      return json({ id: filterId, created: true });
    });
  });

  // Shows the event in the details, with its tag field ready.
  async function showEvent(index: number) {
    await renderTimeline();
    fireEvent.click(row(index));
    await waitFor(() => expect(shownInDetails()).toEqual([`Event ${index} title`]));
    await screen.findByPlaceholderText('Add tag...');
  }

  async function openMenu(index: number) {
    fireEvent.contextMenu(within(row(index)).getByText(`Event ${index} title`), { clientX: 40, clientY: 60 });
    const menu = await screen.findByRole('menu');
    // The menu focuses itself after it opens.
    await act(() => new Promise((resolve) => setTimeout(resolve, 0)));
    return menu;
  }

  it('groups the annotation, pivot, copy and exclusion actions, with their keys', async () => {
    await renderTimeline();
    const menu = await openMenu(2);

    expect(within(menu).getAllByRole('menuitem').map(describeItem)).toEqual([
      'Bookmark [b]',
      'Tag… [t]',
      'Based on location',
      'Based on time',
      'Filename: file2.exe',
      'Copy event ID',
      'Copy entity',
      'Exclude entity [Shift+F]',
      'Exclude path [Shift+P]',
    ]);
  });

  const ACTIONS = [
    {
      item: 'Bookmark',
      key: 'b',
      notice: 'Analyst bookmark added',
      writes: () => [['PUT', `/api/event/${id(2)}/bookmark`, '{}']],
      undo: () => [['DELETE', `/api/event/${id(2)}/bookmark`, null]],
    },
    {
      item: 'Exclude entity',
      key: 'Shift+F',
      confirm: 'Hide 1 row',
      notice: 'Entity exclusion added',
      writes: () => [[
        'POST', '/api/exclusion-filters', JSON.stringify({ pattern: 'C:\\Users\\Admin\\file2.exe', filter_type: 'entity' }),
      ]],
      undo: () => [['DELETE', '/api/exclusion-filters/1', null]],
    },
    {
      item: 'Exclude path',
      key: 'Shift+P',
      confirm: 'Hide 1 row',
      notice: 'Path exclusion added',
      writes: () => [[
        'POST', '/api/exclusion-filters', JSON.stringify({ pattern: 'C:\\Users\\Admin\\', filter_type: 'path' }),
      ]],
      undo: () => [['DELETE', '/api/exclusion-filters/1', null]],
    },
  ];

  // A key as the menu names it: Shift+F is F with Shift held.
  const keyDown = (target: Element, name: string) => fireEvent.keyDown(target, name.startsWith('Shift+')
    ? { key: name.slice('Shift+'.length), shiftKey: true }
    : { key: name });

  // An exclusion asks first: its confirmation's button saves it.
  async function confirmIfAsked(confirm: string | undefined) {
    if (!confirm) return;
    const dialog = await screen.findByRole('dialog', { name: 'Save exclusion filter?' });
    fireEvent.click(await within(dialog).findByRole('button', { name: confirm }));
  }

  async function writesAndUndo(perform: () => void, notice: string, confirm?: string) {
    const before = callCount();
    perform();
    await confirmIfAsked(confirm);
    await screen.findByText(notice);
    const writes = writesSince(before);
    const beforeUndo = callCount();
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }));
    await waitFor(() => expect(writesSince(beforeUndo)).not.toEqual([]));
    return { writes, undo: writesSince(beforeUndo) };
  }

  describe.each(ACTIONS)('$item', ({ item, key, confirm, notice, writes, undo }) => {
    it(`does what ${key} does on the selected row`, async () => {
      await showEvent(2);

      const result = await writesAndUndo(() => keyDown(document.body, key), notice, confirm);

      expect(result).toEqual({ writes: writes(), undo: undo() });
    });

    it('does it on the row it opened on, leaving the selection and the details alone', async () => {
      await showEvent(0);
      const menu = await openMenu(2);

      const result = await writesAndUndo(
        () => fireEvent.click(within(menu).getByRole('menuitem', { name: item })),
        notice,
        confirm,
      );

      expect({ ...result, selected: selectedTitles(), details: shownInDetails() }).toEqual({
        writes: writes(),
        undo: undo(),
        selected: ['Event 0 title'],
        details: ['Event 0 title'],
      });
    });

    it(`does it on the menu's row when ${key} is pressed in the menu`, async () => {
      await showEvent(0);
      const menu = await openMenu(2);
      const before = callCount();

      keyDown(document.activeElement || menu, key);
      await confirmIfAsked(confirm);

      await screen.findByText(notice);
      expect({ writes: writesSince(before), menu: screen.queryByRole('menu') })
        .toEqual({ writes: writes(), menu: null });
    });
  });

  it('says Remove bookmark on a row the analyst bookmarked, and removes it', async () => {
    server.events[2] = { ...server.events[2], bookmarked: true, bookmark_categories: ['human'] };
    await showEvent(0);
    const menu = await openMenu(2);
    const before = callCount();

    fireEvent.click(within(menu).getByRole('menuitem', { name: 'Remove bookmark' }));

    await screen.findByText('Analyst bookmark removed');
    expect(writesSince(before)).toEqual([['DELETE', `/api/event/${id(2)}/bookmark`, null]]);
  });

  // Tag… opens what t opens: the details of the menu's event with the tag
  // field focused, so the tag goes to that event.
  it.each(['t on the selected row', 'Tag… on another row'])('%s focuses the tag field of that event', async (from) => {
    if (from.startsWith('t')) {
      await showEvent(2);
      fireEvent.keyDown(document.body, { key: 't' });
    } else {
      await showEvent(0);
      const menu = await openMenu(2);
      fireEvent.click(within(menu).getByRole('menuitem', { name: 'Tag…' }));
    }
    await waitFor(() => expect(document.activeElement).toBe(screen.getByPlaceholderText('Add tag...')));
    const field = screen.getByPlaceholderText('Add tag...');
    fireEvent.change(field, { target: { value: 'dropper' } });
    fireEvent.keyDown(field, { key: 'Enter' });
    await screen.findByText('Tag “dropper” added');

    expect({
      selected: selectedTitles(),
      details: shownInDetails(),
      tagged: [...server.eventTags.keys()],
    }).toEqual({ selected: ['Event 2 title'], details: ['Event 2 title'], tagged: [id(2)] });
  });

  it.each<[string, Partial<KeyboardEventInit>]>([
    ['Shift+F10', { key: 'F10', shiftKey: true }],
    ['the context-menu key', { key: 'ContextMenu' }],
  ])('opens on the focused row with %s, moves with the arrow keys and gives the focus back', async (_, keyInit) => {
    await renderTimeline();
    const target = row(1);
    act(() => target.focus());

    fireEvent.keyDown(target, keyInit);
    const menu = await screen.findByRole('menu');
    await waitFor(() => expect(menu.contains(document.activeElement)).toBe(true));
    const focused: string[] = [];
    for (const key of ['ArrowDown', 'ArrowDown', 'ArrowUp']) {
      fireEvent.keyDown(document.activeElement!, { key });
      focused.push(describeItem(document.activeElement as HTMLElement));
    }
    fireEvent.keyDown(document.activeElement!, { key: 'Escape' });
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull());

    expect({
      title: within(menu).getAllByText(/^Event \d+ title$/).map((node) => node.textContent),
      focused,
      focusBack: document.activeElement === target,
      selected: selectedTitles(),
    }).toEqual({
      title: ['Event 1 title'],
      focused: ['Bookmark [b]', 'Tag… [t]', 'Bookmark [b]'],
      focusBack: true,
      selected: [],
    });
  });
});

describe('App facet semantics', () => {
  // App shows the assessment presets and the Time Basis column when the case
  // metadata or the filtered counts carry a meaningful record role or time
  // basis; FiltersPanel shows "Timeline meaning" from the filtered counts
  // or an assessment role in the metadata.
  it.each<[
    string,
    Partial<CaseMeta>,
    Partial<FilteredCounts>,
    { assessments: boolean; timeBasisColumn: boolean; timelineMeaning: boolean },
  ]>([
    ['no record roles or time bases', {}, {}, { assessments: false, timeBasisColumn: false, timelineMeaning: false }],
    ['only the untimed basis', { time_basis_counts: { none: 5 } }, {}, { assessments: false, timeBasisColumn: false, timelineMeaning: false }],
    ['the untimed basis in another spelling', { time_basis_counts: { ' NONE ': 5 } }, {}, { assessments: false, timeBasisColumn: false, timelineMeaning: false }],
    [
      'placeholder values only',
      { time_basis_counts: { '': 1, '(empty)': 1, '(unknown)': 1, legacy: 1, ' Unknown ': 1 }, record_kind_counts: { legacy: 2, unknown: 1 } },
      {},
      { assessments: false, timeBasisColumn: false, timelineMeaning: false },
    ],
    ['a zero count', { time_basis_counts: { modified: 0 } }, {}, { assessments: false, timeBasisColumn: false, timelineMeaning: false }],
    [
      'a time basis in the metadata only',
      { time_basis_counts: { modified: 2 } },
      { time_bases: {} },
      { assessments: false, timeBasisColumn: true, timelineMeaning: false },
    ],
    ['a time basis in the filtered counts', {}, { time_bases: { modified: 2 } }, { assessments: false, timeBasisColumn: true, timelineMeaning: true }],
    ['the untimed basis in the filtered counts', {}, { time_bases: { none: 4 } }, { assessments: false, timeBasisColumn: false, timelineMeaning: false }],
    [
      'a message role in the metadata only',
      { record_kind_counts: { message: 5 } },
      { record_kinds: {} },
      { assessments: true, timeBasisColumn: false, timelineMeaning: false },
    ],
    [
      'an assessment role in the metadata only',
      { record_kind_counts: { assessment: 5 } },
      { record_kinds: {} },
      { assessments: true, timeBasisColumn: false, timelineMeaning: true },
    ],
    ['a record role in the filtered counts', {}, { record_kinds: { message: 2 } }, { assessments: true, timeBasisColumn: false, timelineMeaning: true }],
    ['a placeholder role in the filtered counts', {}, { record_kinds: { '(unknown)': 2 } }, { assessments: false, timeBasisColumn: false, timelineMeaning: false }],
    // The role of unparsed input lines, as in a legacy audit trail.
    [
      'only the diagnostic role in the metadata',
      { record_kind_counts: { diagnostic: 1 } },
      { record_kinds: {} },
      { assessments: false, timeBasisColumn: false, timelineMeaning: false },
    ],
    ['only the diagnostic role in the filtered counts', {}, { record_kinds: { diagnostic: 1, '': 3 } }, { assessments: false, timeBasisColumn: false, timelineMeaning: false }],
  ])('%s', async (_, metaOverrides, countOverrides, expected) => {
    server.meta = caseMeta({ assessment_source_records: 5, ...metaOverrides });
    server.filteredCounts = { ...server.filteredCounts, ...countOverrides };
    await renderTimeline();
    // The filtered counts have answered once the type facet shows its count.
    await waitFor(() => expect(screen.queryByLabelText('Loading object type counts')).toBeNull());

    expect({
      assessments: Boolean(screen.queryByRole('button', { name: 'Assessments' })),
      timeBasisColumn: Boolean(screen.queryByRole('columnheader', { name: /Time Basis/ })),
      timelineMeaning: Boolean(screen.queryByText('Timeline meaning')),
    }).toEqual(expected);
  });
});

describe('App keyboard shortcuts', () => {
  // The shortcuts listen on the document, so they run from the focused event
  // row and from the page alike. Enter on a row is the row's own key: it
  // selects that row, which opens the details too.
  const places = ['event table', 'page'] as const;
  const selectedRows = () => screen.getAllByRole('row')
    .filter((row) => row.getAttribute('aria-current') === 'true');
  const selectedTitles = () => selectedRows()
    .map((row) => within(row).getByText(/^Event \d+ title$/).textContent);
  const detailsOpen = () => Boolean(screen.queryByRole('button', { name: 'Close evidence details' }));
  const searchBox = () => screen.getByLabelText<HTMLInputElement>('Search evidence');
  const requestBodies = (method: string, path: string) => vi.mocked(fetch).mock.calls
    .filter(([input, init]) => (init?.method || 'GET') === method
      && new URL(String(input), window.location.origin).pathname === path)
    .map(([, init]) => JSON.parse(String(init?.body)));

  // Opens the first event and returns a function that presses a key on the
  // selected row, or on the page with nothing focused.
  async function openFirstEvent(place: typeof places[number]) {
    await renderTimeline();
    fireEvent.click(screen.getByText('Event 0 title'));
    await screen.findByRole('button', { name: 'Close evidence details' });
    // Shift+F is F with Shift held.
    return (name: string) => {
      const target = place === 'page' ? document.body : selectedRows()[0];
      act(() => {
        if (place === 'page') (document.activeElement as HTMLElement | null)?.blur();
        else target.focus();
      });
      const shifted = name.startsWith('Shift+');
      fireEvent.keyDown(target, { key: shifted ? name.slice('Shift+'.length) : name, shiftKey: shifted });
    };
  }

  // The compact layout shows the details in a dialog over the timeline.
  // These mount the whole App and walk through its dialogs; under load one
  // took longer than Vitest's 5 s default.
  describe('with the compact details open', () => {
    let matchMedia: typeof window.matchMedia;
    beforeEach(() => {
      matchMedia = window.matchMedia;
      window.matchMedia = (query: string) => ({
        ...matchMedia(query),
        matches: query === '(max-width: 68.75em)',
      });
    });
    afterEach(() => {
      window.matchMedia = matchMedia;
    });

    async function openCompactDetails() {
      await renderTimeline();
      fireEvent.click(screen.getByText('Event 0 title'));
      const dialog = await screen.findByRole('dialog', { name: 'Evidence details' });
      await within(dialog).findByPlaceholderText('Add tag...');
      act(() => dialog.focus());
      return dialog;
    }

    it('leaves the timeline behind them alone', async () => {
      const dialog = await openCompactDetails();
      fireEvent.change(within(dialog).getByPlaceholderText('Add tag...'), { target: { value: 'dropper' } });

      for (const key of ['k', 'ArrowUp', 'j', 'ArrowDown', '/', 'd', 'f', 'p', 'c', 'Enter', 'ArrowRight', 'ArrowLeft']) {
        fireEvent.keyDown(dialog, { key });
      }

      const details = screen.queryByRole('dialog', { name: 'Evidence details' });
      expect({
        selected: selectedTitles(),
        shown: details && within(details).queryByText(/^Event \d+ title$/)?.textContent,
        tagDraft: details && within(details).queryByPlaceholderText<HTMLInputElement>('Add tag...')?.value,
        exclusions: requestBodies('POST', '/api/exclusion-filters'),
      }).toEqual({
        selected: ['Event 0 title'],
        shown: 'Event 0 title',
        tagDraft: 'dropper',
        exclusions: [],
      });
    });

    it('bookmarks and tags the event they show', async () => {
      const dialog = await openCompactDetails();

      fireEvent.keyDown(dialog, { key: 'b' });
      await screen.findByText('Analyst bookmark added');
      expect(requestsTo('PUT', `/api/event/${server.events[0].event_id}/bookmark`)).toHaveLength(1);
      fireEvent.keyDown(dialog, { key: 't' });
      expect(document.activeElement).toBe(within(dialog).getByPlaceholderText('Add tag...'));
    });

    // Like the details dialog, the filters drawer holds back the shortcuts
    // that would act on the timeline behind it; `/` and `c` act on its search
    // box.
    it('leave the timeline behind the filters drawer alone once they are closed', async () => {
      const dialog = await openCompactDetails();
      fireEvent.keyDown(dialog, { key: 'Escape' });
      await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Evidence details' })).toBeNull());
      act(() => { (document.activeElement as HTMLElement | null)?.blur(); });
      fireEvent.keyDown(document.body, { key: '/' });
      const drawer = await screen.findByRole('dialog', { name: 'Filters' });
      const search = within(drawer).getByLabelText<HTMLInputElement>('Search evidence');
      await waitFor(() => expect(document.activeElement).toBe(search));
      act(() => drawer.focus());

      // The keys that select an event or open the details come last: the
      // details dialog they open would hold back the others.
      for (const key of ['b', 'f', 'p', 'j', 'ArrowDown', 'k', 't', 'Enter', 'ArrowRight']) {
        fireEvent.keyDown(drawer, { key });
      }
      await act(() => new Promise((resolve) => setTimeout(resolve, 0)));

      expect({
        selected: selectedTitles(),
        details: Boolean(screen.queryByRole('dialog', { name: 'Evidence details' })),
        bookmarks: server.requests
          .filter(({ method, url }) => method === 'PUT' && url.pathname.endsWith('/bookmark')).length,
        exclusions: requestBodies('POST', '/api/exclusion-filters'),
        drawer: Boolean(screen.queryByRole('dialog', { name: 'Filters' })),
      }).toEqual({
        selected: ['Event 0 title'],
        details: false,
        bookmarks: 0,
        exclusions: [],
        drawer: true,
      });

      fireEvent.change(search, { target: { value: 'file1' } });
      fireEvent.keyDown(search, { key: 'Enter' });
      await waitFor(() => expect(latestEventQuery().q).toBe('file1'));
      const refresh = within(drawer).getByRole('button', { name: 'Refresh evidence and annotations' });
      act(() => refresh.focus());
      fireEvent.keyDown(refresh, { key: 'c' });
      await waitFor(() => expect(latestEventQuery().q).toBeUndefined());
      expect(search.value).toBe('');
      fireEvent.keyDown(refresh, { key: '/' });
      expect(document.activeElement).toBe(search);
    });

    // Event 0 references the object of Event 2. The reference button goes
    // away with Event 0, so focus falls back to the dialog.
    async function openReferencedEvent() {
      server.references.set(server.events[0].event_id, `object-${server.events[2].event_id}`);
      const dialog = await openCompactDetails();
      fireEvent.click(within(dialog).getByRole('tab', { name: 'Refs' }));
      const reference = within(dialog).getByRole('button', {
        name: `Open referenced object object-${server.events[2].event_id}`,
      });
      act(() => reference.focus());
      fireEvent.click(reference);
      await within(dialog).findByRole('button', { name: 'Back to Event 0 title' });
      await waitFor(() => expect(document.activeElement).toBe(dialog));
      return dialog;
    }

    const shownInDetails = () => {
      const details = screen.queryByRole('dialog', { name: 'Evidence details' });
      return details && within(details).queryByText(/^Event \d+ title$/)?.textContent;
    };

    // As in the wide layout, Left and Esc go back in reference inspection
    // first. Without a referenced event Esc closes the dialog, and Left does
    // nothing there.
    it('go back from a referenced event on Left', async () => {
      const dialog = await openReferencedEvent();

      fireEvent.keyDown(dialog, { key: 'ArrowLeft' });
      const afterBack = shownInDetails();
      fireEvent.keyDown(dialog, { key: 'ArrowLeft' });

      expect({ afterBack, afterSecond: shownInDetails() })
        .toEqual({ afterBack: 'Event 0 title', afterSecond: 'Event 0 title' });
    });

    it('go back from a referenced event on Esc before Esc closes them', async () => {
      const dialog = await openReferencedEvent();

      fireEvent.keyDown(dialog, { key: 'Escape' });
      const afterBack = shownInDetails();
      fireEvent.keyDown(dialog, { key: 'Escape' });

      expect({ afterBack, afterSecond: shownInDetails() })
        .toEqual({ afterBack: 'Event 0 title', afterSecond: null });
    });
  });

  it.each(places)('moves the selection and opens and closes the details from the %s', async (place) => {
    const press = await openFirstEvent(place);

    press('j');
    await waitFor(() => expect(selectedTitles()).toEqual(['Event 1 title']));
    press('ArrowDown');
    await waitFor(() => expect(selectedTitles()).toEqual(['Event 2 title']));
    press('k');
    await waitFor(() => expect(selectedTitles()).toEqual(['Event 1 title']));
    press('ArrowUp');
    await waitFor(() => expect(selectedTitles()).toEqual(['Event 0 title']));

    press('Escape');
    await waitFor(() => expect(detailsOpen()).toBe(false));
    press('Enter');
    await waitFor(() => expect(detailsOpen()).toBe(true));
    press('ArrowLeft');
    await waitFor(() => expect(detailsOpen()).toBe(false));
    press('ArrowRight');
    await waitFor(() => expect(detailsOpen()).toBe(true));
  });

  it.each(places)('bookmarks, focuses, excludes and clears from the %s', async (place) => {
    const press = await openFirstEvent(place);

    press('b');
    await screen.findByText('Analyst bookmark added');
    expect(requestsTo('PUT', `/api/event/${server.events[0].event_id}/bookmark`)).toHaveLength(1);

    press('t');
    expect(document.activeElement).toBe(screen.getByPlaceholderText('Add tag...'));
    press('/');
    expect(document.activeElement).toBe(searchBox());

    // The exclusions ask first.
    for (const key of ['Shift+F', 'Shift+P']) {
      press(key);
      const dialog = await screen.findByRole('dialog', { name: 'Save exclusion filter?' });
      fireEvent.click(await within(dialog).findByRole('button', { name: 'Hide 1 row' }));
      await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Save exclusion filter?' })).toBeNull());
    }
    await waitFor(() => expect(requestBodies('POST', '/api/exclusion-filters')).toEqual([
      { pattern: 'C:\\Users\\Admin\\file0.exe', filter_type: 'entity' },
      { pattern: 'C:\\Users\\Admin\\', filter_type: 'path' },
    ]));

    fireEvent.change(searchBox(), { target: { value: 'file1' } });
    fireEvent.keyDown(searchBox(), { key: 'Enter' });
    await waitFor(() => expect(latestEventQuery().q).toBe('file1'));
    press('c');
    await waitFor(() => expect(latestEventQuery().q).toBeUndefined());
    expect(searchBox().value).toBe('');

    fireEvent.click(screen.getByRole('button', { name: 'Last 7 days' }));
    await waitFor(() => expect(latestEventQuery().from).toBeDefined());
    press('d');
    await waitFor(() => expect(latestEventQuery().from).toBeUndefined());
    expect(screen.queryByRole('button', { name: 'Clear Selection' })).toBeNull();
  });
});

// An annotation write reloads the event's details once, and a write the
// server rejects says so instead of failing silently.
describe('App annotation writes', () => {
  const settle = () => act(() => new Promise<void>((resolve) => { window.setTimeout(resolve, 50); }));
  const eventId = () => server.events[0].event_id;
  const detailRequests = () => requestsTo('GET', `/api/event/${eventId()}`).length;
  const rejected = () => json({ error: 'database is locked' }, 500, 'Internal Server Error');
  const REJECTION = 'API error: 500 Internal Server Error: database is locked';

  // Answers the requests that match with answer, and the others as before.
  function route(method: string, path: RegExp, answer: (url: URL) => Response) {
    const answerBefore = vi.mocked(fetch).getMockImplementation()!;
    vi.mocked(fetch).mockImplementation(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(input instanceof Request ? input.url : String(input), window.location.origin);
      const requestMethod = (init?.method || 'GET').toUpperCase();
      if (requestMethod !== method || !path.test(url.pathname)) return answerBefore(input, init);
      server.requests.push({ method, url });
      return answer(url);
    });
  }

  // The fake API answers neither removing a tag nor adding a comment.
  beforeEach(() => {
    route('DELETE', /^\/api\/event\/[0-9a-f]{16}\/tags\/[^/]+$/, (url) => {
      const [, , , id, , tag] = url.pathname.split('/');
      server.eventTags.set(id, (server.eventTags.get(id) || []).filter((name) => name !== decodeURIComponent(tag)));
      return json({ status: 'ok' });
    });
    route('POST', /^\/api\/event\/[0-9a-f]{16}\/comments$/, () => json({ status: 'ok' }));
  });

  async function openDetails() {
    await renderTimeline();
    fireEvent.click(screen.getByText('Event 0 title'));
    await screen.findByPlaceholderText('Add tag...');
    await settle();
  }

  async function addTag(tag: string) {
    fireEvent.change(screen.getByPlaceholderText('Add tag...'), { target: { value: tag } });
    fireEvent.click(screen.getByRole('button', { name: 'Add' }));
    await screen.findByText(`Tag “${tag}” added`);
  }

  function openCommentBox() {
    fireEvent.click(screen.getByRole('tab', { name: /Comments/ }));
    return screen.getByPlaceholderText<HTMLTextAreaElement>('Add a comment (markdown supported)...');
  }

  // The notice for a write that failed: an alert, without an Undo.
  async function failureNotice(message: string) {
    const notice = await screen.findByText(message);
    expect({
      alert: Boolean(notice.closest('[role="alert"]')),
      undo: Boolean(screen.queryByRole('button', { name: 'Undo' })),
    }).toEqual({ alert: true, undo: false });
    return notice;
  }

  it('reloads the details once after adding a tag', async () => {
    await openDetails();
    const before = detailRequests();

    await addTag('dropper');
    await settle();

    expect(detailRequests() - before).toBe(1);
    expect(screen.getByRole('button', { name: 'Remove tag dropper' })).toBeTruthy();
  });

  it('reloads the details once after removing a tag', async () => {
    server.eventTags.set(eventId(), ['dropper']);
    await openDetails();
    const before = detailRequests();

    fireEvent.click(screen.getByRole('button', { name: 'Remove tag dropper' }));
    await screen.findByText('Tag “dropper” removed');
    await settle();

    expect(detailRequests() - before).toBe(1);
    expect(screen.queryByRole('button', { name: 'Remove tag dropper' })).toBeNull();
  });

  it('reloads the details once after undoing a tag', async () => {
    await openDetails();
    await addTag('dropper');
    await settle();
    const before = detailRequests();

    fireEvent.click(screen.getByRole('button', { name: 'Undo' }));
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Remove tag dropper' })).toBeNull());
    await settle();

    expect(detailRequests() - before).toBe(1);
  });

  it('reloads the details once after bookmarking from them', async () => {
    await openDetails();
    const before = detailRequests();

    fireEvent.click(screen.getByRole('button', { name: 'Add human bookmark' }));
    await screen.findByText('Analyst bookmark added');
    await settle();

    expect(detailRequests() - before).toBe(1);
  });

  it('reloads the selected event once after a bookmark with the details closed', async () => {
    await openDetails();
    fireEvent.keyDown(document.body, { key: 'Escape' });
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Close evidence details' })).toBeNull());
    const before = detailRequests();

    fireEvent.keyDown(document.body, { key: 'b' });
    await screen.findByText('Analyst bookmark added');
    await settle();

    expect(detailRequests() - before).toBe(1);
  });

  it('reloads the details once after a comment', async () => {
    await openDetails();
    const before = detailRequests();

    const comment = openCommentBox();
    fireEvent.change(comment, { target: { value: 'Seen on host1 before.' } });
    fireEvent.click(screen.getByRole('button', { name: 'Add Comment' }));
    await waitFor(() => expect(comment.value).toBe(''));
    await settle();

    expect({
      comments: requestsTo('POST', `/api/event/${eventId()}/comments`).length,
      details: detailRequests() - before,
    }).toEqual({ comments: 1, details: 1 });
  });

  // The Timeline's detail of the selected event takes the comment too: a
  // list reload shows its selected row's detail again.
  it('keeps a comment in the details after the event list reloads', async () => {
    let comments: unknown[] = [];
    route('POST', /^\/api\/event\/[0-9a-f]{16}\/comments$/, (url) => {
      comments = [{
        id: 1,
        event_id: url.pathname.split('/')[3],
        comment: 'Seen on host1 before.',
        category: 'human',
        created_at: '2026-01-01T00:00:00Z',
      }];
      return json({ status: 'ok' });
    });
    route('GET', new RegExp(`^/api/event/${eventId()}$`), () => json({
      ...server.events[0],
      object_id: `object-${eventId()}`,
      raw_object: '{}',
      raw_reasons: '[]',
      raw_references: '[]',
      comments,
    }));
    await openDetails();

    const comment = openCommentBox();
    fireEvent.change(comment, { target: { value: 'Seen on host1 before.' } });
    fireEvent.click(screen.getByRole('button', { name: 'Add Comment' }));
    await screen.findByText('Seen on host1 before.');
    const searchBox = screen.getByLabelText<HTMLInputElement>('Search evidence');
    fireEvent.change(searchBox, { target: { value: 'file' } });
    fireEvent.keyDown(searchBox, { key: 'Enter' });
    await waitFor(() => expect(latestEventQuery().q).toBe('file'));
    await settle();

    expect(screen.queryByText('Seen on host1 before.')).not.toBeNull();
  });

  // The comment is saved: keeping it in the box for another Add would save
  // it twice.
  it('keeps a saved comment out of the box when only the reload of the details fails', async () => {
    await openDetails();
    route('GET', new RegExp(`^/api/event/${eventId()}$`), rejected);

    const comment = openCommentBox();
    fireEvent.change(comment, { target: { value: 'Seen on host1 before.' } });
    fireEvent.click(screen.getByRole('button', { name: 'Add Comment' }));
    await waitFor(() => expect(requestsTo('GET', `/api/event/${eventId()}`).length).toBeGreaterThan(1));
    await settle();

    expect({
      draft: comment.value,
      error: screen.queryByText(REJECTION),
    }).toEqual({ draft: '', error: null });
  });

  // The server keeps the comments: a deletion hides one, the restore of Undo
  // shows it again, and the details and the event list count the live ones.
  function serveComments() {
    const comments = [
      { id: 7, comment: 'Pasted on the wrong event.', category: 'human', created_at: '2026-01-01T00:00:00Z' },
      {
        id: 8,
        comment: '[AI agent] Beacon to a known address.',
        category: 'agent',
        created_at: '2026-01-01T00:01:00Z',
        provenance: { run_id: 'run-1', scenario_id: 'triage' },
      },
    ].map((comment) => ({ ...comment, event_id: eventId() }));
    const deleted = new Set<number>();
    const live = () => comments.filter((comment) => !deleted.has(comment.id));
    const count = () => {
      server.events[0] = { ...server.events[0], comment_count: live().length };
    };
    count();
    route('GET', new RegExp(`^/api/event/${eventId()}$`), () => json({
      ...server.events[0],
      object_id: `object-${eventId()}`,
      raw_object: '{}',
      raw_reasons: '[]',
      raw_references: '[]',
      comments: live(),
    }));
    route('DELETE', /^\/api\/event\/[0-9a-f]{16}\/comments\/\d+$/, (url) => {
      deleted.add(Number(url.pathname.split('/')[5]));
      count();
      return json({ status: 'ok' });
    });
    route('POST', /^\/api\/event\/[0-9a-f]{16}\/comments\/\d+\/restore$/, (url) => {
      deleted.delete(Number(url.pathname.split('/')[5]));
      count();
      return json({ status: 'ok' });
    });
  }

  // What the counts show: the Comments tab's badge and the event row's.
  const commentCounts = () => ({
    tab: screen.getByRole('tab', { name: /Comments/ }).textContent,
    row: screen.getAllByText('Event 0 title').map((title) => title.parentElement?.textContent)
      .find((text) => text !== 'Event 0 title') ?? 'no badge',
  });

  it('deletes an analyst comment and brings it back with Undo', async () => {
    serveComments();
    await openDetails();
    openCommentBox();
    expect(commentCounts()).toEqual({ tab: 'Comments2', row: '2Event 0 title' });
    // An AI run's comment goes when its run is undone; it has no delete control.
    expect(screen.getAllByRole('button', { name: /^Delete comment/ }).map((button) => button.getAttribute('aria-label')))
      .toEqual(['Delete comment #7']);

    fireEvent.click(screen.getByRole('button', { name: 'Delete comment #7' }));
    await screen.findByText('Comment deleted');
    await waitFor(() => expect(screen.queryByText('Pasted on the wrong event.')).toBeNull());
    expect(commentCounts()).toEqual({ tab: 'Comments1', row: '1Event 0 title' });

    fireEvent.click(screen.getByRole('button', { name: 'Undo' }));
    await screen.findByText('Pasted on the wrong event.');
    await waitFor(() => expect(commentCounts()).toEqual({ tab: 'Comments2', row: '2Event 0 title' }));
    expect({
      deletes: requestsTo('DELETE', `/api/event/${eventId()}/comments/7`).length,
      restores: requestsTo('POST', `/api/event/${eventId()}/comments/7/restore`).length,
    }).toEqual({ deletes: 1, restores: 1 });
  });

  it('says why a comment could not be deleted and keeps it', async () => {
    serveComments();
    route('DELETE', /^\/api\/event\/[0-9a-f]{16}\/comments\/\d+$/, rejected);
    await openDetails();
    openCommentBox();

    fireEvent.click(screen.getByRole('button', { name: 'Delete comment #7' }));

    expect((await screen.findByRole('alert')).textContent).toBe(REJECTION);
    expect(screen.queryByText('Comment deleted')).toBeNull();
    expect(screen.getByText('Pasted on the wrong event.')).toBeTruthy();
  });

  it.each(['details', 'b key'] as const)('reports a bookmark the server rejected, from the %s', async (from) => {
    route('PUT', /\/bookmark$/, rejected);
    await openDetails();

    if (from === 'details') {
      fireEvent.click(screen.getByRole('button', { name: 'Add human bookmark' }));
    } else {
      fireEvent.keyDown(document.body, { key: 'Escape' });
      await waitFor(() => expect(screen.queryByRole('button', { name: 'Close evidence details' })).toBeNull());
      fireEvent.keyDown(document.body, { key: 'b' });
    }

    await failureNotice(`Analyst bookmark could not be changed: ${REJECTION}`);
  });

  it('reports an exclusion the server rejected', async () => {
    route('POST', /^\/api\/exclusion-filters$/, rejected);
    await openDetails();

    fireEvent.keyDown(document.body, { key: 'F', shiftKey: true });
    const dialog = await screen.findByRole('dialog', { name: 'Save exclusion filter?' });
    fireEvent.click(await within(dialog).findByRole('button', { name: 'Hide 1 row' }));

    await failureNotice(`Entity exclusion could not be added: ${REJECTION}`);
  });

  it('reports an exclusion that could not be removed, and keeps showing it', async () => {
    server.exclusionFilters = [
      { id: 7, pattern: 'C:\\Temp\\', filter_type: 'path', created_at: '2026-01-01T00:00:00Z' },
    ];
    route('DELETE', /^\/api\/exclusion-filters\/7$/, rejected);
    await renderTimeline();
    await openSettings();

    fireEvent.click(screen.getByRole('tab', { name: /Exclusions/ }));
    fireEvent.click(await screen.findByRole('button', { name: 'Remove exclusion C:\\Temp\\' }));

    await failureNotice(`Exclusion could not be removed: ${REJECTION}`);
    expect(screen.getByRole('button', { name: 'Remove exclusion C:\\Temp\\' })).toBeTruthy();
  });

  it('reports tags that could not be cleared', async () => {
    server.tags = { dropper: { count: 1, human: 1, agent: 0 } };
    route('DELETE', /^\/api\/tags$/, rejected);
    await renderTimeline();
    await openSettings();

    await deleteHumanTags('Delete 1 human tag');

    await failureNotice(`Tags could not be cleared: ${REJECTION}`);
  });

  // The Tags filter merges tag variants. The dialog shows each tag's events
  // and origin, and the counts the merge changes; Undo asks the server to
  // revert the merge it answered.
  it('merges tags from the Tags filter, and Undo reverts the merge', async () => {
    const variants = {
      'cobalt-strike': { count: 140, human: 1, agent: 140 },
      cobaltstrike: { count: 10, human: 0, agent: 10 },
      CobaltStrike: { count: 2, human: 2, agent: 0 },
    };
    server.tags = variants;
    route('POST', /^\/api\/tags\/merge$/, () => {
      server.tags = { 'cobalt-strike': { count: 150, human: 3, agent: 150 } };
      return json({ merge_id: 7, target: 'cobalt-strike', sources: ['cobaltstrike', 'CobaltStrike'], human: 2, agent: 10, collapsed: 1 });
    });
    route('POST', /^\/api\/tags\/merge\/7\/undo$/, () => {
      server.tags = variants;
      return json({ status: 'ok' });
    });
    await renderTimeline();

    fireEvent.click(await screen.findByRole('button', { name: 'Merge tags…' }));
    const dialog = await screen.findByRole('dialog', { name: 'Merge tags' });
    await within(dialog).findByRole('checkbox', { name: 'cobaltstrike' });
    expect(within(dialog).getAllByRole('listitem').map(readableText).sort()).toEqual([
      'CobaltStrike 2 events · human',
      'cobalt-strike 140 events · human 1, AI 140',
      'cobaltstrike 10 events · AI',
    ]);

    fireEvent.click(within(dialog).getByRole('checkbox', { name: 'cobaltstrike' }));
    fireEvent.click(within(dialog).getByRole('checkbox', { name: 'CobaltStrike' }));
    const target = within(dialog).getByRole('textbox', { name: 'Merge into' }) as HTMLInputElement;
    // The chosen tag on most events is the name until the analyst types one.
    expect(target.value).toBe('cobaltstrike');
    fireEvent.change(target, { target: { value: 'cobalt-strike' } });
    expect(readableText(within(dialog).getByRole('status'))).toBe(
      '2 human tags and 10 AI tags on 2 tag names become “cobalt-strike”. An event that already has “cobalt-strike” keeps one. Undo reverts the merge.',
    );
    const tagLoads = requestsTo('GET', '/api/tags').length;
    fireEvent.click(within(dialog).getByRole('button', { name: 'Merge 2 tags' }));

    await screen.findByText('2 tags merged into “cobalt-strike”');
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Merge tags' })).toBeNull());
    const mergeCall = vi.mocked(fetch).mock.calls.find(([input]) => String(input).endsWith('/api/tags/merge'));
    expect(JSON.parse(String(mergeCall?.[1]?.body))).toEqual({ sources: ['cobaltstrike', 'CobaltStrike'], target: 'cobalt-strike' });
    await waitFor(() => expect(requestsTo('GET', '/api/tags').length).toBeGreaterThan(tagLoads));

    const mergedLoads = requestsTo('GET', '/api/tags').length;
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }));
    await waitFor(() => expect(requestsTo('POST', '/api/tags/merge/7/undo')).toHaveLength(1));
    await waitFor(() => expect(requestsTo('GET', '/api/tags').length).toBeGreaterThan(mergedLoads));
  });

  it('reports an undo the server rejected', async () => {
    await openDetails();
    await addTag('dropper');
    route('DELETE', /\/tags\/dropper$/, rejected);

    fireEvent.click(screen.getByRole('button', { name: 'Undo' }));

    await failureNotice(`Undo failed: ${REJECTION}`);
    expect(screen.getByRole('button', { name: 'Remove tag dropper' })).toBeTruthy();
  });

  it('closes a failure notice on Dismiss', async () => {
    route('PUT', /\/bookmark$/, rejected);
    await openDetails();
    fireEvent.click(screen.getByRole('button', { name: 'Add human bookmark' }));
    const message = `Analyst bookmark could not be changed: ${REJECTION}`;
    await failureNotice(message);

    fireEvent.click(screen.getByRole('button', { name: 'Dismiss notification' }));

    expect(screen.queryByText(message)).toBeNull();
  });
});

describe('App search box', () => {
  const settle = () => act(() => new Promise<void>((resolve) => { window.setTimeout(resolve, 50); }));
  const searchedTexts = (path: string) => requestsTo('GET', path)
    .map(({ url }) => url.searchParams.get('q'))
    .filter((text) => text !== null);

  it('queries the typed text once, after a pause', async () => {
    await renderTimeline();
    await settle();
    const searchBox = screen.getByLabelText<HTMLInputElement>('Search evidence');

    for (const text of ['f', 'fi', 'fil', 'file1']) {
      fireEvent.change(searchBox, { target: { value: text } });
    }
    expect(searchedTexts('/api/events')).toEqual([]);

    await waitFor(() => expect(searchedTexts('/api/events')).toEqual(['file1']));
    await settle();
    expect(searchedTexts('/api/events')).toEqual(['file1']);
    expect(searchedTexts('/api/filtered-counts')).toEqual(['file1']);
    expect(searchBox.value).toBe('file1');
  });
});

// These tests mount every view and walk between them; on a CI runner one took
// 5.3 s, past Vitest's 5 s default.
describe('App view switches', () => {
  // The Timeline's full-table queries: the event list, the facet counts and
  // the histogram.
  const TIMELINE_QUERIES = ['/api/events', '/api/filtered-counts', '/api/buckets-by-type'];
  const timelineQueryCounts = () => Object.fromEntries(
    TIMELINE_QUERIES.map((path) => [path, requestsTo('GET', path).length]),
  );
  // The rows the table holds: those it renders, and those its spacers
  // stand for outside the rendered window.
  const loadedRows = () => [...screen.getByRole('table', { name: 'Evidence' }).querySelector('tbody')!.rows]
    .reduce((count, row) => count + Number(row.dataset.rows ?? 1), 0);
  const tableViewport = () => screen.getByText('Event 0 title').closest<HTMLElement>('.mantine-ScrollArea-viewport')!;
  const caseCards = () => screen.queryAllByRole('button', { name: /^Open case event / });
  const caseViewport = () => caseCards()[0].closest<HTMLElement>('.mantine-ScrollArea-viewport')!;
  const caseQueries = () => server.requests
    .filter(({ url }) => url.pathname === '/api/case-events')
    .map(({ url }) => Object.fromEntries(url.searchParams));
  const latestCaseQuery = () => caseQueries()[caseQueries().length - 1];

  // Lets the requests that an action started reach the fake API and apply.
  const settle = () => act(() => new Promise<void>((resolve) => { window.setTimeout(resolve, 50); }));

  async function leaveTimelineAndReturn(view: ViewName = 'Case') {
    await navigate(view);
    await settle();
    await navigate('Timeline');
    await settle();
  }

  it('shows the Timeline again without querying it again', async () => {
    await renderTimeline();
    await settle();
    const before = timelineQueryCounts();

    for (const view of ['Case', 'Agents', 'Operations'] as const) {
      await leaveTimelineAndReturn(view);
      expect(timelineQueryCounts()).toEqual(before);
    }
    expect(screen.getByText('Event 0 title')).toBeTruthy();
  });

  it('shows the muted rules in the Rules view from the status bar', async () => {
    await renderTimeline();
    fireEvent.click(screen.getByText('Muted rules: none'));
    expect(await screen.findByText('No rule is muted in this case.')).toBeTruthy();
    expect(navButton('Rules').getAttribute('aria-current')).toBe('page');
    expect(new URLSearchParams(window.location.search).get('view')).toBe('rules');
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('queries nothing when the shown Timeline tab is clicked', async () => {
    await renderTimeline();
    await settle();
    const before = timelineQueryCounts();
    const tagLoads = requestsTo('GET', '/api/tags').length;

    fireEvent.click(navButton('Timeline'));
    await settle();
    expect(timelineQueryCounts()).toEqual(before);
    expect(requestsTo('GET', '/api/tags')).toHaveLength(tagLoads);
  });

  it('keeps the loaded Timeline pages and the table scroll position', async () => {
    server.events = makeEvents(120);
    await renderTimeline();
    fireEvent.scroll(tableViewport());
    await waitFor(() => expect(loadedRows()).toBe(120));
    tableViewport().scrollTop = 900;

    await leaveTimelineAndReturn();
    expect(loadedRows()).toBe(120);
    expect(tableViewport().scrollTop).toBe(900);
  });

  it('keeps the expanded filter sections', async () => {
    await renderTimeline();
    const objectTypes = () => screen.getByRole('button', { name: 'Object Types' });
    fireEvent.click(objectTypes());
    expect(objectTypes().getAttribute('aria-expanded')).toBe('true');

    await leaveTimelineAndReturn();
    expect(objectTypes().getAttribute('aria-expanded')).toBe('true');
  });

  it('shows a tag added in the Case view in its Timeline row, keeping the loaded pages', async () => {
    server.events = makeEvents(120);
    server.caseEvents = makeCaseEvents(3);
    window.localStorage.setItem(
      `thor-lens:table-columns:v3:${CASE_NAME}`,
      JSON.stringify(['score', 'time', 'type', 'title', 'entity', 'tags']),
    );
    await renderTimeline();
    fireEvent.scroll(tableViewport());
    await waitFor(() => expect(loadedRows()).toBe(120));
    tableViewport().scrollTop = 900;

    await navigate('Case');
    fireEvent.click(await screen.findByRole('button', { name: 'Open case event Case event 1' }));
    const tagInput = await screen.findByPlaceholderText('Add tag...');
    fireEvent.change(tagInput, { target: { value: 'reviewed' } });
    fireEvent.keyDown(tagInput, { key: 'Enter' });
    await waitFor(() => expect(requestsTo('POST', `/api/event/${server.events[1].event_id}/tags`)).toHaveLength(1));
    fireEvent.click(screen.getByRole('button', { name: 'Close evidence details' }));
    await settle();

    await navigate('Timeline');
    await waitFor(() => expect(
      within(screen.getByText('Event 1 title').closest('tr')!).queryByText('reviewed'),
    ).not.toBeNull());
    expect(loadedRows()).toBe(120);
    expect(tableViewport().scrollTop).toBe(900);
  });

  it('queries no events after a Case view visit that changed no annotation', async () => {
    server.caseEvents = makeCaseEvents(3);
    await renderTimeline();
    await settle();
    const before = timelineQueryCounts();

    await navigate('Case');
    fireEvent.click(await screen.findByRole('button', { name: 'Open case event Case event 1' }));
    await screen.findByPlaceholderText('Add tag...');
    fireEvent.click(screen.getByRole('button', { name: 'Close evidence details' }));
    await navigate('Timeline');
    await settle();
    expect(timelineQueryCounts()).toEqual(before);
  });

  it('reloads the Timeline once when the case data changed while it was hidden', async () => {
    const liveMeta = (dataRevision: number) => caseMeta({
      ingestion: { network_received: true, lifecycle: 'open', data_revision: dataRevision },
    });
    server.meta = liveMeta(1);
    await renderTimeline();
    await settle();
    const before = timelineQueryCounts();

    await navigate('Case');
    server.meta = liveMeta(2);
    const metaLoads = requestsTo('GET', '/api/meta').length;
    // A live case polls its metadata at once when the page is shown again.
    act(() => { document.dispatchEvent(new Event('visibilitychange')); });
    await waitFor(() => expect(requestsTo('GET', '/api/meta').length).toBeGreaterThan(metaLoads));
    await settle();
    expect(timelineQueryCounts()).toEqual(before);

    await navigate('Timeline');
    await settle();
    // /api/events answers the event list and the newest observed evidence.
    expect(timelineQueryCounts()).toEqual(
      Object.fromEntries(TIMELINE_QUERIES.map((path) => [
        path,
        before[path] + (path === '/api/events' ? 2 : 1),
      ])),
    );
  });

  it('shows the Timeline with the query that a pivot from the Case view set', async () => {
    server.caseEvents = makeCaseEvents(3);
    await renderTimeline();
    await navigate('Case');

    fireEvent.contextMenu(await screen.findByRole('button', { name: 'Open case event Case event 0' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Based on time' }));
    await waitFor(() => expect(currentViews()).toEqual(['Timeline']));
    await waitFor(() => expect(latestEventQuery().from).toBe('2024-01-10T11:30:00'));
  });

  it('keeps the Case view lane, type, authors and sort across a view switch', async () => {
    await renderTimeline();
    await navigate('Case');
    fireEvent.click(await screen.findByRole('radio', { name: /^Dismissed/ }));
    fireEvent.click(screen.getByRole('radio', { name: 'Comments' }));
    fireEvent.click(screen.getByRole('button', { name: 'AI' }));
    fireEvent.click(screen.getByRole('button', { name: 'Sort case events oldest first' }));
    await waitFor(() => expect(latestCaseQuery()).toMatchObject({
      lane: 'dismissed',
      types: 'comment',
      categories: 'human',
      sort_direction: 'asc',
    }));

    await navigate('Timeline');
    await navigate('Case');
    expect(screen.getByRole<HTMLInputElement>('radio', { name: /^Dismissed/ }).checked).toBe(true);
    expect(screen.getByRole<HTMLInputElement>('radio', { name: 'Comments' }).checked).toBe(true);
    expect(screen.getByRole('button', { name: 'AI' }).getAttribute('aria-pressed')).toBe('false');
    expect(screen.getByRole('button', { name: 'Sort case events oldest first' }).getAttribute('aria-pressed')).toBe('true');
  });

  it('keeps the loaded case cards after a decision and its undo', async () => {
    server.caseEvents = makeCaseEvents(60);
    await renderTimeline();
    await navigate('Case');
    await waitFor(() => expect(caseCards()).toHaveLength(50));
    fireEvent.scroll(caseViewport());
    await waitFor(() => expect(caseCards()).toHaveLength(60));

    fireEvent.click(screen.getByRole('button', { name: 'Verdict on Case event 55' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Dismiss as False positive' }));
    await waitFor(() => expect(screen.getByRole('radio', { name: /^Dismissed \(1\)/ })).toBeTruthy());
    await settle();
    expect(caseCards()).toHaveLength(59);
    expect(screen.queryByRole('button', { name: 'Open case event Case event 55' })).toBeNull();
    expect(screen.getByRole('button', { name: 'Open case event Case event 59' })).toBeTruthy();

    const removed = screen.getByRole('alert', { name: 'Dismissed' });
    fireEvent.click(within(removed).getByRole('button', { name: 'Undo' }));
    await waitFor(() => expect(screen.getByRole('radio', { name: /^Dismissed \(0\)/ })).toBeTruthy());
    await settle();
    expect(caseCards()).toHaveLength(59);
    expect(screen.getByRole('button', { name: 'Open case event Case event 55' })).toBeTruthy();
  });
});

describe('App shortcuts for closed panels', () => {
  const tagInput = () => screen.getByPlaceholderText('Add tag...');
  const detailsOpen = () => Boolean(screen.queryByRole('button', { name: 'Close evidence details' }));
  const pressOnPage = (key: string) => {
    act(() => { (document.activeElement as HTMLElement | null)?.blur(); });
    fireEvent.keyDown(document.body, { key });
  };

  describe.each(['wide', 'compact'] as const)('in the %s layout', (layout) => {
    // The compact layout shows the filters in a drawer and the details in a
    // dialog.
    let matchMedia: typeof window.matchMedia;
    beforeEach(() => {
      matchMedia = window.matchMedia;
      if (layout !== 'compact') return;
      window.matchMedia = (query: string) => ({
        ...matchMedia(query),
        matches: query === '(max-width: 68.75em)',
      });
    });
    afterEach(() => {
      window.matchMedia = matchMedia;
    });

    it('t opens the closed details of the selected event with the tag field focused', async () => {
      await renderTimeline();
      fireEvent.click(screen.getByText('Event 0 title'));
      await waitFor(() => expect(detailsOpen()).toBe(true));
      pressOnPage('Escape');
      await waitFor(() => expect(detailsOpen()).toBe(false));

      pressOnPage('t');
      await waitFor(() => expect(document.activeElement).toBe(tagInput()));
    });

    it('/ focuses the search box', async () => {
      await renderTimeline();
      pressOnPage('/');

      if (layout === 'compact') {
        const drawer = await screen.findByRole('dialog', { name: 'Filters' });
        await waitFor(() => expect(document.activeElement).toBe(within(drawer).getByLabelText('Search evidence')));
      } else {
        expect(document.activeElement).toBe(screen.getByLabelText('Search evidence'));
      }
    });
  });
});

describe('App host comparison', () => {
  const STORAGE_KEY = `thor-lens:timeline-host-comparison:v1:${CASE_NAME}:${encodeURIComponent('2026-01-01T00:00:00Z')}`;
  const hosts = (count: number) => Array.from({ length: count }, (_, index) => `host${index + 1}`);
  const liveMeta = (dataRevision: number, hostnames: string[]) => caseMeta({
    hostnames,
    ingestion: { network_received: true, lifecycle: 'open', data_revision: dataRevision },
  });

  // The histogram's host picker names how many hosts it compares; a case
  // with one host has none.
  const picker = () => screen.queryByRole('button', { name: /^Choose hosts for breakdown\./ });
  const pickerName = (compared: number, available: number) => (
    `Choose hosts for breakdown. ${compared} of ${available} hosts selected.`
  );
  const storedComparison = () => window.localStorage.getItem(STORAGE_KEY);

  async function renderCase() {
    renderApp();
    await screen.findByText('Event 0 title');
    await screen.findByRole('button', { name: `Current case ${CASE_NAME}. Show case actions` });
  }

  // The hosts the open picker shows checked, in its order.
  function checkedHosts() {
    const dropdown = screen.getByRole('dialog');
    return within(dropdown).getAllByRole<HTMLInputElement>('checkbox')
      .filter((checkbox) => checkbox.checked)
      .map((checkbox) => checkbox.closest('.mantine-Checkbox-root')?.textContent);
  }

  function openPicker() {
    fireEvent.click(picker()!);
    return screen.findByRole('dialog');
  }

  // A live case polls its metadata at once when the page is shown again.
  async function pollLiveMeta(meta: CaseMeta) {
    server.meta = meta;
    const metaLoads = requestsTo('GET', '/api/meta').length;
    act(() => { document.dispatchEvent(new Event('visibilitychange')); });
    await waitFor(() => expect(requestsTo('GET', '/api/meta').length).toBeGreaterThan(metaLoads));
  }

  it.each<[number, number | null]>([
    [1, null],
    [2, 2],
    [4, 4],
    [5, 0],
  ])('starts a case with %i hosts with %s compared', async (available, compared) => {
    server.meta = caseMeta({ hostnames: hosts(available) });
    await renderCase();

    await waitFor(() => expect(picker()?.getAttribute('aria-label') ?? null)
      .toBe(compared === null ? null : pickerName(compared, available)));
    expect(storedComparison()).toBeNull();
  });

  it.each<[string, number, string[], string[]]>([
    ['each known host once', 6, ['host3', 'ghost', 'host3', 'host1'], ['host1', 'host3']],
    ['at most four hosts', 6, hosts(5), hosts(4)],
    ['no host', 3, [], []],
  ])('restores the stored comparison with %s', async (_, available, stored, expected) => {
    server.meta = caseMeta({ hostnames: hosts(available) });
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify(stored));
    await renderCase();

    await waitFor(() => expect(picker()?.getAttribute('aria-label')).toBe(pickerName(expected.length, available)));
    await openPicker();
    expect(checkedHosts()).toEqual(expected);
    // Restoring it does not store it again.
    expect(storedComparison()).toBe(JSON.stringify(stored));
  });

  it.each(['not json', '{"host1":true}', '[1,2]'])('ignores the stored comparison %s', async (stored) => {
    server.meta = caseMeta({ hostnames: hosts(3) });
    window.localStorage.setItem(STORAGE_KEY, stored);
    await renderCase();

    await waitFor(() => expect(picker()?.getAttribute('aria-label')).toBe(pickerName(3, 3)));
  });

  it('stores the hosts the analyst compares', async () => {
    server.meta = caseMeta({ hostnames: hosts(3) });
    await renderCase();
    await waitFor(() => expect(picker()?.getAttribute('aria-label')).toBe(pickerName(3, 3)));
    const dropdown = await openPicker();

    fireEvent.click(within(dropdown).getByRole('checkbox', { name: 'host2' }));
    await waitFor(() => expect(picker()?.getAttribute('aria-label')).toBe(pickerName(2, 3)));
    expect(checkedHosts()).toEqual(['host1', 'host3']);
    expect(storedComparison()).toBe('["host1","host3"]');

    fireEvent.click(within(dropdown).getByRole('button', { name: 'Clear' }));
    await waitFor(() => expect(picker()?.getAttribute('aria-label')).toBe(pickerName(0, 3)));
    expect(storedComparison()).toBe('[]');
  });

  it('follows the hosts a live case discovers until the analyst chooses', async () => {
    server.meta = liveMeta(1, hosts(2));
    await renderCase();
    await waitFor(() => expect(picker()?.getAttribute('aria-label')).toBe(pickerName(2, 2)));

    await pollLiveMeta(liveMeta(2, hosts(3)));
    await waitFor(() => expect(picker()?.getAttribute('aria-label')).toBe(pickerName(3, 3)));
    expect(storedComparison()).toBeNull();

    const dropdown = await openPicker();
    fireEvent.click(within(dropdown).getByRole('checkbox', { name: 'host1' }));
    await waitFor(() => expect(picker()?.getAttribute('aria-label')).toBe(pickerName(2, 3)));

    await pollLiveMeta(liveMeta(3, hosts(4)));
    await waitFor(() => expect(picker()?.getAttribute('aria-label')).toBe(pickerName(2, 4)));
    expect(checkedHosts()).toEqual(['host2', 'host3']);
    expect(storedComparison()).toBe('["host2","host3"]');
  });

  it('drops a compared host that leaves a live case and stores the rest', async () => {
    server.meta = liveMeta(1, ['host1', 'host2', 'host3']);
    window.localStorage.setItem(STORAGE_KEY, '["host2","host3"]');
    await renderCase();
    await waitFor(() => expect(picker()?.getAttribute('aria-label')).toBe(pickerName(2, 3)));

    await pollLiveMeta(liveMeta(2, ['host1', 'host3', 'host4']));
    await waitFor(() => expect(picker()?.getAttribute('aria-label')).toBe(pickerName(1, 3)));
    expect(storedComparison()).toBe('["host3"]');
  });
});

describe('App reference inspection', () => {
  const eventId = (index: number) => server.events[index].event_id;
  // The titles the evidence details show; the table rows show the others.
  const shownInDetails = () => screen.queryAllByText(/^Event \d+ title$/)
    .filter((node) => !node.closest('tr'))
    .map((node) => node.textContent);
  // The histogram's "Back to previous selection" is not one of them.
  const backButton = () => screen.queryByRole('button', { name: /^Back to Event / });
  const selectedTitles = () => screen.getAllByRole('row')
    .filter((row) => row.getAttribute('aria-current') === 'true')
    .map((row) => within(row).getByText(/^Event \d+ title$/).textContent);
  const pressOnPage = (key: string) => {
    act(() => { (document.activeElement as HTMLElement | null)?.blur(); });
    fireEvent.keyDown(document.body, { key });
  };
  const settle = () => act(() => new Promise<void>((resolve) => { window.setTimeout(resolve, 50); }));

  // Event `from` references the object of Event `to`.
  function reference(from: number, to: number) {
    server.references.set(eventId(from), `object-${eventId(to)}`);
  }

  // Holds the details of an event back until the returned function runs.
  function holdDetails(index: number) {
    let release = () => {};
    server.detailGates.set(eventId(index), new Promise((resolve) => { release = resolve; }));
    return () => release();
  }

  async function openEvent(index: number) {
    await renderTimeline();
    fireEvent.click(screen.getByText(`Event ${index} title`));
    await waitFor(() => expect(shownInDetails()).toEqual([`Event ${index} title`]));
  }

  // Opens the reference of the event the details show to Event `index`.
  function openReference(index: number) {
    fireEvent.click(screen.getByRole('tab', { name: 'Refs' }));
    fireEvent.click(screen.getByRole('button', { name: `Open referenced object object-${eventId(index)}` }));
  }

  it('goes back through each opened reference to the selected event', async () => {
    reference(0, 1);
    reference(1, 2);
    await openEvent(0);

    openReference(1);
    await screen.findByRole('button', { name: 'Back to Event 0 title' });
    expect(shownInDetails()).toEqual(['Event 1 title']);
    openReference(2);
    await screen.findByRole('button', { name: 'Back to Event 1 title' });
    expect(shownInDetails()).toEqual(['Event 2 title']);

    fireEvent.click(backButton()!);
    expect(backButton()?.textContent).toBe('Back to Event 0 title');
    expect(shownInDetails()).toEqual(['Event 1 title']);
    fireEvent.click(backButton()!);
    expect(backButton()).toBeNull();
    expect(shownInDetails()).toEqual(['Event 0 title']);
    expect(selectedTitles()).toEqual(['Event 0 title']);
  });

  // The selected event and the 24 newest references stay: after 26
  // references, going back 23 times reaches the selected event's child.
  // It opens 26 events: about 4 s, and 34 to 42 s on a CI runner.
  it('keeps the selected event and the newest references beyond 25 levels', { timeout: 90_000 }, async () => {
    server.events = makeEvents(27);
    for (let index = 0; index < 26; index += 1) reference(index, index + 1);
    await openEvent(0);
    for (let index = 1; index <= 26; index += 1) {
      openReference(index);
      await screen.findByRole('button', { name: `Back to Event ${index - 1} title` });
    }

    for (let step = 0; step < 23; step += 1) fireEvent.click(backButton()!);
    expect(shownInDetails()).toEqual(['Event 3 title']);
    expect(backButton()?.textContent).toBe('Back to Event 0 title');
    fireEvent.click(backButton()!);
    expect(shownInDetails()).toEqual(['Event 0 title']);
    expect(backButton()).toBeNull();
  });

  it('drops a reference that loads after the selection moved on', async () => {
    reference(0, 2);
    const release = holdDetails(2);
    await openEvent(0);
    openReference(2);
    await waitFor(() => expect(requestsTo('GET', `/api/event/${eventId(2)}`)).toHaveLength(1));

    pressOnPage('j');
    await waitFor(() => expect(shownInDetails()).toEqual(['Event 1 title']));
    release();
    await settle();
    expect(shownInDetails()).toEqual(['Event 1 title']);
    expect(backButton()).toBeNull();
  });

  it('keeps the details closed when a reference loads after they closed', async () => {
    reference(0, 2);
    const release = holdDetails(2);
    await openEvent(0);
    openReference(2);
    await waitFor(() => expect(requestsTo('GET', `/api/event/${eventId(2)}`)).toHaveLength(1));

    pressOnPage('Escape');
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Close evidence details' })).toBeNull());
    release();
    await settle();
    expect(screen.queryByRole('button', { name: 'Close evidence details' })).toBeNull();
    expect(selectedTitles()).toEqual(['Event 0 title']);
  });

  it('tags the referenced event it shows and offers to undo it', async () => {
    reference(0, 2);
    await openEvent(0);
    openReference(2);
    await screen.findByRole('button', { name: 'Back to Event 0 title' });

    const tagInput = screen.getByPlaceholderText('Add tag...');
    fireEvent.change(tagInput, { target: { value: 'dropper' } });
    fireEvent.keyDown(tagInput, { key: 'Enter' });
    await screen.findByRole('button', { name: 'Remove tag dropper' });
    expect(requestsTo('POST', `/api/event/${eventId(2)}/tags`)).toHaveLength(1);
    expect(requestsTo('POST', `/api/event/${eventId(0)}/tags`)).toHaveLength(0);
    expect(shownInDetails()).toEqual(['Event 2 title']);
    expect(backButton()?.textContent).toBe('Back to Event 0 title');
    expect(screen.getByText('Tag “dropper” added')).toBeTruthy();
  });

  it('refreshes the selected event below an opened reference', async () => {
    reference(0, 2);
    await openEvent(0);
    openReference(2);
    await screen.findByRole('button', { name: 'Back to Event 0 title' });
    server.eventTags.set(eventId(0), ['reviewed']);

    fireEvent.click(screen.getByRole('button', { name: 'Refresh evidence and annotations' }));
    await waitFor(() => expect(requestsTo('GET', `/api/event/${eventId(0)}`)).toHaveLength(2));
    await settle();
    expect(shownInDetails()).toEqual(['Event 2 title']);
    expect(backButton()?.textContent).toBe('Back to Event 0 title');

    fireEvent.click(backButton()!);
    expect(shownInDetails()).toEqual(['Event 0 title']);
    // Back returns to the Refs tab; the tags are on Overview.
    fireEvent.click(screen.getByRole('tab', { name: 'Overview' }));
    expect(screen.getByRole('button', { name: 'Remove tag reviewed' })).toBeTruthy();
  });

  it('reveals a referenced event in the Timeline as a new selection', async () => {
    reference(0, 2);
    await openEvent(0);
    openReference(2);
    await screen.findByRole('button', { name: 'Back to Event 0 title' });

    fireEvent.click(screen.getByRole('button', { name: 'Reveal inspected event in timeline' }));
    await waitFor(() => expect(latestEventQuery().q).toBe(`object-${eventId(2)}`));
    await waitFor(() => expect(selectedTitles()).toEqual(['Event 2 title']));
    await settle();
    expect(shownInDetails()).toEqual(['Event 2 title']);
    expect(backButton()).toBeNull();
  });
});

describe('App pivots', () => {
  // Event 200 is at 15:20. On the newest-first first page, which ends at Event
  // 150, it is row 50.
  const SEED = 200;
  const SEED_WINDOW = { from: '2024-01-10T14:50:00', to: '2024-01-10T15:50:00' };
  const SEED_QUERY = { ...SEED_WINDOW, sort_by: 'timestamp', sort_direction: 'asc' };
  const eventId = (index: number) => server.events[index].event_id;
  let scrolled: Array<{ row: Element; options: unknown }>;

  beforeEach(() => {
    server.events = makeEvents(250);
    server.ordersEventsByTime = true;
    scrolled = [];
    vi.spyOn(Element.prototype, 'scrollIntoView').mockImplementation(function record(this: Element, options) {
      scrolled.push({ row: this, options });
    });
  });

  async function renderEvents() {
    renderApp();
    await screen.findByText('Event 249 title');
  }

  // What the newest event list query asks for, without the page, the selection
  // and the end of the date window, which follows the clock.
  function shownQuery(): Record<string, string> {
    const queries = eventQueries();
    return Object.fromEntries(Object.entries(queries[queries.length - 1])
      .filter(([key]) => !['limit', 'max_date', 'selected_event_id', 'selected_event_ts'].includes(key)));
  }

  function seedOfNewestQuery() {
    const queries = eventQueries();
    return queries[queries.length - 1].selected_event_id;
  }

  async function settledQuery(expected: Record<string, string>) {
    await waitFor(() => expect(shownQuery()).toEqual(expected));
    await waitFor(() => expect(screen.queryByText('Updating…')).toBeNull());
  }

  async function setMinScore(score: 40 | 60) {
    fireEvent.click(screen.getByRole('button', { name: new RegExp(`^Minimum score ${score}\\+`) }));
    await waitFor(() => expect(shownQuery().min_score).toBe(String(score)));
  }

  async function openEvent(index: number) {
    fireEvent.click(await screen.findByText(`Event ${index} title`));
    await screen.findByRole('button', { name: 'Close evidence details' });
  }

  const openMenuAction = async (index: number, action: string) => {
    fireEvent.contextMenu(screen.getByText(`Event ${index} title`));
    fireEvent.click(await screen.findByRole('menuitem', { name: action }));
  };

  // The filters and the order an analyst works in: the state a pivot replaces.
  const WORKING_QUERY = {
    include_untimed: 'true',
    min_score: '60',
    q: 'payload',
    sort_by: 'score',
    sort_direction: 'desc',
  };

  async function renderWorkingFilters() {
    window.localStorage.setItem(SORT_STORAGE_KEY, JSON.stringify('score-desc'));
    await renderEvents();
    const search = screen.getByLabelText('Search evidence');
    fireEvent.change(search, { target: { value: 'payload' } });
    fireEvent.keyDown(search, { key: 'Enter' });
    await setMinScore(60);
    await settledQuery(WORKING_QUERY);
  }

  const selectedRow = () => screen.getByRole('table', { name: 'Evidence' }).querySelector('tr[aria-current="true"]');
  const rowTitles = () => within(screen.getByRole('table', { name: 'Evidence' }))
    .getAllByText(/^Event \d+ title$/)
    .map((node) => node.textContent);
  // A Select's dropdown carries the label of its input.
  const inputOf = (label: string) => screen.getAllByLabelText<HTMLInputElement>(label)
    .find((element) => element.tagName === 'INPUT')!;
  const inputValue = (label: string) => inputOf(label).value;
  const historyBack = () => screen.getByRole('button', { name: 'Back to previous selection' });
  const historyForward = () => screen.getByRole('button', { name: 'Forward to next selection' });
  const viewport = () => screen.getByRole('table', { name: 'Evidence' }).closest('.mantine-ScrollArea-viewport')!;

  // The seed is the selected row, and the table moved to it after the list of
  // the pivot came in.
  async function expectSeedInView(index: number) {
    await waitFor(() => expect(selectedRow()?.textContent).toContain(`Event ${index} title`));
    await waitFor(() => expect(scrolled[scrolled.length - 1]).toEqual({ row: selectedRow(), options: { block: 'center' } }));
  }

  describe('in time', () => {
    it('±30 min shows the window oldest first and brings the seed into view', async () => {
      await renderWorkingFilters();
      await openEvent(SEED);
      scrolled = [];

      fireEvent.click(screen.getByRole('button', { name: '±30 min' }));

      await settledQuery(SEED_QUERY);
      expect(seedOfNewestQuery()).toBe(eventId(SEED));
      await expectSeedInView(SEED);
      // The first page the server centered on the seed. Asked from the first
      // row, the oldest-first list would not reach the seed on its first page.
      expect(rowTitles()[0]).toBe('Event 150 title');
      expect(inputValue('Sort evidence')).toBe('Time · oldest first');
    });

    it('"Based on time" selects the event of the menu and brings it into view', async () => {
      await renderEvents();
      await openEvent(240);
      scrolled = [];

      await openMenuAction(SEED, 'Based on time');

      await settledQuery(SEED_QUERY);
      expect(seedOfNewestQuery()).toBe(eventId(SEED));
      await expectSeedInView(SEED);
    });

    it('selects the referenced event the details show', async () => {
      server.references.set(eventId(249), `object-${eventId(SEED)}`);
      await renderEvents();
      await openEvent(249);
      fireEvent.click(screen.getByRole('tab', { name: 'Refs' }));
      fireEvent.click(screen.getByRole('button', { name: `Open referenced object object-${eventId(SEED)}` }));
      await screen.findByRole('button', { name: 'Back to Event 249 title' });
      scrolled = [];

      fireEvent.click(screen.getByRole('button', { name: '±30 min' }));

      await settledQuery(SEED_QUERY);
      await expectSeedInView(SEED);
      await waitFor(() => expect(screen.queryByRole('button', { name: 'Back to Event 249 title' })).toBeNull());
    });

    it('leaves the stored order alone, and a reset returns to it', async () => {
      await renderWorkingFilters();
      await openEvent(SEED);
      fireEvent.click(screen.getByRole('button', { name: '±30 min' }));
      await settledQuery(SEED_QUERY);
      expect(JSON.parse(window.localStorage.getItem(SORT_STORAGE_KEY) || 'null')).toBe('score-desc');

      fireEvent.click(screen.getByRole('button', { name: 'Reset table filters' }));
      await settledQuery({
        min_date: '2000-01-01T00:00:00Z',
        include_untimed: 'true',
        sort_by: 'score',
        sort_direction: 'desc',
      });
    });

    it('stores an order the analyst chooses during the pivot', async () => {
      await renderEvents();
      await openEvent(SEED);
      fireEvent.click(screen.getByRole('button', { name: '±30 min' }));
      await settledQuery(SEED_QUERY);

      fireEvent.click(inputOf('Sort evidence'));
      fireEvent.click(await screen.findByRole('option', { name: 'Score · highest first' }));

      await settledQuery({ ...SEED_WINDOW, sort_by: 'score', sort_direction: 'desc' });
      expect(JSON.parse(window.localStorage.getItem(SORT_STORAGE_KEY) || 'null')).toBe('score-desc');
    });

    it('loads the rows before the page centered on the seed when scrolled up', async () => {
      // Only the first page is centered: the rows around it follow both ways.
      server.events = makeEvents(400);
      renderApp();
      await screen.findByText('Event 399 title');
      await openMenuAction(350, 'Based on time');
      await waitFor(() => expect(rowTitles()[0]).toBe('Event 300 title'));
      await expectSeedInView(350);

      fireEvent.scroll(viewport());
      await waitFor(() => expect(rowTitles()[0]).toBe('Event 200 title'));
      const pages = requestsTo('GET', '/api/events');
      expect(pages[pages.length - 1].url.searchParams.get('offset')).toBe('200');
      expect(selectedRow()?.textContent).toContain('Event 350 title');

      // The rows put in front keep the shown rows in place: scroll up again.
      viewport().scrollTop = 0;
      fireEvent.scroll(viewport());
      await waitFor(() => expect(rowTitles()[0]).toBe('Event 100 title'));
      viewport().scrollTop = 0;
      fireEvent.scroll(viewport());
      await waitFor(() => expect(rowTitles()[0]).toBe('Event 0 title'));
      // All 400 rows, the table rendering those near its viewport.
      const rows = [...screen.getByRole('table', { name: 'Evidence' }).querySelector('tbody')!.rows];
      expect(rows.reduce((count, row) => count + Number(row.dataset.rows ?? 1), 0)).toBe(400);
    });
  });

  describe('by search', () => {
    it.each<[string, string]>([
      ['Location', 'C:\\Users\\Admin\\'],
      ['Entity', `C:\\Users\\Admin\\file${SEED}.exe`],
    ])('%s replaces the filters, keeps the order, says so and goes back', async (button, search) => {
      await renderWorkingFilters();
      await openEvent(SEED);

      fireEvent.click(screen.getByRole('button', { name: button }));

      await settledQuery({ include_untimed: 'true', q: search, sort_by: 'score', sort_direction: 'desc' });
      expect(await screen.findByText(/Minimum score: 60\+ \(Warning\)/)).toBeTruthy();

      fireEvent.click(historyBack());
      await settledQuery(WORKING_QUERY);
      expect(selectedRow()?.textContent).toContain(`Event ${SEED} title`);
    });

    it('"Based on location" goes back as well', async () => {
      await renderWorkingFilters();

      await openMenuAction(SEED, 'Based on location');
      await settledQuery({ include_untimed: 'true', q: 'C:\\Users\\Admin\\', sort_by: 'score', sort_direction: 'desc' });

      fireEvent.click(historyBack());
      await settledQuery(WORKING_QUERY);
    });
  });

  describe('the way back', () => {
    async function pivotInTime() {
      await renderWorkingFilters();
      await openEvent(SEED);
      fireEvent.click(screen.getByRole('button', { name: '±30 min' }));
      await settledQuery(SEED_QUERY);
    }

    it('the history restores every filter and the order, and goes forward again', async () => {
      await pivotInTime();
      expect(inputValue('Search evidence')).toBe('');
      scrolled = [];

      fireEvent.click(historyBack());

      await settledQuery(WORKING_QUERY);
      expect(inputValue('Search evidence')).toBe('payload');
      expect(inputValue('Sort evidence')).toBe('Score · highest first');
      expect(historyBack().hasAttribute('disabled')).toBe(true);
      await expectSeedInView(SEED);

      scrolled = [];
      fireEvent.click(historyForward());
      await settledQuery(SEED_QUERY);
      await expectSeedInView(SEED);

      fireEvent.click(historyBack());
      await settledQuery(WORKING_QUERY);
    });

    it.each<[string, () => Promise<HTMLElement>]>([
      ['the history', async () => historyBack()],
      ['Undo', () => screen.findByRole('button', { name: 'Undo' })],
    ])('%s returns to the event selected before the pivot', async (_way, button) => {
      await renderEvents();
      await openEvent(240);
      await openMenuAction(SEED, 'Based on time');
      await settledQuery(SEED_QUERY);
      await waitFor(() => expect(selectedRow()?.textContent).toContain(`Event ${SEED} title`));

      fireEvent.click(await button());

      await waitFor(() => expect(selectedRow()?.textContent).toContain('Event 240 title'));
    });

    it('the notice says what the pivot cleared, and Undo restores it', async () => {
      await pivotInTime();
      const notice = (await screen.findByText(/Minimum score: 60\+ \(Warning\)/)).closest<HTMLElement>('[role="status"]')!;
      expect(notice.textContent).toContain('±30 min');
      expect(notice.textContent).toContain('payload');

      fireEvent.click(within(notice).getByRole('button', { name: 'Undo' }));

      await settledQuery(WORKING_QUERY);
      expect(historyBack().hasAttribute('disabled')).toBe(true);
      expect(historyForward().hasAttribute('disabled')).toBe(false);
    });

    it('a step over a later selection keeps the filters changed since the pivot', async () => {
      await pivotInTime();
      await setMinScore(40);
      fireEvent.click(screen.getByRole('button', { name: 'Clear Selection' }));
      await waitFor(() => expect(shownQuery().from).toBeUndefined());

      fireEvent.click(historyBack());
      await settledQuery({ ...SEED_WINDOW, min_score: '40', sort_by: 'timestamp', sort_direction: 'asc' });

      fireEvent.click(historyBack());
      await settledQuery(WORKING_QUERY);
    });

    it('the same pivot again adds no step to the history', async () => {
      await pivotInTime();
      scrolled = [];

      fireEvent.click(screen.getByRole('button', { name: '±30 min' }));
      await expectSeedInView(SEED);

      fireEvent.click(historyBack());
      await settledQuery(WORKING_QUERY);
    });

    it('leaves the Back keys to the details', async () => {
      await pivotInTime();
      act(() => { (document.activeElement as HTMLElement | null)?.blur(); });

      fireEvent.keyDown(document.body, { key: 'Escape' });

      await waitFor(() => expect(screen.queryByRole('button', { name: 'Close evidence details' })).toBeNull());
      expect(shownQuery()).toEqual(SEED_QUERY);
    });
  });

  describe('in the compact layout', () => {
    let matchMedia: typeof window.matchMedia;
    beforeEach(() => {
      matchMedia = window.matchMedia;
      window.matchMedia = (query: string) => ({
        ...matchMedia(query),
        matches: query === '(max-width: 68.75em)',
      });
    });
    afterEach(() => {
      window.matchMedia = matchMedia;
    });

    it('closes the details, which cover the table, and keeps the seed selected', async () => {
      await renderEvents();
      fireEvent.click(screen.getByText(`Event ${SEED} title`));
      const dialog = await screen.findByRole('dialog', { name: 'Evidence details' });
      await within(dialog).findByPlaceholderText('Add tag...');
      scrolled = [];

      fireEvent.click(within(dialog).getByRole('button', { name: '±30 min' }));

      await settledQuery(SEED_QUERY);
      await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Evidence details' })).toBeNull());
      await expectSeedInView(SEED);
    });
  });
});

// A saved exclusion hides rows in every view, every tab, later sessions and
// the AI runs. Each way of saving one from the Timeline asks first, with the
// rows the pattern hides; while exclusions are saved, the scope bar counts
// the rows they hide.
describe('App exclusion confirmation', () => {
  const DIALOG = 'Save exclusion filter?';
  const confirmation = () => screen.queryByRole('dialog', { name: DIALOG });
  const savedExclusions = () => vi.mocked(fetch).mock.calls
    .filter(([input, init]) => (init?.method || 'GET') === 'POST'
      && new URL(String(input), window.location.origin).pathname === '/api/exclusion-filters')
    .map(([, init]) => JSON.parse(String(init?.body)));
  const previewedPatterns = () => requestsTo('GET', '/api/exclusion-filters/preview')
    .map(({ url }) => url.searchParams.get('pattern'));
  const row = (index: number) => screen.getAllByRole('row')
    .find((candidate) => within(candidate).queryByText(`Event ${index} title`))!;

  // The fake API saves an exclusion, so that its Undo removes it.
  beforeEach(() => {
    const answerBefore = vi.mocked(fetch).getMockImplementation()!;
    vi.mocked(fetch).mockImplementation(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(input instanceof Request ? input.url : String(input), window.location.origin);
      if ((init?.method || 'GET') !== 'POST' || url.pathname !== '/api/exclusion-filters') {
        return answerBefore(input, init);
      }
      server.requests.push({ method: 'POST', url });
      const { pattern, filter_type: filterType } = JSON.parse(String(init?.body)) as {
        pattern: string;
        filter_type: 'entity' | 'path';
      };
      const filterId = server.exclusionFilters.length + 1;
      server.exclusionFilters = [
        ...server.exclusionFilters,
        { id: filterId, pattern, filter_type: filterType, created_at: '2026-01-01T00:00:00Z' },
      ];
      return json({ id: filterId, created: true });
    });
  });

  async function selectEvent(index: number) {
    await renderTimeline();
    fireEvent.click(screen.getByText(`Event ${index} title`));
    await screen.findByRole('button', { name: 'Close evidence details' });
    act(() => { (document.activeElement as HTMLElement | null)?.blur(); });
  }

  // The open confirmation, once it shows the counted rows.
  async function confirmationWith(question: string) {
    const dialog = await screen.findByRole('dialog', { name: DIALOG });
    await within(dialog).findByText(question);
    return dialog;
  }

  it('saves nothing and asks nothing on f or p alone', async () => {
    await selectEvent(2);

    fireEvent.keyDown(document.body, { key: 'f' });
    fireEvent.keyDown(document.body, { key: 'p' });
    await act(() => new Promise((resolve) => setTimeout(resolve, 0)));

    expect({ dialog: confirmation(), previews: previewedPatterns(), saved: savedExclusions() })
      .toEqual({ dialog: null, previews: [], saved: [] });
  });

  it('asks on Shift+F with the rows the entity hides, starts on Cancel, and Cancel saves nothing', async () => {
    server.exclusionPreview = { hidden_events: 4, total_events: 1_864_102, hidden_max_score: 92 };
    await selectEvent(2);

    fireEvent.keyDown(document.body, { key: 'F', shiftKey: true });
    const dialog = await confirmationWith(
      'Hide 4 of 1,864,102 rows (highest score 92, Alert) in every view, every tab, later sessions and AI runs?',
    );
    const shown = {
      pattern: Boolean(within(dialog).queryByText('C:\\Users\\Admin\\file2.exe')),
      focused: document.activeElement?.textContent,
      previews: previewedPatterns(),
    };
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(confirmation()).toBeNull());

    expect({ ...shown, saved: savedExclusions(), notice: screen.queryByText('Entity exclusion added') }).toEqual({
      pattern: true,
      focused: 'Cancel',
      previews: ['C:\\Users\\Admin\\file2.exe'],
      saved: [],
      notice: null,
    });
  });

  it('saves the entity once confirmed, and Undo removes it', async () => {
    server.exclusionPreview = { hidden_events: 4, total_events: 1_864_102, hidden_max_score: 92 };
    await selectEvent(2);

    fireEvent.keyDown(document.body, { key: 'F', shiftKey: true });
    const dialog = await confirmationWith(
      'Hide 4 of 1,864,102 rows (highest score 92, Alert) in every view, every tab, later sessions and AI runs?',
    );
    fireEvent.click(within(dialog).getByRole('button', { name: 'Hide 4 rows' }));
    await screen.findByText('Entity exclusion added');
    await waitFor(() => expect(confirmation()).toBeNull());
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }));

    await waitFor(() => expect(requestsTo('DELETE', '/api/exclusion-filters/1')).toHaveLength(1));
    expect(savedExclusions()).toEqual([{ pattern: 'C:\\Users\\Admin\\file2.exe', filter_type: 'entity' }]);
  });

  it('asks on Shift+P for the parent path, also when it hides no rows', async () => {
    server.exclusionPreview = { hidden_events: 0, total_events: 3, hidden_max_score: null };
    await selectEvent(0);

    fireEvent.keyDown(document.body, { key: 'P', shiftKey: true });
    const dialog = await confirmationWith('Hide 0 of 3 rows in every view, every tab, later sessions and AI runs?');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save exclusion' }));
    await screen.findByText('Path exclusion added');

    expect({ previews: previewedPatterns(), saved: savedExclusions() }).toEqual({
      previews: ['C:\\Users\\Admin\\'],
      saved: [{ pattern: 'C:\\Users\\Admin\\', filter_type: 'path' }],
    });
  });

  it('asks from the event menu, by its item and by its key', async () => {
    await renderTimeline();
    const asked: Array<string | null> = [];
    for (const how of ['item', 'key']) {
      fireEvent.contextMenu(within(row(1)).getByText('Event 1 title'), { clientX: 40, clientY: 60 });
      const menu = await screen.findByRole('menu');
      await act(() => new Promise((resolve) => setTimeout(resolve, 0)));
      if (how === 'item') fireEvent.click(within(menu).getByRole('menuitem', { name: 'Exclude entity' }));
      else fireEvent.keyDown(document.activeElement || menu, { key: 'F', shiftKey: true });
      const dialog = await confirmationWith(
        'Hide 1 of 3 rows (highest score 52, Notice) in every view, every tab, later sessions and AI runs?',
      );
      asked.push(within(dialog).queryByText('C:\\Users\\Admin\\file1.exe')?.textContent ?? null);
      fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
      await waitFor(() => expect(confirmation()).toBeNull());
    }

    expect({ asked, saved: savedExclusions() }).toEqual({
      asked: ['C:\\Users\\Admin\\file1.exe', 'C:\\Users\\Admin\\file1.exe'],
      saved: [],
    });
  });

  it('asks from the selection menu', async () => {
    await renderTimeline();
    const resultCount = screen.getByText('3 table results');
    const range = document.createRange();
    range.selectNodeContents(resultCount);
    window.getSelection()!.removeAllRanges();
    window.getSelection()!.addRange(range);
    fireEvent.contextMenu(resultCount);

    fireEvent.click(await screen.findByRole('menuitem', { name: 'Add to exclusion filters' }));
    const dialog = await confirmationWith(
      'Hide 1 of 3 rows (highest score 52, Notice) in every view, every tab, later sessions and AI runs?',
    );
    fireEvent.click(within(dialog).getByRole('button', { name: 'Hide 1 row' }));
    await screen.findByText('Entity exclusion added');

    expect({ previews: previewedPatterns(), saved: savedExclusions() }).toEqual({
      previews: ['3 table results'],
      saved: [{ pattern: '3 table results', filter_type: 'entity' }],
    });
  });

  it('counts the rows the saved exclusions hide in the scope bar, and opens them from there', async () => {
    server.exclusionFilters = [{ id: 7, pattern: 'C:\\Temp\\', filter_type: 'path', created_at: '2026-01-01T00:00:00Z' }];
    server.exclusionHidden = { hidden_events: 18, total_events: 1_864_102, hidden_max_score: 92 };
    await renderTimeline();
    const exclusionsSection = () => screen.getByRole('button', { name: /^Exclusions/ });
    const collapsedBefore = exclusionsSection().getAttribute('aria-expanded');

    fireEvent.click(await screen.findByRole('button', { name: '18 rows hidden by exclusions' }));

    await waitFor(() => expect(exclusionsSection().getAttribute('aria-expanded')).toBe('true'));
    expect({ collapsedBefore, removable: Boolean(screen.queryByRole('button', { name: 'Remove exclusion C:\\Temp\\' })) })
      .toEqual({ collapsedBefore: 'false', removable: true });
  });

  it('shows no hidden-rows count without saved exclusions', async () => {
    await renderTimeline();
    await waitFor(() => expect(requestsTo('GET', '/api/exclusion-filters')).not.toHaveLength(0));

    expect({
      indicator: screen.queryByRole('button', { name: /hidden by exclusions/ }),
      counted: requestsTo('GET', '/api/exclusion-filters/hidden'),
    }).toEqual({ indicator: null, counted: [] });
  });
});

// The Timeline's tour over the real Timeline: jsdom gets a layout, so that
// the histogram, the filters, the table and the shortcut hints are on screen.
describe('App guided tour', () => {
  const tourTitle = () => document.querySelector('.lens-tour-title')?.textContent ?? null;
  const tourHead = () => document.querySelector('.lens-tour-head')?.textContent ?? null;
  const inTour = () => within(document.querySelector('.lens-tour-callout') as HTMLElement);
  const seenTours = () => JSON.parse(window.localStorage.getItem(SEEN_TOURS_KEY) ?? '{}') as Record<string, number>;
  const tourStarts = async () => {
    await waitFor(() => expect(tourTitle()).not.toBeNull(), { timeout: 5000 });
  };
  // Long enough for a tour to start by itself.
  const settle = () => act(async () => {
    await new Promise((resolve) => { window.setTimeout(resolve, 1500); });
  });

  beforeEach(() => {
    stubLayout();
  });

  it('shows the Timeline tour on the first visit, step by step, and not again', async () => {
    const first = renderApp();
    await screen.findByText('Event 0 title');
    await tourStarts();

    const steps: Array<{ head: string | null; title: string | null }> = [];
    for (let guard = 0; guard < 10; guard += 1) {
      steps.push({ head: tourHead(), title: tourTitle() });
      const next = inTour().queryByRole('button', { name: 'Next' });
      if (!next) break;
      fireEvent.click(next);
    }
    expect(steps).toEqual([
      { head: 'Timeline tour1 of 6', title: 'Six views of one case' },
      { head: 'Timeline tour2 of 6', title: 'Evidence over time' },
      { head: 'Timeline tour3 of 6', title: 'Filters' },
      { head: 'Timeline tour4 of 6', title: 'Evidence table' },
      { head: 'Timeline tour5 of 6', title: 'Keyboard' },
      { head: 'Timeline tour6 of 6', title: 'Status bar' },
    ]);
    fireEvent.click(inTour().getByRole('button', { name: 'Done' }));
    expect(tourTitle()).toBeNull();
    expect(seenTours()).toEqual({ timeline: 1, 'frame:toolbar': 1, 'frame:statusbar': 1 });
    // The tour left the Timeline as it was.
    expect({ view: currentViews(), parts: timelineParts() }).toEqual({ view: ['Timeline'], parts: ALL_TIMELINE_PARTS });

    first.unmount();
    await renderTimeline();
    await settle();
    expect(tourTitle()).toBeNull();
  });

  it('can be left with Escape at any step and started again with Tour', async () => {
    await renderTimeline();
    await tourStarts();
    fireEvent.click(inTour().getByRole('button', { name: 'Next' }));
    expect(tourTitle()).toBe('Evidence over time');

    fireEvent.keyDown(inTour().getByRole('button', { name: 'Next' }), { key: 'Escape' });
    expect(tourTitle()).toBeNull();
    await settle();
    expect(tourTitle()).toBeNull();

    // On request the tour also points at "Muted rules" in the status bar.
    fireEvent.click(screen.getByRole('button', { name: 'Tour' }));
    expect({ head: tourHead(), title: tourTitle() })
      .toEqual({ head: 'Timeline tour1 of 7', title: 'Six views of one case' });
  });

  it('shows the tour of the details when an event is opened for the first time', async () => {
    window.localStorage.setItem(
      SEEN_TOURS_KEY,
      JSON.stringify({ timeline: 1, 'frame:toolbar': 1, 'frame:statusbar': 1 }),
    );
    await renderTimeline();
    await settle();
    expect(tourTitle()).toBeNull();

    fireEvent.click(screen.getByText('Event 0 title'));
    await tourStarts();
    expect({ head: tourHead(), title: tourTitle() })
      .toEqual({ head: 'Evidence details tour1 of 3', title: 'From this event to its surroundings' });
    // The details stay usable behind the tour.
    expect(screen.getByRole('button', { name: 'Close evidence details' })).toBeTruthy();
  });
});
