// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AIAssessment, CaseEvent, Comment } from '../api/types';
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

let nextCommentId = 1;
function comment(eventId: string, category: Comment['category'], text: string, runId?: string): Comment {
  return {
    id: nextCommentId++,
    event_id: eventId,
    comment: text,
    category,
    created_at: '2024-03-05T09:00:00Z',
    ...(runId ? { provenance: { run_id: runId, scenario_id: 'triage' } } : {}),
  };
}

function assessment(eventId: string, runId: string): AIAssessment {
  return {
    event_id: eventId,
    run_id: runId,
    scenario_id: 'triage',
    verdict: 'suspicious',
    confidence: 0.7,
    summary: `Assessment of run ${runId}`,
    assessed_at: '2024-03-05T09:00:00Z',
  };
}

function caseEvent(eventId: string, title: string, overrides: Partial<CaseEvent>): CaseEvent {
  return {
    event_id: eventId,
    object_id: `object-${eventId}`,
    ts: '2024-03-01T12:00:00Z',
    ts_precision: 'second',
    object_type: 'file',
    time_kind: 'MODIFIED',
    title,
    entity: `C:\\Temp\\${eventId}.exe`,
    score: 60,
    ...overrides,
  };
}

// Without structured assessments every visible comment is shown.
const NOTES_ONLY = caseEvent('00000000000000a1', 'Notes only', {
  comments: [
    comment('00000000000000a1', 'human', 'Human note A'),
    comment('00000000000000a1', 'agent', 'Agent note A'),
    comment('00000000000000a1', 'agent', 'Agent note from run 1', 'run-1'),
  ],
});

// With structured assessments the agent comments of an assessed run are left
// to the assessment cards, the other agent comments are earlier notes.
const ASSESSED = caseEvent('00000000000000b2', 'Assessed', {
  ai_assessments: [assessment('00000000000000b2', 'run-1')],
  comments: [
    comment('00000000000000b2', 'agent', 'Agent note from run 1', 'run-1'),
    comment('00000000000000b2', 'human', 'Human note B'),
    comment('00000000000000b2', 'agent', 'Agent note from run 2', 'run-2'),
    comment('00000000000000b2', 'agent', 'Agent note without a run'),
    // An assessment of another event does not cover a run of this one.
    comment('00000000000000b2', 'agent', 'Agent note from run 3', 'run-3'),
  ],
});
ASSESSED.ai_assessments!.push(assessment('00000000000000c3', 'run-3'));

// Only an agent note of the assessed run: nothing is left to show next to the
// assessment card.
const COVERED = caseEvent('00000000000000d4', 'Covered', {
  ai_assessments: [assessment('00000000000000d4', 'run-1')],
  comments: [comment('00000000000000d4', 'agent', 'Agent note from run 1', 'run-1')],
});

const NOTHING = caseEvent('00000000000000e5', 'Nothing', { tags: ['triage'] });

// The layout the view remembers for the viewer.
const LAYOUT_KEY = 'thor-lens:case-view-layout:v1';
const showCards = () => window.localStorage.setItem(LAYOUT_KEY, JSON.stringify('cards'));

beforeEach(() => {
  window.localStorage.clear();
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), window.location.origin);
    if (url.pathname !== '/api/case-events') {
      return new Response(JSON.stringify({ error: 'not found' }), { status: 404 });
    }
    const events = url.searchParams.get('lane') === 'actionable' ? [NOTES_ONLY, ASSESSED, COVERED, NOTHING] : [];
    return new Response(JSON.stringify({
      events,
      total: events.length,
      has_more: false,
      offset: 0,
      lane_totals: { actionable: 4, needs_review: 0, ai_cleared: 0, dismissed: 0 },
    }), { status: 200, headers: { 'Content-Type': 'application/json' } });
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

async function renderCaseView(
  onOpenContextMenu?: (event: CaseEvent, position: { x: number; y: number }) => void,
) {
  render(
    <MantineProvider theme={theme} env="test">
      <CaseView
        selectedEventId={null}
        refreshVersion={0}
        onSelectEvent={() => {}}
        onOpenContextMenu={onOpenContextMenu}
      />
    </MantineProvider>,
  );
  await screen.findByRole('button', { name: 'Open case event Notes only' });
}

const texts = (elements: Iterable<Element>) => [...elements].map((element) => element.textContent);

// What a card shows of its comments: the comments in its narrative, its
// earlier AI notes, the assessments its cards show and the audit trail of
// its snapshot.
function cardComments(title: string) {
  const card = screen.getByRole('button', { name: `Open case event ${title}` }).closest('.case-event-card')!;
  const narrative = card.querySelector('.case-event-narrative');
  const earlier = card.querySelector('.case-earlier-ai-notes');
  return {
    shown: texts(narrative?.querySelectorAll(':scope > div > .case-event-comment-text') ?? []),
    earlier: earlier ? {
      summary: earlier.querySelector('summary')!.textContent,
      notes: texts(earlier.querySelectorAll('.case-event-comment-text')),
    } : null,
    assessments: card.querySelectorAll('.ai-assessment-card-source').length,
    auditTrail: card.querySelector('.case-event-audit-trail summary')?.textContent ?? null,
  };
}

const allCards = () => Object.fromEntries(
  ['Notes only', 'Assessed', 'Covered', 'Nothing'].map((title) => [title, cardComments(title)]),
);

async function showType(label: string) {
  fireEvent.click(screen.getByRole('radio', { name: label }));
  await waitFor(() => expect(vi.mocked(fetch).mock.calls.length).toBeGreaterThan(1));
  await screen.findByRole('button', { name: 'Open case event Notes only' });
}

describe('CaseView card selection', { timeout: 15_000 }, () => {
  beforeEach(showCards);

  // A card has a 4 px left accent in its object type's colour. A rerender
  // that changes a shorthand style (`border`) resets every side it covers,
  // and React warns about it when a conflicting one (`borderLeft`) is set.
  it('keeps the left accent and logs no style warning when the selection changes', async () => {
    const consoleError = vi.spyOn(console, 'error');
    const caseView = (selectedEventId: string | null) => (
      <MantineProvider theme={theme} env="test">
        <CaseView selectedEventId={selectedEventId} refreshVersion={0} onSelectEvent={() => {}} />
      </MantineProvider>
    );
    const { rerender } = render(caseView(null));
    const button = await screen.findByRole('button', { name: 'Open case event Notes only' });
    const card = button.closest<HTMLElement>('.case-event-card')!;
    const leftAccent = () => ({
      selected: button.getAttribute('aria-pressed'),
      width: card.style.borderLeftWidth,
      color: card.style.borderLeftColor,
    });

    const accents = [leftAccent()];
    rerender(caseView(NOTES_ONLY.event_id));
    accents.push(leftAccent());
    rerender(caseView(null));
    accents.push(leftAccent());

    // React's warnings, with their %s placeholders filled in, without the
    // component stack.
    const warnings = consoleError.mock.calls.map(([message, ...args]) => String(message)
      .replace(/%s/g, () => String(args.shift() ?? ''))
      .split('\n')[0]);
    // The file colour, #7bdff9.
    const accent = { width: '4px', color: 'rgb(123, 223, 249)' };
    expect({ accents, warnings }).toEqual({
      accents: [
        { selected: 'false', ...accent },
        { selected: 'true', ...accent },
        { selected: 'false', ...accent },
      ],
      warnings: [],
    });
  });
});

// A loaded runner takes longer than Vitest's 5 s default for these renders.
describe('CaseView comments', { timeout: 15_000 }, () => {
  beforeEach(showCards);

  it('shows the human and the unassessed agent comments of every type', async () => {
    await renderCaseView();
    expect(allCards()).toEqual({
      'Notes only': {
        shown: ['Human note A', 'Agent note A', 'Agent note from run 1'],
        earlier: null,
        assessments: 0,
        auditTrail: null,
      },
      Assessed: {
        shown: ['Human note B'],
        earlier: {
          summary: 'Earlier AI notes (3)',
          notes: ['Agent note from run 2', 'Agent note without a run', 'Agent note from run 3'],
        },
        assessments: 2,
        auditTrail: 'Audit trail (3 worker runs)',
      },
      Covered: {
        shown: [],
        earlier: null,
        assessments: 1,
        auditTrail: null,
      },
      Nothing: { shown: [], earlier: null, assessments: 0, auditTrail: null },
    });
  });

  it('shows every visible comment in the comments view', async () => {
    await renderCaseView();
    await showType('Comments');
    expect(allCards()).toEqual({
      'Notes only': {
        shown: ['Human note A', 'Agent note A', 'Agent note from run 1'],
        earlier: null,
        assessments: 0,
        auditTrail: null,
      },
      Assessed: {
        shown: [
          'Agent note from run 1',
          'Human note B',
          'Agent note from run 2',
          'Agent note without a run',
          'Agent note from run 3',
        ],
        earlier: null,
        assessments: 0,
        auditTrail: null,
      },
      Covered: { shown: ['Agent note from run 1'], earlier: null, assessments: 0, auditTrail: null },
      Nothing: { shown: [], earlier: null, assessments: 0, auditTrail: null },
    });
  });

  it('shows no comment in the assessments view', async () => {
    await renderCaseView();
    await showType('Assessments');
    expect(allCards()).toEqual({
      'Notes only': { shown: [], earlier: null, assessments: 0, auditTrail: null },
      Assessed: {
        shown: [],
        earlier: null,
        assessments: 2,
        auditTrail: null,
      },
      Covered: { shown: [], earlier: null, assessments: 1, auditTrail: null },
      Nothing: { shown: [], earlier: null, assessments: 0, auditTrail: null },
    });
  });

  it('shows the comments of the chosen authors only', async () => {
    await renderCaseView();
    fireEvent.click(screen.getByRole('button', { name: 'AI' }));
    await waitFor(() => expect(cardComments('Assessed').assessments).toBe(0));
    expect(allCards()).toEqual({
      'Notes only': { shown: ['Human note A'], earlier: null, assessments: 0, auditTrail: null },
      // The assessments still decide which comments are shown.
      Assessed: { shown: ['Human note B'], earlier: null, assessments: 0, auditTrail: null },
      Covered: { shown: [], earlier: null, assessments: 0, auditTrail: null },
      Nothing: { shown: [], earlier: null, assessments: 0, auditTrail: null },
    });

    fireEvent.click(screen.getByRole('button', { name: 'AI' }));
    fireEvent.click(screen.getByRole('button', { name: 'Human' }));
    await waitFor(() => expect(cardComments('Notes only').shown).toEqual(['Agent note A', 'Agent note from run 1']));
    expect(allCards()).toEqual({
      'Notes only': {
        shown: ['Agent note A', 'Agent note from run 1'],
        earlier: null,
        assessments: 0,
        auditTrail: null,
      },
      Assessed: {
        shown: [],
        earlier: {
          summary: 'Earlier AI notes (3)',
          notes: ['Agent note from run 2', 'Agent note without a run', 'Agent note from run 3'],
        },
        assessments: 2,
        auditTrail: 'Audit trail (3 worker runs)',
      },
      Covered: { shown: [], earlier: null, assessments: 1, auditTrail: null },
      Nothing: { shown: [], earlier: null, assessments: 0, auditTrail: null },
    });
  });
});

const cardOf = (title: string) => screen
  .getByRole('button', { name: `Open case event ${title}` })
  .closest<HTMLElement>('.case-event-card')!;

describe('CaseView card content', { timeout: 15_000 }, () => {
  beforeEach(showCards);

  it('puts the provenance of each assessment behind Details', async () => {
    await renderCaseView();
    const sources = [...cardOf('Assessed').querySelectorAll('.ai-assessment-card-source')];
    expect(sources).toHaveLength(2);
    expect(sources.map((source) => {
      const details = source.closest('details');
      return details && !details.open ? details.querySelector('summary')?.textContent : null;
    })).toEqual(['Details', 'Details']);
  });

  // The inspector shows the type, times, source and object ID of the
  // selected point; the card keeps the entity and each point's time.
  it('shows the entity and the time of its point instead of an evidence snapshot', async () => {
    await renderCaseView();
    const card = cardOf('Notes only');
    expect(card.querySelector('.case-event-snapshot')).toBeNull();
    expect(within(card).getByText('C:\\Temp\\00000000000000a1.exe')).toBeTruthy();
    expect(within(card).getByText('MODIFIED 2024-03-01 12:00:00')).toBeTruthy();
    expect(card.textContent).not.toContain('object-00000000000000a1');
  });
});

// What a row shows: its time, score, object type, title, verdicts and
// decision control.
function rowCells(row: HTMLElement) {
  const title = row.querySelector('[aria-label^="Open case event "]')!
    .getAttribute('aria-label')!.slice('Open case event '.length);
  return {
    time: row.querySelector('.case-event-row-time')?.textContent,
    score: row.querySelector('.case-event-row-score')?.textContent,
    type: row.querySelector('.case-event-row-type')?.textContent,
    title,
    verdicts: [...row.querySelectorAll('.case-event-row-verdict')].map((verdict) => verdict.textContent),
    decide: Boolean(within(row).queryByRole('button', { name: `Verdict on ${title}` })),
  };
}

const rows = () => [...document.querySelectorAll<HTMLElement>('.case-event-row')];

describe('CaseView list', { timeout: 15_000 }, () => {
  it('opens on a compact list with one row per item', async () => {
    await renderCaseView();
    expect(screen.getByRole<HTMLInputElement>('radio', { name: 'List' }).checked).toBe(true);
    expect(document.querySelectorAll('.case-event-card')).toHaveLength(0);
    const row = { time: '12:00', score: '60', type: 'file', decide: true };
    expect(rows().map(rowCells)).toEqual([
      // AI comments without a structured assessment carry no verdict.
      { ...row, title: 'Notes only', verdicts: ['AI notes', 'Analyst'] },
      { ...row, title: 'Assessed', verdicts: ['Suspicious 70%', 'Analyst'] },
      { ...row, title: 'Covered', verdicts: ['Suspicious 70%'] },
      { ...row, title: 'Nothing', verdicts: ['Analyst'] },
    ]);
  });

  it('heads each day of rows with its UTC date', async () => {
    await renderCaseView();
    expect([...document.querySelectorAll('.case-event-list-day')].map((day) => day.textContent))
      .toEqual(['01 Mar 2024 UTC']);
  });

  it('opens the context menu of a row', async () => {
    const onOpenContextMenu = vi.fn();
    await renderCaseView(onOpenContextMenu);
    fireEvent.contextMenu(rows()[1], { clientX: 40, clientY: 60 });
    expect(onOpenContextMenu.mock.calls).toEqual([[ASSESSED, { x: 40, y: 60 }]]);
  });

  it('remembers the layout the viewer chooses', async () => {
    await renderCaseView();
    fireEvent.click(screen.getByRole('radio', { name: 'Cards' }));
    await waitFor(() => expect(document.querySelectorAll('.case-event-card')).toHaveLength(4));
    expect(rows()).toHaveLength(0);
    expect(window.localStorage.getItem(LAYOUT_KEY)).toBe(JSON.stringify('cards'));

    cleanup();
    await renderCaseView();
    expect(screen.getByRole<HTMLInputElement>('radio', { name: 'Cards' }).checked).toBe(true);
    expect(document.querySelectorAll('.case-event-card')).toHaveLength(4);
    expect(rows()).toHaveLength(0);
  });
});
