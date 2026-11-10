// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { CaseEvent, CaseLane } from '../api/types';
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
});

// The tests drive the real API client against a fake server that keeps the
// lane of every case event, so they pin the decisions the controls send and
// what the view shows for them.

interface Decision {
  method: string;
  eventId: string;
  body?: unknown;
}

function caseEvent(index: number, overrides: Partial<CaseEvent> = {}): CaseEvent {
  const eventId = index.toString(16).padStart(16, '0');
  return {
    event_id: eventId,
    object_id: `object-${eventId}`,
    ts: `2024-03-01T12:${String(59 - index).padStart(2, '0')}:00Z`,
    ts_precision: 'second',
    object_type: 'file',
    time_kind: 'MODIFIED',
    title: `Item ${index}`,
    entity: `C:\\Temp\\${index}.exe`,
    score: 60,
    tags: ['triage'],
    ...overrides,
  };
}

let events: CaseEvent[];
let lanes: Map<string, CaseLane>;
let decisions: Decision[];
// Event IDs whose decision the server refuses.
let refused: Set<string>;

function serve(input: RequestInfo | URL, init: RequestInit = {}) {
  const url = new URL(String(input), window.location.origin);
  const method = (init.method ?? 'GET').toUpperCase();
  const json = (body: unknown, status = 200) => Promise.resolve(new Response(JSON.stringify(body), {
    status,
    statusText: status === 200 ? 'OK' : 'Internal Server Error',
    headers: { 'Content-Type': 'application/json' },
  }));
  const decision = url.pathname.match(/^\/api\/event\/([^/]+)\/case-disposition$/);
  if (decision) {
    const eventId = decodeURIComponent(decision[1]);
    decisions.push({
      method,
      eventId,
      ...(init.body ? { body: JSON.parse(String(init.body)) } : {}),
    });
    if (refused.has(eventId)) return json({ error: 'database is locked' }, 500);
    lanes.set(eventId, method === 'PUT' ? 'dismissed' : 'actionable');
    return json({});
  }
  if (url.pathname !== '/api/case-events') return json({ error: 'not found' }, 404);
  const lane = url.searchParams.get('lane') as CaseLane;
  const inLane = events
    .filter((event) => lanes.get(event.event_id) === lane)
    .map((event) => ({
      ...event,
      case_lane: lane,
      ...(lane === 'dismissed'
        ? { case_disposition: { event_id: event.event_id, disposition: 'dismissed', reason: 'false_positive' } }
        : {}),
    }));
  const count = (wanted: CaseLane) => events.filter((event) => lanes.get(event.event_id) === wanted).length;
  return json({
    events: inLane,
    total: inLane.length,
    has_more: false,
    offset: 0,
    lane_totals: {
      actionable: count('actionable'),
      needs_review: count('needs_review'),
      ai_cleared: count('ai_cleared'),
      dismissed: count('dismissed'),
    },
  });
}

beforeEach(() => {
  window.localStorage.clear();
  events = [caseEvent(1), caseEvent(2), caseEvent(3)];
  lanes = new Map(events.map((event) => [event.event_id, 'actionable']));
  decisions = [];
  refused = new Set();
  vi.stubGlobal('fetch', vi.fn(serve));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

async function renderCaseView(firstTitle = 'Item 1') {
  render(
    <MantineProvider theme={theme} env="test">
      <CaseView selectedEventId={null} refreshVersion={0} onSelectEvent={() => {}} />
    </MantineProvider>,
  );
  await screen.findByRole('button', { name: `Open case event ${firstTitle}` });
}

// The titles of the case items the view shows, in order.
const shownItems = () => screen.queryAllByRole('button', { name: /^Open case event / })
  .map((element) => element.getAttribute('aria-label')!.slice('Open case event '.length));

// Waits for a lane control to show the count.
const expectLane = (name: string) => waitFor(() => expect(screen.getByRole('radio', { name })).toBeTruthy());

async function openRemoveMenu(title: string) {
  fireEvent.click(screen.getByRole('button', { name: `Remove ${title} from case` }));
  return screen.findByRole('menu');
}

// Every layout offers the same decisions.
const LAYOUTS = ['list', 'cards'] as const;

// A loaded runner takes longer than Vitest's 5 s default for these renders.
describe.each(LAYOUTS)('CaseView decisions in the %s layout', { timeout: 15_000 }, (layout) => {
  beforeEach(() => {
    window.localStorage.setItem('thor-lens:case-view-layout:v1', JSON.stringify(layout));
  });

  it('offers every removal reason and saves the chosen one with an inline Undo', async () => {
    await renderCaseView();
    const menu = await openRemoveMenu('Item 2');
    expect(within(menu).getByText('Remove from case as…')).toBeTruthy();
    expect(within(menu).getAllByRole('menuitem').map((item) => item.textContent)).toEqual([
      'Not relevant',
      'Incorrect AI interpretation',
      'False positive',
      'Benign / expected',
      'Duplicate',
      'Out of scope',
      'Other',
    ]);

    fireEvent.click(within(menu).getByRole('menuitem', { name: 'False positive' }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 1', 'Item 3']));
    expect(decisions).toEqual([{
      method: 'PUT',
      eventId: events[1].event_id,
      body: { disposition: 'dismissed', reason: 'false_positive' },
    }]);
    await expectLane('Dismissed (1)');
    await expectLane('Actionable (2)');

    const removed = screen.getByRole('alert', { name: 'Removed from case' });
    expect(within(removed).getByText('Item 2')).toBeTruthy();
    fireEvent.click(within(removed).getByRole('button', { name: 'Undo' }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 1', 'Item 2', 'Item 3']));
    expect(decisions.slice(1)).toEqual([{ method: 'DELETE', eventId: events[1].event_id }]);
    expect(screen.queryByRole('alert', { name: 'Removed from case' })).toBeNull();
    await expectLane('Dismissed (0)');
  });

  it('asks for a note for Other and saves it with the note', async () => {
    await renderCaseView();
    fireEvent.click(within(await openRemoveMenu('Item 1')).getByRole('menuitem', { name: 'Other' }));
    const dialog = await screen.findByRole('dialog', { name: 'Remove from case' });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Remove from case' })).toBeNull());
    expect(decisions).toEqual([]);

    fireEvent.click(within(await openRemoveMenu('Item 1')).getByRole('menuitem', { name: 'Other' }));
    const note = await screen.findByLabelText('Analyst note');
    fireEvent.change(note, { target: { value: 'Seen on every host' } });
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Remove from case' }))
      .getByRole('button', { name: 'Remove from case' }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 2', 'Item 3']));
    expect(decisions).toEqual([{
      method: 'PUT',
      eventId: events[0].event_id,
      body: { disposition: 'dismissed', reason: 'other', note: 'Seen on every host' },
    }]);
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Remove from case' })).toBeNull());
  });

  it('keeps the item and reports a decision the server refuses', async () => {
    refused.add(events[2].event_id);
    await renderCaseView();
    fireEvent.click(within(await openRemoveMenu('Item 3')).getByRole('menuitem', { name: 'Duplicate' }));
    await screen.findByText('Case decision could not be saved');
    expect(screen.getByText('API error: 500 Internal Server Error: database is locked')).toBeTruthy();
    expect(shownItems()).toEqual(['Item 1', 'Item 2', 'Item 3']);
    expect(screen.queryByRole('alert', { name: 'Removed from case' })).toBeNull();
  });

  it('restores a dismissed item from the Dismissed lane', async () => {
    lanes.set(events[0].event_id, 'dismissed');
    lanes.set(events[2].event_id, 'dismissed');
    await renderCaseView('Item 2');
    fireEvent.click(screen.getByRole('radio', { name: /^Dismissed/ }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 1', 'Item 3']));
    expect(screen.getAllByText('Removed from case · False positive')).toHaveLength(2);
    expect(screen.queryByRole('button', { name: 'Remove Item 1 from case' })).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Restore Item 3 to case' }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 1']));
    expect(decisions).toEqual([{ method: 'DELETE', eventId: events[2].event_id }]);
    await expectLane('Actionable (2)');
  });
});

// Three timeline points of one source record (the ACCESSED, MODIFIED and
// CREATED times of one file) around a point of another record.
function seedOneRecord() {
  const record: Partial<CaseEvent> = {
    object_id: 'File:C:\\Windows\\System32\\winevt\\Logs\\System.evtx',
    source_file: 'audit.jsonl.gz',
    source_line: 7,
    title: 'System.evtx',
    entity: 'C:\\Windows\\System32\\winevt\\Logs\\System.evtx',
    score: 79,
  };
  events = [
    caseEvent(1, { ...record, time_kind: 'ACCESSED' }),
    caseEvent(2),
    caseEvent(3, { ...record, time_kind: 'MODIFIED' }),
    caseEvent(4, { ...record, time_kind: 'CREATED' }),
  ];
  lanes = new Map(events.map((event) => [event.event_id, 'actionable']));
  return [events[0], events[2], events[3]].map((event) => event.event_id);
}

const itemOf = (title: string) => screen
  .getByRole('button', { name: `Open case event ${title}` })
  .closest<HTMLElement>('.case-item')!;

describe.each(LAYOUTS)('CaseView source records in the %s layout', { timeout: 15_000 }, (layout) => {
  beforeEach(() => {
    window.localStorage.setItem('thor-lens:case-view-layout:v1', JSON.stringify(layout));
  });

  it('shows the timeline points of one source record as one item', async () => {
    seedOneRecord();
    await renderCaseView('System.evtx');
    expect(shownItems()).toEqual(['System.evtx', 'Item 2']);
    expect(within(itemOf('System.evtx')).getByText('3 points')).toBeTruthy();
    expect(within(itemOf('Item 2')).queryByText(/points$/)).toBeNull();
    // The lanes count timeline points.
    expect(screen.getByText('4 timeline points')).toBeTruthy();
    await expectLane('Actionable (4)');
  });

  it('removes every point with one decision and restores them with one Undo', async () => {
    const points = seedOneRecord();
    await renderCaseView('System.evtx');
    fireEvent.click(within(await openRemoveMenu('System.evtx')).getByRole('menuitem', { name: 'Duplicate' }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 2']));
    expect(decisions).toEqual(points.map((eventId) => ({
      method: 'PUT',
      eventId,
      body: { disposition: 'dismissed', reason: 'duplicate' },
    })));
    await expectLane('Dismissed (3)');
    expect(screen.getByText('1 timeline point')).toBeTruthy();

    const removed = screen.getByRole('alert', { name: 'Removed from case' });
    expect(within(removed).getByText('System.evtx · 3 points')).toBeTruthy();
    fireEvent.click(within(removed).getByRole('button', { name: 'Undo' }));
    await waitFor(() => expect(shownItems()).toEqual(['System.evtx', 'Item 2']));
    expect(decisions.slice(3)).toEqual(points.map((eventId) => ({ method: 'DELETE', eventId })));
    await expectLane('Dismissed (0)');
    expect(screen.queryByRole('alert', { name: 'Removed from case' })).toBeNull();
  });

  it('keeps the points the server refuses and undoes the others', async () => {
    const [accessed, modified, created] = seedOneRecord();
    refused.add(modified);
    await renderCaseView('System.evtx');
    fireEvent.click(within(await openRemoveMenu('System.evtx')).getByRole('menuitem', { name: 'Duplicate' }));
    await screen.findByText('Case decision could not be saved');
    expect(screen.getByText(
      '1 of 3 timeline points could not be removed: API error: 500 Internal Server Error: database is locked',
    )).toBeTruthy();
    expect(decisions.map((decision) => decision.eventId)).toEqual([accessed, modified, created]);
    // The refused point stays, as an item of its own at its own time.
    await waitFor(() => expect(shownItems()).toEqual(['Item 2', 'System.evtx']));
    expect(within(itemOf('System.evtx')).queryByText(/points$/)).toBeNull();

    const removed = screen.getByRole('alert', { name: 'Removed from case' });
    expect(within(removed).getByText('System.evtx · 2 points')).toBeTruthy();
    fireEvent.click(within(removed).getByRole('button', { name: 'Undo' }));
    await waitFor(() => expect(decisions.slice(3)).toEqual([
      { method: 'DELETE', eventId: accessed },
      { method: 'DELETE', eventId: created },
    ]));
    await waitFor(() => expect(within(itemOf('System.evtx')).getByText('3 points')).toBeTruthy());
  });

  it('restores every point of a dismissed record at once', async () => {
    const points = seedOneRecord();
    for (const eventId of points) lanes.set(eventId, 'dismissed');
    await renderCaseView('Item 2');
    fireEvent.click(screen.getByRole('radio', { name: /^Dismissed/ }));
    await waitFor(() => expect(shownItems()).toEqual(['System.evtx']));
    fireEvent.click(screen.getByRole('button', { name: 'Restore System.evtx to case' }));
    await screen.findByText('No dismissed findings');
    expect(decisions).toEqual(points.map((eventId) => ({ method: 'DELETE', eventId })));
    await expectLane('Actionable (4)');
  });
});

describe('CaseView source record cards', { timeout: 15_000 }, () => {
  beforeEach(() => {
    window.localStorage.setItem('thor-lens:case-view-layout:v1', JSON.stringify('cards'));
  });

  // A decision on a group leaves the same comment on every point.
  it('shows a comment that several points carry once', async () => {
    seedOneRecord();
    let nextId = 1;
    const note = (index: number, comment: string) => ({
      id: nextId++,
      event_id: events[index].event_id,
      comment,
      category: 'human' as const,
      created_at: '2024-03-05T09:00:00Z',
    });
    const restored = 'Human decision: Restored to this case.';
    events[0].comments = [note(0, restored), note(0, restored)];
    events[2].comments = [note(2, restored), note(2, 'Only on MODIFIED')];
    events[3].comments = [note(3, restored)];
    await renderCaseView('System.evtx');
    const comments = [...itemOf('System.evtx').querySelectorAll('.case-event-comment-text')]
      .map((comment) => comment.textContent);
    // A text one point repeats stays repeated.
    expect(comments).toEqual([restored, restored, 'Only on MODIFIED']);
  });
});
