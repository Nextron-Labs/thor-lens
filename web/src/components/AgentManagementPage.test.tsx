// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import type { ComponentType } from 'react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AgentRun, ScenarioInfo } from '../api/types';
import { theme } from '../theme';
import { AgentManagementPage } from './AgentManagementPage';

// The page runs against a fake server: every fetch goes to a route the test
// defines. Intervals and Date are faked, so a poll or a clock tick runs only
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

type Handler = (search: URLSearchParams) => unknown;

let routes = new Map<string, Handler>();
let requests: string[] = [];
let unrouted: string[] = [];

function route(key: string, handler: Handler) {
  routes.set(key, handler);
}

function requestsTo(key: string): number {
  return requests.filter((request) => request === key).length;
}

async function fakeFetch(input: RequestInfo | URL, init: RequestInit = {}): Promise<Response> {
  const url = new URL(String(input), window.location.href);
  const key = `${(init.method ?? 'GET').toUpperCase()} ${url.pathname}`;
  requests.push(key);
  const handler = routes.get(key);
  if (!handler) {
    unrouted.push(key);
    return new Response(JSON.stringify({ error: `no test route for ${key}` }), { status: 404 });
  }
  // A new body on every request, like the server: equal runs are equal by
  // value, never by identity.
  return new Response(JSON.stringify(handler(url.searchParams)), {
    status: 200,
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

// Serves the run list and each run's detail and live data.
function serveRuns(runs: () => AgentRun[]) {
  route('GET /api/agents/runs', () => runs());
  for (const run of runs()) {
    route(`GET /api/agents/runs/${run.run_id}`, () => runs().find((item) => item.run_id === run.run_id));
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

function renderPage() {
  render(
    <MantineProvider theme={theme} env="test">
      <AgentManagementPage onAnnotationsChanged={onAnnotationsChanged} />
    </MantineProvider>,
  );
}

// Lets pending fetches, their JSON bodies and the state updates they cause
// finish.
async function settle() {
  for (let round = 0; round < 3; round += 1) {
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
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
  cardRenders.count = 0;
  onAnnotationsChanged.mockReset();
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] });
  vi.setSystemTime(now);
  vi.stubGlobal('fetch', fakeFetch);
  pageHidden = false;
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => pageHidden });
  Object.defineProperty(document, 'visibilityState', {
    configurable: true,
    get: () => (pageHidden ? 'hidden' : 'visible'),
  });
  route('GET /api/agents/scenarios', () => ({ scenarios: [scenario], directory: 'scenarios', count: 1 }));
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

  it('keeps unsaved scenario YAML when switching tabs', async () => {
    serveRuns(() => []);
    renderPage();
    await settle();

    openTab(/Scenarios/);
    await settle();
    fireEvent.click(await screen.findByRole('button', { name: 'Edit' }));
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
