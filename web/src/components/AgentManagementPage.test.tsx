// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import type { ComponentType } from 'react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AgentRun, AgentRunOutcome, ScenarioInfo } from '../api/types';
import { theme } from '../theme';
import { AgentManagementPage } from './AgentManagementPage';

// The page runs against a fake server: every fetch goes to a route the test
// defines. Timers and Date are faked, so a poll or a clock tick runs only
// when a test advances the clock.

// Every run card renders exactly one Mantine Card, and nothing else on the
// page does, so the Card's renders count the run cards' renders.
const cardRenders = vi.hoisted(() => ({ count: 0 }));

vi.mock('@mantine/core', async (importOriginal) => {
  const mantine = await importOriginal<typeof import('@mantine/core')>();
  const { createElement } = await import('react');
  const Card = mantine.Card as unknown as ComponentType<Record<string, unknown>>;
  function CountedCard(props: Record<string, unknown>) {
    cardRenders.count += 1;
    return createElement(Card, props);
  }
  return { ...mantine, Card: Object.assign(CountedCard, { Section: mantine.Card.Section }) };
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
  Element.prototype.scrollTo = () => {};
  Element.prototype.scrollIntoView = () => {};
});

// A handler answers with a body, or with a Response for an error, or with a
// promise of either to hold the answer until the test sends it.
type Handler = (search: URLSearchParams) => unknown;

let routes = new Map<string, Handler>();
let requests: string[] = [];
let queries: string[] = [];
let unrouted: string[] = [];

function route(key: string, handler: Handler) {
  routes.set(key, handler);
}

function requestsTo(key: string): number {
  return requests.filter((request) => request === key).length;
}

function abortError(): DOMException {
  return new DOMException('The operation was aborted.', 'AbortError');
}

async function answer(key: string, search: URLSearchParams): Promise<Response> {
  const handler = routes.get(key);
  if (!handler) {
    unrouted.push(key);
    return new Response(JSON.stringify({ error: `no test route for ${key}` }), { status: 404 });
  }
  const body = await handler(search);
  if (body instanceof Response) return body;
  // A new body on every request, like the server: equal runs are equal by
  // value, never by identity.
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { 'Content-Type': 'application/json' },
  });
}

// Like the browser's fetch, an aborted request rejects at once.
async function fakeFetch(input: RequestInfo | URL, init: RequestInit = {}): Promise<Response> {
  const url = new URL(String(input), window.location.href);
  const key = `${(init.method ?? 'GET').toUpperCase()} ${url.pathname}`;
  requests.push(key);
  queries.push(`${key}${url.search}`);
  const { signal } = init;
  if (signal?.aborted) throw abortError();
  const reply = answer(key, url.searchParams);
  if (!signal) return reply;
  return new Promise((resolve, reject) => {
    signal.addEventListener('abort', () => reject(abortError()), { once: true });
    reply.then(resolve, reject);
  });
}

// An answer the test sends when it is ready to observe the state before it.
function heldReply() {
  let resolve!: (body: unknown) => void;
  const promise = new Promise<unknown>((settle) => {
    resolve = settle;
  });
  return { promise, resolve };
}

function serverError(): Response {
  return new Response(JSON.stringify({ error: 'agent store unavailable' }), {
    status: 500,
    statusText: 'Internal Server Error',
    headers: { 'Content-Type': 'application/json' },
  });
}

const now = new Date('2026-03-01T10:00:59Z');

function agentRun(runId: string, status: AgentRun['status'], overrides: Partial<AgentRun> = {}): AgentRun {
  return {
    run_id: runId,
    scenario_name: `Scenario ${runId}`,
    scenario_path: 'scenarios/test.yaml',
    status,
    started_at: '2026-03-01T10:00:00Z',
    completed_at: status === 'running' || status === 'pending' ? undefined : '2026-03-01T10:00:30Z',
    dry_run: false,
    limits: {
      max_runtime_seconds: 600,
      max_llm_calls: 50,
      max_actions: 20,
      max_steps: 10,
      max_depth: 3,
    },
    stats: { events_analyzed: 10, tags_applied: 1, comments_added: 2, bookmarks_set: 0, llm_calls: 3 },
    ...overrides,
  };
}

// What every run of these tests left in the case.
function outcomeOf(runId: string): AgentRunOutcome {
  return {
    run_id: runId,
    verdicts: { malicious: 2, suspicious: 1, benign: 0, unknown: 0 },
    annotated_events: 3,
    case_events: 3,
    decisions: { open: 3, confirmed: 0, dismissed: 0 },
    top: [{ event_id: 'event-1', title: 'Encoded PowerShell', score: 90, verdict: 'malicious' }],
  };
}

// The runs a batch outcome request asked for.
function outcomeRunIDs(search: URLSearchParams): string[] {
  return search.getAll('run_id');
}

// Answers the run list as the server does: newest first, at most limit runs,
// and with after_run the runs after that one.
function listPage(runs: AgentRun[], search: URLSearchParams): AgentRun[] {
  const after = search.get('after_run');
  const start = after === null ? 0 : runs.findIndex((run) => run.run_id === after) + 1;
  const limit = Number(search.get('limit') || 500);
  return runs.slice(start, start + limit);
}

// Serves the run list and each run's detail, outcome and live data.
function serveRuns(runs: () => AgentRun[]) {
  route('GET /api/agents/runs', (search) => listPage(runs(), search));
  route('GET /api/agents/run-outcomes', (search) => ({
    outcomes: outcomeRunIDs(search).map(outcomeOf),
    not_found: [],
  }));
  for (const run of runs()) {
    route(`GET /api/agents/runs/${run.run_id}`, () => runs().find((item) => item.run_id === run.run_id));
    route(`GET /api/agents/runs/${run.run_id}/outcome`, () => outcomeOf(run.run_id));
    route(`GET /api/agents/runs/${run.run_id}/thinking`, () => ({
      entries: [{ timestamp: now.toISOString(), phase: 'analyzing', summary: 'Reading events' }],
      count: 1,
    }));
    route(`GET /api/agents/runs/${run.run_id}/progress`, () => ({
      control_state: 'running',
      total_discovered: 4,
      processed: 1,
      pending: 3,
      skipped: 0,
      failed: 0,
      current_todo: 'todo-1',
    }));
  }
}

const scenario: ScenarioInfo = {
  path: 'scenarios/test.yaml',
  name: 'Test scenario',
  description: 'Looks at test events',
  version: '1.0',
  steps: 2,
  goal_count: 1,
  annotation_context: 'all',
};

const onAnnotationsChanged = vi.fn();

function renderPage(onViewRunInCase?: (run: AgentRun) => void) {
  render(
    <MantineProvider theme={theme} env="test">
      <AgentManagementPage onAnnotationsChanged={onAnnotationsChanged} onViewRunInCase={onViewRunInCase} />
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
    vi.advanceTimersByTime(ms);
  });
  await settle();
}

function openTab(name: RegExp) {
  fireEvent.click(screen.getByRole('tab', { name }));
}

// Mounted cards, in the open panel or in a hidden one.
function mountedCards(runId: string): number {
  return screen.queryAllByText(runId).length;
}

// The batch outcome requests that asked for a run.
function outcomeLoads(runId: string): number {
  return queries
    .filter((query) => query.startsWith('GET /api/agents/run-outcomes?'))
    .filter((query) => new URLSearchParams(query.split('?')[1]).getAll('run_id').includes(runId))
    .length;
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
  queries = [];
  unrouted = [];
  cardRenders.count = 0;
  onAnnotationsChanged.mockReset();
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] });
  vi.setSystemTime(now);
  vi.stubGlobal('fetch', fakeFetch);
  pageHidden = false;
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => pageHidden });
  Object.defineProperty(document, 'visibilityState', {
    configurable: true,
    get: () => (pageHidden ? 'hidden' : 'visible'),
  });
  route('GET /api/agents/scenarios', () => ({ scenarios: [scenario], directory: 'scenarios', count: 1 }));
  route('GET /api/agents/annotation-runs', () => ({ runs: [] }));
  route('GET /api/agents/scenarios/content', (search) => ({
    path: search.get('path'),
    content: 'name: Test scenario\n',
  }));
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  expect(unrouted).toEqual([]);
});

describe('AgentManagementPage run cards', () => {
  it('mounts one card per run, in the open tab only', async () => {
    serveRuns(() => [agentRun('run-active', 'running'), agentRun('run-done', 'completed')]);
    renderPage();
    await settle();

    expect({ active: mountedCards('run-active'), done: mountedCards('run-done') })
      .toEqual({ active: 1, done: 0 });

    openTab(/Finished/);
    await settle();
    expect({ active: mountedCards('run-active'), done: mountedCards('run-done') })
      .toEqual({ active: 0, done: 1 });

    openTab(/All/);
    await settle();
    expect({ active: mountedCards('run-active'), done: mountedCards('run-done') })
      .toEqual({ active: 1, done: 1 });
  });

  it('polls a running run once per interval', async () => {
    serveRuns(() => [agentRun('run-active', 'running')]);
    renderPage();
    await settle();

    const polls = () => ({
      list: requestsTo('GET /api/agents/runs'),
      detail: requestsTo('GET /api/agents/runs/run-active'),
      thinking: requestsTo('GET /api/agents/runs/run-active/thinking'),
      progress: requestsTo('GET /api/agents/runs/run-active/progress'),
    });
    expect(polls()).toEqual({ list: 1, detail: 1, thinking: 1, progress: 1 });

    // The card polls the live trace and progress every 2 s, the page polls
    // the run list every 3 s.
    await advance(2000);
    expect(polls()).toEqual({ list: 1, detail: 1, thinking: 2, progress: 2 });

    await advance(1000);
    expect(polls()).toEqual({ list: 2, detail: 2, thinking: 2, progress: 2 });

    await advance(1000);
    expect(polls()).toEqual({ list: 2, detail: 2, thinking: 3, progress: 3 });
  });

  it('pauses the live trace and progress poll while the page is hidden', async () => {
    serveRuns(() => [agentRun('run-active', 'running')]);
    renderPage();
    await settle();

    const cardPolls = () => requestsTo('GET /api/agents/runs/run-active/thinking')
      + requestsTo('GET /api/agents/runs/run-active/progress');
    const before = cardPolls();

    setPageHidden(true);
    await advance(6000);
    expect(cardPolls() - before).toBe(0);

    // Coming back fetches at once, then polls on the interval again.
    setPageHidden(false);
    await settle();
    expect(cardPolls() - before).toBe(2);
    await advance(2000);
    expect(cardPolls() - before).toBe(4);
  });

  it('re-renders only the runtime counter on a clock tick', async () => {
    serveRuns(() => [agentRun('run-active', 'running')]);
    renderPage();
    await settle();
    expect(screen.getAllByText('0m / 10m').length).toBeGreaterThan(0);

    const rendersBefore = cardRenders.count;
    await advance(1000);
    expect(cardRenders.count - rendersBefore).toBe(0);
    expect(screen.getAllByText('1m / 10m').length).toBeGreaterThan(0);
  });

  it('re-renders only the cards of runs that changed on a list poll', async () => {
    // A pending run keeps the list polling, and has no live trace poll.
    let doneOne = agentRun('run-done-1', 'completed');
    const runs = () => [agentRun('run-queued', 'pending'), doneOne, agentRun('run-done-2', 'completed')];
    serveRuns(runs);
    renderPage();
    await settle();
    openTab(/All/);
    await settle();
    const openPanel = () => within(screen.getByRole('tabpanel'));
    expect(openPanel().queryByText('Changes undone')).toBeNull();

    // An undo elsewhere changes one finished run.
    doneOne = { ...doneOne, annotation_revert_status: 'completed' };
    let rendersBefore = cardRenders.count;
    await advance(3000);
    expect(openPanel().getByText('Changes undone')).toBeTruthy();
    expect(cardRenders.count - rendersBefore).toBe(1);

    // Nothing changed.
    rendersBefore = cardRenders.count;
    await advance(3000);
    expect(requestsTo('GET /api/agents/runs')).toBe(3);
    expect(cardRenders.count - rendersBefore).toBe(0);
  });

  it('loads a finished run’s outcome once and opens the run in the Case view', async () => {
    serveRuns(() => [agentRun('run-done', 'completed')]);
    const onViewRunInCase = vi.fn();
    renderPage(onViewRunInCase);
    await settle();
    openTab(/Finished/);
    await settle();

    expect(screen.getByText('2 malicious · 1 suspicious · 0 benign')).toBeTruthy();
    expect(screen.getByText('Encoded PowerShell')).toBeTruthy();
    // Switching tabs shows the loaded outcome again; nothing polls it.
    openTab(/All/);
    await settle();
    await advance(10_000);
    expect(screen.getByText('2 malicious · 1 suspicious · 0 benign')).toBeTruthy();
    expect(outcomeLoads('run-done')).toBe(1);

    fireEvent.click(screen.getByRole('button', { name: 'View in Case' }));
    expect(onViewRunInCase).toHaveBeenCalledWith(expect.objectContaining({ run_id: 'run-done' }));
  });

  it('reloads a running run’s outcome when the run changes', async () => {
    let llmCalls = 3;
    serveRuns(() => [agentRun('run-active', 'running', {
      stats: { events_analyzed: 10, tags_applied: 1, comments_added: 2, bookmarks_set: 0, llm_calls: llmCalls },
    })]);
    renderPage();
    await settle();
    expect(outcomeLoads('run-active')).toBe(1);
    expect(screen.getByText('Outcome so far')).toBeTruthy();

    // An unchanged run keeps its outcome; a run that worked reloads it.
    await advance(3000);
    expect(outcomeLoads('run-active')).toBe(1);
    llmCalls = 4;
    await advance(3000);
    expect(outcomeLoads('run-active')).toBe(2);
  });

  it('loads the outcomes of all runs in one request and shows each card loading until then', async () => {
    serveRuns(() => [
      agentRun('run-1', 'completed'),
      agentRun('run-2', 'partial'),
      agentRun('run-3', 'cancelled'),
      agentRun('run-dry', 'completed', { dry_run: true }),
    ]);
    const outcomes = heldReply();
    route('GET /api/agents/run-outcomes', () => outcomes.promise);
    renderPage();
    await settle();
    openTab(/All/);
    await settle();

    expect(requestsTo('GET /api/agents/run-outcomes')).toBe(1);
    expect(requests.filter((request) => request.endsWith('/outcome'))).toEqual([]);
    const asked = queries.find((query) => query.startsWith('GET /api/agents/run-outcomes?')) ?? '';
    // A dry run left nothing in the case to load.
    expect(new URLSearchParams(asked.split('?')[1]).getAll('run_id').sort()).toEqual(['run-1', 'run-2', 'run-3']);
    expect(screen.getAllByText('Loading the outcome…')).toHaveLength(3);

    await act(async () => {
      outcomes.resolve({ outcomes: ['run-1', 'run-2', 'run-3'].map(outcomeOf), not_found: [] });
    });
    await settle();
    expect(screen.queryByText('Loading the outcome…')).toBeNull();
    expect(screen.getAllByText('2 malicious · 1 suspicious · 0 benign')).toHaveLength(3);
  });

  it('shows on its card that an outcome failed to load, and loads it again on Retry', async () => {
    serveRuns(() => [agentRun('run-done', 'completed')]);
    route('GET /api/agents/run-outcomes', () => serverError());
    route('GET /api/agents/runs/run-done/outcome', () => serverError());
    renderPage();
    await settle();
    openTab(/Finished/);
    await settle();

    const card = within(screen.getByRole('tabpanel'));
    expect(card.getByText(/The outcome could not be loaded: .*agent store unavailable/)).toBeTruthy();

    route('GET /api/agents/run-outcomes', (search) => ({ outcomes: outcomeRunIDs(search).map(outcomeOf), not_found: [] }));
    fireEvent.click(card.getByRole('button', { name: 'Retry loading the outcome' }));
    await settle();
    expect(card.queryByText(/The outcome could not be loaded/)).toBeNull();
    expect(card.getByText('2 malicious · 1 suspicious · 0 benign')).toBeTruthy();
  });

  it('shows Refresh loading until the runs and their outcomes are loaded again', async () => {
    serveRuns(() => [agentRun('run-done', 'completed')]);
    renderPage();
    await settle();
    const refresh = screen.getByRole('button', { name: 'Refresh' });
    expect(refresh.getAttribute('data-loading')).toBeNull();
    expect(outcomeLoads('run-done')).toBe(1);

    // The analyst decided on the run's items elsewhere: Refresh loads the
    // outcomes again, also of runs that did not change.
    const slowOutcomes = heldReply();
    route('GET /api/agents/run-outcomes', () => slowOutcomes.promise);
    fireEvent.click(refresh);
    await settle();
    expect(requestsTo('GET /api/agents/runs')).toBe(2);
    expect(outcomeLoads('run-done')).toBe(2);
    expect(refresh.getAttribute('data-loading')).toBe('true');

    await act(async () => {
      slowOutcomes.resolve({ outcomes: [outcomeOf('run-done')], not_found: [] });
    });
    await settle();
    expect(refresh.getAttribute('data-loading')).toBeNull();
  });

  it('lists older runs with Load more', { timeout: 15_000 }, async () => {
    const runs = Array.from({ length: 55 }, (_, index) => (
      agentRun(`run-${String(55 - index).padStart(3, '0')}`, 'completed')
    ));
    serveRuns(() => runs);
    renderPage();
    await settle();
    openTab(/Finished/);
    await settle();

    expect(mountedCards('run-055')).toBe(1);
    expect(mountedCards('run-006')).toBe(1);
    expect(mountedCards('run-005')).toBe(0);
    fireEvent.click(screen.getByRole('button', { name: 'Load more runs' }));
    await settle();

    expect(queries.some((query) => query.startsWith('GET /api/agents/runs?')
      && new URLSearchParams(query.split('?')[1]).get('after_run') === 'run-006')).toBe(true);
    expect(mountedCards('run-005')).toBe(1);
    expect(mountedCards('run-001')).toBe(1);
    expect(screen.queryByRole('button', { name: 'Load more runs' })).toBeNull();
    // Every run loaded so far has its outcome.
    expect(outcomeLoads('run-001')).toBe(1);
  });

  it('keeps unsaved scenario YAML when switching tabs', async () => {
    serveRuns(() => []);
    renderPage();
    await settle();

    openTab(/Scenarios/);
    await settle();
    fireEvent.click(screen.getByRole('button', { name: 'Edit' }));
    fireEvent.change(screen.getByRole('textbox', { name: 'Scenario YAML' }), {
      target: { value: 'name: Edited scenario\n' },
    });

    openTab(/Active/);
    await settle();
    openTab(/Scenarios/);
    await settle();

    expect(screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'Scenario YAML' }).value)
      .toBe('name: Edited scenario\n');
    expect(screen.getByText('Unsaved')).toBeTruthy();
    expect(requestsTo('GET /api/agents/scenarios')).toBe(1);
  });
});

describe('AgentManagementPage polls', () => {
  it('starts no list poll while the previous one is still loading', async () => {
    // A pending run keeps the list polling, and has no live trace poll.
    serveRuns(() => [agentRun('run-queued', 'pending')]);
    renderPage();
    await settle();
    expect(requestsTo('GET /api/agents/runs')).toBe(1);

    const slowList = heldReply();
    route('GET /api/agents/runs', () => slowList.promise);
    await advance(3000);
    expect(requestsTo('GET /api/agents/runs')).toBe(2);

    // The server is slow: no other poll starts while this one waits.
    await advance(6000);
    expect(requestsTo('GET /api/agents/runs')).toBe(2);

    // The next poll comes one interval after the answer.
    route('GET /api/agents/runs', () => [agentRun('run-queued', 'pending')]);
    await act(async () => {
      slowList.resolve([agentRun('run-queued', 'pending')]);
    });
    await settle();
    await advance(2999);
    expect(requestsTo('GET /api/agents/runs')).toBe(2);
    await advance(1);
    expect(requestsTo('GET /api/agents/runs')).toBe(3);
  });

  it('pauses the list poll while the page is hidden', async () => {
    let queued = agentRun('run-queued', 'pending');
    serveRuns(() => [queued]);
    renderPage();
    await settle();

    // An agent annotates while the page is hidden.
    setPageHidden(true);
    queued = agentRun('run-queued', 'pending', {
      stats: { events_analyzed: 10, tags_applied: 2, comments_added: 2, bookmarks_set: 0, llm_calls: 3 },
    });
    await advance(9000);
    expect(requestsTo('GET /api/agents/runs')).toBe(1);
    expect(onAnnotationsChanged).not.toHaveBeenCalled();

    // Coming back loads the list at once and reports the new annotations,
    // then polls on the interval again.
    setPageHidden(false);
    await settle();
    expect(requestsTo('GET /api/agents/runs')).toBe(2);
    expect(onAnnotationsChanged).toHaveBeenCalledTimes(1);
    await advance(3000);
    expect(requestsTo('GET /api/agents/runs')).toBe(3);
  });

  it('starts no live trace poll while the previous one is still loading', async () => {
    serveRuns(() => [agentRun('run-active', 'running')]);
    renderPage();
    await settle();
    const tracePolls = () => requestsTo('GET /api/agents/runs/run-active/thinking');
    expect(tracePolls()).toBe(1);

    const slowTrace = heldReply();
    route('GET /api/agents/runs/run-active/thinking', () => slowTrace.promise);
    await advance(2000);
    expect(tracePolls()).toBe(2);
    await advance(4000);
    expect(tracePolls()).toBe(2);
  });

  it('backs off the live trace poll while it fails', async () => {
    serveRuns(() => [agentRun('run-active', 'running')]);
    route('GET /api/agents/runs/run-active/progress', () => serverError());
    renderPage();
    await settle();
    const progressPolls = () => requestsTo('GET /api/agents/runs/run-active/progress');
    expect(progressPolls()).toBe(1);

    // After the first failure the poll waits 2 s, then 4 s, then 8 s.
    await advance(2000);
    expect(progressPolls()).toBe(2);
    await advance(3999);
    expect(progressPolls()).toBe(2);
    await advance(1);
    expect(progressPolls()).toBe(3);
    await advance(7999);
    expect(progressPolls()).toBe(3);
    await advance(1);
    expect(progressPolls()).toBe(4);

    // An answer ends the back-off.
    serveRuns(() => [agentRun('run-active', 'running')]);
    await advance(16_000);
    expect(progressPolls()).toBe(5);
    await advance(2000);
    expect(progressPolls()).toBe(6);
  });

  it('loads the persisted trace of a run that ended during a live trace poll', async () => {
    let status: AgentRun['status'] = 'running';
    serveRuns(() => [agentRun('run-x', status)]);
    const liveTrace = heldReply();
    route('GET /api/agents/runs/run-x/thinking', (search) => (search.get('limit') === '20'
      ? liveTrace.promise
      : {
        entries: [{ timestamp: now.toISOString(), phase: 'complete', summary: 'Persisted entry' }],
        count: 1,
      }));
    renderPage();
    await settle();
    openTab(/All/);
    await settle();

    // The run ends while the card waits for its live trace.
    status = 'completed';
    await advance(3000);
    expect(screen.getByRole('button', { name: /Investigation Trace/ })).toBeTruthy();
    await act(async () => {
      liveTrace.resolve({
        entries: [{ timestamp: now.toISOString(), phase: 'analyzing', summary: 'Live entry' }],
        count: 1,
      });
    });
    await settle();

    fireEvent.click(screen.getByRole('button', { name: /Investigation Trace/ }));
    await settle();
    expect(queries).toContain('GET /api/agents/runs/run-x/thinking?limit=201');
    expect(screen.getByText('Persisted entry')).toBeTruthy();
    expect(screen.queryByText('Live entry')).toBeNull();
  });
});
