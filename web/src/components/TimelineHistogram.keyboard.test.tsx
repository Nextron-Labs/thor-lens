// @vitest-environment jsdom
import { useRef, type ComponentProps } from 'react';
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi, type Mock } from 'vitest';
import type { EventDetail, TimeBucket } from '../api/types';
import { useKeyboard } from '../hooks/useKeyboard';
import { theme } from '../theme';
import { DetailPane } from './DetailPane';
import { EventContextMenu } from './EventContextMenu';
import { TimelineHistogram } from './TimelineHistogram';

// These tests mount the histogram next to the Timeline's global shortcuts the
// way App does, and check that a key a focused histogram control uses does
// not also run a shortcut, that Shift and the arrow keys select a range, and
// that the bucket details show for keyboard and touch users.

const BUCKETS: TimeBucket[] = ['2024-01-10', '2024-01-11', '2024-01-12'].map((day, index) => ({
  bucket: `${day}T00:00:00Z`,
  total: index + 1,
  type_counts: { file: index + 1 },
  hostname_counts: { host1: index + 1 },
  max_score: 60,
}));

function detail(eventId: string, title: string): EventDetail {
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
  };
}

const LOADER = detail('00000000000000a1', 'loader');
const PAYLOAD = detail('00000000000000b2', 'payload');

type Shortcuts = Parameters<typeof useKeyboard>[0];
type HistogramProps = ComponentProps<typeof TimelineHistogram>;

let shortcuts: { [K in keyof Shortcuts]: Mock<Shortcuts[K]> };
let histogram: { [K in 'onBrushSelectionChange' | 'onDateRangeChange']: Mock<HistogramProps[K]> };
let detailPane: { onBack: Mock<() => void>; onClose: Mock<() => void> };

function TimelinePage({ drillDown = false, contextMenu = false }: { drillDown?: boolean; contextMenu?: boolean }) {
  useKeyboard(shortcuts);
  const tagInputRef = useRef<HTMLInputElement>(null!);
  return (
    <>
      <TimelineHistogram
        buckets={BUCKETS}
        scoreBuckets={[]}
        baselineBuckets={[]}
        baselineScoreBuckets={[]}
        bucketSize="day"
        bucketSizeOverride="auto"
        bucketSizeAvailability={{ minute: true, hour: true, day: true, week: true, month: true, year: true }}
        onBucketSizeChange={() => {}}
        onMaxBucketsChange={() => {}}
        histogramMode="count"
        onHistogramModeChange={() => {}}
        loading={false}
        error={null}
        onRetry={() => {}}
        from={null}
        to={null}
        onDateRangeChange={histogram.onDateRangeChange}
        brushSelection={null}
        onBrushSelectionChange={histogram.onBrushSelectionChange}
        canNavigateSelectionBack={false}
        canNavigateSelectionForward={false}
        onNavigateSelectionBack={() => {}}
        onNavigateSelectionForward={() => {}}
        caseMinDate="2024-01-10T00:00:00Z"
        caseMaxDate="2024-01-12T12:00:00Z"
        fullCaseRange={false}
        configuredRangeExcludedCount={0}
        configuredRangeCountLoading={false}
        availableHostnames={['host1']}
        comparedHostnames={[]}
        onComparedHostnamesChange={() => {}}
        onReset={() => {}}
        configuredWindowDescription="2000-01-01 to 2026-11-15"
        histogramFit={null}
        fitOffered={false}
        onFitToResult={() => {}}
        onShowCaseRange={() => {}}
      />
      <DetailPane
        event={drillDown ? PAYLOAD : LOADER}
        comparedHostnames={[]}
        tagInputRef={tagInputRef}
        onClose={detailPane.onClose}
        onAddTag={() => {}}
        onRemoveTag={() => {}}
        onAddComment={() => {}}
        onToggleBookmark={() => {}}
        onShowRelatedLocation={() => {}}
        onShowRelatedTime={() => {}}
        onShowRelatedElement={() => {}}
        parentEvent={drillDown ? LOADER : undefined}
        onBack={drillDown ? detailPane.onBack : undefined}
        onSelectRelatedEvent={() => {}}
      />
      {contextMenu ? (
        <EventContextMenu
          event={LOADER}
          position={{ x: 10, y: 10 }}
          onClose={() => {}}
          onShowRelatedLocation={() => {}}
          onShowRelatedTime={() => {}}
          onShowRelatedElement={() => {}}
          onToggleBookmark={() => {}}
          onTag={() => {}}
          onExcludeEntity={() => {}}
          onExcludePath={() => {}}
        />
      ) : null}
    </>
  );
}

function renderTimelinePage(props: ComponentProps<typeof TimelinePage> = {}) {
  return render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <TimelinePage {...props} />
    </MantineProvider>,
  );
}

const elementMatches = Element.prototype.matches;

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
  // jsdom never matches :focus-visible. A browser matches it on keyboard
  // focus, which is the only way a bucket takes focus here: the histogram
  // cancels the mousedown that would focus it.
  Element.prototype.matches = function matchesWithFocusVisible(this: Element, selector: string) {
    return elementMatches.call(this, selector === ':focus-visible' ? ':focus' : selector);
  };
});

afterAll(() => {
  Element.prototype.matches = elementMatches;
});

beforeEach(() => {
  window.localStorage.clear();
  shortcuts = {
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
  histogram = { onBrushSelectionChange: vi.fn(), onDateRangeChange: vi.fn() };
  detailPane = { onBack: vi.fn(), onClose: vi.fn() };
  // The details pane asks for nothing these tests need.
  vi.stubGlobal('fetch', vi.fn(async () => new Response('{}', { status: 404 })));
});

afterEach(() => {
  // Vitest globals are off, so Testing Library cannot register its own cleanup.
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const bucketBars = () => screen.getAllByRole('button', { name: /total timeline points/ });

function focus(element: HTMLElement) {
  act(() => element.focus());
  expect(document.activeElement).toBe(element);
}

// fireEvent returns false when a handler cancelled the key, which in a
// browser also cancels a button's Enter activation.
const keyDown = (element: Element, key: string) => fireEvent.keyDown(element, { key });

const shortcutCalls = () => Object.fromEntries(
  Object.entries(shortcuts)
    .filter(([, handler]) => handler.mock.calls.length > 0)
    .map(([name, handler]) => [name, handler.mock.calls.length]),
);

describe('TimelineHistogram keys', () => {
  it('keeps every arrow key on a bucket away from the shortcuts', () => {
    renderTimelinePage();
    const bars = bucketBars();
    focus(bars[0]);

    keyDown(bars[0], 'ArrowUp');
    keyDown(bars[0], 'ArrowDown');
    // The first bar has no left neighbour, the last no right one.
    keyDown(bars[0], 'ArrowLeft');
    keyDown(bars[0], 'ArrowRight');
    expect(document.activeElement).toBe(bars[1]);
    keyDown(bars[1], 'ArrowRight');
    expect(document.activeElement).toBe(bars[2]);
    keyDown(bars[2], 'ArrowRight');
    expect(document.activeElement).toBe(bars[2]);

    expect(shortcutCalls()).toEqual({});
  });

  it('selects the bucket on Enter and clears the selection on Escape', () => {
    renderTimelinePage();
    const bars = bucketBars();
    focus(bars[1]);

    keyDown(bars[1], 'Enter');
    expect(histogram.onBrushSelectionChange).toHaveBeenLastCalledWith({
      from: '2024-01-11T00:00:00',
      to: '2024-01-11T23:59:59.999999999',
    });
    keyDown(bars[1], 'Escape');
    expect(histogram.onBrushSelectionChange).toHaveBeenLastCalledWith(null);

    expect(shortcutCalls()).toEqual({});
  });

  it('resizes the timeline with the arrow keys on its separator', () => {
    renderTimelinePage();
    const separator = screen.getByRole('separator', { name: 'Resize timeline height' });
    focus(separator);

    keyDown(separator, 'ArrowDown');
    keyDown(separator, 'ArrowDown');
    keyDown(separator, 'ArrowUp');
    expect(separator.getAttribute('aria-valuenow')).toBe('130');

    expect(shortcutCalls()).toEqual({});
  });

  it('leaves Enter to a focused button or menu item', async () => {
    renderTimelinePage({ contextMenu: true });
    const menu = await screen.findByRole('menu');
    const targets = [
      screen.getByRole('button', { name: 'Last 30 days' }),
      screen.getByRole('button', { name: 'Close evidence details' }),
      within(menu).getAllByRole('menuitem')[0],
    ];

    for (const target of targets) {
      focus(target);
      expect(keyDown(target, 'Enter'), target.textContent || '').toBe(true);
    }
    expect(shortcutCalls()).toEqual({});
  });

  it('keeps ArrowLeft and Escape on a bucket while a reference is open', () => {
    renderTimelinePage({ drillDown: true });
    const bars = bucketBars();
    focus(bars[1]);

    keyDown(bars[1], 'ArrowLeft');
    keyDown(document.activeElement!, 'Escape');
    expect(detailPane.onBack).not.toHaveBeenCalled();

    expect(document.activeElement).toBe(bars[0]);
    expect(histogram.onBrushSelectionChange).toHaveBeenLastCalledWith(null);
    expect(shortcutCalls()).toEqual({});
  });
});

// The bars a range marks. A marked bar is outlined and the others are dimmed;
// without a range every bar has its full colour.
const markedBars = () => bucketBars().map((bar) => bar.dataset.selected === 'true');
const shiftKeyDown = (element: Element, key: string) => fireEvent.keyDown(element, { key, shiftKey: true });

describe('TimelineHistogram keyboard ranges', () => {
  it('marks bars with Shift and the arrow keys and zooms into them on Enter', () => {
    renderTimelinePage();
    const bars = bucketBars();
    focus(bars[0]);

    expect(shiftKeyDown(bars[0], 'ArrowRight')).toBe(false);
    expect(document.activeElement).toBe(bars[1]);
    expect(markedBars()).toEqual([true, true, false]);
    shiftKeyDown(bars[1], 'ArrowRight');
    expect(document.activeElement).toBe(bars[2]);
    expect(markedBars()).toEqual([true, true, true]);
    // The marked range shows under the axis; nothing is selected yet.
    expect(screen.getByText('3 days')).toBeTruthy();
    expect(histogram.onBrushSelectionChange).not.toHaveBeenCalled();

    keyDown(bars[2], 'Enter');
    expect(histogram.onBrushSelectionChange).toHaveBeenCalledTimes(1);
    expect(histogram.onBrushSelectionChange).toHaveBeenLastCalledWith({
      from: '2024-01-10T00:00:00',
      to: '2024-01-12T23:59:59.999999999',
    });
    expect(markedBars()).toEqual([false, false, false]);

    expect(shortcutCalls()).toEqual({});
  });

  it('keeps the bar where the range started while it moves past it', () => {
    renderTimelinePage();
    const bars = bucketBars();
    focus(bars[1]);

    shiftKeyDown(bars[1], 'ArrowLeft');
    expect(markedBars()).toEqual([true, true, false]);
    shiftKeyDown(bars[0], 'End');
    expect(document.activeElement).toBe(bars[2]);
    expect(markedBars()).toEqual([false, true, true]);
    shiftKeyDown(bars[2], 'Home');
    expect(markedBars()).toEqual([true, true, false]);

    keyDown(bars[0], ' ');
    expect(histogram.onBrushSelectionChange).toHaveBeenLastCalledWith({
      from: '2024-01-10T00:00:00',
      to: '2024-01-11T23:59:59.999999999',
    });
    expect(shortcutCalls()).toEqual({});
  });

  it('unmarks the bars on Escape and clears the selection on a second Escape', () => {
    renderTimelinePage();
    const bars = bucketBars();
    focus(bars[0]);

    shiftKeyDown(bars[0], 'ArrowRight');
    keyDown(bars[1], 'Escape');
    expect(markedBars()).toEqual([false, false, false]);
    expect(histogram.onBrushSelectionChange).not.toHaveBeenCalled();

    keyDown(bars[1], 'Escape');
    expect(histogram.onBrushSelectionChange).toHaveBeenLastCalledWith(null);
    expect(shortcutCalls()).toEqual({});
  });

  it('unmarks the bars when a key without Shift moves the focus', () => {
    renderTimelinePage();
    const bars = bucketBars();
    focus(bars[0]);

    shiftKeyDown(bars[0], 'ArrowRight');
    keyDown(bars[1], 'ArrowRight');
    expect(document.activeElement).toBe(bars[2]);
    expect(markedBars()).toEqual([false, false, false]);

    // The next Shift key starts a new range at the focused bar.
    shiftKeyDown(bars[2], 'ArrowLeft');
    expect(markedBars()).toEqual([false, true, true]);
    keyDown(bars[1], 'ArrowLeft');

    keyDown(bars[0], 'Enter');
    expect(histogram.onBrushSelectionChange).toHaveBeenLastCalledWith({
      from: '2024-01-10T00:00:00',
      to: '2024-01-10T23:59:59.999999999',
    });
  });

  it('unmarks the bars when the focus leaves them or a drag starts', () => {
    renderTimelinePage();
    const bars = bucketBars();
    focus(bars[0]);

    shiftKeyDown(bars[0], 'ArrowRight');
    expect(markedBars()).toEqual([true, true, false]);
    focus(screen.getByRole('button', { name: 'Last 30 days' }));
    expect(markedBars()).toEqual([false, false, false]);

    focus(bars[1]);
    shiftKeyDown(bars[1], 'ArrowRight');
    expect(markedBars()).toEqual([false, true, true]);
    // Three bars of 24 px with 1 px gaps, centred in an 800 px chart: the
    // first one's centre is at 4 + (792 - 74) / 2 + 12 = 375 px.
    const chart = bars[0].parentElement!;
    chart.getBoundingClientRect = () => ({
      x: 0, y: 0, left: 0, top: 0, right: 800, bottom: 120, width: 800, height: 120, toJSON: () => ({}),
    });
    fireEvent.mouseDown(chart, { button: 0, clientX: 375 });
    expect(markedBars()).toEqual([true, false, false]);
    fireEvent.mouseUp(document);
    expect(markedBars()).toEqual([false, false, false]);
  });
});

describe('TimelineHistogram bucket details', () => {
  it('shows a bucket tooltip when the bucket gets keyboard focus', async () => {
    renderTimelinePage();
    const bars = bucketBars();
    focus(bars[0]);

    const tooltip = await screen.findByRole('tooltip');
    expect(within(tooltip).getByText('1 timeline point')).toBeTruthy();

    keyDown(bars[0], 'ArrowRight');
    await waitFor(() => expect(screen.getByRole('tooltip').textContent).toContain('2 timeline points'));
  });

  it('shows a bucket tooltip when the bucket is touched', async () => {
    renderTimelinePage();
    const bar = bucketBars()[2];

    fireEvent.pointerDown(bar, { pointerType: 'touch' });
    fireEvent.pointerEnter(bar, { pointerType: 'touch' });
    fireEvent.mouseEnter(bar);

    const tooltip = await screen.findByRole('tooltip');
    expect(within(tooltip).getByText('3 timeline points')).toBeTruthy();
  });
});
