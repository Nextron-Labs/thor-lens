// @vitest-environment jsdom
import { useState } from 'react';
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { CaseEvent, CaseLane, EventSummary } from '../api/types';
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
  Element.prototype.scrollTo = () => {};
  Element.prototype.scrollIntoView = () => {};
});

// The tests drive the real API client against a fake server. Like THOR Lens,
// it decides every point of a source record when POST /api/case-dispositions
// names one of them; PUT and DELETE decide the one point they name, as the
// server before per-record decisions did.

interface SentRequest {
  method: string;
  path: string;
  params: Record<string, string>;
  body?: unknown;
}

function caseEvent(index: number, overrides: Partial<CaseEvent> = {}): CaseEvent {
  const eventId = index.toString(16).padStart(16, '0');
  return {
    event_id: eventId,
    object_id: `object-${eventId}`,
    source_file: 'audit.jsonl',
    source_line: index,
    ts: new Date(Date.UTC(2024, 2, 1, 12, 0, 0) - index * 60_000).toISOString(),
    ts_precision: 'second',
    object_type: 'file',
    time_kind: 'MODIFIED',
    title: `Item ${index}`,
    entity: `C:\\Temp\\${index}.exe`,
    score: Math.min(100, 40 + index * 10),
    tags: ['triage'],
    ...overrides,
  };
}

let events: CaseEvent[];
let lanes: Map<string, CaseLane>;
let verdicts: Map<string, { disposition: string; reason?: string; note?: string }>;
let requests: SentRequest[];
// Decision requests wait here while held.
let holdDecisions: boolean;
let heldDecisions: Array<() => void>;

const recordKey = (event: CaseEvent) => `${event.source_file}\u0000${event.source_line}\u0000${event.object_id}`;

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    statusText: status === 200 ? 'OK' : 'Error',
    headers: { 'Content-Type': 'application/json' },
  });
}

function decide(eventId: string, decision: { disposition: string; reason?: string; note?: string }) {
  const previous = verdicts.get(eventId);
  if (decision.disposition === 'active') {
    verdicts.set(eventId, { disposition: 'active' });
    lanes.set(eventId, 'actionable');
  } else {
    verdicts.set(eventId, decision);
    lanes.set(eventId, decision.disposition === 'confirmed' ? 'actionable' : 'dismissed');
  }
  return { event_id: eventId, previous: previous ? { event_id: eventId, ...previous } : null, changed: true };
}

function answerDecision(url: URL, method: string, body: unknown): Response {
  if (url.pathname === '/api/case-dispositions') {
    const { decisions, scope } = body as {
      scope?: string;
      decisions: Array<{ disposition: string; reason?: string; note?: string; event_ids: string[] }>;
    };
    const results = decisions.flatMap(({ event_ids: eventIds, ...decision }) => eventIds.map((eventId) => {
      const named = events.find((event) => event.event_id === eventId)!;
      const points = scope === 'event'
        ? [named]
        : events.filter((event) => recordKey(event) === recordKey(named));
      return { event_id: eventId, points: points.map((point) => decide(point.event_id, decision)) };
    }));
    return json({ results, changed: results.reduce((sum, result) => sum + result.points.length, 0) });
  }
  const eventId = decodeURIComponent(url.pathname.split('/')[3]);
  decide(eventId, method === 'PUT' ? body as { disposition: string } : { disposition: 'active' });
  return json({});
}

function answerCaseEvents(url: URL): Response {
  const params = url.searchParams;
  const lane = params.get('lane') as CaseLane;
  const query = (params.get('q') || '').toLowerCase();
  const minScore = Number(params.get('min_score') || 0);
  const descending = params.get('sort_direction') !== 'asc';
  const byScore = params.get('sort_by') === 'score';
  const inLane = events
    .filter((event) => lanes.get(event.event_id) === lane)
    .filter((event) => !query || event.title.toLowerCase().includes(query))
    .filter((event) => event.score >= minScore)
    .sort((left, right) => {
      const order = byScore ? left.score - right.score : left.ts.localeCompare(right.ts);
      return (descending ? -order : order) || left.event_id.localeCompare(right.event_id);
    })
    .map((event) => {
      const verdict = verdicts.get(event.event_id);
      return {
        ...event,
        case_lane: lane,
        ...(verdict ? { case_disposition: { event_id: event.event_id, ...verdict } } : {}),
      };
    });
  const offset = Number(params.get('offset') || 0);
  const limit = Number(params.get('limit') || 50);
  const count = (wanted: CaseLane) => events.filter((event) => lanes.get(event.event_id) === wanted).length;
  return json({
    events: inLane.slice(offset, offset + limit),
    total: inLane.length,
    has_more: offset + limit < inLane.length,
    offset,
    lane_totals: {
      actionable: count('actionable'),
      needs_review: count('needs_review'),
      ai_cleared: count('ai_cleared'),
      dismissed: count('dismissed'),
    },
  });
}

async function serve(input: RequestInfo | URL, init: RequestInit = {}): Promise<Response> {
  const url = new URL(String(input), window.location.origin);
  const method = (init.method ?? 'GET').toUpperCase();
  const body = init.body ? JSON.parse(String(init.body)) : undefined;
  requests.push({ method, path: url.pathname, params: Object.fromEntries(url.searchParams), ...(body ? { body } : {}) });
  if (url.pathname === '/api/case-events') return answerCaseEvents(url);
  if (url.pathname === '/api/case-dispositions' || url.pathname.endsWith('/case-disposition')) {
    if (holdDecisions) await new Promise<void>((release) => heldDecisions.push(release));
    return answerDecision(url, method, body);
  }
  return json({ error: 'not found' }, 404);
}

beforeEach(() => {
  window.localStorage.clear();
  events = [1, 2, 3, 4].map((index) => caseEvent(index));
  lanes = new Map(events.map((event) => [event.event_id, 'actionable']));
  verdicts = new Map();
  requests = [];
  holdDecisions = false;
  heldDecisions = [];
  vi.stubGlobal('fetch', vi.fn(serve));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

// The Case view with the selection App keeps for it.
function Harness({ onOpenContextMenu }: { onOpenContextMenu?: (event: CaseEvent) => void }) {
  const [selected, setSelected] = useState<EventSummary | null>(null);
  return (
    <MantineProvider theme={theme} env="test">
      <CaseView
        selectedEventId={selected?.event_id ?? null}
        refreshVersion={0}
        onSelectEvent={setSelected}
        onOpenContextMenu={onOpenContextMenu ? (event) => onOpenContextMenu(event) : undefined}
      />
    </MantineProvider>
  );
}

async function renderCaseView(firstTitle = 'Item 1', props: Parameters<typeof Harness>[0] = {}) {
  render(<Harness {...props} />);
  await screen.findByRole('button', { name: `Open case event ${firstTitle}` });
}

const shownItems = () => screen.queryAllByRole('button', { name: /^Open case event / })
  .map((element) => element.getAttribute('aria-label')!.slice('Open case event '.length));
const decisionRequests = () => requests.filter((request) => request.method !== 'GET');
const lastCaseQuery = () => requests.filter((request) => request.path === '/api/case-events').slice(-1)[0].params;
const expectLane = (name: string) => waitFor(() => expect(screen.getByRole('radio', { name })).toBeTruthy());
const rowButton = (title: string) => screen.getByRole('button', { name: `Open case event ${title}` });
const checkbox = (title: string) => screen.getByRole<HTMLInputElement>('checkbox', { name: `Select ${title}` });
// The Verdict control of one item, with or without its current verdict.
const verdictOn = (title: string) => new RegExp(`^Verdict on ${title}(:|$)`);

async function chooseVerdict(buttonName: RegExp | string, verdict: string) {
  fireEvent.click(screen.getByRole('button', { name: buttonName }));
  fireEvent.click(within(await screen.findByRole('menu')).getByRole('menuitem', { name: verdict }));
}

// jsdom has no layout, so every scroll position is near the end of the list.
async function scrollToEnd() {
  for (let round = 0; round < 3; round += 1) {
    await act(async () => {
      fireEvent.scroll(document.querySelector('.mantine-ScrollArea-viewport')!);
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
  }
}

const LAYOUTS = ['list', 'cards'] as const;

describe.each(LAYOUTS)('Case triage in the %s layout', { timeout: 15_000 }, (layout) => {
  beforeEach(() => {
    window.localStorage.setItem('thor-lens:case-view-layout:v1', JSON.stringify(layout));
  });

  it('decides every point of an item on the server, also the points not loaded yet', async () => {
    // Item 1 has a second point far down the lane, on the second page.
    const later = caseEvent(1, { event_id: 'f000000000000001', time_kind: 'CREATED', ts: '2023-01-01T00:00:00Z' });
    events = [...Array.from({ length: 60 }, (_, index) => caseEvent(index + 1)), later];
    lanes = new Map(events.map((event) => [event.event_id, 'actionable']));
    await renderCaseView();
    await chooseVerdict(verdictOn('Item 1'), 'Dismiss as Duplicate');
    await waitFor(() => expect(shownItems()).not.toContain('Item 1'));
    expect(decisionRequests()).toEqual([{
      method: 'POST',
      path: '/api/case-dispositions',
      params: {},
      body: { decisions: [{ disposition: 'dismissed', reason: 'duplicate', event_ids: [events[0].event_id] }] },
    }]);
    await expectLane('Dismissed (2)');

    await scrollToEnd();
    await waitFor(() => expect(shownItems()).toContain('Item 60'));
    expect(shownItems()).not.toContain('Item 1');

    // Undo returns each point the server decided to the decision it had.
    fireEvent.click(within(screen.getByRole('alert', { name: 'Dismissed' })).getByRole('button', { name: 'Undo' }));
    await expectLane('Dismissed (0)');
    expect(decisionRequests()[1]).toEqual({
      method: 'POST',
      path: '/api/case-dispositions',
      params: {},
      body: {
        scope: 'event',
        decisions: [{ disposition: 'active', event_ids: [events[0].event_id, later.event_id] }],
      },
    });
  });

  it('dismisses the selected items with one reason, one request and one Undo', async () => {
    await renderCaseView();
    fireEvent.click(checkbox('Item 1'));
    fireEvent.click(checkbox('Item 3'), { shiftKey: true });
    expect(['Item 1', 'Item 2', 'Item 3', 'Item 4'].map((title) => checkbox(title).checked))
      .toEqual([true, true, true, false]);
    const bar = screen.getByRole('toolbar', { name: 'Selected items' });
    expect(within(bar).getByText('3 selected')).toBeTruthy();

    await chooseVerdict('Verdict on 3 selected items', 'Dismiss as False positive');
    await waitFor(() => expect(shownItems()).toEqual(['Item 4']));
    expect(decisionRequests()).toEqual([{
      method: 'POST',
      path: '/api/case-dispositions',
      params: {},
      body: {
        decisions: [{
          disposition: 'dismissed',
          reason: 'false_positive',
          event_ids: events.slice(0, 3).map((event) => event.event_id),
        }],
      },
    }]);
    await expectLane('Dismissed (3)');
    expect(screen.queryByRole('toolbar', { name: 'Selected items' })).toBeNull();

    const removed = screen.getByRole('alert', { name: 'Dismissed' });
    expect(within(removed).getByText('3 items')).toBeTruthy();
    fireEvent.click(within(removed).getByRole('button', { name: 'Undo' }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 1', 'Item 2', 'Item 3', 'Item 4']));
    expect(decisionRequests()).toHaveLength(2);
  });

  it('selects every item in the lane, also those not loaded yet', async () => {
    events = Array.from({ length: 56 }, (_, index) => caseEvent(index + 1));
    lanes = new Map(events.map((event) => [event.event_id, 'actionable']));
    await renderCaseView();
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select all items in the lane' }));
    const bar = await screen.findByRole('toolbar', { name: 'Selected items' });
    await waitFor(() => expect(within(bar).getByText('56 selected')).toBeTruthy());
    expect(checkbox('Item 56').checked).toBe(true);
    fireEvent.click(within(bar).getByRole('button', { name: 'Clear selection' }));
    expect(screen.queryByRole('toolbar', { name: 'Selected items' })).toBeNull();
    expect(checkbox('Item 1').checked).toBe(false);
  });

  it('locks only the rows of a decision that is being saved', async () => {
    holdDecisions = true;
    await renderCaseView();
    await chooseVerdict(verdictOn('Item 1'), 'Dismiss as Duplicate');
    await waitFor(() => expect(heldDecisions).toHaveLength(1));
    expect(screen.getByRole<HTMLButtonElement>('button', { name: verdictOn('Item 1') }).disabled).toBe(true);
    expect(screen.getByRole<HTMLButtonElement>('button', { name: verdictOn('Item 2') }).disabled).toBe(false);

    // A second decision goes out while the first waits.
    await chooseVerdict(verdictOn('Item 2'), 'Confirm as malicious');
    await waitFor(() => expect(heldDecisions).toHaveLength(2));
    holdDecisions = false;
    act(() => heldDecisions.forEach((release) => release()));
    await waitFor(() => expect(shownItems()).toEqual(['Item 2', 'Item 3', 'Item 4']));
  });
});

describe('Case lane search, filters and sort', { timeout: 15_000 }, () => {
  it('searches the lane, filters it by score and sorts it by score', async () => {
    await renderCaseView();
    fireEvent.change(screen.getByRole('textbox', { name: 'Search the lane' }), { target: { value: 'Item 3' } });
    await waitFor(() => expect(shownItems()).toEqual(['Item 3']));
    expect(lastCaseQuery()).toMatchObject({ lane: 'actionable', q: 'Item 3' });
    expect(screen.getByText('1 of 4 timeline points')).toBeTruthy();

    fireEvent.change(screen.getByRole('textbox', { name: 'Search the lane' }), { target: { value: '' } });
    fireEvent.change(screen.getByRole('combobox', { name: 'Minimum score' }), { target: { value: '60' } });
    await waitFor(() => expect(shownItems()).toEqual(['Item 2', 'Item 3', 'Item 4']));
    expect(lastCaseQuery()).toMatchObject({ min_score: '60' });
    expect(lastCaseQuery().q).toBeUndefined();

    fireEvent.click(screen.getByRole('radio', { name: 'Score' }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 4', 'Item 3', 'Item 2']));
    expect(lastCaseQuery()).toMatchObject({ sort_by: 'score', sort_direction: 'desc' });
  });
});

describe('Case keyboard', { timeout: 15_000 }, () => {
  it('steps through the items with j and k, selects with x and decides with a number key', async () => {
    await renderCaseView();
    fireEvent.keyDown(rowButton('Item 1'), { key: 'j' });
    await waitFor(() => expect(document.activeElement).toBe(rowButton('Item 1')));
    fireEvent.keyDown(document.activeElement!, { key: 'j' });
    await waitFor(() => expect(document.activeElement).toBe(rowButton('Item 2')));
    expect(rowButton('Item 2').getAttribute('aria-pressed')).toBe('true');
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowDown' });
    await waitFor(() => expect(document.activeElement).toBe(rowButton('Item 3')));
    fireEvent.keyDown(document.activeElement!, { key: 'k' });
    await waitFor(() => expect(document.activeElement).toBe(rowButton('Item 2')));

    fireEvent.keyDown(document.activeElement!, { key: 'x' });
    expect(checkbox('Item 2').checked).toBe(true);
    fireEvent.keyDown(document.activeElement!, { key: 'j' });
    fireEvent.keyDown(document.activeElement!, { key: 'x' });
    expect(checkbox('Item 3').checked).toBe(true);

    // 7 is the seventh verdict of the menu, Dismiss as Duplicate.
    fireEvent.keyDown(document.activeElement!, { key: '7' });
    await waitFor(() => expect(shownItems()).toEqual(['Item 1', 'Item 4']));
    expect(decisionRequests().map((request) => request.body)).toEqual([{
      decisions: [{
        disposition: 'dismissed',
        reason: 'duplicate',
        event_ids: [events[1].event_id, events[2].event_id],
      }],
    }]);

    // Without a selection, a number key decides the current item.
    fireEvent.click(rowButton('Item 4'));
    await waitFor(() => expect(rowButton('Item 4').getAttribute('aria-pressed')).toBe('true'));
    fireEvent.keyDown(rowButton('Item 4'), { key: '1' });
    await waitFor(() => expect(decisionRequests()).toHaveLength(2));
    expect(decisionRequests()[1].body).toEqual({
      decisions: [{ disposition: 'confirmed', reason: 'malicious', event_ids: [events[3].event_id] }],
    });
  });

  it('opens the event menu of the current item with Shift+F10 and the context-menu key', async () => {
    const opened = vi.fn();
    await renderCaseView('Item 1', { onOpenContextMenu: opened });
    fireEvent.keyDown(rowButton('Item 1'), { key: 'j' });
    fireEvent.keyDown(rowButton('Item 1'), { key: 'j' });
    await waitFor(() => expect(document.activeElement).toBe(rowButton('Item 2')));
    fireEvent.keyDown(document.activeElement!, { key: 'F10', shiftKey: true });
    expect(opened).toHaveBeenCalledTimes(1);
    expect(opened.mock.calls[0][0].event_id).toBe(events[1].event_id);
    fireEvent.keyDown(document.activeElement!, { key: 'ContextMenu' });
    expect(opened).toHaveBeenCalledTimes(2);
  });

  it('leaves the keys alone while the search box has the focus', async () => {
    await renderCaseView();
    const search = screen.getByRole('textbox', { name: 'Search the lane' });
    search.focus();
    fireEvent.keyDown(search, { key: 'j' });
    fireEvent.keyDown(search, { key: '7' });
    expect(document.activeElement).toBe(search);
    expect(decisionRequests()).toEqual([]);
  });
});
