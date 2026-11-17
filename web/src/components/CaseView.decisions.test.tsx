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
// what the view shows for them. Like THOR Lens, it decides every point of the
// source record of an event that POST /api/case-dispositions names, and all
// of a request or none of it.

interface Verdict {
  disposition: string;
  reason?: string;
  note?: string;
}

// A request of POST /api/case-dispositions.
interface Batch {
  scope?: string;
  decisions: Array<Verdict & { event_ids: string[] }>;
}

// The body of a request that decides eventIds.
const batch = (verdict: Verdict, eventIds: string[], scope?: 'event'): Batch => ({
  ...(scope ? { scope } : {}),
  decisions: [{ ...verdict, event_ids: eventIds }],
});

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
// The lane of each event; a decision moves it, and DELETE returns it home.
let lanes: Map<string, CaseLane>;
let home: Map<string, CaseLane>;
// The analyst's current decision of each event.
let verdicts: Map<string, Verdict>;
let decisions: Batch[];
// Event IDs whose decision the server refuses.
let refused: Set<string>;

const recordKey = (event: CaseEvent) => [
  event.hostname ?? '',
  event.source_file ?? '',
  event.source_line ?? '',
  event.object_id,
].join('\u0000');

function serve(input: RequestInfo | URL, init: RequestInit = {}) {
  const url = new URL(String(input), window.location.origin);
  const method = (init.method ?? 'GET').toUpperCase();
  const json = (body: unknown, status = 200) => Promise.resolve(new Response(JSON.stringify(body), {
    status,
    statusText: status === 200 ? 'OK' : 'Internal Server Error',
    headers: { 'Content-Type': 'application/json' },
  }));
  if (method === 'POST' && url.pathname === '/api/case-dispositions') {
    const request = JSON.parse(String(init.body)) as Batch;
    decisions.push(request);
    const covered = request.decisions.map(({ event_ids: eventIds, ...verdict }) => ({
      verdict,
      named: eventIds.map((eventId) => {
        const event = events.find((candidate) => candidate.event_id === eventId)!;
        const points = request.scope === 'event'
          ? [event]
          : events.filter((candidate) => recordKey(candidate) === recordKey(event));
        return { eventId, points };
      }),
    }));
    const refusedPoint = covered.some(({ named }) => named.some(({ points }) => (
      points.some((point) => refused.has(point.event_id)))));
    if (refusedPoint) return json({ error: 'database is locked' }, 500);
    const results = covered.flatMap(({ verdict, named }) => named.map(({ eventId, points }) => ({
      event_id: eventId,
      points: points.map(({ event_id: pointId }) => {
        const previous = verdicts.get(pointId);
        if (verdict.disposition === 'active') {
          // The server then answers the withdrawn decision as active.
          verdicts.set(pointId, { disposition: 'active' });
          lanes.set(pointId, home.get(pointId) ?? 'actionable');
        } else {
          verdicts.set(pointId, verdict);
          lanes.set(pointId, verdict.disposition === 'confirmed' ? 'actionable' : 'dismissed');
        }
        return { event_id: pointId, previous: previous ? { event_id: pointId, ...previous } : null, changed: true };
      }),
    })));
    return json({ results, changed: results.reduce((sum, result) => sum + result.points.length, 0) });
  }
  if (url.pathname !== '/api/case-events') return json({ error: 'not found' }, 404);
  const lane = url.searchParams.get('lane') as CaseLane;
  const inLane = events
    .filter((event) => lanes.get(event.event_id) === lane)
    .map((event) => {
      const verdict = verdicts.get(event.event_id)
        ?? (lane === 'dismissed' ? { disposition: 'dismissed', reason: 'false_positive' } : undefined);
      return {
        ...event,
        case_lane: lane,
        ...(verdict ? { case_disposition: { event_id: event.event_id, ...verdict } } : {}),
      };
    });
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
  home = new Map();
  verdicts = new Map();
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

// The lane an event has without a decision.
function seedLane(eventId: string, lane: CaseLane) {
  home.set(eventId, lane);
  lanes.set(eventId, lane);
}

async function openVerdictMenu(title: string) {
  fireEvent.click(screen.getByRole('button', { name: new RegExp(`^Verdict on ${title}`) }));
  return screen.findByRole('menu');
}

const DISMISSAL_REASONS = [
  'Not relevant',
  'Incorrect AI interpretation',
  'False positive',
  'Benign / expected',
  'Duplicate',
  'Out of scope',
  'Other',
];

// Every layout offers the same decisions.
const LAYOUTS = ['list', 'cards'] as const;

// A loaded runner takes longer than Vitest's 5 s default for these renders.
describe.each(LAYOUTS)('CaseView decisions in the %s layout', { timeout: 15_000 }, (layout) => {
  beforeEach(() => {
    window.localStorage.setItem('thor-lens:case-view-layout:v1', JSON.stringify(layout));
  });

  it('offers the confirmations and every dismissal reason and saves the chosen one with an inline Undo', async () => {
    await renderCaseView();
    const menu = await openVerdictMenu('Item 2');
    expect(within(menu).getByText('Confirm as…')).toBeTruthy();
    expect(within(menu).getByText('Dismiss as…')).toBeTruthy();
    const items = within(menu).getAllByRole('menuitem');
    expect(items.map((item) => item.querySelector('.mantine-Menu-itemLabel')!.textContent)).toEqual([
      'Malicious',
      'Suspicious',
      ...DISMISSAL_REASONS,
    ]);
    // Each choice shows the number key that makes it.
    expect(items.map((item) => item.querySelector('kbd')!.textContent))
      .toEqual(['1', '2', '3', '4', '5', '6', '7', '8', '9']);

    fireEvent.click(within(menu).getByRole('menuitem', { name: 'Dismiss as False positive' }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 1', 'Item 3']));
    expect(decisions).toEqual([batch({ disposition: 'dismissed', reason: 'false_positive' }, [events[1].event_id])]);
    await expectLane('Dismissed (1)');
    await expectLane('Actionable (2)');

    const removed = screen.getByRole('alert', { name: 'Dismissed' });
    expect(within(removed).getByText('Item 2')).toBeTruthy();
    fireEvent.click(within(removed).getByRole('button', { name: 'Undo' }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 1', 'Item 2', 'Item 3']));
    expect(decisions.slice(1)).toEqual([batch({ disposition: 'active' }, [events[1].event_id], 'event')]);
    expect(screen.queryByRole('alert', { name: 'Dismissed' })).toBeNull();
    await expectLane('Dismissed (0)');
  });

  it('asks for a note for Other and saves it with the note', async () => {
    await renderCaseView();
    fireEvent.click(within(await openVerdictMenu('Item 1')).getByRole('menuitem', { name: 'Dismiss as Other' }));
    const dialog = await screen.findByRole('dialog', { name: 'Dismiss as Other' });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Dismiss as Other' })).toBeNull());
    expect(decisions).toEqual([]);

    fireEvent.click(within(await openVerdictMenu('Item 1')).getByRole('menuitem', { name: 'Dismiss as Other' }));
    const note = await screen.findByLabelText('Analyst note');
    fireEvent.change(note, { target: { value: 'Seen on every host' } });
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Dismiss as Other' }))
      .getByRole('button', { name: 'Dismiss' }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 2', 'Item 3']));
    expect(decisions).toEqual([
      batch({ disposition: 'dismissed', reason: 'other', note: 'Seen on every host' }, [events[0].event_id]),
    ]);
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Dismiss as Other' })).toBeNull());
  });

  it('keeps the item and reports a decision the server refuses', async () => {
    refused.add(events[2].event_id);
    await renderCaseView();
    fireEvent.click(within(await openVerdictMenu('Item 3')).getByRole('menuitem', { name: 'Dismiss as Duplicate' }));
    await screen.findByText('Case decision could not be saved');
    expect(screen.getByText('API error: 500 Internal Server Error: database is locked')).toBeTruthy();
    expect(shownItems()).toEqual(['Item 1', 'Item 2', 'Item 3']);
    expect(screen.queryByRole('alert', { name: 'Dismissed' })).toBeNull();
  });

  it('restores a dismissed item from the Dismissed lane', async () => {
    lanes.set(events[0].event_id, 'dismissed');
    lanes.set(events[2].event_id, 'dismissed');
    await renderCaseView('Item 2');
    fireEvent.click(screen.getByRole('radio', { name: /^Dismissed/ }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 1', 'Item 3']));
    expect(screen.getAllByText('Dismissed · False positive')).toHaveLength(2);
    expect(screen.queryByRole('button', { name: /^Verdict on Item 1/ })).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Restore Item 3 to case' }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 1']));
    expect(decisions).toEqual([batch({ disposition: 'active' }, [events[2].event_id])]);
    await expectLane('Actionable (2)');
  });
});

describe.each(LAYOUTS)('CaseView verdicts in the %s layout', { timeout: 15_000 }, (layout) => {
  beforeEach(() => {
    window.localStorage.setItem('thor-lens:case-view-layout:v1', JSON.stringify(layout));
  });

  it('confirms a Needs review item, which moves to Actionable, and Undo returns it', async () => {
    seedLane(events[1].event_id, 'needs_review');
    await renderCaseView();
    fireEvent.click(screen.getByRole('radio', { name: /^Needs review/ }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 2']));

    fireEvent.click(within(await openVerdictMenu('Item 2')).getByRole('menuitem', { name: 'Confirm as malicious' }));
    await screen.findByText('Nothing needs review');
    expect(decisions).toEqual([batch({ disposition: 'confirmed', reason: 'malicious' }, [events[1].event_id])]);
    await expectLane('Actionable (3)');

    const confirmed = screen.getByRole('alert', { name: 'Confirmed malicious' });
    expect(within(confirmed).getByText('Item 2')).toBeTruthy();
    fireEvent.click(within(confirmed).getByRole('button', { name: 'Undo' }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 2']));
    expect(decisions.slice(1)).toEqual([batch({ disposition: 'active' }, [events[1].event_id], 'event')]);
    await expectLane('Actionable (2)');
  });

  it('shows a confirmation on the item and withdraws it', async () => {
    verdicts.set(events[0].event_id, { disposition: 'confirmed', reason: 'suspicious', note: 'Beacon' });
    await renderCaseView();
    const item = itemOf('Item 1');
    expect(within(item).getByText('Confirmed suspicious')).toBeTruthy();
    expect(within(item).getByRole('button', { name: 'Verdict on Item 1: Confirmed suspicious' })).toBeTruthy();

    const menu = await openVerdictMenu('Item 1');
    expect(within(menu).getByRole('menuitem', { name: 'Confirm as suspicious' }).getAttribute('aria-current')).toBe('true');
    fireEvent.click(within(menu).getByRole('menuitem', { name: 'Withdraw confirmation' }));
    await waitFor(() => expect(decisions).toEqual([batch({ disposition: 'active' }, [events[0].event_id])]));
    await waitFor(() => expect(within(itemOf('Item 1')).queryByText('Confirmed suspicious')).toBeNull());
  });

  it('returns a dismissed confirmation to the confirmation on Undo', async () => {
    verdicts.set(events[0].event_id, { disposition: 'confirmed', reason: 'malicious' });
    await renderCaseView();
    fireEvent.click(within(await openVerdictMenu('Item 1')).getByRole('menuitem', { name: 'Dismiss as Duplicate' }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 2', 'Item 3']));

    fireEvent.click(within(screen.getByRole('alert', { name: 'Dismissed' })).getByRole('button', { name: 'Undo' }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 1', 'Item 2', 'Item 3']));
    expect(decisions.slice(1)).toEqual([
      batch({ disposition: 'confirmed', reason: 'malicious' }, [events[0].event_id], 'event'),
    ]);
  });
});

// The comments the store writes for an item's decisions are its audit trail,
// not an analyst's notes: like the lanes, the Case view does not mark the item
// Analyst for them.
describe.each(LAYOUTS)('CaseView decision comments in the %s layout', { timeout: 15_000 }, (layout) => {
  beforeEach(() => {
    window.localStorage.setItem('thor-lens:case-view-layout:v1', JSON.stringify(layout));
  });

  it('marks an item Analyst for an analyst note, not for the comments of its decisions', async () => {
    let nextId = 1;
    const human = (eventId: string, text: string) => ({
      id: nextId++,
      event_id: eventId,
      comment: text,
      category: 'human' as const,
      created_at: '2024-03-05T09:00:00Z',
    });
    const [decided, lookAlike, noted] = [1, 2, 3].map((index) => index.toString(16).padStart(16, '0'));
    events = [
      caseEvent(1, {
        tags: [],
        comments: [
          human(decided, 'Human decision: Confirmed as suspicious for this case.'),
          human(decided, 'Human decision: Withdrew the confirmation for this case.'),
        ],
      }),
      // The same words on an event that never had a decision are a note.
      caseEvent(2, { tags: [], comments: [human(lookAlike, 'Human decision: escalate to IR.')] }),
      caseEvent(3, { tags: [], comments: [human(noted, 'Check the parent process.')] }),
    ];
    lanes = new Map(events.map((event) => [event.event_id, 'actionable']));
    verdicts.set(decided, { disposition: 'active' });
    await renderCaseView();

    if (layout === 'list') {
      const verdictsOf = (title: string) => [...itemOf(title).querySelectorAll('.case-event-row-verdict')]
        .map((verdict) => verdict.textContent);
      expect(verdictsOf('Item 1')).toEqual([]);
      expect(verdictsOf('Item 2')).toEqual(['Analyst']);
      expect(verdictsOf('Item 3')).toEqual(['Analyst']);
    } else {
      const notesOf = (title: string) => [...itemOf(title).querySelectorAll('.case-event-comment-text')]
        .map((comment) => comment.textContent);
      // The decisions stay as the item's audit trail, in their own lines.
      expect(notesOf('Item 1')).toEqual([]);
      expect([...itemOf('Item 1').querySelectorAll('.case-event-decision-comment')]
        .map((comment) => comment.textContent)).toEqual([
        'Human decision: Confirmed as suspicious for this case.',
        'Human decision: Withdrew the confirmation for this case.',
      ]);
      expect(notesOf('Item 2')).toEqual(['Human decision: escalate to IR.']);
      expect(notesOf('Item 3')).toEqual(['Check the parent process.']);
    }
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

  it('dismisses every point with one decision and restores them with one Undo', async () => {
    const points = seedOneRecord();
    await renderCaseView('System.evtx');
    fireEvent.click(within(await openVerdictMenu('System.evtx')).getByRole('menuitem', { name: 'Dismiss as Duplicate' }));
    await waitFor(() => expect(shownItems()).toEqual(['Item 2']));
    expect(decisions).toEqual([batch({ disposition: 'dismissed', reason: 'duplicate' }, points)]);
    await expectLane('Dismissed (3)');
    expect(screen.getByText('1 timeline point')).toBeTruthy();

    const removed = screen.getByRole('alert', { name: 'Dismissed' });
    expect(within(removed).getByText('System.evtx · 3 points')).toBeTruthy();
    fireEvent.click(within(removed).getByRole('button', { name: 'Undo' }));
    await waitFor(() => expect(shownItems()).toEqual(['System.evtx', 'Item 2']));
    expect(decisions.slice(1)).toEqual([batch({ disposition: 'active' }, points, 'event')]);
    await expectLane('Dismissed (0)');
    expect(screen.queryByRole('alert', { name: 'Dismissed' })).toBeNull();
  });

  // The server decides all of a request or none of it.
  it('keeps every point when the server refuses the decision', async () => {
    const [, modified] = seedOneRecord();
    refused.add(modified);
    await renderCaseView('System.evtx');
    fireEvent.click(within(await openVerdictMenu('System.evtx')).getByRole('menuitem', { name: 'Dismiss as Duplicate' }));
    await screen.findByText('Case decision could not be saved');
    expect(screen.getByText('API error: 500 Internal Server Error: database is locked')).toBeTruthy();
    expect(shownItems()).toEqual(['System.evtx', 'Item 2']);
    expect(within(itemOf('System.evtx')).getByText('3 points')).toBeTruthy();
    expect(screen.queryByRole('alert', { name: 'Dismissed' })).toBeNull();
    // The controls of the item work again.
    expect(screen.getByRole<HTMLButtonElement>('button', { name: /^Verdict on System.evtx/ }).disabled).toBe(false);
  });

  it('confirms every point with one decision and returns them with one Undo', async () => {
    const points = seedOneRecord();
    for (const eventId of points) seedLane(eventId, 'needs_review');
    await renderCaseView('Item 2');
    fireEvent.click(screen.getByRole('radio', { name: /^Needs review/ }));
    await waitFor(() => expect(shownItems()).toEqual(['System.evtx']));

    fireEvent.click(within(await openVerdictMenu('System.evtx')).getByRole('menuitem', { name: 'Confirm as suspicious' }));
    await screen.findByText('Nothing needs review');
    expect(decisions).toEqual([batch({ disposition: 'confirmed', reason: 'suspicious' }, points)]);
    await expectLane('Actionable (4)');

    const confirmed = screen.getByRole('alert', { name: 'Confirmed suspicious' });
    expect(within(confirmed).getByText('System.evtx · 3 points')).toBeTruthy();
    fireEvent.click(within(confirmed).getByRole('button', { name: 'Undo' }));
    await waitFor(() => expect(shownItems()).toEqual(['System.evtx']));
    expect(decisions.slice(1)).toEqual([batch({ disposition: 'active' }, points, 'event')]);
    await expectLane('Needs review (3)');
  });

  it('restores every point of a dismissed record at once', async () => {
    const points = seedOneRecord();
    for (const eventId of points) lanes.set(eventId, 'dismissed');
    await renderCaseView('Item 2');
    fireEvent.click(screen.getByRole('radio', { name: /^Dismissed/ }));
    await waitFor(() => expect(shownItems()).toEqual(['System.evtx']));
    fireEvent.click(screen.getByRole('button', { name: 'Restore System.evtx to case' }));
    await screen.findByText('No dismissed findings');
    expect(decisions).toEqual([batch({ disposition: 'active' }, points)]);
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
