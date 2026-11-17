// @vitest-environment jsdom
import { createRef, useCallback, useRef, useState } from 'react';
import { MantineProvider, Slider } from '@mantine/core';
import { act, cleanup, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { CaseDecision, CaseDecisionState, Comment, EventDetail, ReferenceTargetResponse } from '../api/types';
import { DEFAULT_FILTERS } from '../hooks/useAppState';
import { useKeyboard } from '../hooks/useKeyboard';
import { theme } from '../theme';
import { scoreBandColor } from '../utils/thorScore';
import { CompactDetailDrawer } from './CompactDetailDrawer';
import { DetailPane } from './DetailPane';
import { EventContextMenu } from './EventContextMenu';
import { EventTable } from './EventTable';

// Counts how often a comment's Markdown is parsed and a stored record is
// pretty-printed or highlighted, so a test can tell what an interaction rebuilt.
// Both pass through to the real code.
const renderWork = vi.hoisted(() => ({ markdown: 0, prettified: 0, highlighted: 0 }));
vi.mock('react-markdown', async (importOriginal) => {
  const original = await importOriginal<typeof import('react-markdown')>();
  return {
    ...original,
    default: (options: Parameters<typeof original.default>[0]) => {
      renderWork.markdown += 1;
      return original.default(options);
    },
  };
});
vi.mock('../utils/rawJson', async (importOriginal) => {
  const original = await importOriginal<typeof import('../utils/rawJson')>();
  return {
    ...original,
    prettifyJSON: (json: string | undefined) => {
      renderWork.prettified += 1;
      return original.prettifyJSON(json);
    },
    formatJSON: (json: string | undefined) => {
      renderWork.highlighted += 1;
      return original.formatJSON(json);
    },
  };
});

function countRenderWork(action: () => void) {
  Object.assign(renderWork, { markdown: 0, prettified: 0, highlighted: 0 });
  action();
  return { ...renderWork };
}

async function countRenderWorkAsync(action: () => Promise<void>) {
  Object.assign(renderWork, { markdown: 0, prettified: 0, highlighted: 0 });
  await action();
  return { ...renderWork };
}

// These tests mount the evidence details the way App does: one DetailPane
// shows the top of an inspector stack, following a reference pushes the
// referenced event and Back pops it. In the compact layout the pane sits in
// CompactDetailDrawer, next to the event context menu.

function detail(eventId: string, title: string, overrides: Partial<EventDetail> = {}): EventDetail {
  return {
    event_id: eventId,
    ts: '2024-01-10T12:00:00Z',
    ts_precision: 'second',
    object_type: 'file',
    time_kind: 'MODIFIED',
    title,
    entity: `C:\\Temp\\${title}.exe`,
    score: 70,
    hostname: 'host1',
    object_id: `object-${eventId}`,
    raw_object: '{}',
    raw_reasons: '[]',
    raw_references: '[]',
    ...overrides,
  };
}

const PAYLOAD_TARGET = 'payload-object';
const LOADER = detail('00000000000000a1', 'loader', {
  raw_references: JSON.stringify([{ target_id: PAYLOAD_TARGET, relation_name: 'drops' }]),
});
const PAYLOAD = detail('00000000000000b2', 'payload');
const DETAILS: Record<string, EventDetail> = {
  [LOADER.event_id]: LOADER,
  [PAYLOAD.event_id]: PAYLOAD,
};

interface Annotation {
  eventId: string;
  text: string;
}

let comments: Annotation[];
let tags: Annotation[];
// Answer an Add Comment click and an added tag; the defaults save at once.
let saveComment: (annotation: Annotation) => void | Promise<void>;
let saveTag: (annotation: Annotation) => void | Promise<void>;
let removeTag: (tag: string) => void | Promise<void>;
// Answers a comment's Delete click; the pane gets it, stable like App's
// handler, when the Inspector is deletable.
let deleteComment: (comment: Comment) => void | Promise<void>;
const onDeleteComment = (comment: Comment) => deleteComment(comment);
// The case verdicts chosen in the inspector; null withdraws the current one.
let decisions: Array<{ eventId: string; decision: CaseDecision | null }>;
let saveDecision: (entry: { eventId: string; decision: CaseDecision | null }) => void | Promise<void>;

function Inspector({
  root = LOADER,
  compact = false,
  initiallyOpen = true,
  tagInputRef: givenTagInputRef,
  deletable = false,
}: {
  root?: EventDetail;
  compact?: boolean;
  initiallyOpen?: boolean;
  tagInputRef?: React.RefObject<HTMLInputElement>;
  deletable?: boolean;
}) {
  const [stack, setStack] = useState<EventDetail[]>([root]);
  const [open, setOpen] = useState(initiallyOpen);
  // Stable, like App's closeDetailPanel.
  const close = useCallback(() => setOpen(false), []);
  const [menu, setMenu] = useState<{ event: EventDetail; x: number; y: number } | null>(null);
  const ownTagInputRef = useRef<HTMLInputElement>(null!);
  const tagInputRef = givenTagInputRef ?? ownTagInputRef;
  const event = stack[stack.length - 1];
  const parentEvent = stack.length > 1 ? stack[stack.length - 2] : undefined;

  // App's annotation handlers write to the event shown when they are called.
  const pane = open ? (
    <DetailPane
      event={event}
      comparedHostnames={[]}
      tagInputRef={tagInputRef}
      onClose={close}
      onAddTag={(tag) => saveTag({ eventId: event.event_id, text: tag })}
      onRemoveTag={(tag) => removeTag(tag)}
      onAddComment={(comment) => saveComment({ eventId: event.event_id, text: comment })}
      onDeleteComment={deletable ? onDeleteComment : undefined}
      onToggleBookmark={() => {}}
      onSetCaseDisposition={(decision) => saveDecision({ eventId: event.event_id, decision })}
      onShowRelatedLocation={() => {}}
      onShowRelatedTime={() => {}}
      onShowRelatedElement={() => {}}
      parentEvent={parentEvent}
      onBack={parentEvent ? () => setStack((current) => current.slice(0, -1)) : undefined}
      onSelectRelatedEvent={(related) => setStack((current) => [...current, DETAILS[related.event_id]])}
      onOpenContextMenu={(target, position) => setMenu({ event: target, ...position })}
    />
  ) : null;

  if (!compact) return pane;
  return (
    <>
      <button type="button" onClick={() => setOpen(true)}>Open details</button>
      <CompactDetailDrawer opened={Boolean(pane)} onClose={close}>
        {pane}
      </CompactDetailDrawer>
      <EventContextMenu
        event={menu?.event || null}
        position={menu ? { x: menu.x, y: menu.y } : null}
        onClose={() => setMenu(null)}
        onShowRelatedLocation={() => {}}
        onShowRelatedTime={() => {}}
        onShowRelatedElement={() => {}}
        onToggleBookmark={() => {}}
        onTag={() => {}}
        onExcludeEntity={() => {}}
        onExcludePath={() => {}}
      />
    </>
  );
}

function renderInspector(props: Parameters<typeof Inspector>[0] = {}) {
  return render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <Inspector {...props} />
    </MantineProvider>,
  );
}

beforeAll(() => {
  // jsdom has no layout: Mantine needs these to mount.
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
  comments = [];
  tags = [];
  saveComment = (annotation) => { comments.push(annotation); };
  saveTag = (annotation) => { tags.push(annotation); };
  removeTag = () => {};
  deleteComment = () => {};
  decisions = [];
  saveDecision = (entry) => { decisions.push(entry); };
  // The only request the pane makes here resolves the loader's reference.
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(input instanceof Request ? input.url : String(input), window.location.origin);
    if (url.pathname === '/api/reference-targets' && url.searchParams.get('target_id') === PAYLOAD_TARGET) {
      const body: ReferenceTargetResponse = {
        target_id: PAYLOAD_TARGET,
        events: [PAYLOAD],
        has_more: false,
      };
      return new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
    }
    return new Response(JSON.stringify({ error: `not found: ${url.pathname}` }), { status: 404 });
  }));
});

afterEach(() => {
  // Vitest globals are off, so Testing Library cannot register its own cleanup.
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const commentBox = () => screen.getByPlaceholderText<HTMLTextAreaElement>('Add a comment (markdown supported)...');
const tagBox = () => screen.getByPlaceholderText<HTMLInputElement>('Add tag...');
const addCommentButton = () => screen.getByRole<HTMLButtonElement>('button', { name: 'Add Comment' });
const quickTagsButton = () => screen.getByRole<HTMLButtonElement>('button', { name: 'Quick tags' });
const quickTagsDialog = () => screen.queryByRole('dialog', { name: 'Quick tags' });
const verdictButton = () => screen.getByRole<HTMLButtonElement>('button', { name: /^Verdict/ });
const verdictMenu = () => screen.queryByRole('menu');

function chooseVerdict(name: string) {
  fireEvent.click(verdictButton());
  fireEvent.click(within(verdictMenu()!).getByRole('menuitem', { name }));
}

function decided(eventId: string, caseDisposition: CaseDecisionState) {
  return detail(eventId, 'decided', { case_disposition: caseDisposition });
}

function addQuickTag(name: string) {
  fireEvent.click(quickTagsButton());
  fireEvent.click(within(quickTagsDialog()!).getByRole('button', { name }));
}

function typeDrafts(comment: string, tag: string) {
  fireEvent.click(screen.getByRole('tab', { name: /Comments/ }));
  fireEvent.change(commentBox(), { target: { value: comment } });
  fireEvent.change(tagBox(), { target: { value: tag } });
}

async function followReferenceToPayload() {
  fireEvent.click(screen.getByRole('tab', { name: 'Refs' }));
  fireEvent.click(screen.getByRole('button', { name: `Open referenced object ${PAYLOAD_TARGET}` }));
  await screen.findByRole('button', { name: 'Back to loader' });
  fireEvent.click(screen.getByRole('tab', { name: /Comments/ }));
}

async function goBackToLoader() {
  fireEvent.click(screen.getByRole('button', { name: 'Back to loader' }));
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Back to loader' })).toBeNull());
  fireEvent.click(screen.getByRole('tab', { name: /Comments/ }));
}

describe('DetailPane annotation drafts', () => {
  it('keeps unsent text with the event it was typed for', async () => {
    renderInspector();
    typeDrafts('Drops the payload', 'dropper');

    await followReferenceToPayload();
    expect({ comment: commentBox().value, tag: tagBox().value }).toEqual({ comment: '', tag: '' });
    expect((addCommentButton() as HTMLButtonElement).disabled).toBe(true);

    await goBackToLoader();
    expect({ comment: commentBox().value, tag: tagBox().value })
      .toEqual({ comment: 'Drops the payload', tag: 'dropper' });
  });

  it('does not post a draft to the referenced event', async () => {
    renderInspector();
    typeDrafts('Drops the payload', 'dropper');

    await followReferenceToPayload();
    fireEvent.click(addCommentButton());
    fireEvent.keyDown(tagBox(), { key: 'Enter' });

    expect({ comments, tags }).toEqual({ comments: [], tags: [] });
  });

  it('posts each draft to its own event', async () => {
    renderInspector();
    typeDrafts('Drops the payload', 'dropper');
    await followReferenceToPayload();
    typeDrafts('Written by the loader', 'payload');

    fireEvent.click(addCommentButton());
    fireEvent.keyDown(tagBox(), { key: 'Enter' });
    await waitFor(() => expect(commentBox().value).toBe(''));
    await goBackToLoader();
    fireEvent.click(addCommentButton());
    fireEvent.keyDown(tagBox(), { key: 'Enter' });
    await waitFor(() => expect(commentBox().value).toBe(''));

    expect({ comments, tags }).toEqual({
      comments: [
        { eventId: PAYLOAD.event_id, text: 'Written by the loader' },
        { eventId: LOADER.event_id, text: 'Drops the payload' },
      ],
      tags: [
        { eventId: PAYLOAD.event_id, text: 'payload' },
        { eventId: LOADER.event_id, text: 'dropper' },
      ],
    });
    expect(tagBox().value).toBe('');
  });

  it('clears the draft of the event a comment was saved for', async () => {
    let finishSave = () => {};
    saveComment = (annotation) => new Promise<void>((resolve) => {
      finishSave = () => {
        comments.push(annotation);
        resolve();
      };
    });
    renderInspector();
    typeDrafts('Drops the payload', '');
    fireEvent.click(addCommentButton());

    // The save finishes while the referenced event is shown.
    await followReferenceToPayload();
    fireEvent.change(commentBox(), { target: { value: 'Written by the loader' } });
    finishSave();
    await waitFor(() => expect(comments).toHaveLength(1));
    expect(commentBox().value).toBe('Written by the loader');

    await goBackToLoader();
    expect(commentBox().value).toBe('');
    expect(comments).toEqual([{ eventId: LOADER.event_id, text: 'Drops the payload' }]);
  });
});

describe('DetailPane saves', () => {
  interface HeldSave {
    annotation: Annotation;
    resolve: () => void;
    reject: (error: Error) => void;
  }

  // Holds every save until the test answers it, like a request the server
  // has not answered yet.
  let held: HeldSave[];
  const holdSave = (annotation: Annotation) => new Promise<void>((resolve, reject) => {
    held.push({ annotation, resolve, reject });
  });
  const heldFor = (eventId: string) => held
    .filter((save) => save.annotation.eventId === eventId)
    .map((save) => save.annotation.text);
  async function answer(eventId: string, outcome: Error | null) {
    await act(async () => {
      for (const save of held.filter((candidate) => candidate.annotation.eventId === eventId)) {
        if (outcome) save.reject(outcome);
        else save.resolve();
      }
    });
  }

  const addTagButton = () => screen.getByRole<HTMLButtonElement>('button', { name: 'Add' });
  // Whether the Add buttons show a running save and can be clicked.
  const controls = () => ({
    tag: { saving: addTagButton().hasAttribute('data-loading'), disabled: addTagButton().disabled },
    comment: { saving: addCommentButton().hasAttribute('data-loading'), disabled: addCommentButton().disabled },
  });
  const alerts = () => screen.queryAllByRole('alert').map((alert) => alert.textContent);

  function saveDrafts() {
    fireEvent.keyDown(tagBox(), { key: 'Enter' });
    fireEvent.click(addCommentButton());
  }

  beforeEach(() => {
    held = [];
    saveTag = holdSave;
    saveComment = holdSave;
  });

  it('shows a running save only on the event it was started for', async () => {
    renderInspector();
    typeDrafts('Drops the payload', 'dropper');
    saveDrafts();
    const loaderSaving = controls();

    await followReferenceToPayload();
    typeDrafts('Written by the loader', 'payload');
    const payloadWhileLoaderSaves = controls();
    saveDrafts();

    await goBackToLoader();
    expect({
      loaderSaving,
      payloadWhileLoaderSaves,
      loaderAfterBack: controls(),
      saved: { loader: heldFor(LOADER.event_id), payload: heldFor(PAYLOAD.event_id) },
    }).toEqual({
      loaderSaving: {
        tag: { saving: true, disabled: true },
        comment: { saving: true, disabled: true },
      },
      payloadWhileLoaderSaves: {
        tag: { saving: false, disabled: false },
        comment: { saving: false, disabled: false },
      },
      loaderAfterBack: {
        tag: { saving: true, disabled: true },
        comment: { saving: true, disabled: true },
      },
      saved: {
        loader: ['dropper', 'Drops the payload'],
        payload: ['payload', 'Written by the loader'],
      },
    });
  });

  it('reports a late failure to the event it was saved for', async () => {
    renderInspector();
    typeDrafts('Drops the payload', 'dropper');
    saveDrafts();
    await followReferenceToPayload();

    await answer(LOADER.event_id, new Error('database is locked'));
    const payload = {
      alerts: alerts(),
      invalid: [tagBox().getAttribute('aria-invalid'), commentBox().getAttribute('aria-invalid')],
      controls: controls().tag,
    };

    await goBackToLoader();
    expect({
      payload,
      loader: {
        alerts: alerts(),
        invalid: [tagBox().getAttribute('aria-invalid'), commentBox().getAttribute('aria-invalid')],
        drafts: [tagBox().value, commentBox().value],
        controls: controls().tag,
      },
    }).toEqual({
      payload: {
        alerts: [],
        invalid: ['false', 'false'],
        controls: { saving: false, disabled: false },
      },
      loader: {
        alerts: ['database is locked', 'database is locked'],
        invalid: ['true', 'true'],
        drafts: ['dropper', 'Drops the payload'],
        controls: { saving: false, disabled: false },
      },
    });
  });

  it('leaves the error of the shown event when another event\'s save succeeds', async () => {
    renderInspector();
    typeDrafts('', 'dropper');
    fireEvent.keyDown(tagBox(), { key: 'Enter' });
    await followReferenceToPayload();
    saveTag = () => { throw new Error('Tag could not be saved'); };
    addQuickTag('IOC');
    await screen.findByRole('alert');

    await answer(LOADER.event_id, null);

    expect(alerts()).toEqual(['Tag could not be saved']);
    await goBackToLoader();
    expect({ alerts: alerts(), tag: tagBox().value }).toEqual({ alerts: [], tag: '' });
  });
});

describe('DetailPane comments', () => {
  it('shows comment times in UTC', () => {
    renderInspector({
      root: detail('00000000000000c3', 'commented', {
        comments: [{
          id: 4,
          event_id: '00000000000000c3',
          comment: 'Seen on host1',
          category: 'human',
          created_at: '2024-03-05T07:08:09Z',
        }],
      }),
    });
    fireEvent.click(screen.getByRole('tab', { name: /Comments/ }));

    expect(screen.getByText('2024-03-05 07:08:09 UTC')).toBeTruthy();
  });

  // An image element would request its address as soon as the tab opens.
  it('shows an image in a comment as its alt text, without loading it', () => {
    renderInspector({
      root: detail('00000000000000c3', 'commented', {
        comments: [
          {
            id: 4,
            event_id: '00000000000000c3',
            comment: '[AI agent] Beacon ![status chart](http://127.0.0.1:9/pixel.png?host=host1) seen',
            category: 'agent',
            created_at: '2024-03-05T07:08:09Z',
          },
          {
            id: 5,
            event_id: '00000000000000c3',
            comment: '![](http://127.0.0.1:9/blank.png)',
            category: 'human',
            created_at: '2024-03-05T08:08:09Z',
          },
        ],
      }),
    });
    fireEvent.click(screen.getByRole('tab', { name: /Comments/ }));
    const panel = screen.getByRole('tabpanel');

    expect(panel.querySelector('img')).toBeNull();
    expect(within(panel).getByText('[image: status chart]').parentElement?.textContent)
      .toBe('Beacon [image: status chart] seen');
    expect(within(panel).getByText('[image]')).toBeTruthy();
    // The address shows on hover only.
    expect(within(panel).getByText('[image: status chart]').getAttribute('title'))
      .toBe('http://127.0.0.1:9/pixel.png?host=host1');
  });
});

// An event that fills every tab.
const RICH_ID = '00000000000000d4';
const RICH_SUBJECT = {
  path: 'C:\\Temp\\implant.exe',
  size: 1024,
  hashes: { md5: 'abc', sha256: 'def' },
  signed: false,
  owner: null,
};
const RICH_REASONS = [{
  summary: 'YARA match',
  signature: {
    rule_name: 'Implant_Loader',
    score: 85,
    description: 'Detects the loader',
    tags: ['T1059'],
  },
  matched: [{ data: 'evil-string', field: 'content', offset: 16 }],
}];
const RICH = detail(RICH_ID, 'implant', {
  time_basis: 'file_mtime',
  observed_at: '2024-01-10T12:05:00Z',
  record_kind: 'finding',
  level: 'Alert',
  module: 'Filescan',
  scan_id: 'scan-1',
  scan_state: 'partial',
  scan_first_received_at: '2024-01-10T12:01:00Z',
  scan_last_received_at: '2024-01-10T12:02:00Z',
  source_file: 'thor.jsonl',
  source_line: 42,
  score: 85,
  raw_object: JSON.stringify(RICH_SUBJECT),
  raw_reasons: JSON.stringify(RICH_REASONS),
  raw_references: JSON.stringify([{ target_id: PAYLOAD_TARGET, relation_name: 'drops' }]),
  raw_record: JSON.stringify({ time: '2024-01-10T12:00:00Z', module: 'Filescan', score: 85, subject: RICH_SUBJECT }),
  comments: [
    {
      id: 4,
      event_id: RICH_ID,
      comment: '### Triage\nSeen on **host1**, see [ticket](https://example.com/t/4).\n\n- `run key`\n- *scheduled*\n\n> from the analyst',
      category: 'human',
      created_at: '2024-03-05T07:08:09Z',
    },
    {
      id: 5,
      event_id: RICH_ID,
      comment: '[AI agent] Likely a **dropper**.\n\n> quoted [source](https://example.com/s/5)',
      category: 'agent',
      created_at: '2024-03-05T08:00:00Z',
      provenance: { run_id: 'run-1', scenario_id: 'triage', seed_event_id: RICH_ID },
    },
  ],
  ai_assessments: [{
    event_id: RICH_ID,
    verdict: 'malicious',
    confidence: 0.85,
    summary: 'Loader drops an implant',
    scenario_id: 'triage',
    run_id: 'run-1',
    provider: 'test',
    model: 'model-1',
    assessed_at: '2024-03-05T09:00:00Z',
    evidence_event_ids: [PAYLOAD.event_id],
  }],
});

const pretty = (json: string) => JSON.stringify(JSON.parse(json), null, 2);
// Testing Library skips hidden elements, so this is the panel of the tab that is shown.
const shownPanel = () => screen.getByRole('tabpanel');
const showTab = (name: string | RegExp) => fireEvent.click(screen.getByRole('tab', { name }));
const copyButton = () => screen.getByRole<HTMLButtonElement>('button', { name: /^Cop(y|ied) evidence details$/ });
// Each field label of a field grid with its value, in order.
const fieldPairs = (container: HTMLElement) => Array.from(container.querySelectorAll('dt'))
  .map((term) => [term.textContent, term.nextElementSibling?.textContent]);

describe('DetailPane tabs', () => {
  it('shows the overview fields', () => {
    renderInspector({ root: RICH });
    const panel = shownPanel();

    expect(screen.getByRole('tab', { selected: true }).textContent).toBe('Overview');
    expect(within(panel).getByText('Evidence overview')).toBeTruthy();
    expect(within(panel).getByText('Aggregated score from findings').previousElementSibling?.textContent).toBe('Alert');
    expect(within(panel).getByText('Aggregated score from findings')).toBeTruthy();
    expect(within(panel).getByText('host1')).toBeTruthy();
    expect(fieldPairs(panel)).toEqual([
      ['Path', 'C:\\Temp\\implant.exe'],
      ['Sha256', 'def'],
      ['Type', 'file'],
      ['Timeline Time', '2024-01-10T12:00:00.000Z'],
      ['Time Kind', 'Modified'],
      ['Time Basis', 'file_mtime'],
      ['Observed At', '2024-01-10 12:05:00 UTC'],
      ['Record Role', 'finding'],
      ['Level', 'Alert'],
      ['Module', 'Filescan'],
      ['Scan Id', 'scan-1'],
      ['Source Record', 'thor.jsonl:42'],
      ['Object Id', `object-${RICH_ID}`],
    ]);
    expect(panel.querySelector('.overview-score-level')).toBeNull();
  });

  it('names THOR\'s stored level on the overview when it is not the band of the score', () => {
    renderInspector({ root: detail('00000000000000c2', 'warned', { score: 85, level: 'Warning' }) });
    const panel = shownPanel();

    expect(within(panel).getByText('Aggregated score from findings').previousElementSibling?.textContent).toBe('Alert');
    expect(panel.querySelector('.overview-score-level')?.textContent).toBe('THOR level: Warning');
  });

  it('colours the score badge of the header by its band, with black text', () => {
    const headerBadge = (score: number) => {
      renderInspector({ root: detail('00000000000000c1', `score-${score}`, { score }) });
      const badge = screen.getByText(`score-${score}`).parentElement!.firstElementChild as HTMLElement;
      const shown = [badge.textContent, badge.style.getPropertyValue('--badge-bg'), badge.style.getPropertyValue('--badge-color')];
      cleanup();
      return shown;
    };
    const black = 'var(--mantine-color-black)';
    expect([12, 35, 45, 75, 90].map(headerBadge)).toEqual([
      ['12', scoreBandColor('unscored', 'css'), black],
      ['35', scoreBandColor('info', 'css'), black],
      ['45', scoreBandColor('notice', 'css'), black],
      ['75', scoreBandColor('warning', 'css'), black],
      ['90', scoreBandColor('alert', 'css'), black],
    ]);
  });

  it('shows the assessments', () => {
    renderInspector({ root: RICH });
    showTab(/Assessments/);

    expect(within(shownPanel()).getByText('Loader drops an implant')).toBeTruthy();
  });

  it('shows the comments with their author, time and Markdown', () => {
    renderInspector({ root: RICH });
    showTab(/Comments/);
    const panel = shownPanel();

    expect(within(panel).getByText(/^Comments are free-form notes/).textContent)
      .toBe('Comments are free-form notes. This event also has 1 structured AI assessment.');
    expect(within(panel).getAllByText(/^(Analyst|AI agent)$/).map((badge) => badge.textContent))
      .toEqual(['Analyst', 'AI agent']);
    expect(within(panel).getAllByText(/^#\d+$/).map((id) => id.textContent)).toEqual(['#4', '#5']);
    expect(within(panel).getByText('2024-03-05 07:08:09 UTC')).toBeTruthy();
    expect(within(panel).getByText('2024-03-05 08:00:00 UTC')).toBeTruthy();

    expect(within(panel).getByText('Triage')).toBeTruthy();
    expect(within(panel).getByText('host1').tagName).toBe('STRONG');
    expect(within(panel).getByText('run key').tagName).toBe('CODE');
    expect(within(panel).getByText('scheduled').tagName).toBe('EM');
    expect(within(panel).getAllByRole('listitem').map((item) => item.textContent))
      .toEqual(['run key', 'scheduled']);
    // Analyst comments are green and agent comments blue, down to their quotes and links.
    const cardStyle = (id: string) => within(panel).getByText(id).closest('[style*="border-left"]')?.getAttribute('style');
    const quoteStyle = (text: string) => within(panel).getByText(text).parentElement?.getAttribute('style');
    expect(cardStyle('#4')).toContain('border-left: 3px solid var(--mantine-color-forensicGreen-6)');
    expect(cardStyle('#5')).toContain('border-left: 3px solid var(--mantine-color-forensicBlue-6)');
    expect(quoteStyle('from the analyst')).toContain('border-left: 3px solid var(--mantine-color-forensicGreen-6)');
    expect(quoteStyle('quoted')).toContain('border-left: 3px solid var(--mantine-color-forensicBlue-6)');
    // The agent prefix is not repeated in the text.
    expect(within(panel).getByText('dropper').parentElement?.textContent).toBe('Likely a dropper.');

    const links = within(panel).getAllByRole('link').map((link) => ({
      text: link.textContent,
      href: link.getAttribute('href'),
      target: link.getAttribute('target'),
      rel: link.getAttribute('rel'),
      style: link.getAttribute('style'),
    }));
    expect(links).toEqual([
      {
        text: 'ticket',
        href: 'https://example.com/t/4',
        target: '_blank',
        rel: 'noopener noreferrer',
        style: expect.stringContaining('forensicGreen'),
      },
      {
        text: 'source',
        href: 'https://example.com/s/5',
        target: '_blank',
        rel: 'noopener noreferrer',
        style: expect.stringContaining('forensicBlue'),
      },
    ]);
    // Only the agent's comment offers its evidence.
    expect(within(panel).getAllByRole('button').map((button) => button.textContent))
      .toEqual(['View Assessments', 'Investigation details', 'Add Comment']);
  });

  it('switches from the comments note to the assessments', () => {
    renderInspector({ root: RICH });
    showTab(/Comments/);

    fireEvent.click(screen.getByRole('button', { name: 'View Assessments' }));

    expect(screen.getByRole('tab', { selected: true }).textContent).toMatch(/^Assessments/);
    expect(within(shownPanel()).getByText('Loader drops an implant')).toBeTruthy();
  });

  it('gives the comments note the role of a note, which is not read out at once', () => {
    renderInspector({ root: RICH });
    showTab(/Comments/);
    const panel = shownPanel();

    const note = within(panel).getByRole('note');
    expect({
      text: note.textContent,
      // Still Mantine's Alert.
      alert: note.className.includes('mantine-Alert-root'),
      alerts: within(panel).queryAllByRole('alert').length,
    }).toEqual({
      text: 'Comments are free-form notes. This event also has 1 structured AI assessment.View Assessments',
      alert: true,
      alerts: 0,
    });
  });

  it('says when there are no comments', () => {
    renderInspector();
    showTab(/Comments/);

    expect(within(shownPanel()).getByText('No free-form comments yet')).toBeTruthy();
  });

  it('shows the subject fields', () => {
    renderInspector({ root: RICH });
    showTab('Subject');
    const panel = shownPanel();

    expect(within(panel).getByText('Subject details')).toBeTruthy();
    expect(within(panel).getByText('Hashes')).toBeTruthy();
    expect(within(panel).getByText('2 fields')).toBeTruthy();
    expect(fieldPairs(panel)).toEqual([
      ['Path', 'C:\\Temp\\implant.exe'],
      ['Size', '1024'],
      ['Signed', 'False'],
      ['Owner', 'Not set'],
      ['Md5', 'abc'],
      ['Sha256', 'def'],
    ]);
  });

  it('shows the detection reasons', () => {
    renderInspector({ root: RICH });
    showTab('Reasons');
    const panel = shownPanel();

    expect(within(panel).getByText('Detection reasons')).toBeTruthy();
    expect(within(panel).getByText('Finding 1')).toBeTruthy();
    expect(within(panel).getByText('Implant_Loader')).toBeTruthy();
    expect(within(panel).getByText('Detects the loader')).toBeTruthy();
    expect(within(panel).getByLabelText('Score 85')).toBeTruthy();
    expect(within(panel).getByText('evil-string')).toBeTruthy();
    expect(within(panel).getByText('content').parentElement?.textContent).toBe('field content');
    expect(within(panel).getByText('16').parentElement?.textContent).toBe('offset 16');
    expect(within(panel).getByText('T1059')).toBeTruthy();
  });

  it('shows the references', () => {
    renderInspector({ root: RICH });
    showTab('Refs');
    const panel = shownPanel();

    expect(within(panel).getByText('Related objects')).toBeTruthy();
    expect(within(panel).getByText('Reference 1')).toBeTruthy();
    expect(within(panel).getByText('drops')).toBeTruthy();
    expect(within(panel).getByRole('button', { name: `Open referenced object ${PAYLOAD_TARGET}` })).toBeTruthy();
  });

  it('shows the raw record, highlighted', () => {
    renderInspector({ root: RICH });
    showTab('Raw JSON');
    const panel = shownPanel();

    expect(panel.textContent).toBe(pretty(RICH.raw_record!));
    expect(Array.from(panel.querySelectorAll('.json-key'), (key) => key.textContent)).toEqual([
      '"time":', '"module":', '"score":', '"subject":',
      '"path":', '"size":', '"hashes":', '"md5":', '"sha256":', '"signed":', '"owner":',
    ]);
  });

  it('says when a legacy case has no raw record', () => {
    renderInspector();
    showTab('Raw JSON');

    expect(shownPanel().textContent).toBe(
      'Raw JSON is not available for this legacy case. Re-import the original log to preserve complete records.',
    );
  });

  it('shows each event on the tab it was last shown on', async () => {
    renderInspector();
    const shownTab = () => screen.getByRole('tab', { selected: true }).textContent;

    // Following the reference leaves the loader on Refs.
    await followReferenceToPayload();
    showTab('Reasons');
    fireEvent.click(screen.getByRole('button', { name: 'Back to loader' }));
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Back to loader' })).toBeNull());
    expect(shownTab()).toBe('Refs');

    fireEvent.click(screen.getByRole('button', { name: `Open referenced object ${PAYLOAD_TARGET}` }));
    await screen.findByRole('button', { name: 'Back to loader' });
    expect(shownTab()).toBe('Reasons');
  });
});

// A finding's collapsed sections are the DOM's own state: each event's
// findings start closed, and a reload of the shown event keeps them as they are.
describe('DetailPane tab list', () => {
  it('wraps, so every tab stays on screen without a hidden sideways scroll', () => {
    renderInspector({ root: RICH });
    const list = screen.getByRole('tablist');

    expect(list.style.flexWrap).toBe('wrap');
    expect(list.style.overflowX).toBe('');
    expect(screen.getAllByRole('tab').map((tab) => tab.textContent))
      .toEqual(['Overview', 'Assessments1', 'Comments2', 'Subject', 'Reasons', 'Refs', 'Raw JSON']);
  });

  it('moves through the tabs with the arrow keys and builds only the shown one', () => {
    renderInspector({ root: RICH });
    const shown: Array<string | null> = [];

    screen.getByRole('tab', { name: 'Overview' }).focus();
    for (let step = 0; step < 6; step += 1) {
      fireEvent.keyDown(document.activeElement!, { key: 'ArrowRight' });
      shown.push(screen.getByRole('tab', { selected: true }).textContent);
    }

    expect(shown).toEqual(['Assessments1', 'Comments2', 'Subject', 'Reasons', 'Refs', 'Raw JSON']);
    expect(document.activeElement).toBe(screen.getByRole('tab', { name: 'Raw JSON' }));
    const panels = screen.getAllByRole('tabpanel', { hidden: true });
    expect(panels.filter((panel) => panel.childElementCount > 0)).toEqual([shownPanel()]);
  });
});

describe('DetailPane overview', () => {
  const assessment = (verdict: 'malicious' | 'suspicious' | 'benign', confidence: number, summary: string, run: string) => ({
    event_id: '00000000000000e1',
    verdict,
    confidence,
    summary,
    scenario_id: 'triage',
    run_id: run,
  });
  const assessed = (...ai_assessments: Array<ReturnType<typeof assessment>>) => (
    detail('00000000000000e1', 'assessed', { ai_assessments })
  );
  const verdictCard = () => within(shownPanel()).getByText('AI verdict').closest<HTMLElement>('.ai-assessment-card')!;

  it('leads with the AI verdict and opens the assessments from it', () => {
    renderInspector({ root: RICH });

    const card = verdictCard();
    expect(within(card).getByText('Malicious')).toBeTruthy();
    expect(within(card).getByText('85% confidence')).toBeTruthy();
    expect(within(card).getByText('Loader drops an implant')).toBeTruthy();
    expect(card.compareDocumentPosition(within(shownPanel()).getByText('Aggregated score from findings')))
      .toBe(Node.DOCUMENT_POSITION_FOLLOWING);

    fireEvent.click(within(card).getByRole('button', { name: 'View Assessments' }));

    expect(screen.getByRole('tab', { selected: true }).textContent).toBe('Assessments1');
  });

  it('shows no verdict for an event without assessments', () => {
    renderInspector();

    expect(within(shownPanel()).queryByText('AI verdict')).toBeNull();
  });

  it('shows the conclusion with the highest confidence and counts the others', () => {
    renderInspector({
      root: assessed(
        assessment('benign', 0.5, 'Looks routine', 'run-1'),
        assessment('suspicious', 0.9, 'Unusual parent process', 'run-2'),
      ),
    });

    const card = verdictCard();
    expect(card.getAttribute('data-verdict')).toBe('suspicious');
    expect(within(card).getByText('Suspicious')).toBeTruthy();
    expect(within(card).getByText('Unusual parent process')).toBeTruthy();
    expect(within(card).queryByText('Benign')).toBeNull();
    expect(within(card).getByText('1 more conclusion at lower confidence')).toBeTruthy();
  });

  it('shows every conclusion of a tie', () => {
    renderInspector({
      root: assessed(
        assessment('benign', 0.8, 'Expected admin tool', 'run-1'),
        assessment('malicious', 0.8, 'Dumps credentials', 'run-2'),
      ),
    });

    const card = verdictCard();
    expect(within(card).getByText('Tied highest confidence')).toBeTruthy();
    for (const text of ['Benign', 'Expected admin tool', 'Malicious', 'Dumps credentials']) {
      expect(within(card).getByText(text)).toBeTruthy();
    }
  });

  const keyFieldPairs = () => {
    const section = within(shownPanel()).queryByRole('region', { name: 'Key subject fields' });
    return section ? fieldPairs(section) : [];
  };
  const HASHES = { md5: 'md5-value', sha1: 'sha1-value', sha256: 'sha256-value' };

  it.each<[string, unknown, string[][]]>([
    ['a process', {
      type: 'process',
      name: 'cmd.exe',
      command: 'cmd.exe /c whoami',
      owner: 'HOST\\alice',
      image: { path: 'C:\\Windows\\cmd.exe', hashes: HASHES },
      parent_info: { pid: 7, exe: 'C:\\httpd.exe', command: '"C:\\httpd.exe" -k run' },
    }, [
      ['Command Line', 'cmd.exe /c whoami'],
      ['Parent', '"C:\\httpd.exe" -k run'],
      ['User', 'HOST\\alice'],
      ['Path', 'C:\\Windows\\cmd.exe'],
      ['Sha256', 'sha256-value'],
    ]],
    ['a process creation in the event log', {
      type: 'eventlog entry',
      entry: {
        SubjectUserName: 'wpadmin',
        NewProcessName: 'C:\\Windows\\cmd.exe',
        CommandLine: 'cmd.exe /s /c "dir"',
        ParentProcessName: 'C:\\httpd.exe',
        TargetUserName: '-',
        EventID: '4688',
      },
    }, [
      ['Command Line', 'cmd.exe /s /c "dir"'],
      ['Parent', 'C:\\httpd.exe'],
      ['User', 'wpadmin'],
      ['Path', 'C:\\Windows\\cmd.exe'],
    ]],
    ['a logon, whose subject is unset in the event log', {
      type: 'eventlog entry',
      entry: { SubjectUserName: '-', TargetUserName: 'alice', EventID: '4624' },
    }, [['User', 'alice']]],
    ['a Sysmon process creation', {
      type: 'eventlog entry',
      entry: { Image: 'C:\\a.exe', CommandLine: 'a.exe', ParentCommandLine: 'b.exe /x', ParentImage: 'C:\\b.exe', User: 'HOST\\bob', Hashes: 'SHA256=abc' },
    }, [
      ['Command Line', 'a.exe'],
      ['Parent', 'b.exe /x'],
      ['User', 'HOST\\bob'],
      ['Path', 'C:\\a.exe'],
      ['Hashes', 'SHA256=abc'],
    ]],
    ['a file with weaker hashes', { type: 'file', path: 'C:\\a.txt', hashes: { md5: 'md5-value', sha1: 'sha1-value' }, owner: null }, [
      ['Path', 'C:\\a.txt'],
      ['Sha1', 'sha1-value'],
    ]],
    ['an AmCache entry', { type: 'AmCache entry', sha1: 'top-sha1', file: { path: 'c:\\a.exe', hashes: HASHES } }, [
      ['Path', 'c:\\a.exe'],
      ['Sha256', 'sha256-value'],
    ]],
    ['a service', { type: 'Windows service', key: 'Services\\x', user: 'LocalSystem', image: { path: 'C:\\x.sys', hashes: HASHES } }, [
      ['User', 'LocalSystem'],
      ['Path', 'C:\\x.sys'],
      ['Sha256', 'sha256-value'],
    ]],
    ['a subject without key fields', { type: 'mutex', mutex: 'Global\\x' }, []],
    ['a list', ['a', 'b'], []],
  ])('shows the key fields of %s', (_, subject, expected) => {
    renderInspector({ root: detail('00000000000000e2', 'subject', { raw_object: JSON.stringify(subject) }) });

    expect(keyFieldPairs()).toEqual(expected);
  });

  it('shows no key fields for a subject that is not JSON', () => {
    renderInspector({ root: detail('00000000000000e3', 'plain', { raw_object: 'not json' }) });

    expect(keyFieldPairs()).toEqual([]);
    expect(within(shownPanel()).getByText('Evidence overview')).toBeTruthy();
  });

  it('shows the entity unless a key field already does', () => {
    const entityShown = (subject: unknown) => {
      renderInspector({
        root: detail('00000000000000e4', 'entity', {
          entity: 'C:\\a.exe -x',
          raw_object: JSON.stringify(subject),
        }),
      });
      const shown = fieldPairs(shownPanel()).some(([label]) => label === 'Entity');
      cleanup();
      return shown;
    };

    expect(entityShown({ command: 'C:\\a.exe -x' })).toBe(false);
    expect(entityShown({ path: 'C:\\a.exe' })).toBe(true);
    expect(entityShown({})).toBe(true);
  });

  const TAGGED = detail('00000000000000e5', 'tagged', {
    tags: ['dropper', 'c2'],
    tag_details: [
      { name: 'dropper', category: 'human' },
      { name: 'c2', category: 'agent', provenance: { run_id: 'run-1', scenario_id: 'triage' } },
    ],
  });

  it('shows the tags of the event, and only an analyst tag can be removed', () => {
    renderInspector({ root: TAGGED });
    const panel = within(shownPanel());

    expect(panel.getByText('dropper')).toBeTruthy();
    expect(panel.getByText('c2')).toBeTruthy();
    expect(panel.getByRole('button', { name: 'Remove tag dropper' })).toBeTruthy();
    expect(panel.queryByRole('button', { name: 'Remove tag c2' })).toBeNull();

    showTab('Subject');
    expect(screen.queryByText('dropper')).toBeNull();
  });

  // Who added an AI tag or bookmark is in a tooltip, which the keyboard
  // reaches too: the tag takes the focus, which shows the tooltip and makes
  // it the tag's description.
  it('shows the provenance of an AI tag and an AI bookmark on keyboard focus', async () => {
    // Tab moves the focus, so the browser shows it (:focus-visible).
    const tabTo = (element: HTMLElement) => {
      fireEvent.keyDown(document.body, { key: 'Tab' });
      act(() => element.focus());
    };
    renderInspector({
      root: {
        ...TAGGED,
        bookmark_categories: ['agent'],
        bookmarks: [{
          event_id: TAGGED.event_id,
          label: '',
          category: 'agent',
          created_at: '2024-01-10T12:00:00Z',
          provenance: { run_id: 'run-2', scenario_id: 'hunt' },
        }],
      },
    });

    const tag = within(shownPanel()).getByText('c2').closest<HTMLElement>('[tabindex="0"]');
    expect(tag).not.toBeNull();
    tabTo(tag!);
    const tagTooltip = await screen.findByRole('tooltip');
    expect(tagTooltip.textContent).toContain('Scenario: triage');
    expect(tag!.getAttribute('aria-describedby')).toBe(tagTooltip.id);

    const bookmark = screen.getByText('AI').closest<HTMLElement>('[tabindex="0"]');
    expect(bookmark).not.toBeNull();
    tabTo(bookmark!);
    await waitFor(() => expect(screen.getByRole('tooltip').textContent).toContain('Scenario: hunt'));
  });

  // A placeholder disappears once text is typed and is no label: the tag and
  // comment fields carry their own names.
  it('names the tag and comment fields', () => {
    renderInspector({ root: TAGGED });
    fireEvent.click(screen.getByRole('tab', { name: /Comments/ }));

    expect(screen.getByRole('textbox', { name: 'Add a tag' })).toBe(tagBox());
    expect(screen.getByRole('textbox', { name: 'Add a comment' })).toBe(commentBox());
  });

  it('says why a tag could not be removed', async () => {
    const removed: string[] = [];
    removeTag = (tag) => {
      removed.push(tag);
      throw new Error('Tag could not be removed: the case changed');
    };
    renderInspector({ root: TAGGED });

    fireEvent.click(screen.getByRole('button', { name: 'Remove tag dropper' }));

    expect((await screen.findByRole('alert')).textContent).toBe('Tag could not be removed: the case changed');
    expect(removed).toEqual(['dropper']);
  });

  it('copies the tags with the overview', async () => {
    const copied: string[] = [];
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: async (text: string) => { copied.push(text); } },
      configurable: true,
    });
    try {
      renderInspector({ root: TAGGED });
      await act(async () => { fireEvent.click(copyButton()); });

      expect(copied[0].split('\n')).toContain('Tags: dropper, c2');
    } finally {
      delete (navigator as { clipboard?: unknown }).clipboard;
    }
  });
});

describe('DetailPane collapsed sections', () => {
  // A Sigma finding as THOR writes it, with rule details.
  const sigmaReasons = (ruleName: string) => JSON.stringify([{
    type: 'reason',
    summary: `Sigma rule ${ruleName}`,
    signature: { score: 70, origin: 'internal', kind: 'Sigma Rule', rule_name: ruleName, author: 'Analyst' },
    matched: [{ data: '1116', field: '/EventID' }],
  }]);
  const IMPLANT_TARGET = 'implant-object';
  const DROPPER = detail('00000000000000e1', 'dropper', {
    raw_reasons: sigmaReasons('Dropper_Rule'),
    raw_references: JSON.stringify([{ target_id: IMPLANT_TARGET, relation_name: 'drops' }]),
  });
  const IMPLANT = detail('00000000000000f2', 'implant', { raw_reasons: sigmaReasons('Implant_Rule') });
  const ruleDetails = () => within(shownPanel()).getByText('Rule details').closest('details')!;
  const shownFinding = () => ({
    rule: shownPanel().querySelector('.reason-rule-name')?.textContent,
    open: ruleDetails().open,
  });

  beforeEach(() => {
    DETAILS[IMPLANT.event_id] = IMPLANT;
  });
  afterEach(() => {
    delete DETAILS[IMPLANT.event_id];
  });

  it('starts each event with its findings closed', async () => {
    // The lookup of the dropper's reference waits until the test answers it.
    let answer!: () => void;
    const answered = new Promise<void>((resolve) => {
      answer = resolve;
    });
    vi.stubGlobal('fetch', vi.fn(async () => {
      await answered;
      const body: ReferenceTargetResponse = { target_id: IMPLANT_TARGET, events: [IMPLANT], has_more: false };
      return new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
    }));
    renderInspector({ root: DROPPER });

    // The analyst follows the reference and reads the dropper's findings
    // while it is looked up, so the dropper stays on Reasons.
    showTab('Refs');
    fireEvent.click(screen.getByRole('button', { name: `Open referenced object ${IMPLANT_TARGET}` }));
    showTab('Reasons');
    expect(shownFinding()).toEqual({ rule: 'Dropper_Rule', open: false });
    await act(async () => answer());
    await screen.findByRole('button', { name: 'Back to dropper' });

    // The implant's rule details are opened, and Back returns to the dropper.
    showTab('Reasons');
    ruleDetails().open = true;
    fireEvent.click(screen.getByRole('button', { name: 'Back to dropper' }));
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Back to dropper' })).toBeNull());

    expect(screen.getByRole('tab', { selected: true }).textContent).toBe('Reasons');
    expect(shownFinding()).toEqual({ rule: 'Dropper_Rule', open: false });
  });

  it('keeps them open when the shown event reloads', () => {
    // App reloads the shown event after a tag, comment or bookmark.
    const pane = (event: EventDetail) => (
      <MantineProvider theme={theme} defaultColorScheme="dark">
        <DetailPane
          event={event}
          comparedHostnames={[]}
          tagInputRef={createRef<HTMLInputElement>() as React.RefObject<HTMLInputElement>}
          onClose={() => {}}
          onAddTag={() => {}}
          onRemoveTag={() => {}}
          onAddComment={() => {}}
          onToggleBookmark={() => {}}
          onShowRelatedLocation={() => {}}
          onShowRelatedTime={() => {}}
          onShowRelatedElement={() => {}}
          onSelectRelatedEvent={() => {}}
        />
      </MantineProvider>
    );
    const { rerender } = render(pane(DROPPER));
    showTab('Reasons');
    ruleDetails().open = true;

    rerender(pane({ ...DROPPER, tags: ['dropper'] }));

    expect(shownFinding()).toEqual({ rule: 'Dropper_Rule', open: true });
  });
});

// The Timeline shows the event table and the filters' score slider next to
// the details pane, whose Back keys listen on the whole document.
function renderTimelineControls() {
  return render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <EventTable
        events={[LOADER, PAYLOAD]}
        selectedEventId={PAYLOAD.event_id}
        loading={false}
        loadingMore={false}
        hasMore={false}
        filters={DEFAULT_FILTERS}
        sortMode="time-desc"
        exclusionFilters={[]}
        onSelectEvent={() => {}}
        onLoadMore={() => {}}
        onSortModeChange={() => {}}
        caseStorageKey="case"
        multiHost={false}
        comparedHostnames={[]}
        hostnameAvailable={false}
        semanticTimeAvailable={false}
        recordRoleSemanticsAvailable={false}
        observationTimeAvailable={false}
        observationFocused={false}
        standardLog={false}
      />
      <Slider thumbLabel="Minimum score" defaultValue={50} step={5} />
    </MantineProvider>,
  );
}

describe('DetailPane Back keys', () => {
  const backShown = () => Boolean(screen.queryByRole('button', { name: 'Back to loader' }));

  it.each([
    ['a column-resize separator', () => screen.getByRole('separator', { name: 'Resize Title column' }), '210'],
    ['a slider', () => screen.getByRole('slider', { name: 'Minimum score' }), '45'],
  ])('leaves ArrowLeft and Escape to %s while a reference is open', async (_name, control, narrowed) => {
    // The event table keeps its column widths there.
    window.localStorage.clear();
    renderInspector();
    await followReferenceToPayload();
    renderTimelineControls();
    act(() => control().focus());

    fireEvent.keyDown(control(), { key: 'ArrowLeft' });
    const afterArrowLeft = { back: backShown(), value: control().getAttribute('aria-valuenow') };
    fireEvent.keyDown(control(), { key: 'Escape' });
    expect({ afterArrowLeft, backAfterEscape: backShown() }).toEqual({
      afterArrowLeft: { back: true, value: narrowed },
      backAfterEscape: true,
    });

    // Outside a control, ArrowLeft still goes back.
    act(() => control().blur());
    fireEvent.keyDown(document.body, { key: 'ArrowLeft' });
    await waitFor(() => expect(backShown()).toBe(false));
  });
});

describe('DetailPane copy', () => {
  let clipboardWrites: string[];

  function stubClipboard(writeText: (text: string) => Promise<void> = async (text) => { clipboardWrites.push(text); }) {
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
  }

  async function copyShownTab() {
    await act(async () => { fireEvent.click(copyButton()); });
    return clipboardWrites[clipboardWrites.length - 1];
  }

  beforeEach(() => {
    clipboardWrites = [];
    stubClipboard();
  });

  afterEach(() => {
    delete (navigator as { clipboard?: unknown }).clipboard;
  });

  it('copies what the shown tab shows', async () => {
    renderInspector({ root: RICH });
    const copied: Record<string, string | undefined> = {};
    const tabs: Array<[string, string | RegExp]> = [
      ['overview', 'Overview'],
      ['assessments', /Assessments/],
      ['comments', /Comments/],
      ['subject', 'Subject'],
      ['reasons', 'Reasons'],
      ['refs', 'Refs'],
      ['raw', 'Raw JSON'],
    ];
    for (const [key, name] of tabs) {
      showTab(name);
      copied[key] = await copyShownTab();
    }

    expect(copied).toEqual({
      overview: [
        'AI verdict: malicious, 85% confidence',
        'AI summary: Loader drops an implant',
        'Path: C:\\Temp\\implant.exe',
        'Sha256: def',
        'Type: file',
        'Timeline time: 2024-01-10T12:00:00.000Z',
        'Time kind: Modified (MODIFIED)',
        'Time basis: file_mtime',
        'Observed at: 2024-01-10 12:05:00 UTC',
        'Record role: finding',
        'Hostname: host1',
        'Module: Filescan',
        'Scan ID: scan-1',
        'Source scan status: partial',
        'First record received: 2024-01-10 12:01:00 UTC',
        'Last record received: 2024-01-10 12:02:00 UTC',
        'Source: thor.jsonl:42',
        'Entity: C:\\Temp\\implant.exe',
        `Object ID: object-${RICH_ID}`,
      ].join('\n'),
      assessments: [
        'Verdict: malicious',
        'Confidence: 85%',
        'Summary: Loader drops an implant',
        'Scenario: triage',
        'Run: run-1',
        'Provider: test',
        'Model: model-1',
        'Assessed at: 2024-03-05 09:00:00 UTC',
        `Evidence event IDs: ${PAYLOAD.event_id}`,
      ].join('\n'),
      comments: [
        'Analyst, 2024-03-05 07:08:09 UTC (comment #4)',
        RICH.comments![0].comment,
        '',
        'AI agent, 2024-03-05 08:00:00 UTC (comment #5)',
        'Likely a **dropper**.\n\n> quoted [source](https://example.com/s/5)',
      ].join('\n'),
      subject: pretty(RICH.raw_object!),
      reasons: pretty(RICH.raw_reasons!),
      refs: pretty(RICH.raw_references!),
      raw: pretty(RICH.raw_record!),
    });
    expect(copyButton().getAttribute('aria-label')).toBe('Copied evidence details');
  });

  it('copies stored text that is not JSON as it is, and offers no copy of an empty tab', async () => {
    renderInspector({
      root: detail('00000000000000e5', 'sparse', {
        raw_object: 'not json',
        raw_reasons: '[]',
        raw_record: '  ',
      }),
    });
    const copied: Record<string, string | false | undefined> = {};
    const tabs: Array<[string, string | RegExp]> = [
      ['overview', 'Overview'],
      ['comments', /Comments/],
      ['subject', 'Subject'],
      ['reasons', 'Reasons'],
      ['raw', 'Raw JSON'],
    ];
    for (const [key, name] of tabs) {
      showTab(name);
      copied[key] = copyButton().disabled ? false : await copyShownTab();
    }

    expect(copied).toEqual({
      overview: expect.stringMatching(/^Type: file\n/),
      comments: false,
      subject: 'not json',
      reasons: '[]',
      raw: false,
    });
  });

  it('offers no copy of an empty subject or a missing raw record', () => {
    renderInspector({ root: detail('00000000000000e6', 'legacy', { raw_object: '' }) });

    showTab('Subject');
    expect(copyButton().disabled).toBe(true);
    showTab('Raw JSON');
    expect(copyButton().disabled).toBe(true);
  });

  it('says when the details could not be copied', async () => {
    stubClipboard(async () => { throw new Error('denied'); });
    renderInspector({ root: RICH });

    await copyShownTab();

    expect(screen.getByRole('alert').textContent)
      .toBe('The details could not be copied automatically. Select and copy them manually.');
    expect(copyButton().getAttribute('aria-label')).toBe('Copy evidence details');
  });
});

describe('DetailPane annotation fields', () => {
  it('keeps typed text while another tab is shown', () => {
    renderInspector();
    typeDrafts('Drops the payload', 'dropper');

    showTab('Raw JSON');
    showTab(/Comments/);

    expect({ comment: commentBox().value, tag: tagBox().value })
      .toEqual({ comment: 'Drops the payload', tag: 'dropper' });
  });

  it('adds a trimmed tag on Enter or Add and empties the field', async () => {
    renderInspector();

    fireEvent.change(tagBox(), { target: { value: '  dropper ' } });
    fireEvent.keyDown(tagBox(), { key: 'Enter' });
    await waitFor(() => expect(tagBox().value).toBe(''));
    fireEvent.change(tagBox(), { target: { value: 'loader' } });
    fireEvent.click(screen.getByRole('button', { name: 'Add' }));
    await waitFor(() => expect(tagBox().value).toBe(''));
    fireEvent.change(tagBox(), { target: { value: '   ' } });
    fireEvent.keyDown(tagBox(), { key: 'Enter' });

    expect(tags).toEqual([
      { eventId: LOADER.event_id, text: 'dropper' },
      { eventId: LOADER.event_id, text: 'loader' },
    ]);
  });

  it('adds a quick tag at once and closes the quick tags', () => {
    renderInspector();

    addQuickTag('IOC');

    expect(tags).toEqual([{ eventId: LOADER.event_id, text: 'IOC' }]);
    expect(quickTagsDialog()).toBeNull();
  });

  it('says why a quick tag was rejected', async () => {
    saveTag = () => { throw new Error('Tag is longer than 64 bytes'); };
    renderInspector();

    addQuickTag('IOC');

    expect((await screen.findByRole('alert')).textContent).toBe('Tag is longer than 64 bytes');
  });

  it('keeps the tag controls on one row, with the quick tags behind a button', () => {
    renderInspector();
    const row = tagBox().closest<HTMLElement>('.mantine-Group-root')!;

    expect(row.style.getPropertyValue('--group-wrap')).toBe('nowrap');
    expect(row.parentElement?.childElementCount).toBe(1);
    expect(within(row).getAllByRole('button').map((button) => button.getAttribute('aria-label') || button.textContent))
      .toEqual(['Add', 'Quick tags', 'Verdict', 'Add human bookmark']);
    expect(quickTagsDialog()).toBeNull();
    expect(screen.queryByRole('button', { name: 'IOC' })).toBeNull();

    fireEvent.click(quickTagsButton());

    // The verdicts (suspicious, benign, false-positive) are in the Verdict menu.
    expect(within(quickTagsDialog()!).getAllByRole('button').map((button) => button.textContent)).toEqual([
      'IOC',
      'lateral-movement',
      'persistence',
      'exfiltration',
      'needs-review',
    ]);
  });

  it('offers as quick tags only those the event does not have', () => {
    const allTags = ['IOC', 'lateral-movement', 'persistence', 'exfiltration', 'needs-review'];
    renderInspector({ root: detail('00000000000000e6', 'tagged', { tags: ['persistence', 'IOC'] }) });
    fireEvent.click(quickTagsButton());
    expect(within(quickTagsDialog()!).getAllByRole('button').map((button) => button.textContent))
      .toEqual(allTags.filter((tag) => tag !== 'persistence' && tag !== 'IOC'));
    cleanup();

    renderInspector({ root: detail('00000000000000e7', 'all-tagged', { tags: allTags }) });
    expect(quickTagsButton().disabled).toBe(true);
  });

  it('leaves Escape in the quick tags to them', () => {
    const onCloseDetail = vi.fn();
    renderHook(() => useKeyboard({
      onNext: () => {},
      onPrev: () => {},
      onToggleBookmark: () => {},
      onFocusSearch: () => {},
      onFocusTag: () => {},
      onOpenDetail: () => {},
      onCloseDetail,
      onClearBrushSelection: () => {},
      onAddEntityToExclusion: () => {},
      onAddPathToExclusion: () => {},
      onClearSearch: () => {},
    }));
    renderInspector();
    quickTagsButton().focus();
    fireEvent.click(quickTagsButton());

    // The dialog itself has the focus after a click on its background.
    fireEvent.keyDown(quickTagsDialog()!, { key: 'Escape' });

    expect(quickTagsDialog()).toBeNull();
    expect(onCloseDetail).not.toHaveBeenCalled();
    expect(document.activeElement).toBe(quickTagsButton());
  });

  it('adds a trimmed comment and offers Add Comment only for text', async () => {
    renderInspector();
    showTab(/Comments/);

    expect(addCommentButton().disabled).toBe(true);
    fireEvent.change(commentBox(), { target: { value: '   ' } });
    expect(addCommentButton().disabled).toBe(true);
    fireEvent.change(commentBox(), { target: { value: ' Drops the payload\n' } });
    expect(addCommentButton().disabled).toBe(false);
    fireEvent.click(addCommentButton());
    await waitFor(() => expect(commentBox().value).toBe(''));

    expect(comments).toEqual([{ eventId: LOADER.event_id, text: 'Drops the payload' }]);
  });

  it('says why a tag was rejected until the text changes', async () => {
    saveTag = () => { throw new Error('Tag is longer than 64 bytes'); };
    renderInspector();

    fireEvent.change(tagBox(), { target: { value: 'dropper' } });
    fireEvent.keyDown(tagBox(), { key: 'Enter' });

    expect((await screen.findByRole('alert')).textContent).toBe('Tag is longer than 64 bytes');
    expect(tagBox().value).toBe('dropper');
    expect(tagBox().getAttribute('aria-invalid')).toBe('true');
    fireEvent.change(tagBox(), { target: { value: 'droppe' } });
    expect(screen.queryByRole('alert')).toBeNull();
    expect(tagBox().getAttribute('aria-invalid')).toBe('false');
  });

  it('says why a comment was rejected until the text changes', async () => {
    saveComment = () => { throw new Error('Comment is longer than 10000 characters'); };
    renderInspector();
    showTab(/Comments/);

    fireEvent.change(commentBox(), { target: { value: 'Drops the payload' } });
    fireEvent.click(addCommentButton());

    expect((await screen.findByRole('alert')).textContent).toBe('Comment is longer than 10000 characters');
    expect(commentBox().value).toBe('Drops the payload');
    expect(commentBox().getAttribute('aria-invalid')).toBe('true');
    fireEvent.change(commentBox(), { target: { value: 'Drops the payload.' } });
    expect(screen.queryByRole('alert')).toBeNull();
    expect(commentBox().getAttribute('aria-invalid')).toBe('false');
  });

  it('gives App the tag field for its keyboard shortcut', () => {
    const tagInputRef = createRef<HTMLInputElement>() as React.RefObject<HTMLInputElement>;
    renderInspector({ tagInputRef });

    expect(tagInputRef.current).toBe(tagBox());
  });
});

describe('DetailPane case verdict', () => {
  it('confirms or dismisses the event from the Verdict menu', () => {
    renderInspector();

    chooseVerdict('Confirm as suspicious');
    expect(verdictMenu()).toBeNull();
    chooseVerdict('Confirm as malicious');
    chooseVerdict('Dismiss as False positive');
    chooseVerdict('Dismiss as Benign / expected');

    expect(decisions).toEqual([
      { eventId: LOADER.event_id, decision: { disposition: 'confirmed', reason: 'suspicious' } },
      { eventId: LOADER.event_id, decision: { disposition: 'confirmed', reason: 'malicious' } },
      { eventId: LOADER.event_id, decision: { disposition: 'dismissed', reason: 'false_positive' } },
      { eventId: LOADER.event_id, decision: { disposition: 'dismissed', reason: 'benign_expected' } },
    ]);
  });

  it('lists the confirmations and every dismissal reason, as the Case view does', () => {
    renderInspector();
    fireEvent.click(verdictButton());

    expect(within(verdictMenu()!).getAllByRole('menuitem').map((item) => item.getAttribute('aria-label'))).toEqual([
      'Confirm as malicious',
      'Confirm as suspicious',
      'Dismiss as Not relevant',
      'Dismiss as Incorrect AI interpretation',
      'Dismiss as False positive',
      'Dismiss as Benign / expected',
      'Dismiss as Duplicate',
      'Dismiss as Out of scope',
      'Dismiss as Other',
    ]);
  });

  it('shows the current verdict and withdraws or restores it', () => {
    renderInspector({ root: decided('00000000000000c1', { disposition: 'confirmed', reason: 'malicious' }) });
    expect(verdictButton().getAttribute('aria-label')).toBe('Verdict: Confirmed malicious');
    // Choosing the current verdict again changes nothing.
    chooseVerdict('Confirm as malicious');
    chooseVerdict('Withdraw confirmation');
    cleanup();

    renderInspector({ root: decided('00000000000000c2', { disposition: 'dismissed', reason: 'false_positive' }) });
    expect(verdictButton().getAttribute('aria-label')).toBe('Verdict: Dismissed · False positive');
    chooseVerdict('Restore to case');
    cleanup();

    // A withdrawn decision leaves the event without a verdict.
    renderInspector({ root: decided('00000000000000c3', { disposition: 'active' }) });
    expect(verdictButton().getAttribute('aria-label')).toBe('Verdict');
    fireEvent.click(verdictButton());
    expect(within(verdictMenu()!).queryByRole('menuitem', { name: 'Restore to case' })).toBeNull();

    expect(decisions).toEqual([
      { eventId: '00000000000000c1', decision: null },
      { eventId: '00000000000000c2', decision: null },
    ]);
  });

  it('says why a verdict was not saved', async () => {
    saveDecision = () => { throw new Error('The case changed in another tab'); };
    renderInspector();

    chooseVerdict('Confirm as malicious');

    expect((await screen.findByRole('alert')).textContent).toBe('The case changed in another tab');
  });

  it('leaves Escape in the Verdict menu to it', () => {
    const onCloseDetail = vi.fn();
    renderHook(() => useKeyboard({
      onNext: () => {},
      onPrev: () => {},
      onToggleBookmark: () => {},
      onFocusSearch: () => {},
      onFocusTag: () => {},
      onOpenDetail: () => {},
      onCloseDetail,
      onClearBrushSelection: () => {},
      onAddEntityToExclusion: () => {},
      onAddPathToExclusion: () => {},
      onClearSearch: () => {},
    }));
    renderInspector();
    verdictButton().focus();
    fireEvent.click(verdictButton());

    fireEvent.keyDown(verdictMenu()!, { key: 'Escape' });

    expect(verdictMenu()).toBeNull();
    expect(onCloseDetail).not.toHaveBeenCalled();
    expect(document.activeElement).toBe(verdictButton());
  });
});

describe('DetailPane comment deletion', () => {
  const comment = (id: number, text: string, overrides: Partial<Comment> = {}): Comment => ({
    id,
    event_id: '00000000000000d4',
    comment: text,
    category: 'human',
    created_at: '2024-03-05T07:08:09Z',
    ...overrides,
  });
  const COMMENTED = detail('00000000000000d4', 'commented', {
    comments: [
      comment(1, 'Analyst note'),
      comment(2, '[AI agent] Run note', { category: 'agent', provenance: { run_id: 'run-1', scenario_id: 'triage' } }),
      comment(3, '[AI agent] Client note', { category: 'agent' }),
    ],
  });
  const deleteButtons = () => screen.queryAllByRole('button', { name: /^Delete comment/ })
    .map((button) => button.getAttribute('aria-label'));

  // Undoing an AI run withdraws its comments; an AI comment that no run
  // wrote has no such undo.
  it('offers deletion of every comment but an AI run\'s', () => {
    const deleted: number[] = [];
    deleteComment = (target) => { deleted.push(target.id); };
    renderInspector({ root: COMMENTED, deletable: true });
    showTab(/Comments/);

    expect(deleteButtons()).toEqual(['Delete comment #1', 'Delete comment #3']);
    fireEvent.click(screen.getByRole('button', { name: 'Delete comment #3' }));
    expect(deleted).toEqual([3]);
  });

  it('offers no deletion without a handler', () => {
    renderInspector({ root: COMMENTED });
    showTab(/Comments/);

    expect(deleteButtons()).toEqual([]);
  });

  it('says why a comment could not be deleted', async () => {
    deleteComment = () => { throw new Error('comment not found'); };
    renderInspector({ root: COMMENTED, deletable: true });
    showTab(/Comments/);

    fireEvent.click(screen.getByRole('button', { name: 'Delete comment #1' }));

    expect((await screen.findByRole('alert')).textContent).toBe('comment not found');
  });

  // The delete handler is stable, so the memoized cards keep their Markdown.
  it('parses no comment again when the pane renders again', async () => {
    Object.defineProperty(navigator, 'clipboard', { value: { writeText: async () => {} }, configurable: true });
    try {
      renderInspector({ root: COMMENTED, deletable: true });
      showTab(/Comments/);

      // The Copy click renders the pane again to say "Copied".
      const copying = await countRenderWorkAsync(() => act(async () => { fireEvent.click(copyButton()); }));

      expect(copyButton().getAttribute('aria-label')).toBe('Copied evidence details');
      expect(copying.markdown).toBe(0);
    } finally {
      delete (navigator as { clipboard?: unknown }).clipboard;
    }
  });
});

describe('DetailPane render work', () => {
  it('parses no comment and formats no record while a tag or comment is typed', () => {
    renderInspector({ root: RICH });
    showTab(/Comments/);
    const typingOnComments = countRenderWork(() => {
      fireEvent.change(commentBox(), { target: { value: 'Drops' } });
      fireEvent.change(tagBox(), { target: { value: 'd' } });
    });
    showTab('Raw JSON');
    const typingOnRaw = countRenderWork(() => {
      fireEvent.change(tagBox(), { target: { value: 'dr' } });
    });

    expect({ typingOnComments, typingOnRaw }).toEqual({
      typingOnComments: { markdown: 0, prettified: 0, highlighted: 0 },
      typingOnRaw: { markdown: 0, prettified: 0, highlighted: 0 },
    });
  });

  it('builds only the tab that is shown', () => {
    const opening = countRenderWork(() => renderInspector({ root: RICH }));
    const shown = shownPanel();
    const hiddenPanels = screen.getAllByRole('tabpanel', { hidden: true }).filter((panel) => panel !== shown);

    expect(opening).toEqual({ markdown: 0, prettified: 0, highlighted: 0 });
    expect(hiddenPanels.map((panel) => panel.childElementCount)).toEqual([0, 0, 0, 0, 0, 0]);
  });

  it('pretty-prints the raw record for Copy only when Copy is clicked', async () => {
    const copied: string[] = [];
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: async (text: string) => { copied.push(text); } },
      configurable: true,
    });
    try {
      renderInspector({ root: RICH });

      const showingRaw = countRenderWork(() => showTab('Raw JSON'));
      const copying = await countRenderWorkAsync(() => act(async () => { fireEvent.click(copyButton()); }));

      expect({ showingRaw, copying }).toEqual({
        showingRaw: { markdown: 0, prettified: 0, highlighted: 1 },
        copying: { markdown: 0, prettified: 1, highlighted: 0 },
      });
      expect(copied).toEqual([pretty(RICH.raw_record!)]);
    } finally {
      delete (navigator as { clipboard?: unknown }).clipboard;
    }
  });

  it('parses no comment again when the pane renders again', async () => {
    Object.defineProperty(navigator, 'clipboard', { value: { writeText: async () => {} }, configurable: true });
    try {
      renderInspector({ root: RICH });
      showTab(/Comments/);

      // The Copy click renders the pane again to say "Copied".
      const copying = await countRenderWorkAsync(() => act(async () => { fireEvent.click(copyButton()); }));

      expect(copyButton().getAttribute('aria-label')).toBe('Copied evidence details');
      expect(copying).toEqual({ markdown: 0, prettified: 0, highlighted: 0 });
    } finally {
      delete (navigator as { clipboard?: unknown }).clipboard;
    }
  });
});

describe('CompactDetailDrawer', () => {
  const drawer = () => screen.queryByRole('dialog', { name: 'Evidence details' });

  async function openDrawer() {
    renderInspector({ compact: true, initiallyOpen: false });
    const opener = screen.getByRole('button', { name: 'Open details' });
    opener.focus();
    fireEvent.click(opener);
    const dialog = await screen.findByRole('dialog', { name: 'Evidence details' });
    // Let a deferred initial focus run before the test moves focus itself.
    await act(() => new Promise((resolve) => setTimeout(resolve, 0)));
    return { opener, dialog };
  }

  it('moves focus into the drawer and back to where it was on close', async () => {
    const { opener, dialog } = await openDrawer();
    expect(dialog.contains(document.activeElement)).toBe(true);

    fireEvent.keyDown(document.activeElement || document.body, { key: 'Escape' });

    expect(drawer()).toBeNull();
    expect(document.activeElement).toBe(opener);
  });

  it('closes on Escape outside text fields and menus', async () => {
    await openDrawer();

    fireEvent.keyDown(screen.getByRole('tab', { name: 'Overview' }), { key: 'Escape' });

    expect(drawer()).toBeNull();
  });

  it('keeps the drawer and the drafts when Escape is pressed in a text field', async () => {
    await openDrawer();
    typeDrafts('Drops the payload', 'dropper');

    fireEvent.keyDown(commentBox(), { key: 'Escape' });
    expect(drawer()).not.toBeNull();
    fireEvent.keyDown(tagBox(), { key: 'Escape' });
    expect(drawer()).not.toBeNull();

    expect({ comment: commentBox().value, tag: tagBox().value })
      .toEqual({ comment: 'Drops the payload', tag: 'dropper' });
  });

  it('closes only the open context menu on Escape', async () => {
    await openDrawer();
    fireEvent.contextMenu(screen.getByText('loader'));
    const menu = await screen.findByRole('menu');

    fireEvent.keyDown(menu, { key: 'Escape' });

    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull());
    expect(drawer()).not.toBeNull();
  });

  it('leaves an Escape that another handler already took', async () => {
    await openDrawer();
    const takeEscape = (event: KeyboardEvent) => event.preventDefault();
    document.addEventListener('keydown', takeEscape, true);

    try {
      fireEvent.keyDown(screen.getByRole('tab', { name: 'Overview' }), { key: 'Escape' });
    } finally {
      document.removeEventListener('keydown', takeEscape, true);
    }

    expect(drawer()).not.toBeNull();
  });

  // jsdom does not move focus on Tab: a key whose default action is not
  // prevented would leave the drawer in a browser.
  it('keeps Tab inside the drawer', async () => {
    await openDrawer();
    const focusedControl = () => {
      const focused = document.activeElement;
      return focused?.getAttribute('aria-label') || focused?.textContent || focused?.tagName;
    };
    const last = screen.getByRole('button', { name: 'Add human bookmark' });

    last.focus();
    const tabLeaves = fireEvent.keyDown(last, { key: 'Tab' });
    expect({ tabLeaves, focused: focusedControl() })
      .toEqual({ tabLeaves: false, focused: 'Close evidence details' });

    const shiftTabLeaves = fireEvent.keyDown(document.activeElement || document.body, { key: 'Tab', shiftKey: true });
    expect({ shiftTabLeaves, focused: focusedControl() })
      .toEqual({ shiftTabLeaves: false, focused: 'Add human bookmark' });
  });

  // Mantine's popovers sit below this dialog when they are in a portal.
  it('opens the quick tags inside the drawer and keeps focus in them', async () => {
    const { dialog } = await openDrawer();
    quickTagsButton().focus();
    fireEvent.click(quickTagsButton());
    const quickTags = quickTagsDialog()!;
    expect(dialog.contains(quickTags)).toBe(true);
    await waitFor(() => expect(quickTags.contains(document.activeElement)).toBe(true));

    const buttons = within(quickTags).getAllByRole('button');
    const last = buttons[buttons.length - 1];
    last.focus();
    const tabLeaves = fireEvent.keyDown(last, { key: 'Tab' });

    expect({ tabLeaves, focused: document.activeElement }).toEqual({ tabLeaves: false, focused: buttons[0] });
  });

  it('opens the Verdict menu inside the drawer', async () => {
    const { dialog } = await openDrawer();
    fireEvent.click(verdictButton());

    expect(dialog.contains(verdictMenu())).toBe(true);
    fireEvent.click(within(verdictMenu()!).getByRole('menuitem', { name: 'Confirm as suspicious' }));
    expect(decisions).toEqual([{ eventId: LOADER.event_id, decision: { disposition: 'confirmed', reason: 'suspicious' } }]);
    expect(drawer()).not.toBeNull();
  });

  it('closes only the quick tags on Escape and returns to their button', async () => {
    await openDrawer();
    quickTagsButton().focus();
    fireEvent.click(quickTagsButton());
    const quickTags = quickTagsDialog()!;
    await waitFor(() => expect(quickTags.contains(document.activeElement)).toBe(true));

    fireEvent.keyDown(document.activeElement!, { key: 'Escape' });

    expect(quickTagsDialog()).toBeNull();
    expect(drawer()).not.toBeNull();
    expect(document.activeElement).toBe(quickTagsButton());
  });

  it('returns to the quick tags button after a quick tag is added', async () => {
    await openDrawer();
    quickTagsButton().focus();
    addQuickTag('persistence');

    expect(tags).toEqual([{ eventId: LOADER.event_id, text: 'persistence' }]);
    expect(drawer()).not.toBeNull();
    expect(document.activeElement).toBe(quickTagsButton());
  });

  // App's timeline shortcuts listen on the whole document.
  it.each([
    ['the drawer', () => screen.getByRole('dialog', { name: 'Evidence details' })],
    ['a tab in it', () => screen.getByRole('tab', { name: 'Overview' })],
    ['the page', () => document.body],
  ])('runs only the shortcuts for the shown event from %s', async (_, target) => {
    const shortcuts = {
      onNext: vi.fn(),
      onPrev: vi.fn(),
      onToggleBookmark: vi.fn(),
      onFocusSearch: vi.fn(),
      onFocusTag: vi.fn(),
      onOpenDetail: vi.fn(),
      onCloseDetail: vi.fn(),
      onClearBrushSelection: vi.fn(),
      onAddEntityToExclusion: vi.fn(),
      onAddPathToExclusion: vi.fn(),
      onClearSearch: vi.fn(),
    };
    renderHook(() => useKeyboard(shortcuts));
    await openDrawer();

    // Escape closes the drawer itself (see above).
    const ran: Record<string, string[]> = {};
    for (const key of ['j', 'ArrowDown', 'k', 'ArrowUp', 'b', '/', 't', 'd', 'f', 'p', 'c', 'Enter', 'ArrowRight', 'ArrowLeft']) {
      for (const shortcut of Object.values(shortcuts)) shortcut.mockClear();
      fireEvent.keyDown(target(), { key });
      const handlers = Object.entries(shortcuts)
        .filter(([, shortcut]) => shortcut.mock.calls.length > 0)
        .map(([name]) => name);
      if (handlers.length) ran[key] = handlers;
    }

    expect(ran).toEqual({ b: ['onToggleBookmark'], t: ['onFocusTag'] });
    expect(drawer()).not.toBeNull();
  });

  it('keeps focus in the drawer when the focused control goes away', async () => {
    const { dialog } = await openDrawer();
    fireEvent.click(screen.getByRole('tab', { name: 'Refs' }));
    const openReference = screen.getByRole('button', { name: `Open referenced object ${PAYLOAD_TARGET}` });
    openReference.focus();

    // The payload has no references, so its pane has no Refs tab.
    fireEvent.click(openReference);
    await screen.findByRole('button', { name: 'Back to loader' });
    expect(openReference.isConnected).toBe(false);
    expect(document.activeElement).toBe(dialog);

    fireEvent.keyDown(dialog, { key: 'Tab' });
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Close evidence details' }));
  });
});
