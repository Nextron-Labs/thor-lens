// @vitest-environment jsdom
import { useState, type ReactNode } from 'react';
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ViewMode } from '../App';
import type { CaseMeta, MCPInfo } from '../api/types';
import { PageShell } from '../components/PageShell';
import { theme } from '../theme';
import { WATCH_MS } from './GuidedTour';
import { SEEN_TOURS_KEY } from './seenTours';
import { stubLayout } from './tourTestLayout';
import { TOURS, tourAnchor, type TourAnchor } from './tours';

// The tours in the frame every view of a case shares: the real toolbar, the
// real status bar with "Tour", and stand-ins for the parts of the views. The
// test of the whole App walks the Timeline's tour over the real Timeline.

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

beforeEach(() => {
  window.localStorage.clear();
  vi.useFakeTimers();
  stubLayout();
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

const META = { case_name: 'case1' } as CaseMeta;
const MCP_INFO = { enabled: true, available: true, active_case: 'case1', case_activation_id: 'act-1' } as MCPInfo;

const TIMELINE_PARTS: TourAnchor[] = ['timeline-histogram', 'timeline-filters', 'timeline-table', 'timeline-shortcuts'];
const DETAILS_PARTS: TourAnchor[] = ['details-related', 'details-tabs', 'details-annotate'];

function Parts({ anchors }: { anchors: TourAnchor[] }) {
  return <>{anchors.map((anchor) => <div key={anchor} {...tourAnchor(anchor)}>{anchor}</div>)}</>;
}

// A case with the Timeline and the Case view. "Open details" opens the
// details of an event, "Open the Reasons tab" a finding with "Mute this
// rule", and "Open a dialog" a dialog of the view. With `mutedRules` the
// status bar has its "Muted rules" item, as it has in the App.
function Harness({ view: firstView = 'timeline', parts = TIMELINE_PARTS, mutedRules = false, children }: {
  view?: ViewMode;
  parts?: TourAnchor[];
  mutedRules?: boolean;
  children?: ReactNode;
}) {
  const [view, setView] = useState<ViewMode>(firstView);
  const [details, setDetails] = useState(false);
  const [finding, setFinding] = useState(false);
  const [dialog, setDialog] = useState(false);
  return (
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <PageShell
        currentView={view}
        meta={META}
        mcpInfo={MCP_INFO}
        uiConfig={{ timeline_min_date: '2020-01-01', timeline_future_days: 1 }}
        exclusionFilters={[]}
        settingsOpen={false}
        undoNotice={null}
        onNavigate={setView}
        onRefreshServiceState={async () => {}}
        onCloseCase={async () => {}}
        onSwitchCase={async () => {}}
        onSettingsOpenChange={vi.fn()}
        onSaveSettings={vi.fn()}
        onRemoveExclusionFilter={vi.fn()}
        onClearAllTags={vi.fn()}
        onDismissUndo={vi.fn()}
        mutedRules={mutedRules ? { count: 0, paused: false } : undefined}
        onOpenMutedRules={mutedRules ? vi.fn() : undefined}
      >
        {view === 'timeline' ? <Parts anchors={parts} /> : null}
        {view === 'case' ? <Parts anchors={['case-lanes', 'case-filters', 'case-actions']} /> : null}
        {details ? <Parts anchors={DETAILS_PARTS} /> : null}
        {finding ? <Parts anchors={['reason-mute']} /> : null}
        {dialog ? <div role="dialog" aria-modal="true" aria-label="A dialog of the view" /> : null}
        <button type="button" onClick={() => setDetails((open) => !open)}>Open details</button>
        <button type="button" onClick={() => setFinding((open) => !open)}>Open the Reasons tab</button>
        <button type="button" onClick={() => setDialog((open) => !open)}>Open a dialog</button>
        <input aria-label="Search evidence" />
        {children}
      </PageShell>
    </MantineProvider>
  );
}

// Lets the page be looked at `looks` times, and the frames after them run.
function wait(looks = 3) {
  act(() => {
    vi.advanceTimersByTime(WATCH_MS * looks);
  });
}

const tour = () => screen.queryByRole('dialog', { name: /./, hidden: false });
const tourTitle = () => {
  const dialog = document.querySelector('.lens-tour-callout');
  return dialog ? within(dialog as HTMLElement).getByRole('heading').textContent : null;
};
const tourHead = () => document.querySelector('.lens-tour-head')?.textContent ?? null;
const inTour = () => within(document.querySelector('.lens-tour-callout') as HTMLElement);
const press = (name: string) => fireEvent.click(inTour().getByRole('button', { name }));
const seen = () => JSON.parse(window.localStorage.getItem(SEEN_TOURS_KEY) ?? '{}') as Record<string, number>;
const tourButton = () => screen.getByRole('button', { name: 'Tour' });

// The titles of the steps from the shown one to the last, stepping with Next.
function walk(): string[] {
  const titles: string[] = [];
  for (let guard = 0; guard < 20 && tourTitle(); guard += 1) {
    titles.push(tourTitle()!);
    const next = inTour().queryByRole('button', { name: 'Next' });
    if (!next) break;
    fireEvent.click(next);
  }
  return titles;
}

const TIMELINE_TITLES = TOURS.find((each) => each.id === 'timeline')!.steps.map((step) => step.title);
const DETAILS_TITLES = TOURS.find((each) => each.id === 'details')!.steps.map((step) => step.title);
const MUTED_RULES_TITLES = TOURS.find((each) => each.id === 'muted-rules')!.steps.map((step) => step.title);

describe('the first visit of a view', () => {
  it('shows the tour once the view stands, from the toolbar to the status bar', () => {
    render(<Harness />);
    expect(tour()).toBeNull();
    wait(1);
    expect(tour()).toBeNull();
    wait(1);

    expect(tourHead()).toBe('Timeline tour1 of 6');
    expect(screen.getByRole('dialog', { name: 'Five views of one case' }).getAttribute('aria-modal')).toBe('false');
    expect(walk()).toEqual(['Five views of one case', ...TIMELINE_TITLES, 'Status bar']);
    expect(tourHead()).toBe('Timeline tour6 of 6');

    press('Done');
    expect(tour()).toBeNull();
    expect(seen()).toEqual({ timeline: 1, 'frame:toolbar': 1, 'frame:statusbar': 1 });
  });

  it('does not show the tour again, in this page or after a reload', () => {
    const first = render(<Harness />);
    wait();
    press('Skip tour');
    wait(6);
    expect(tour()).toBeNull();

    first.unmount();
    render(<Harness />);
    wait(6);
    expect(tour()).toBeNull();
  });

  it('counts as seen at any step it is left at', () => {
    render(<Harness />);
    wait();
    press('Next');
    press('Next');
    expect(tourTitle()).toBe('Filters');
    press('Close the tour');

    expect(tour()).toBeNull();
    // The status bar's step was not reached: the next view's tour ends with it.
    expect(seen()).toEqual({ timeline: 1, 'frame:toolbar': 1 });
  });

  it('leaves out the steps whose place is not on screen and counts the others', () => {
    // A narrow window: the filters are in a closed drawer, and a touch
    // screen has no bar of shortcuts.
    render(<Harness parts={['timeline-histogram', 'timeline-table']} />);
    wait();

    expect(tourHead()).toBe('Timeline tour1 of 4');
    expect(walk()).toEqual(['Five views of one case', 'Evidence over time', 'Evidence table', 'Status bar']);
  });

  it('waits while a dialog is open', () => {
    render(<Harness />);
    fireEvent.click(screen.getByRole('button', { name: 'Open a dialog' }));
    wait(8);
    expect(document.querySelector('.lens-tour-callout')).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Open a dialog' }));
    wait(1);
    expect(tourTitle()).toBe('Five views of one case');
  });

  it('starts no tour by itself while the browser refuses storage, and still shows it on request', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new DOMException('The operation is insecure.', 'SecurityError');
    });
    render(<Harness />);
    wait(8);
    expect(tour()).toBeNull();

    fireEvent.click(tourButton());
    expect(tourTitle()).toBe('Five views of one case');
  });

  it('shows the tour of the next view without the frame steps it has shown', () => {
    render(<Harness />);
    wait();
    walk();
    press('Done');

    fireEvent.click(screen.getByRole('button', { name: 'Case' }));
    wait();
    expect(tourHead()).toBe('Case tour1 of 3');
    expect(walk()).toEqual(TOURS.find((each) => each.id === 'case')!.steps.map((step) => step.title));
  });

  it('ends with its view', () => {
    render(<Harness />);
    wait();
    expect(tourTitle()).toBe('Five views of one case');

    fireEvent.click(screen.getByRole('button', { name: 'Case' }));
    expect(tour()).toBeNull();
    wait();
    expect(tourHead()).toBe('Case tour1 of 4');
  });
});

describe('"Skip all tours"', () => {
  it('is offered on the first step of a tour that started by itself', () => {
    render(<Harness />);
    wait();
    expect(inTour().queryByRole('button', { name: 'Skip all tours' })).not.toBeNull();
    press('Next');
    expect(inTour().queryByRole('button', { name: 'Skip all tours' })).toBeNull();
  });

  it('shows no tour by itself any more, in any view', () => {
    render(<Harness />);
    wait();
    press('Skip all tours');
    expect(tour()).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Case' }));
    wait(6);
    fireEvent.click(screen.getByRole('button', { name: 'Open details' }));
    wait(6);
    expect(tour()).toBeNull();
    for (const each of TOURS) expect(seen()[each.id]).toBe(each.version);
  });
});

describe('"Tour" in the status bar', () => {
  it('shows the tour of the view again, with the frame steps', () => {
    window.localStorage.setItem(SEEN_TOURS_KEY, JSON.stringify({ timeline: 1, 'frame:toolbar': 1, 'frame:statusbar': 1 }));
    render(<Harness />);
    wait(6);
    expect(tour()).toBeNull();

    fireEvent.click(tourButton());
    expect(tourHead()).toBe('Timeline tour1 of 6');
    expect(inTour().queryByRole('button', { name: 'Skip all tours' })).toBeNull();
    expect(walk()).toEqual(['Five views of one case', ...TIMELINE_TITLES, 'Status bar']);
  });

  it('includes the details of an event while they are open', () => {
    window.localStorage.setItem(SEEN_TOURS_KEY, JSON.stringify({ timeline: 1, details: 1 }));
    render(<Harness />);
    fireEvent.click(screen.getByRole('button', { name: 'Open details' }));

    fireEvent.click(tourButton());
    expect(walk()).toEqual(['Five views of one case', ...TIMELINE_TITLES, ...DETAILS_TITLES, 'Status bar']);
  });

  it('starts from the first step when the tour is open', () => {
    render(<Harness />);
    wait();
    press('Next');
    fireEvent.click(tourButton());
    expect(tourHead()).toBe('Timeline tour1 of 6');
  });
});

describe('the tour of a part that opens later', () => {
  const seenTimeline = () => window.localStorage.setItem(
    SEEN_TOURS_KEY,
    JSON.stringify({ timeline: 1, 'frame:toolbar': 1, 'frame:statusbar': 1 }),
  );

  it('starts when the details of an event open for the first time', () => {
    seenTimeline();
    render(<Harness />);
    wait(6);
    expect(tour()).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Open details' }));
    wait();
    expect(tourHead()).toBe('Evidence details tour1 of 3');
    expect(walk()).toEqual(DETAILS_TITLES);
    press('Done');
    expect(seen().details).toBe(1);

    // Closed and opened again: seen.
    fireEvent.click(screen.getByRole('button', { name: 'Open details' }));
    fireEvent.click(screen.getByRole('button', { name: 'Open details' }));
    wait(6);
    expect(tour()).toBeNull();
  });

  it('does not follow the tour of the view while the details stay open', () => {
    render(<Harness />);
    fireEvent.click(screen.getByRole('button', { name: 'Open details' }));
    wait();
    expect(tourHead()).toBe('Timeline tour1 of 6');
    wait(4);
    press('Skip tour');
    wait(8);
    expect(tour()).toBeNull();

    // The next time the details open, their tour starts.
    fireEvent.click(screen.getByRole('button', { name: 'Open details' }));
    wait(2);
    fireEvent.click(screen.getByRole('button', { name: 'Open details' }));
    wait();
    expect(tourHead()).toBe('Evidence details tour1 of 3');
  });
});

describe('the tour of the muted rules', () => {
  const seenTimeline = () => window.localStorage.setItem(
    SEEN_TOURS_KEY,
    JSON.stringify({ timeline: 1, details: 1, 'frame:toolbar': 1, 'frame:statusbar': 1 }),
  );

  it('waits for a finding, although the status bar shows "Muted rules" in every view', () => {
    seenTimeline();
    render(<Harness mutedRules />);
    expect(screen.getByRole('button', { name: 'Muted rules: none' })).toBeTruthy();
    wait(6);
    expect(tour()).toBeNull();
    expect(seen()['muted-rules']).toBeUndefined();
  });

  it('starts at the first finding and leads from "Mute this rule" to the list in the status bar', () => {
    seenTimeline();
    render(<Harness mutedRules />);
    wait(6);

    fireEvent.click(screen.getByRole('button', { name: 'Open the Reasons tab' }));
    wait();
    expect(tourHead()).toBe('Muted rules tour1 of 2');
    expect(seen()['muted-rules']).toBe(1);
    expect(walk()).toEqual(MUTED_RULES_TITLES);
    press('Done');

    // The next finding: seen.
    fireEvent.click(screen.getByRole('button', { name: 'Open the Reasons tab' }));
    fireEvent.click(screen.getByRole('button', { name: 'Open the Reasons tab' }));
    wait(6);
    expect(tour()).toBeNull();
  });

  it('shows the list of muted rules in the tour on request, and the finding while one is shown', () => {
    seenTimeline();
    render(<Harness mutedRules />);
    wait(6);

    fireEvent.click(tourButton());
    wait(1);
    expect(walk()).toEqual(['Five views of one case', ...TIMELINE_TITLES, MUTED_RULES_TITLES[1], 'Status bar']);
    press('Done');
    // No finding was on screen: its tour still starts with the first one.
    expect(seen()['muted-rules']).toBeUndefined();

    fireEvent.click(screen.getByRole('button', { name: 'Open the Reasons tab' }));
    fireEvent.click(tourButton());
    wait(1);
    expect(walk()).toEqual(['Five views of one case', ...TIMELINE_TITLES, ...MUTED_RULES_TITLES, 'Status bar']);
    expect(seen()['muted-rules']).toBe(1);
  });
});

describe('the tour and the keyboard', () => {
  it('takes the focus, steps with the arrow keys and gives the focus back', () => {
    render(<Harness />);
    const before = screen.getByRole('button', { name: 'Open details' });
    before.focus();
    wait();

    const next = inTour().getByRole('button', { name: 'Next' });
    expect(document.activeElement).toBe(next);
    fireEvent.keyDown(next, { key: 'ArrowRight' });
    expect(tourTitle()).toBe('Evidence over time');
    fireEvent.keyDown(next, { key: 'ArrowRight' });
    fireEvent.keyDown(next, { key: 'ArrowLeft' });
    expect(tourTitle()).toBe('Evidence over time');
    fireEvent.keyDown(next, { key: 'ArrowLeft' });
    fireEvent.keyDown(next, { key: 'ArrowLeft' });
    expect(tourTitle()).toBe('Five views of one case');

    fireEvent.keyDown(next, { key: 'Escape' });
    expect(tour()).toBeNull();
    expect(document.activeElement).toBe(before);
  });

  it('closes on Escape wherever the focus is, and the view does not hear that key', () => {
    const heard = vi.fn();
    document.addEventListener('keydown', heard);
    render(<Harness />);
    wait();

    fireEvent.keyDown(screen.getByRole('button', { name: 'Open details' }), { key: 'Escape' });
    expect(tour()).toBeNull();
    expect(heard).not.toHaveBeenCalled();
    document.removeEventListener('keydown', heard);
  });

  it('leaves Escape to an open dialog', () => {
    const heard = vi.fn();
    document.addEventListener('keydown', heard);
    render(<Harness />);
    wait();
    fireEvent.click(screen.getByRole('button', { name: 'Open a dialog' }));

    fireEvent.keyDown(screen.getByRole('button', { name: 'Open a dialog' }), { key: 'Escape' });
    expect(tourTitle()).toBe('Five views of one case');
    expect(heard).toHaveBeenCalledTimes(1);
    document.removeEventListener('keydown', heard);
  });

  it('keeps the keys pressed in it from the shortcuts of the view', () => {
    const heard = vi.fn();
    document.addEventListener('keydown', heard);
    render(<Harness />);
    wait();

    const next = inTour().getByRole('button', { name: 'Next' });
    for (const key of ['j', 'b', '/', 'ArrowRight']) fireEvent.keyDown(next, { key });
    expect(heard).not.toHaveBeenCalled();
    // Outside the tour the view keeps its keys.
    fireEvent.keyDown(screen.getByRole('button', { name: 'Open details' }), { key: 'j' });
    expect(heard).toHaveBeenCalledTimes(1);
    document.removeEventListener('keydown', heard);
  });

  it('does not take the focus from a text field', () => {
    render(<Harness />);
    const search = screen.getByRole('textbox', { name: 'Search evidence' });
    search.focus();
    wait();

    expect(tourTitle()).toBe('Five views of one case');
    expect(document.activeElement).toBe(search);
  });
});

describe('the tour and the view behind it', () => {
  it('lets a click reach the view and stays open', () => {
    const onClick = vi.fn();
    render(<Harness><button type="button" onClick={onClick}>A control of the view</button></Harness>);
    wait();

    fireEvent.click(screen.getByRole('button', { name: 'A control of the view' }));
    expect(onClick).toHaveBeenCalledTimes(1);
    expect(tourTitle()).toBe('Five views of one case');
    // Only the explanation takes the pointer: the layer above the view does not.
    expect(document.querySelector('.lens-tour-ring')?.getAttribute('aria-hidden')).toBe('true');
  });

  it('steps aside while a dialog of the view is open', () => {
    render(<Harness />);
    wait();
    const layer = () => document.querySelector('.lens-tour') as HTMLElement;
    expect(layer().hasAttribute('data-covered')).toBe(false);

    fireEvent.click(screen.getByRole('button', { name: 'Open a dialog' }));
    wait(1);
    expect(layer().hasAttribute('data-covered')).toBe(true);

    fireEvent.click(screen.getByRole('button', { name: 'Open a dialog' }));
    wait(1);
    expect(layer().hasAttribute('data-covered')).toBe(false);
    expect(tourTitle()).toBe('Five views of one case');
  });

  it('counts the steps again when a part of the view opens', () => {
    render(<Harness />);
    wait();
    expect(tourHead()).toBe('Timeline tour1 of 6');
    // "Tour" with the details open has their steps as well.
    fireEvent.click(screen.getByRole('button', { name: 'Open details' }));
    fireEvent.click(tourButton());
    expect(tourHead()).toBe('Timeline tour1 of 9');
  });
});
