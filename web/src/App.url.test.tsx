// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MantineProvider } from '@mantine/core';
import { DatesProvider } from '@mantine/dates';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import RootApp from './RootApp';
import { theme } from './theme';
import type { CaseEvent, CaseMeta, EventSummary, MCPInfo, ServerAppState } from './api/types';

// The address of an open case holds its view, the shown event, the Case lane
// and the Timeline filters: a reload restores them, a copied link opens them,
// and Back and Forward step through them. Unsent comment and tag text stays
// with its event above the views, and this tab says so when another tab
// closes or switches its case. Each test mounts RootApp, as the page does,
// against a small fake API.

vi.setConfig({ testTimeout: 30_000 });

const CASE_NAME = 'case1';
const OTHER_CASE = 'case2';

function mcpInfo(caseName: string): MCPInfo {
  return {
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
    active_case: caseName,
    case_activation_id: `act-${caseName}`,
    binding_mode: 'manual',
  };
}

const readyState = (caseName: string): ServerAppState => ({
  mode: 'ready',
  active_case: { name: caseName },
  mcp: mcpInfo(caseName),
});

const EVENTS: EventSummary[] = Array.from({ length: 3 }, (_, index) => ({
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
const EVENT_1 = EVENTS[1].event_id;

const CASE_EVENTS: CaseEvent[] = EVENTS.map((event, index) => ({
  ...event,
  title: `Case event ${index}`,
  object_id: `object-${event.event_id}`,
}));

function caseMeta(caseName: string): CaseMeta {
  return {
    case_name: caseName,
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
  };
}

let appState: ServerAppState;
let requests: Array<{ method: string; url: URL }>;
// Answers a comment write; a test replaces it to refuse one.
let commentReply: () => Response;

function json(body: unknown, status = 200, statusText = 'OK'): Response {
  return new Response(JSON.stringify(body), {
    status,
    statusText,
    headers: { 'Content-Type': 'application/json' },
  });
}

function respond(method: string, url: URL): Response {
  const path = url.pathname;
  const caseName = appState.active_case?.name ?? CASE_NAME;
  if (method === 'GET') {
    switch (path) {
      case '/api/app-state':
        return json(appState);
      case '/api/cases':
        return json([{ name: CASE_NAME }, { name: OTHER_CASE }]);
      case '/api/meta':
        return json(caseMeta(caseName));
      case '/api/config':
        return json({ timeline_min_date: '2000-01-01T00:00:00Z', timeline_future_days: 7 });
      case '/api/tags':
      case '/api/exclusion-filters':
        return json(path === '/api/tags' ? {} : []);
      case '/api/exclusion-filters/hidden':
        return json({ hidden_events: 0, total_events: 3, hidden_max_score: null, count_basis: 'timeline_rows' });
      case '/api/hostname-counts':
        return json({ host1: 3 });
      case '/api/filtered-counts':
        return json({ object_types: { file: 3 }, time_kinds: { MODIFIED: 3 } });
      case '/api/buckets-by-type':
      case '/api/buckets-by-score':
        return json([]);
      case '/api/events':
        return json({ events: EVENTS, total: EVENTS.length, hidden_by_time_range: 0, has_more: false, offset: 0 });
      case '/api/case-events': {
        const lane = url.searchParams.get('lane');
        const events = lane === 'dismissed' ? CASE_EVENTS.slice(2) : CASE_EVENTS.slice(0, 2);
        return json({
          events: events.map((event) => ({ ...event, case_lane: lane })),
          total: events.length,
          has_more: false,
          offset: 0,
          lane_totals: { actionable: 2, needs_review: 0, ai_cleared: 0, dismissed: 1 },
        });
      }
      case '/api/operations':
        return json({ case_name: caseName, case_storage_bytes: 1024, input_bytes: 2048, measured_at: '2026-01-01T00:00:00Z' });
      case '/api/agents/runs':
        return json([]);
    }
    const detail = path.match(/^\/api\/event\/([0-9a-f]{16})$/);
    const event = EVENTS.find((candidate) => candidate.event_id === detail?.[1]);
    if (event) {
      return json({ ...event, object_id: `object-${event.event_id}`, raw_object: '{}', raw_reasons: '[]', raw_references: '[]' });
    }
  }
  if (method === 'POST' && /^\/api\/event\/[0-9a-f]{16}\/comments$/.test(path)) return commentReply();
  if (method === 'POST' && /^\/api\/event\/[0-9a-f]{16}\/tags$/.test(path)) return json({ status: 'ok', created: true });
  const activation = path.match(/^\/api\/cases\/([^/]+)\/activate$/);
  if (method === 'POST' && activation) {
    appState = readyState(decodeURIComponent(activation[1]));
    return json(appState);
  }
  if (method === 'POST' && path === '/api/case/close') {
    appState = { mode: 'setup', mcp: { ...mcpInfo(''), available: false, case_activation_id: undefined } };
    return json(appState);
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
  window.history.replaceState(null, '', '/');
  document.title = 'THOR Lens';
  appState = readyState(CASE_NAME);
  requests = [];
  commentReply = () => json({ status: 'ok' });
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(input instanceof Request ? input.url : String(input), window.location.origin);
    const method = (init?.method || 'GET').toUpperCase();
    requests.push({ method, url });
    if (init?.signal?.aborted) throw new DOMException('Aborted', 'AbortError');
    return respond(method, url);
  }));
  vi.spyOn(console, 'error').mockImplementation(() => {});
  vi.spyOn(console, 'warn').mockImplementation(() => {});
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

// Opens the page at address, as a reload or a pasted link does.
function openPage(address = '/') {
  window.history.replaceState(null, '', address);
  return render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <DatesProvider settings={{ firstDayOfWeek: 1, timezone: 'UTC' }}>
        <RootApp />
      </DatesProvider>
    </MantineProvider>,
  );
}

type ViewName = 'Timeline' | 'Case' | 'Agents' | 'Operations';
const navButton = (view: ViewName) => screen.getByRole('button', { name: view });
const currentView = () => (['Timeline', 'Case', 'Agents', 'Operations'] as const)
  .find((view) => navButton(view).getAttribute('aria-current') === 'page');

async function navigate(view: ViewName) {
  fireEvent.click(navButton(view));
  await waitFor(() => expect(currentView()).toBe(view));
}

// Lets the requests an action started reach the fake API and apply.
const settle = (ms = 50) => act(() => new Promise<void>((resolve) => { window.setTimeout(resolve, ms); }));

async function goBack() {
  await act(async () => {
    window.history.back();
    await new Promise((resolve) => { window.setTimeout(resolve, 20); });
  });
  await settle();
}

async function goForward() {
  await act(async () => {
    window.history.forward();
    await new Promise((resolve) => { window.setTimeout(resolve, 20); });
  });
  await settle();
}

const address = () => new URLSearchParams(window.location.search);
const searchBox = () => screen.getAllByLabelText<HTMLInputElement>('Search evidence')[0];
// The event list's latest query, not the one-row query for the latest evidence.
const lastEventsQuery = () => {
  const query = [...requests].reverse()
    .find(({ url }) => url.pathname === '/api/events' && url.searchParams.get('limit') !== '1')?.url.searchParams;
  return query ? Object.fromEntries(query) : {};
};

async function openTimeline(address = '/') {
  openPage(address);
  await screen.findByText('Event 0 title');
  await settle();
}

async function selectRow(title: string) {
  fireEvent.click(screen.getAllByText(title)[0]);
  await screen.findByRole('button', { name: 'Close evidence details' });
  await settle();
}

// The address keeps what the analyst sees: a reload in any view, a pasted
// link and Back and Forward show it again.
describe('App address', () => {
  it('a reload in Operations stays in Operations', async () => {
    openPage(`/?case=${CASE_NAME}&view=operations`);

    expect(await screen.findByRole('heading', { name: 'Operations' })).toBeTruthy();
    expect(currentView()).toBe('Operations');
    expect(requests.some(({ url }) => url.pathname === '/api/events')).toBe(false);
  });

  it('a reload restores the search, the filters and the shown event', async () => {
    openPage(`/?case=${CASE_NAME}&view=timeline&event=${EVENT_1}&q=file1&host=host1&min_score=50&type=file`);
    await screen.findByText('Event 0 title');
    await settle();

    expect(currentView()).toBe('Timeline');
    expect(searchBox().value).toBe('file1');
    expect(lastEventsQuery()).toMatchObject({
      q: 'file1',
      hostnames: 'host1',
      min_score: '50',
      object_types: 'file',
    });
    expect(await screen.findByRole('button', { name: 'Close evidence details' })).toBeTruthy();
    await waitFor(() => expect(requests.some(({ url }) => url.pathname === `/api/event/${EVENT_1}`)).toBe(true));
    expect(screen.getAllByText('Event 1 title').length).toBeGreaterThan(1);
  });

  it('a reload restores the Case lane', async () => {
    openPage(`/?case=${CASE_NAME}&view=case&lane=dismissed`);

    const dismissed = await screen.findByRole<HTMLInputElement>('radio', { name: /^Dismissed/ });
    expect(currentView()).toBe('Case');
    await waitFor(() => expect(dismissed.checked).toBe(true));
    await waitFor(() => {
      const query = [...requests].reverse().find(({ url }) => url.pathname === '/api/case-events');
      expect(query?.url.searchParams.get('lane')).toBe('dismissed');
    });
  });

  it('writes the view, the shown event, the lane and the filters, and adds history only for views and selections', async () => {
    await openTimeline();
    expect(address().get('case')).toBe(CASE_NAME);
    expect(address().get('view')).toBe('timeline');
    const start = window.history.length;

    fireEvent.change(searchBox(), { target: { value: 'file2' } });
    await waitFor(() => expect(address().get('q')).toBe('file2'), { timeout: 2000 });
    expect(window.history.length).toBe(start);

    await selectRow('Event 2 title');
    expect(address().get('event')).toBe(EVENTS[2].event_id);
    expect(window.history.length).toBe(start + 1);

    await navigate('Case');
    expect(address().get('view')).toBe('case');
    expect(window.history.length).toBe(start + 2);
    fireEvent.click(await screen.findByRole('radio', { name: /^Dismissed/ }));
    await waitFor(() => expect(address().get('lane')).toBe('dismissed'));
    expect(window.history.length).toBe(start + 2);
  });

  it('steps through Case items with j and k without a history entry for each key', async () => {
    openPage(`/?case=${CASE_NAME}&view=case`);
    const first = await screen.findByRole('button', { name: 'Open case event Case event 0' });
    await settle();
    const start = window.history.length;

    fireEvent.keyDown(first, { key: 'j' });
    await waitFor(() => expect(address().get('event')).toBe(EVENTS[0].event_id));
    fireEvent.keyDown(document.activeElement!, { key: 'j' });
    await waitFor(() => expect(address().get('event')).toBe(EVENTS[1].event_id));
    await settle(200);
    expect(window.history.length).toBe(start);

    // A click on an item is the analyst's selection: it adds an entry.
    fireEvent.click(screen.getByRole('button', { name: 'Open case event Case event 0' }));
    await waitFor(() => expect(address().get('event')).toBe(EVENTS[0].event_id));
    expect(window.history.length).toBe(start + 1);
  });

  it('Back and Forward step through view changes and selections', async () => {
    await openTimeline();
    await selectRow('Event 1 title');
    await navigate('Operations');
    await screen.findByRole('heading', { name: 'Operations' });

    await goBack();
    expect(currentView()).toBe('Timeline');
    expect(address().get('event')).toBe(EVENT_1);
    expect(screen.getByRole('button', { name: 'Close evidence details' })).toBeTruthy();

    await goBack();
    expect(currentView()).toBe('Timeline');
    expect(address().get('event')).toBeNull();
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Close evidence details' })).toBeNull());

    await goForward();
    expect(address().get('event')).toBe(EVENT_1);
    await waitFor(() => expect(screen.getByRole('button', { name: 'Close evidence details' })).toBeTruthy());

    await goForward();
    expect(await screen.findByRole('heading', { name: 'Operations' })).toBeTruthy();
    expect(currentView()).toBe('Operations');
  });

  it('Back restores the filters an entry was left with', async () => {
    await openTimeline();
    fireEvent.change(searchBox(), { target: { value: 'file2' } });
    await waitFor(() => expect(address().get('q')).toBe('file2'), { timeout: 2000 });
    await navigate('Case');
    await navigate('Timeline');
    fireEvent.change(searchBox(), { target: { value: '' } });
    await waitFor(() => expect(address().get('q')).toBeNull(), { timeout: 2000 });

    await goBack();
    await goBack();
    expect(currentView()).toBe('Timeline');
    expect(searchBox().value).toBe('file2');
    await waitFor(() => expect(lastEventsQuery().q).toBe('file2'));
  });

  it('ignores unknown and invalid parameters and uses the defaults', async () => {
    openPage(`/?case=${CASE_NAME}&view=bogus&lane=nowhere&min_score=high&from=yesterday&to=2024-13-45&event=xyz&type_mode=sideways&colour=red`);
    await screen.findByText('Event 0 title');
    await settle();

    expect(currentView()).toBe('Timeline');
    expect(searchBox().value).toBe('');
    const query = lastEventsQuery();
    expect(query.min_score).toBeUndefined();
    expect(query.from).toBeUndefined();
    expect(query.to).toBeUndefined();
    expect(screen.queryByRole('button', { name: 'Close evidence details' })).toBeNull();
    expect(screen.queryByRole('alert')).toBeNull();
    await waitFor(() => expect(window.location.search).toBe(`?case=${CASE_NAME}&view=timeline`));
  });

  it('names the shown event, the view and the case in the title', async () => {
    await openTimeline();
    expect(document.title).toBe(`Timeline · ${CASE_NAME} — THOR Lens`);

    await selectRow('Event 1 title');
    expect(document.title).toBe(`Event 1 title · Timeline · ${CASE_NAME} — THOR Lens`);

    await navigate('Agents');
    expect(document.title).toBe(`Agents · ${CASE_NAME} — THOR Lens`);
    await navigate('Case');
    expect(document.title).toBe(`Case · ${CASE_NAME} — THOR Lens`);
  });

  it('keeps this case and says so when a link names another case', async () => {
    openPage(`/?case=${OTHER_CASE}&view=case&q=file2`);
    await screen.findByText('Event 0 title');
    await settle();

    expect(currentView()).toBe('Timeline');
    expect(searchBox().value).toBe('');
    const notice = screen.getByText(new RegExp(`This link is for case “${OTHER_CASE}”, but case “${CASE_NAME}” is open`));
    expect(notice.closest('[role="status"]')).toBeTruthy();
    expect(address().get('case')).toBe(CASE_NAME);
  });

  it('shows the view of a link to another case once that case is opened in the tab', async () => {
    openPage(`/?case=${OTHER_CASE}&view=operations`);
    await screen.findByText('Event 0 title');
    expect(currentView()).toBe('Timeline');

    fireEvent.click(await screen.findByRole('button', { name: `Current case ${CASE_NAME}. Show case actions` }));
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Switch case…' }));
    const dialog = await screen.findByRole('dialog', { name: 'Switch case' });
    fireEvent.click(await within(dialog).findByRole('button', { name: `Switch to case ${OTHER_CASE}` }));

    await screen.findByRole('button', { name: `Current case ${OTHER_CASE}. Show case actions` });
    expect(await screen.findByRole('heading', { name: 'Operations' })).toBeTruthy();
    await waitFor(() => expect(window.location.search).toBe(`?case=${OTHER_CASE}&view=operations`));
  });
});

// Whether leaving or reloading the page asks first.
function unloadAsks(): boolean {
  const unload = new Event('beforeunload', { cancelable: true });
  window.dispatchEvent(unload);
  return unload.defaultPrevented;
}

const commentBox = () => screen.getByPlaceholderText<HTMLTextAreaElement>('Add a comment (markdown supported)...');
const tagBox = () => screen.getByPlaceholderText<HTMLInputElement>('Add tag...');

function openCommentBox() {
  fireEvent.click(screen.getByRole('tab', { name: /Comments/ }));
  return commentBox();
}

// Unsent comment and tag text stays with its event above the views, until it
// is sent; the page asks before it is lost.
describe('App drafts', () => {
  it('keeps unsent comment and tag text across a view switch and a row click', async () => {
    await openTimeline();
    await selectRow('Event 0 title');
    fireEvent.change(openCommentBox(), { target: { value: 'Seen on host1 before.' } });
    fireEvent.change(tagBox(), { target: { value: 'dropper' } });

    await navigate('Case');
    await navigate('Timeline');
    await selectRow('Event 0 title');
    expect(openCommentBox().value).toBe('Seen on host1 before.');
    expect(tagBox().value).toBe('dropper');

    // A stray click on another row shows that row's own, empty, fields.
    await selectRow('Event 1 title');
    await waitFor(() => expect(tagBox().value).toBe(''));
    await selectRow('Event 0 title');
    await waitFor(() => expect(tagBox().value).toBe('dropper'));
    expect(openCommentBox().value).toBe('Seen on host1 before.');
  });

  it('asks before unsent text is lost, and not once it is sent', async () => {
    await openTimeline();
    await selectRow('Event 0 title');
    expect(unloadAsks()).toBe(false);

    fireEvent.change(openCommentBox(), { target: { value: 'Seen on host1 before.' } });
    expect(unloadAsks()).toBe(true);

    // Closing the case says what it discards.
    fireEvent.click(screen.getByRole('button', { name: `Current case ${CASE_NAME}. Show case actions` }));
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Close case…' }));
    const dialog = await screen.findByRole('dialog', { name: 'Close this case?' });
    expect(dialog.textContent).toContain('Unsent comment or tag text on 1 event in this tab is discarded when the case closes.');
    fireEvent.click(screen.getByRole('button', { name: 'Keep case open' }));

    fireEvent.click(screen.getByRole('button', { name: 'Add Comment' }));
    await waitFor(() => expect(commentBox().value).toBe(''));
    expect(unloadAsks()).toBe(false);
  });
});

// The service has one open case. When another tab closes or switches it,
// this tab says so where it lands, instead of changing without a word.
describe('App when another tab moves the case', () => {
  const statusWith = (text: string) => screen.getByText(text, { exact: false }).closest('[role="status"]');

  // The page reads the service state again when its window gets focus.
  async function anotherTabMovesTheCase(next: ServerAppState) {
    appState = next;
    await act(async () => {
      window.dispatchEvent(new Event('focus'));
      await new Promise((resolve) => { window.setTimeout(resolve, 20); });
    });
    await settle();
  }

  it('names the case another tab opened, and keeps unsent text for when this case opens again', async () => {
    await openTimeline();
    await selectRow('Event 0 title');
    fireEvent.change(openCommentBox(), { target: { value: 'Seen on host1 before.' } });

    await anotherTabMovesTheCase(readyState(OTHER_CASE));
    await screen.findByRole('button', { name: `Current case ${OTHER_CASE}. Show case actions` });
    expect(statusWith(
      `Case “${CASE_NAME}” was closed in another tab or window, and case “${OTHER_CASE}” is open now. `
        + `Unsent comment or tag text on 1 event of case “${CASE_NAME}” is kept in this tab until that case is opened here again.`,
    )).toBeTruthy();
    expect(unloadAsks()).toBe(true);

    // Case 1 opened again: its address and its unsent text come back.
    await anotherTabMovesTheCase(readyState(CASE_NAME));
    await screen.findByRole('button', { name: `Current case ${CASE_NAME}. Show case actions` });
    await screen.findAllByText('Event 0 title');
    expect(address().get('event')).toBe(EVENTS[0].event_id);
    await screen.findByRole('button', { name: 'Close evidence details' });
    await selectRow('Event 0 title');
    expect(openCommentBox().value).toBe('Seen on host1 before.');
  });

  it('says that another tab closed the case', async () => {
    await openTimeline();

    await anotherTabMovesTheCase({ mode: 'setup', mcp: { ...mcpInfo(''), available: false, case_activation_id: undefined } });
    await screen.findByRole('tab', { name: /Open case/ });
    expect(statusWith(`Case “${CASE_NAME}” was closed in another tab or window.`)).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Timeline' })).toBeNull();
  });

  it('reads the service state at once when a write is refused because the case changed', async () => {
    await openTimeline();
    await selectRow('Event 0 title');
    fireEvent.change(openCommentBox(), { target: { value: 'Seen on host1 before.' } });
    appState = readyState(OTHER_CASE);
    commentReply = () => json(
      { error: 'this case was closed or replaced, for example in another browser tab; the request was not carried out' },
      409,
      'Conflict',
    );

    fireEvent.click(screen.getByRole('button', { name: 'Add Comment' }));
    expect(await screen.findByText(
      `Case “${CASE_NAME}” was closed in another tab or window, and case “${OTHER_CASE}” is open now.`,
      { exact: false },
    )).toBeTruthy();
  });
});

// A service greets with its start page, as a workstation does, also while its
// receiver case is open. The page names the open case and stays until the
// analyst opens it; an address that names something is a reload or a link.
describe('A service with an open case', () => {
  const serviceState = (caseName: string): ServerAppState => ({
    ...readyState(caseName),
    operating_mode: 'service',
    mcp: { ...mcpInfo(caseName), binding_mode: 'receiver' },
  });
  // The start page's headline beside an open case, and without one.
  const BESIDE_CASE = 'Monitor this THOR Lens service';
  const startHeading = () => screen.queryByRole('heading', { name: BESIDE_CASE });
  const refocus = async () => {
    await act(async () => { window.dispatchEvent(new Event('focus')); });
    await settle();
  };

  beforeEach(() => {
    appState = serviceState(CASE_NAME);
  });

  it('opens on the start page, names the case and stays there', async () => {
    openPage('/');

    expect(await screen.findByRole('heading', { name: BESIDE_CASE })).toBeTruthy();
    expect(screen.getByText('Current case')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Return to active analysis' })).toBeTruthy();
    // The page reads the service state when it is shown and on focus.
    await refocus();
    expect(startHeading()).toBeTruthy();
    expect(screen.queryByRole('heading', { name: 'Operations' })).toBeNull();
    expect(window.location.search).toBe('');
  });

  it('opens the case in Operations from the start page', async () => {
    openPage('/');
    fireEvent.click(await screen.findByRole('button', { name: 'Return to active analysis' }));

    expect(await screen.findByRole('heading', { name: 'Operations' })).toBeTruthy();
    expect(currentView()).toBe('Operations');
    await waitFor(() => expect(address().get('case')).toBe(CASE_NAME));
  });

  it('opens what an address names instead of the start page', async () => {
    openPage(`/?case=${CASE_NAME}&view=operations`);

    expect(await screen.findByRole('heading', { name: 'Operations' })).toBeTruthy();
    expect(startHeading()).toBeNull();
  });

  it('follows a case that opens after the shown one was closed', async () => {
    openPage('/');
    await screen.findByRole('heading', { name: BESIDE_CASE });

    appState = { mode: 'setup', operating_mode: 'service', mcp: { ...mcpInfo(''), available: false, case_activation_id: undefined } };
    await refocus();
    expect(await screen.findByRole('heading', { name: /Collect THOR scans/ })).toBeTruthy();
    appState = serviceState(OTHER_CASE);
    await refocus();

    expect(await screen.findByRole('heading', { name: 'Operations' })).toBeTruthy();
    await waitFor(() => expect(address().get('case')).toBe(OTHER_CASE));
  });

  it('a workstation opens its case at once', async () => {
    appState = readyState(CASE_NAME);
    await openTimeline('/');

    expect(currentView()).toBe('Timeline');
    expect(startHeading()).toBeNull();
  });
});
