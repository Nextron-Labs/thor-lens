// @vitest-environment jsdom
import type { ComponentProps } from 'react';
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ScoreBucket, TimeBucket } from '../api/types';
import { theme } from '../theme';
import { TimelineHistogram } from './TimelineHistogram';

// What the histogram shows around its bars: the header, the date-window
// status, the host breakdown legend and picker, the chart states, the height
// handle, the selection under the axis, and the controls below the chart.

type HistogramProps = ComponentProps<typeof TimelineHistogram>;

const HOSTS = ['alpha', 'beta', 'gamma'];

const COUNT_BASELINE: TimeBucket[] = [
  { bucket: '2024-03-01T00:00:00Z', total: 40, type_counts: { file: 40 }, hostname_counts: { alpha: 20, beta: 15, gamma: 5 }, max_score: 85 },
  { bucket: '2024-03-02T00:00:00Z', total: 1, type_counts: { file: 1 }, hostname_counts: { beta: 1 }, max_score: 30 },
  { bucket: '2024-03-04T00:00:00Z', total: 200, type_counts: { process: 200 }, hostname_counts: { gamma: 100, alpha: 100 }, max_score: 65 },
];

const COUNT_FILTERED: TimeBucket[] = [
  { bucket: '2024-03-01T00:00:00Z', total: 10, type_counts: { file: 10 }, hostname_counts: { alpha: 5, beta: 1, gamma: 4 }, max_score: 85 },
  { bucket: '2024-03-04T00:00:00Z', total: 120, type_counts: { process: 120 }, hostname_counts: { gamma: 70, alpha: 50 }, max_score: 45 },
];

const SCORE_FILTERED: ScoreBucket[] = [
  { bucket: '2024-03-01T00:00:00Z', count: 10, sum_score: 250.4, max_score: 84.6, hostname_counts: { alpha: 5, beta: 1, gamma: 4 } },
  { bucket: '2024-03-04T00:00:00Z', count: 120, sum_score: 540, max_score: 45, hostname_counts: { gamma: 70, alpha: 50 } },
];

const noop = () => {};

function histogramProps(overrides: Partial<HistogramProps> = {}): HistogramProps {
  return {
    buckets: [],
    scoreBuckets: [],
    baselineBuckets: [],
    baselineScoreBuckets: [],
    bucketSize: 'day',
    bucketSizeOverride: 'auto',
    bucketSizeAvailability: { minute: true, hour: true, day: true, week: true, month: true, year: true },
    onBucketSizeChange: noop,
    onMaxBucketsChange: noop,
    histogramMode: 'count',
    onHistogramModeChange: noop,
    loading: false,
    error: null,
    onRetry: noop,
    from: null,
    to: null,
    onDateRangeChange: noop,
    brushSelection: null,
    onBrushSelectionChange: noop,
    canNavigateSelectionBack: false,
    canNavigateSelectionForward: false,
    onNavigateSelectionBack: noop,
    onNavigateSelectionForward: noop,
    caseMinDate: '2024-03-01T00:00:00Z',
    caseMaxDate: '2024-03-04T12:00:00Z',
    fullCaseRange: true,
    configuredRangeExcludedCount: null,
    configuredRangeCountLoading: false,
    availableHostnames: HOSTS,
    comparedHostnames: [],
    onComparedHostnamesChange: noop,
    onReset: noop,
    configuredWindowDescription: '2000-01-01 to 2026-11-15',
    histogramFit: null,
    fitOffered: false,
    onFitToResult: noop,
    onShowCaseRange: noop,
    ...overrides,
  };
}

function wrap(props: HistogramProps) {
  return (
    <MantineProvider theme={theme} defaultColorScheme="dark" env="test">
      <TimelineHistogram {...props} />
    </MantineProvider>
  );
}

function renderHistogram(overrides: Partial<HistogramProps> = {}) {
  const view = render(wrap(histogramProps(overrides)));
  return {
    ...view,
    rerenderWith: (next: Partial<HistogramProps>) => view.rerender(wrap(histogramProps({ ...overrides, ...next }))),
  };
}

// The callbacks ResizeObserver was created with, so a test can report a width.
let resizeCallbacks: ResizeObserverCallback[] = [];

beforeAll(() => {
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
    constructor(callback: ResizeObserverCallback) {
      resizeCallbacks.push(callback);
    }
    observe() {}
    unobserve() {}
    disconnect() {}
  };
  Element.prototype.scrollIntoView = () => {};
});

beforeEach(() => {
  resizeCallbacks = [];
});

afterEach(() => {
  cleanup();
  window.localStorage.clear();
  vi.useRealTimers();
});

function reportWidth(width: number) {
  act(() => {
    for (const callback of resizeCallbacks) {
      callback([{ contentRect: { width } } as ResizeObserverEntry], {} as ResizeObserver);
    }
  });
}

function bucketCells() {
  return [...document.querySelectorAll<HTMLElement>('[data-timeline-bucket]')];
}

function chart() {
  return bucketCells()[0]?.parentElement ?? null;
}

function stubContainerBox() {
  const container = chart()!;
  container.getBoundingClientRect = () => ({
    x: 0, y: 0, left: 0, top: 0, right: 800, bottom: 120, width: 800, height: 120, toJSON: () => ({}),
  });
  const count = bucketCells().length;
  const barWidth = Math.max(2, Math.min(24, (792 - (count - 1)) / count));
  const contentLeft = 4 + Math.max(0, (792 - (count * barWidth + count - 1)) / 2);
  return { container, xOf: (index: number) => contentLeft + index * (barWidth + 1) + barWidth / 2 };
}

const selectedBars = () => bucketCells().map((cell) => cell.dataset.selected === 'true');

describe('TimelineHistogram header', () => {
  it.each([
    ['over the baseline', { buckets: COUNT_FILTERED, baselineBuckets: COUNT_BASELINE }, '· 130 selected / 241 total'],
    ['when nothing is selected', { buckets: [], baselineBuckets: COUNT_BASELINE }, '· 0 selected / 241 total'],
    [
      'on an axis fitted to them',
      {
        buckets: COUNT_FILTERED,
        baselineBuckets: COUNT_BASELINE,
        histogramFit: { key: 'k', from: '2024-03-01T00:00:00', to: '2024-03-04T23:59:59', selectedPoints: 144, windowPoints: 900 },
      },
      '· 130 of 144 selected',
    ],
  ])('counts the selected timeline points %s', (_name, props, text) => {
    renderHistogram(props);

    expect(screen.getByText('Evidence over time').parentElement!.textContent).toContain(text);
  });

  // The scope bar has the one primary count of the first screen.
  it.each([
    ['without timeline points', {}],
    ['without a baseline', { buckets: COUNT_FILTERED }],
    ['in score mode', { histogramMode: 'score' as const, scoreBuckets: SCORE_FILTERED }],
  ])('shows no count %s', (_name, props) => {
    renderHistogram(props);

    expect(screen.getByText('Evidence over time').nextElementSibling!.getAttribute('aria-label')).toBe('Explain timeline scope');
  });

  it('names the bar height of each mode and the five score colours', () => {
    const { rerenderWith } = renderHistogram({ buckets: COUNT_FILTERED });
    expect(screen.getByText('Height: timeline-point volume (log)')).toBeTruthy();

    rerenderWith({ histogramMode: 'score', scoreBuckets: SCORE_FILTERED });
    expect(screen.getByText('Height: total score (log)')).toBeTruthy();
    expect(screen.getAllByLabelText(/^Highest score /).map((swatch) => swatch.getAttribute('aria-label'))).toHaveLength(5);
  });

  // A name on an element without a role is not read out.
  it('reads out the five score colours as images', () => {
    renderHistogram({ buckets: COUNT_FILTERED });

    expect(screen.getAllByRole('img', { name: /^Highest score / }).map((swatch) => swatch.getAttribute('aria-label'))).toEqual([
      'Highest score No score / 0–20',
      'Highest score 21–39 (Info)',
      'Highest score 40–59 (Notice)',
      'Highest score 60–80 (Warning)',
      'Highest score 81+ (Alert)',
    ]);
  });

  it('counts the highlighted hosts when the case has more than four', () => {
    const many = ['h1', 'h2', 'h3', 'h4', 'h5'];
    const { rerenderWith } = renderHistogram({ buckets: COUNT_FILTERED, availableHostnames: many });
    expect(screen.getByText('5 hosts · no breakdown')).toBeTruthy();

    rerenderWith({ comparedHostnames: ['h2', 'h5'] });
    expect(screen.getByText('2 / 5 hosts highlighted')).toBeTruthy();
  });

  it('explains the host count in its tooltip', async () => {
    const many = ['h1', 'h2', 'h3', 'h4', 'h5'];
    const { rerenderWith } = renderHistogram({ buckets: COUNT_FILTERED, availableHostnames: many });

    // The badge's label sits in a span inside the element the tooltip wraps.
    fireEvent.mouseEnter(screen.getByText('5 hosts · no breakdown').parentElement!);
    expect(await screen.findByText(
      '5 hosts are in this case. Select up to four hosts to show their proportional share inside the event-volume bars.',
    )).toBeTruthy();

    rerenderWith({ comparedHostnames: ['h2', 'h5'] });
    expect(await screen.findByText(
      'The footer strip in each event-volume bar highlights 2 selected hosts; all remaining hosts are grouped as Other.',
    )).toBeTruthy();
  });

  it('has no host count for four hosts or fewer', () => {
    renderHistogram({ buckets: COUNT_FILTERED, availableHostnames: ['h1', 'h2', 'h3', 'h4'] });

    expect(screen.queryByText(/hosts · no breakdown|hosts highlighted/)).toBeNull();
  });
});

describe('TimelineHistogram date-window status', () => {
  const configured = { fullCaseRange: false, buckets: COUNT_FILTERED };

  it('marks the full case range', async () => {
    renderHistogram({ buckets: COUNT_FILTERED });

    // The badge's label sits in a span inside the element the tooltip wraps.
    fireEvent.mouseEnter(screen.getByText('Full case range').parentElement!);
    expect(await screen.findByText('Full case range: 2024-03-01 00:00:00 UTC to 2024-03-04 12:00:00 UTC')).toBeTruthy();
  });

  it('says that it checks the date window while the count loads', () => {
    renderHistogram({ ...configured, configuredRangeCountLoading: true, configuredRangeExcludedCount: 12, error: 'failed' });

    expect(screen.getByRole('status').textContent).toBe('Checking date-window scope…');
  });

  it('offers the full case when timeline points lie outside the date window', () => {
    const onReset = vi.fn();
    renderHistogram({ ...configured, configuredRangeExcludedCount: 1234, error: 'failed', onReset });

    const count = (1234).toLocaleString();
    const button = screen.getByRole('button', {
      name: `${count} timeline points outside the configured date window. Show full case range.`,
    });
    expect(button.textContent).toBe(`${count} outside date window · Show full case`);
    fireEvent.click(button);
    expect(onReset).toHaveBeenCalledTimes(1);
  });

  it('says when the date window covers the whole case', () => {
    renderHistogram({ ...configured, configuredRangeExcludedCount: 0 });

    expect(screen.getByText('Configured window covers full case')).toBeTruthy();
  });

  it('offers the full case when the timeline failed to load', async () => {
    const onReset = vi.fn();
    renderHistogram({ ...configured, error: 'failed', onReset });

    const button = screen.getByRole('button', { name: 'Configured date window · Show full case' });
    fireEvent.mouseEnter(button);
    expect(await screen.findByText(/^The exact outside-window count is unavailable because the timeline failed to load\./)).toBeTruthy();
    fireEvent.click(button);
    expect(onReset).toHaveBeenCalledTimes(1);
  });

  it('offers the full case when the outside count is unknown', () => {
    const onReset = vi.fn();
    renderHistogram({ ...configured, onReset });

    fireEvent.click(screen.getByRole('button', { name: 'Configured date window active. Show full case range.' }));
    expect(onReset).toHaveBeenCalledTimes(1);
  });

  it.each([
    ['a range is set', { ...configured, from: '2024-03-02T00:00:00' }],
    ['a range end is set', { ...configured, to: '2024-03-02T23:59:59.999999999' }],
    ['the case has no time range', { ...configured, caseMaxDate: null }],
    ['the full case range has no time range', { buckets: COUNT_FILTERED, caseMinDate: null }],
  ])('shows nothing when %s', (_name, props) => {
    renderHistogram({ ...props, configuredRangeExcludedCount: 5 });

    expect(screen.queryByText(/date window|Full case range|covers full case/)).toBeNull();
  });
});

describe('TimelineHistogram host breakdown legend', () => {
  it('lists the compared hosts and the others in event volume', () => {
    renderHistogram({ buckets: COUNT_FILTERED, comparedHostnames: ['gamma', 'alpha'] });

    const legend = screen.getByLabelText('Host breakdown legend');
    expect(legend.textContent).toBe('Host breakdown:gammaalphaOther hosts· strip shows share within each bar');
  });

  it('reads out the legend as a named group', () => {
    renderHistogram({ buckets: COUNT_FILTERED, comparedHostnames: ['gamma', 'alpha'] });

    expect(screen.getByRole('group', { name: 'Host breakdown legend' }).textContent)
      .toBe('Host breakdown:gammaalphaOther hosts· strip shows share within each bar');
  });

  it('points to event volume in score mode', () => {
    renderHistogram({ histogramMode: 'score', scoreBuckets: SCORE_FILTERED, comparedHostnames: ['beta'] });

    expect(screen.getByLabelText('Host breakdown legend').textContent).toContain('· proportional host shares are shown in Event volume');
  });

  it('keeps the first four distinct hosts of the case', () => {
    renderHistogram({
      buckets: COUNT_FILTERED,
      availableHostnames: ['alpha', 'beta', 'gamma', 'delta', 'epsilon'],
      comparedHostnames: ['beta', 'beta', 'omega', 'gamma', 'alpha', 'epsilon', 'delta'],
    });

    expect(screen.getByLabelText('Host breakdown legend').textContent).toBe('Host breakdown:betagammaalphaepsilonOther hosts· strip shows share within each bar');
  });

  it('has no other hosts when all are compared', () => {
    renderHistogram({ buckets: COUNT_FILTERED, comparedHostnames: ['beta', 'gamma', 'alpha'] });

    expect(screen.getByLabelText('Host breakdown legend').textContent).toBe('Host breakdown:betagammaalpha· strip shows share within each bar');
  });

  it('has no breakdown for a single host', () => {
    renderHistogram({ buckets: COUNT_FILTERED, availableHostnames: ['alpha'], comparedHostnames: ['alpha'] });

    expect(screen.queryByLabelText('Host breakdown legend')).toBeNull();
    expect(screen.queryByText('Host breakdown')).toBeNull();
  });
});

describe('TimelineHistogram chart states', () => {
  it('offers a retry when the timeline failed', () => {
    const onRetry = vi.fn();
    renderHistogram({ buckets: COUNT_FILTERED, error: 'boom', onRetry });

    expect(screen.getByRole('alert').textContent).toContain('Timeline could not be loaded');
    expect(bucketCells()).toHaveLength(0);
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it('says that it loads until it has bars', () => {
    const { rerenderWith } = renderHistogram({ loading: true });
    expect(screen.getByText('Loading timeline…')).toBeTruthy();

    rerenderWith({ buckets: COUNT_FILTERED });
    expect(screen.queryByText('Loading timeline…')).toBeNull();
    expect(bucketCells()).toHaveLength(4);
  });

  it('says when no timeline point matches', () => {
    renderHistogram();

    expect(screen.getByText('No timeline points match the active filters')).toBeTruthy();
  });

  it('does not select while it loads', () => {
    const onBrushSelectionChange = vi.fn();
    renderHistogram({
      buckets: COUNT_FILTERED,
      loading: true,
      onBrushSelectionChange,
      brushSelection: { from: '2024-03-02T00:00:00', to: '2024-03-02T23:59:59.999999999' },
    });
    const { container, xOf } = stubContainerBox();
    expect(container.style.cursor).toBe('default');

    fireEvent.mouseDown(container, { button: 0, clientX: xOf(0) });
    fireEvent.mouseMove(container, { clientX: xOf(1) });
    fireEvent.mouseUp(document);
    fireEvent.doubleClick(container);

    expect(onBrushSelectionChange).not.toHaveBeenCalled();
    // The committed selection still marks its bars, but its range is not shown.
    expect(selectedBars()).toEqual([false, true, false, false]);
    expect(screen.queryByText('1 day')).toBeNull();
  });

  it('shows a crosshair, and a column cursor while dragging', () => {
    renderHistogram({ buckets: COUNT_FILTERED });
    const { container, xOf } = stubContainerBox();
    expect(container.style.cursor).toBe('crosshair');

    fireEvent.mouseDown(container, { button: 0, clientX: xOf(0) });
    expect(container.style.cursor).toBe('col-resize');
    fireEvent.mouseUp(document);
    expect(container.style.cursor).toBe('crosshair');
  });

  it('starts a selection only with the main button', () => {
    const onBrushSelectionChange = vi.fn();
    renderHistogram({ buckets: COUNT_FILTERED, onBrushSelectionChange });
    const { container, xOf } = stubContainerBox();

    fireEvent.mouseDown(container, { button: 2, clientX: xOf(0) });
    fireEvent.mouseMove(container, { clientX: xOf(2) });
    fireEvent.mouseUp(document);

    expect(onBrushSelectionChange).not.toHaveBeenCalled();
    expect(selectedBars()).toEqual([false, false, false, false]);
  });

  it('clears the selection on double-click', () => {
    const onBrushSelectionChange = vi.fn();
    renderHistogram({ buckets: COUNT_FILTERED, onBrushSelectionChange });

    fireEvent.doubleClick(chart()!);
    expect(onBrushSelectionChange).toHaveBeenCalledWith(null);
  });

  it('selects one bar on a click, clamped to the edge bars', () => {
    const onBrushSelectionChange = vi.fn();
    renderHistogram({ buckets: COUNT_FILTERED, onBrushSelectionChange });
    const { container } = stubContainerBox();

    fireEvent.mouseDown(container, { button: 0, clientX: 799 });
    fireEvent.mouseUp(document);
    fireEvent.mouseDown(container, { button: 0, clientX: 1 });
    fireEvent.mouseUp(document);

    expect(onBrushSelectionChange.mock.calls).toEqual([
      [{ from: '2024-03-04T00:00:00', to: '2024-03-04T23:59:59.999999999' }],
      [{ from: '2024-03-01T00:00:00', to: '2024-03-01T23:59:59.999999999' }],
    ]);
  });

  it('keeps a dragged selection inside the visible range', () => {
    const onBrushSelectionChange = vi.fn();
    renderHistogram({
      buckets: COUNT_FILTERED,
      from: '2024-03-01T12:00:00',
      to: '2024-03-04T06:00:00.5',
      onBrushSelectionChange,
    });
    const { container, xOf } = stubContainerBox();

    fireEvent.mouseDown(container, { button: 0, clientX: xOf(3) });
    fireEvent.mouseMove(container, { clientX: xOf(0) });
    fireEvent.mouseUp(document);

    expect(onBrushSelectionChange).toHaveBeenCalledWith({ from: '2024-03-01T12:00:00', to: '2024-03-04T06:00:00.5' });
  });

  // Outside the chart, the pointer moves over the page, not the chart.
  it('extends a drag to the edge bar when the pointer leaves the chart', () => {
    const onBrushSelectionChange = vi.fn();
    renderHistogram({ buckets: COUNT_FILTERED, onBrushSelectionChange });
    const { container, xOf } = stubContainerBox();

    fireEvent.mouseDown(container, { button: 0, clientX: xOf(1) });
    fireEvent.mouseMove(document.body, { clientX: 900 });
    expect(selectedBars()).toEqual([false, true, true, true]);
    fireEvent.mouseUp(document.body);

    fireEvent.mouseDown(container, { button: 0, clientX: xOf(2) });
    fireEvent.mouseMove(document.body, { clientX: -40 });
    expect(selectedBars()).toEqual([true, true, true, false]);
    fireEvent.mouseUp(document.body);

    expect(onBrushSelectionChange.mock.calls).toEqual([
      [{ from: '2024-03-02T00:00:00', to: '2024-03-04T23:59:59.999999999' }],
      [{ from: '2024-03-01T00:00:00', to: '2024-03-03T23:59:59.999999999' }],
    ]);
  });

  describe('when the bars change during a drag', () => {
    const daysWithPoints = (...days: number[]) => days.map((day) => ({
      ...COUNT_FILTERED[0],
      bucket: `2024-03-0${day}T00:00:00Z`,
    }));

    function dragOverTheLastTwoOfThreeDays() {
      const onBrushSelectionChange = vi.fn();
      const view = renderHistogram({ buckets: daysWithPoints(2, 3, 4), onBrushSelectionChange });
      const { container, xOf } = stubContainerBox();
      fireEvent.mouseDown(container, { button: 0, clientX: xOf(1) });
      fireEvent.mouseMove(container, { clientX: xOf(2) });
      expect(selectedBars()).toEqual([false, true, true]);
      return { ...view, onBrushSelectionChange };
    }

    it('keeps the dragged days when a refresh adds a day before them', () => {
      const { rerenderWith, onBrushSelectionChange } = dragOverTheLastTwoOfThreeDays();

      rerenderWith({ buckets: daysWithPoints(1, 2, 3, 4) });
      expect(selectedBars()).toEqual([false, false, true, true]);
      fireEvent.mouseUp(document);

      expect(onBrushSelectionChange).toHaveBeenCalledWith({ from: '2024-03-03T00:00:00', to: '2024-03-04T23:59:59.999999999' });
    });

    it('selects nothing when a refresh removes the day the drag started on', () => {
      const { rerenderWith, onBrushSelectionChange } = dragOverTheLastTwoOfThreeDays();

      rerenderWith({ buckets: daysWithPoints(4, 5) });
      expect(selectedBars()).toEqual([false, false]);
      fireEvent.mouseUp(document);

      expect(onBrushSelectionChange).not.toHaveBeenCalled();
    });
  });

  it('marks every bar a committed selection reaches into', () => {
    renderHistogram({
      buckets: COUNT_FILTERED,
      brushSelection: { from: '2024-03-02T12:00:00', to: '2024-03-03T01:00:00Z' },
    });

    expect(selectedBars()).toEqual([false, true, true, false]);
  });

  it('marks nothing for a selection outside the bars', () => {
    renderHistogram({
      buckets: COUNT_FILTERED,
      brushSelection: { from: '2024-04-01T00:00:00', to: '2024-04-02T00:00:00' },
    });

    expect(bucketCells().map((cell) => cell.style.opacity)).toEqual(['0.3', '0.3', '0.3', '0.3']);
  });
});

describe('TimelineHistogram width', () => {
  it('reports how many bars fit the measured width and sizes the bars to it', () => {
    // Each width is a resize of its own: the chart settles before the next.
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    const settledWidth = (width: number) => {
      reportWidth(width);
      act(() => {
        vi.advanceTimersByTime(1000);
      });
    };
    const onMaxBucketsChange = vi.fn();
    renderHistogram({ buckets: COUNT_FILTERED, onMaxBucketsChange });

    settledWidth(400);
    expect(onMaxBucketsChange).toHaveBeenLastCalledWith(131);
    // No room for the empty bucket between: the server's two buckets, at the
    // smallest width.
    settledWidth(0);
    expect(onMaxBucketsChange).toHaveBeenLastCalledWith(1);
    expect(bucketCells().map((cell) => cell.style.width)).toEqual(['2px', '2px']);
    settledWidth(60);
    expect(onMaxBucketsChange).toHaveBeenLastCalledWith(17);
    expect(bucketCells()[0].style.width).toBe('12.25px');
  });

  it('keeps the server buckets when the empty ones would not fit the measured width', () => {
    renderHistogram({ buckets: COUNT_FILTERED });

    reportWidth(10);
    expect(bucketCells()).toHaveLength(2);
  });

  it('measures the chart before it draws the bars and their axis', () => {
    // A 343 px chart, as on a 375 px phone; its 4 px padding leaves 335 px.
    Object.defineProperty(HTMLElement.prototype, 'clientWidth', {
      configurable: true,
      get(this: HTMLElement) {
        return this.querySelector(':scope > [data-timeline-bucket]') ? 343 : 0;
      },
    });
    try {
      const onMaxBucketsChange = vi.fn();
      const hours: TimeBucket[] = Array.from({ length: 48 }, (_, index) => ({
        bucket: new Date(Date.UTC(2024, 2, 1, index)).toISOString().replace('.000Z', 'Z'),
        total: index + 1,
        type_counts: { file: index + 1 },
        hostname_counts: {},
        max_score: 0,
      }));
      renderHistogram({ buckets: hours, bucketSize: 'hour', onMaxBucketsChange });

      // No ResizeObserver report yet: the first width is measured on mount.
      expect(onMaxBucketsChange).toHaveBeenCalledWith(109);
      // The axis is no wider than the chart. Drawn at the 800 px default
      // first, it was 792 px wide and widened a phone's page.
      const axis = screen.getByText('2024-03-01 00:00 UTC').parentElement!;
      expect(Number.parseFloat(axis.style.minWidth)).toBeLessThanOrEqual(335);
    } finally {
      // Back to jsdom's own clientWidth (0) on Element.prototype.
      Reflect.deleteProperty(HTMLElement.prototype, 'clientWidth');
    }
  });
});

describe('TimelineHistogram height handle', () => {
  const separator = () => screen.getByRole('separator', { name: 'Resize timeline height' });

  it('resizes the chart while the handle is dragged, between 40 and 300 px', () => {
    renderHistogram({ buckets: COUNT_FILTERED });

    fireEvent.mouseDown(separator(), { clientY: 100 });
    expect(separator().style.backgroundColor).toBe('var(--mantine-color-forensicBlue-5)');
    fireEvent.mouseMove(document, { clientY: 150 });
    expect(separator().getAttribute('aria-valuenow')).toBe('170');
    expect(chart()!.style.height).toBe('170px');
    fireEvent.mouseMove(document, { clientY: 1000 });
    expect(separator().getAttribute('aria-valuenow')).toBe('300');
    fireEvent.mouseMove(document, { clientY: -1000 });
    expect(separator().getAttribute('aria-valuenow')).toBe('40');

    fireEvent.mouseUp(document);
    expect(separator().style.backgroundColor).toBe('var(--mantine-color-dark-5)');
    fireEvent.mouseMove(document, { clientY: 150 });
    expect(separator().getAttribute('aria-valuenow')).toBe('40');
  });

  it('keeps the keyboard within the same bounds and remembers the height', () => {
    window.localStorage.setItem('thor-lens:histogram-height:v1', '45');
    renderHistogram({ buckets: COUNT_FILTERED });
    expect(separator().getAttribute('aria-valuenow')).toBe('45');

    fireEvent.keyDown(separator(), { key: 'ArrowUp' });
    expect(separator().getAttribute('aria-valuenow')).toBe('40');
    expect(window.localStorage.getItem('thor-lens:histogram-height:v1')).toBe('40');
  });

  it('highlights the handle under the pointer', () => {
    renderHistogram({ buckets: COUNT_FILTERED });

    fireEvent.mouseEnter(separator());
    expect(separator().style.backgroundColor).toBe('var(--mantine-color-forensicBlue-5)');
    fireEvent.mouseLeave(separator());
    expect(separator().style.backgroundColor).toBe('var(--mantine-color-dark-5)');
  });
});

describe('TimelineHistogram selection under the axis', () => {
  it.each([
    ['2024-03-02T00:00:00', '2024-03-02T00:00:59.999999999', '1 minute'],
    ['2024-03-02T00:00:00', '2024-03-02T00:00:10', '1 minute'],
    ['2024-03-02T00:00:00', '2024-03-02T00:44:59.999999999', '45 minutes'],
    ['2024-03-02T00:00:00', '2024-03-02T00:59:59.999999999', '1 hour'],
    ['2024-03-02T00:00:00', '2024-03-02T05:29:59.999999999', '5 hours'],
    ['2024-03-01T00:00:00', '2024-03-03T23:59:59.999999999', '3 days'],
  ])('names the length of %s to %s as %s', (from, to, length) => {
    renderHistogram({ buckets: COUNT_FILTERED, brushSelection: { from, to } });

    expect(screen.getByText(length)).toBeTruthy();
  });

  it('shows both ends of the selection to the minute', () => {
    renderHistogram({ buckets: COUNT_FILTERED, brushSelection: { from: '2024-03-02T06:30:15', to: '2024-03-03T23:59:59.999999999' } });

    const length = screen.getByText('1 day');
    expect(length.parentElement!.parentElement!.textContent).toBe('2024-03-02 06:30 UTC1 day2024-03-03 23:59 UTC');
  });

  it('has no axis without bars', () => {
    renderHistogram({ brushSelection: { from: '2024-03-02T00:00:00', to: '2024-03-02T23:59:59.999999999' } });

    expect(screen.queryByText('1 day')).toBeNull();
  });
});

describe('TimelineHistogram bucket details', () => {
  it('lists the five largest object types and the hosts of a bucket', async () => {
    const hostname_counts = { h1: 1, h2: 6, h3: 3, h4: 2, h5: 5, h6: 4 };
    renderHistogram({
      buckets: [{
        bucket: '2024-03-01T00:00:00Z',
        total: 21,
        type_counts: { file: 1, process: 6, registry: 3, service: 2, task: 5, network: 4 },
        hostname_counts,
        max_score: 72.6,
      }],
      availableHostnames: Object.keys(hostname_counts),
    });

    fireEvent.mouseEnter(bucketCells()[0]);
    const tooltip = await screen.findByRole('tooltip');
    expect(within(tooltip).getByText('21 timeline points')).toBeTruthy();
    expect(within(tooltip).getByText('Highest score').nextElementSibling!.textContent).toBe('73');
    expect(within(tooltip).getByText('+1 more object type')).toBeTruthy();
    expect(within(tooltip).queryByText('file')).toBeNull();
    expect(within(tooltip).getByText('Hosts in bucket (6)')).toBeTruthy();
    expect(within(tooltip).getByText('h2').parentElement!.nextElementSibling!.textContent).toBe('6 · 29%');
    expect(within(tooltip).queryByText('h1')).toBeNull();
    expect(within(tooltip).getByText('+1 other host')).toBeTruthy();
  });

  it('names an unscored score bucket', async () => {
    renderHistogram({
      histogramMode: 'score',
      scoreBuckets: [{ bucket: '2024-03-01T00:00:00Z', count: 3, sum_score: 30.4, max_score: 20, hostname_counts: { alpha: 3 } }],
    });

    fireEvent.mouseEnter(bucketCells()[0]);
    const tooltip = await screen.findByRole('tooltip');
    expect(within(tooltip).getByText('Timeline points').nextElementSibling!.textContent).toBe('3');
    expect(within(tooltip).getByText('Score sum').nextElementSibling!.textContent).toBe('30');
    expect(within(tooltip).getByText('No score above 20 in this bucket')).toBeTruthy();
  });
});

describe('TimelineHistogram focus', () => {
  it('moves the tab stop back to the first bar when the mode changes', () => {
    const { rerenderWith } = renderHistogram({ buckets: COUNT_FILTERED, scoreBuckets: SCORE_FILTERED });
    act(() => bucketCells()[0].focus());
    fireEvent.keyDown(bucketCells()[0], { key: 'End' });
    expect(bucketCells().map((cell) => cell.tabIndex)).toEqual([-1, -1, -1, 0]);

    rerenderWith({ histogramMode: 'score' });
    expect(bucketCells().map((cell) => cell.tabIndex)).toEqual([0, -1, -1, -1]);
  });

  it('keeps the tab stop on the last bar when the bars get fewer', () => {
    const { rerenderWith } = renderHistogram({ buckets: COUNT_FILTERED });
    act(() => bucketCells()[0].focus());
    fireEvent.keyDown(bucketCells()[0], { key: 'End' });

    rerenderWith({ buckets: COUNT_FILTERED.slice(0, 1) });
    expect(bucketCells().map((cell) => cell.tabIndex)).toEqual([0]);
    rerenderWith({ buckets: COUNT_FILTERED });
    expect(bucketCells().map((cell) => cell.tabIndex)).toEqual([0, -1, -1, -1]);
  });

  // A cancelled key does not scroll the page.
  it('cancels the keys that move the tab stop, and only those', () => {
    renderHistogram({ buckets: COUNT_FILTERED });
    act(() => bucketCells()[0].focus());

    expect(fireEvent.keyDown(bucketCells()[0], { key: 'ArrowRight' })).toBe(false);
    expect(fireEvent.keyDown(document.activeElement!, { key: 'End' })).toBe(false);
    expect(fireEvent.keyDown(document.activeElement!, { key: 'ArrowRight' })).toBe(true);
    expect(fireEvent.keyDown(document.activeElement!, { key: 'Home' })).toBe(false);
    expect(fireEvent.keyDown(document.activeElement!, { key: 'ArrowLeft' })).toBe(true);
  });

  it('moves to the first bar on Home', () => {
    renderHistogram({ buckets: COUNT_FILTERED });
    act(() => bucketCells()[0].focus());
    fireEvent.keyDown(bucketCells()[0], { key: 'End' });
    fireEvent.keyDown(document.activeElement!, { key: 'Home' });

    expect(document.activeElement).toBe(bucketCells()[0]);
    expect(bucketCells().map((cell) => cell.tabIndex)).toEqual([0, -1, -1, -1]);
  });

  it('selects a bar on Space, inside the visible range', () => {
    const onBrushSelectionChange = vi.fn();
    renderHistogram({ buckets: COUNT_FILTERED, from: '2024-03-01T08:00:00', onBrushSelectionChange });

    fireEvent.keyDown(bucketCells()[0], { key: ' ' });
    expect(onBrushSelectionChange).toHaveBeenCalledWith({ from: '2024-03-01T08:00:00', to: '2024-03-01T23:59:59.999999999' });
  });
});

describe('TimelineHistogram controls', () => {
  it('names the automatic bar size and the sizes that need a closer range', async () => {
    const onBucketSizeChange = vi.fn();
    renderHistogram({
      buckets: COUNT_FILTERED,
      bucketSizeAvailability: { minute: false, hour: true, day: true, week: true, month: true, year: true },
      onBucketSizeChange,
    });
    const select = screen.getByRole('textbox', { name: 'Bar size' }) as HTMLInputElement;
    expect(select.value).toBe('Auto · Days');

    fireEvent.click(select);
    const options = await screen.findAllByRole('option');
    expect(options.map((option) => [option.textContent, option.getAttribute('data-combobox-disabled')])).toEqual([
      ['Auto · Days', null],
      ['Minutes — zoom in', 'true'],
      ['Hours', null],
      ['Days', null],
      ['Weeks', null],
      ['Months', null],
      ['Years', null],
    ]);
    fireEvent.click(screen.getByRole('option', { name: 'Weeks' }));
    expect(onBucketSizeChange).toHaveBeenCalledWith('week');
  });

  it('shows the chosen bar size', () => {
    renderHistogram({ buckets: COUNT_FILTERED, bucketSize: 'week', bucketSizeOverride: 'week' });

    expect((screen.getByRole('textbox', { name: 'Bar size' }) as HTMLInputElement).value).toBe('Weeks');
  });

  it('switches between event volume and total score', () => {
    const onHistogramModeChange = vi.fn();
    renderHistogram({ buckets: COUNT_FILTERED, onHistogramModeChange });

    fireEvent.click(screen.getByRole('radio', { name: 'Total score' }));
    expect(onHistogramModeChange).toHaveBeenCalledWith('score');
  });

  it('steps through the selection history', () => {
    const onNavigateSelectionBack = vi.fn();
    const onNavigateSelectionForward = vi.fn();
    const { rerenderWith } = renderHistogram({ buckets: COUNT_FILTERED, onNavigateSelectionBack, onNavigateSelectionForward });
    const back = () => screen.getByRole('button', { name: 'Back to previous selection' }) as HTMLButtonElement;
    const forward = () => screen.getByRole('button', { name: 'Forward to next selection' }) as HTMLButtonElement;
    expect([back().disabled, forward().disabled]).toEqual([true, true]);

    rerenderWith({ canNavigateSelectionBack: true, canNavigateSelectionForward: true });
    fireEvent.click(back());
    fireEvent.click(forward());
    expect(onNavigateSelectionBack).toHaveBeenCalledTimes(1);
    expect(onNavigateSelectionForward).toHaveBeenCalledTimes(1);
  });

  it('clears a selection, also one that is the visible range', () => {
    const onBrushSelectionChange = vi.fn();
    const selection = { from: '2024-03-02T00:00:00', to: '2024-03-02T23:59:59.999999999' };
    const { rerenderWith } = renderHistogram({ buckets: COUNT_FILTERED, onBrushSelectionChange });
    expect(screen.queryByRole('button', { name: 'Clear Selection' })).toBeNull();

    rerenderWith({ brushSelection: selection, from: selection.from, to: selection.to });
    fireEvent.click(screen.getByRole('button', { name: 'Clear Selection' }));
    expect(onBrushSelectionChange).toHaveBeenCalledWith(null);
  });
});

describe('TimelineHistogram host picker', () => {
  const MANY = ['alpha', 'beta', 'gamma', 'delta', 'epsilon'];

  function openPicker(compared: string[] = [], overrides: Partial<HistogramProps> = {}) {
    const onComparedHostnamesChange = vi.fn();
    renderHistogram({
      buckets: COUNT_FILTERED,
      availableHostnames: MANY,
      comparedHostnames: compared,
      onComparedHostnamesChange,
      ...overrides,
    });
    const button = screen.getByRole('button', { name: /^Choose hosts for breakdown\./ });
    fireEvent.click(button);
    return { button, onComparedHostnamesChange };
  }

  const hostBoxes = () => screen.getAllByRole('checkbox') as HTMLInputElement[];

  it('summarizes the choice on its button', () => {
    const { button } = openPicker(['gamma', 'alpha']);

    expect(button.getAttribute('aria-label')).toBe('Choose hosts for breakdown. 2 of 5 hosts selected.');
    expect(button.getAttribute('aria-expanded')).toBe('true');
    expect(button.textContent).toBe('2 selected');
    expect(screen.getByText('2 / 4 selected')).toBeTruthy();
  });

  it('explains that each bar shows the chosen hosts\' share and groups the others', () => {
    openPicker(['gamma']);

    expect(screen.getByText(
      'Select up to four named hosts. Each event-volume bar shows their proportional share; '
      + 'unselected hosts are grouped as Other.',
    )).toBeTruthy();
  });

  it('asks for up to four hosts when none is chosen', () => {
    const { button } = openPicker();

    expect(button.textContent).toBe('Select up to 4');
    expect((screen.getByRole('button', { name: 'Clear' }) as HTMLButtonElement).disabled).toBe(true);
  });

  it('adds and removes a host, keeping the order of the choice', () => {
    const { onComparedHostnamesChange } = openPicker(['gamma']);

    fireEvent.click(screen.getByRole('checkbox', { name: 'alpha' }));
    fireEvent.click(screen.getByRole('checkbox', { name: 'gamma' }));
    expect(onComparedHostnamesChange.mock.calls).toEqual([[['gamma', 'alpha']], [[]]]);
  });

  it('allows no fifth host', () => {
    const { onComparedHostnamesChange } = openPicker(['alpha', 'beta', 'gamma', 'delta']);

    expect(hostBoxes().map((box) => [box.checked, box.disabled])).toEqual([
      [true, false], [true, false], [true, false], [true, false], [false, true],
    ]);
    fireEvent.click(screen.getByRole('checkbox', { name: 'epsilon' }));
    expect(onComparedHostnamesChange).not.toHaveBeenCalled();
  });

  it('filters the hosts by a search and forgets it when it closes', () => {
    const { button } = openPicker();
    const search = () => screen.getByRole('textbox', { name: 'Search hosts for breakdown' }) as HTMLInputElement;

    fireEvent.change(search(), { target: { value: '  LP ' } });
    expect(hostBoxes().map((box) => box.labels?.[0]?.textContent)).toEqual(['alpha']);
    fireEvent.change(search(), { target: { value: 'zeta' } });
    expect(screen.getByText('No matching host')).toBeTruthy();

    fireEvent.keyDown(search(), { key: 'Escape' });
    expect(button.getAttribute('aria-expanded')).toBe('false');
    fireEvent.click(button);
    expect(search().value).toBe('');
    expect(hostBoxes()).toHaveLength(5);
  });

  it('clears the choice', () => {
    const { onComparedHostnamesChange } = openPicker(['beta']);

    fireEvent.click(screen.getByRole('button', { name: 'Clear' }));
    expect(onComparedHostnamesChange).toHaveBeenCalledWith([]);
  });
});

describe('TimelineHistogram range presets', () => {
  function presetRanges(overrides: Partial<HistogramProps> = {}) {
    const onDateRangeChange = vi.fn();
    const view = renderHistogram({ buckets: COUNT_FILTERED, onDateRangeChange, ...overrides });
    for (const name of ['Last 2 days', 'Last 7 days', 'Last 30 days', 'Last 3 months']) {
      fireEvent.click(screen.getByRole('button', { name }));
    }
    return { ...view, ranges: onDateRangeChange.mock.calls };
  }

  it('ends on the day of the latest evidence in the last bar', () => {
    const { ranges } = presetRanges();

    expect(ranges).toEqual([
      ['2024-03-03T00:00:00', '2024-03-04T23:59:59.999999999'],
      ['2024-02-27T00:00:00', '2024-03-04T23:59:59.999999999'],
      ['2024-02-04T00:00:00', '2024-03-04T23:59:59.999999999'],
      ['2023-12-04T00:00:00', '2024-03-04T23:59:59.999999999'],
    ]);
  });

  it('prefers the latest timestamp inside the last bar', () => {
    const buckets = [{ ...COUNT_FILTERED[0], bucket: '2024-03-01T00:00:00Z', latest_ts: '2024-03-12T10:00:00Z' }];
    const { ranges } = presetRanges({ buckets, bucketSize: 'month', caseMaxDate: '2024-03-20T00:00:00Z' });

    expect(ranges[0]).toEqual(['2024-03-11T00:00:00', '2024-03-12T23:59:59.999999999']);
  });

  it('prefers the latest observed evidence to a future scheduled time in the last bar', () => {
    const buckets = [{ ...COUNT_FILTERED[0], bucket: '2024-03-01T00:00:00Z', latest_ts: '2024-03-27T12:00:00Z' }];
    const { ranges } = presetRanges({
      buckets,
      bucketSize: 'month',
      caseMaxDate: '2024-03-27T12:00:00Z',
      latestEvidence: '2024-03-06T15:05:26Z',
    });

    expect(ranges[1]).toEqual(['2024-02-29T00:00:00', '2024-03-06T23:59:59.999999999']);
    expect(screen.getByRole('button', { name: 'Last 7 days' }).title)
      .toBe('Whole UTC days ending on 2024-03-06');
  });

  it('keeps the last bar when the latest observed evidence cannot be read', () => {
    expect(presetRanges({ latestEvidence: 'not a time' }).ranges[0])
      .toEqual(['2024-03-03T00:00:00', '2024-03-04T23:59:59.999999999']);
  });

  it('ends with the last bar when the latest evidence lies beyond it or is unknown', () => {
    expect(presetRanges({ caseMaxDate: '2025-01-01T00:00:00Z' }).ranges[0])
      .toEqual(['2024-03-03T00:00:00', '2024-03-04T23:59:59.999999999']);
    cleanup();
    expect(presetRanges({ caseMaxDate: null, bucketSize: 'week', buckets: [{ ...COUNT_FILTERED[0], bucket: '2024-03-04T00:00:00Z' }] }).ranges[0])
      .toEqual(['2024-03-09T00:00:00', '2024-03-10T23:59:59.999999999']);
  });

  it('keeps its anchor while a range is set', () => {
    const onDateRangeChange = vi.fn();
    const { rerenderWith } = renderHistogram({ buckets: COUNT_FILTERED, onDateRangeChange });

    rerenderWith({ from: '2024-01-01T00:00:00', buckets: [{ ...COUNT_FILTERED[0], bucket: '2024-01-01T00:00:00Z' }] });
    fireEvent.click(screen.getByRole('button', { name: 'Last 2 days' }));
    expect(onDateRangeChange).toHaveBeenCalledWith('2024-03-03T00:00:00', '2024-03-04T23:59:59.999999999');
  });

  it('counts back from today before any bar has loaded', () => {
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(new Date('2024-05-10T15:00:00Z'));
    const { ranges } = presetRanges({ buckets: [], from: '2024-01-01T00:00:00' });

    expect(ranges[0]).toEqual(['2024-05-09T00:00:00', '2024-05-10T23:59:59.999999999']);
  });

  it('shows the configured date window, without asking for the full case', () => {
    const onShowCaseRange = vi.fn();
    const onReset = vi.fn();
    renderHistogram({ buckets: COUNT_FILTERED, onShowCaseRange, onReset });

    fireEvent.click(screen.getByRole('button', { name: 'Show the configured date window, 2000-01-01 to 2026-11-15' }));
    expect({ caseRange: onShowCaseRange.mock.calls.length, fullCase: onReset.mock.calls.length })
      .toEqual({ caseRange: 1, fullCase: 0 });
  });

  it('can show the configured date window before the case range is known', () => {
    renderHistogram({ buckets: COUNT_FILTERED, caseMinDate: null });

    expect((screen.getByRole('button', { name: /^Show the configured date window/ }) as HTMLButtonElement).disabled).toBe(false);
  });
});

describe('TimelineHistogram fitted axis', () => {
  const FIT = { key: 'k', from: '2024-03-01T00:00:00', to: '2024-03-04T23:59:59.999999999', selectedPoints: 144, windowPoints: 900 };
  const fitted = { buckets: COUNT_FILTERED, baselineBuckets: COUNT_BASELINE, histogramFit: FIT };

  it('says what the axis holds and leads to the case range', async () => {
    const onShowCaseRange = vi.fn();
    renderHistogram({ ...fitted, onShowCaseRange });

    const status = screen.getByRole('button', {
      name: 'Fitted axis, 2024-03-01 to 2024-03-04, 130 of the 144 timeline points of this view. Show case range.',
    });
    expect(status.textContent).toBe('Fitted axis · Show case range');
    fireEvent.mouseEnter(status);
    expect((await screen.findByRole('tooltip')).textContent).toContain('The table lists every point either way');

    fireEvent.click(status);
    expect(onShowCaseRange).toHaveBeenCalledTimes(1);
  });

  it('waits for the bars before it says what the axis holds', () => {
    renderHistogram({ ...fitted, loading: true });

    expect(screen.queryByRole('button', { name: /^Fitted axis/ })).toBeNull();
  });

  it('offers to fit the axis again', () => {
    const onFitToResult = vi.fn();
    renderHistogram({ buckets: COUNT_FILTERED, fitOffered: true, onFitToResult });

    fireEvent.click(screen.getByRole('button', { name: 'Fit axis to evidence' }));
    expect(onFitToResult).toHaveBeenCalledTimes(1);
  });

  it('says nothing about the axis while it is not fitted and no fit is offered', () => {
    renderHistogram({ buckets: COUNT_FILTERED });

    expect(screen.queryByRole('button', { name: /^Fitted axis|^Fit axis/ })).toBeNull();
  });
});
