// @vitest-environment jsdom
import type { ComponentProps, ReactElement } from 'react';
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import type { ScoreBucket, TimeBucket } from '../api/types';
import { theme } from '../theme';
import { TimelineHistogram } from './TimelineHistogram';

// Every bar sits in its own Tooltip, so counting the Tooltips that wrap a
// bucket cell counts bar renders. The real Tooltip still renders.
const renders = vi.hoisted(() => ({ bars: 0 }));
vi.mock('@mantine/core', async (importOriginal) => {
  const mantine = await importOriginal<typeof import('@mantine/core')>();
  function CountingTooltip(props: ComponentProps<typeof mantine.Tooltip>) {
    const child = props.children as ReactElement<Record<string, unknown>>;
    if (child.props['data-timeline-bucket'] !== undefined) renders.bars += 1;
    return <mantine.Tooltip {...props} />;
  }
  return { ...mantine, Tooltip: Object.assign(CountingTooltip, mantine.Tooltip) };
});

type HistogramProps = ComponentProps<typeof TimelineHistogram>;

const HOSTS = ['alpha', 'beta', 'gamma'];

// Four days of unfiltered context; the third is empty.
const COUNT_BASELINE: TimeBucket[] = [
  { bucket: '2024-03-01T00:00:00Z', total: 40, type_counts: { file: 40 }, hostname_counts: { alpha: 20, beta: 15, gamma: 5 }, max_score: 85 },
  { bucket: '2024-03-02T00:00:00Z', total: 1, type_counts: { file: 1 }, hostname_counts: { beta: 1 }, max_score: 30 },
  { bucket: '2024-03-03T00:00:00Z', total: 0, type_counts: {}, hostname_counts: {}, max_score: 0 },
  { bucket: '2024-03-04T00:00:00Z', total: 200, type_counts: { process: 200 }, hostname_counts: { gamma: 100, alpha: 100 }, max_score: 65 },
];

// The filtered view of the same days: nothing matches on the second and third.
const COUNT_FILTERED: TimeBucket[] = [
  { bucket: '2024-03-01T00:00:00Z', total: 10, type_counts: { file: 10 }, hostname_counts: { alpha: 5, beta: 1, gamma: 4 }, max_score: 85 },
  { bucket: '2024-03-04T00:00:00Z', total: 120, type_counts: { process: 120 }, hostname_counts: { gamma: 70, alpha: 50 }, max_score: 45 },
];

const SCORE_BASELINE: ScoreBucket[] = [
  { bucket: '2024-03-01T00:00:00Z', count: 40, sum_score: 600, max_score: 85, hostname_counts: { alpha: 20, beta: 15, gamma: 5 } },
  { bucket: '2024-03-02T00:00:00Z', count: 1, sum_score: 30, max_score: 30, hostname_counts: { beta: 1 } },
  { bucket: '2024-03-03T00:00:00Z', count: 0, sum_score: 0, max_score: 0, hostname_counts: {} },
  { bucket: '2024-03-04T00:00:00Z', count: 200, sum_score: 900, max_score: 65, hostname_counts: { gamma: 100, alpha: 100 } },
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
    ...overrides,
  };
}

function renderHistogram(overrides: Partial<HistogramProps> = {}) {
  return render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <TimelineHistogram {...histogramProps(overrides)} />
    </MantineProvider>,
  );
}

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
});

afterEach(() => {
  cleanup();
  window.localStorage.clear();
});

// Bar heights are log-scaled against the tallest bar of the baseline.
const pct = (value: number, max: number) => `${(Math.log1p(value) / Math.log1p(max)) * 100}%`;

const ALERT = 'var(--mantine-color-red-6)';
const WARNING = 'var(--mantine-color-forensicYellow-5)';
const NOTICE = 'var(--mantine-color-forensicBlue-5)';
const INFO = 'var(--mantine-color-forensicGreen-5)';
const UNSCORED = 'var(--mantine-color-dark-3)';
const OUTLINE = '1px solid var(--mantine-color-gray-1)';

function bucketCells() {
  return [...document.querySelectorAll<HTMLElement>('[data-timeline-bucket]')];
}

// A bar is a focusable cell with two absolutely positioned layers at its
// bottom: the muted baseline, then the colored bar, which may hold the host
// strip.
function describeBar(cell: HTMLElement) {
  const [baseline, fill] = [...cell.querySelectorAll<HTMLElement>('div')]
    .filter((layer) => layer.style.bottom === '0px' && layer.style.height.endsWith('%'));
  const strip = fill.querySelector<HTMLElement>('div');
  return {
    label: cell.getAttribute('aria-label'),
    tabIndex: cell.tabIndex,
    width: cell.style.width,
    opacity: cell.style.opacity,
    transition: cell.style.transition,
    baseline: {
      hidden: baseline.getAttribute('aria-hidden'),
      height: baseline.style.height,
      minHeight: baseline.style.minHeight,
      background: baseline.style.background,
      opacity: baseline.style.opacity,
    },
    bar: {
      height: fill.style.height,
      minHeight: fill.style.minHeight,
      background: fill.style.background,
      outline: fill.style.outline,
    },
    strip: strip
      ? {
        hidden: strip.getAttribute('aria-hidden'),
        height: strip.style.height,
        segments: [...strip.children].map((segment) => {
          const style = (segment as HTMLElement).style;
          return `${style.flexGrow} ${style.background}`;
        }),
      }
      : null,
  };
}

// Selection state only: opacity (selected 1, dimmed 0.3, none 0.8) and the
// outline of the colored bar.
function selectionState() {
  return bucketCells().map((cell) => {
    const { opacity, bar } = describeBar(cell);
    return `${opacity} ${bar.outline}`;
  });
}

// Gives the bar container the 800 px box the histogram assumes before it is
// measured, and returns the pointer position of a bar's centre.
function stubContainerBox() {
  const container = bucketCells()[0].parentElement!;
  container.getBoundingClientRect = () => ({
    x: 0, y: 0, left: 0, top: 0, right: 800, bottom: 120, width: 800, height: 120, toJSON: () => ({}),
  });
  // Bars between 2 and 24 px wide with 1 px gaps, centred in the 792 px
  // content box.
  const count = bucketCells().length;
  const barWidth = Math.max(2, Math.min(24, (792 - (count - 1)) / count));
  const contentLeft = 4 + Math.max(0, (792 - (count * barWidth + count - 1)) / 2);
  return { container, xOf: (index: number) => contentLeft + index * (barWidth + 1) + barWidth / 2 };
}

describe('TimelineHistogram bars', () => {
  it('draws count bars from the bucket totals', () => {
    renderHistogram({ buckets: COUNT_BASELINE });

    expect(bucketCells().map(describeBar)).toEqual([
      {
        label: '2024-03-01 UTC, 40 selected of 40 total timeline points, highest selected score 85, 3 hosts; largest contributor alpha with 20 timeline points, 50%',
        tabIndex: 0,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: pct(40, 200), minHeight: '4px', background: UNSCORED, opacity: '0' },
        bar: { height: pct(40, 200), minHeight: '4px', background: ALERT, outline: 'none' },
        strip: null,
      },
      {
        label: '2024-03-02 UTC, 1 selected of 1 total timeline points, highest selected score 30, 1 host; largest contributor beta with 1 timeline point, 100%',
        tabIndex: -1,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: pct(1, 200), minHeight: '4px', background: UNSCORED, opacity: '0' },
        bar: { height: pct(1, 200), minHeight: '4px', background: INFO, outline: 'none' },
        strip: null,
      },
      {
        label: '2024-03-03 UTC, 0 selected of 0 total timeline points, highest selected score 0, no host breakdown available',
        tabIndex: -1,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: '0%', minHeight: '0px', background: UNSCORED, opacity: '0' },
        bar: { height: '0%', minHeight: '0px', background: UNSCORED, outline: 'none' },
        strip: null,
      },
      {
        // A tie between hosts goes to the first name.
        label: '2024-03-04 UTC, 200 selected of 200 total timeline points, highest selected score 65, 2 hosts; largest contributor alpha with 100 timeline points, 50%',
        tabIndex: -1,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: '100%', minHeight: '4px', background: UNSCORED, opacity: '0' },
        bar: { height: '100%', minHeight: '4px', background: WARNING, outline: 'none' },
        strip: null,
      },
    ]);
  });

  it('draws the filtered count over the baseline with the compared hosts in a strip', () => {
    renderHistogram({
      buckets: COUNT_FILTERED,
      baselineBuckets: COUNT_BASELINE,
      comparedHostnames: ['gamma', 'alpha'],
    });

    expect(bucketCells().map(describeBar)).toEqual([
      {
        label: '2024-03-01 UTC, 10 selected of 40 total timeline points, highest selected score 85, host breakdown: gamma 4 timeline points, 40%; alpha 5 timeline points, 50%; Other hosts 1 timeline point, 10%',
        tabIndex: 0,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: pct(40, 200), minHeight: '4px', background: UNSCORED, opacity: '0.28' },
        bar: { height: pct(10, 200), minHeight: '8px', background: ALERT, outline: 'none' },
        // Compared hosts in their chosen order, then the remaining hosts.
        strip: {
          hidden: 'true',
          height: '6px',
          segments: ['4 rgb(53, 220, 255)', '5 rgb(255, 210, 31)', '1 rgb(112, 128, 140)'],
        },
      },
      {
        label: '2024-03-02 UTC, 0 selected of 1 total timeline points, highest selected score 0, no host breakdown available',
        tabIndex: -1,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: pct(1, 200), minHeight: '4px', background: UNSCORED, opacity: '0.28' },
        bar: { height: '0%', minHeight: '0px', background: UNSCORED, outline: 'none' },
        strip: null,
      },
      {
        label: '2024-03-03 UTC, 0 selected of 0 total timeline points, highest selected score 0, no host breakdown available',
        tabIndex: -1,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: '0%', minHeight: '0px', background: UNSCORED, opacity: '0.28' },
        bar: { height: '0%', minHeight: '0px', background: UNSCORED, outline: 'none' },
        strip: null,
      },
      {
        // Hosts without timeline points in the bucket leave the strip.
        label: '2024-03-04 UTC, 120 selected of 200 total timeline points, highest selected score 45, host breakdown: gamma 70 timeline points, 58%; alpha 50 timeline points, 42%; Other hosts 0 timeline points, 0%',
        tabIndex: -1,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: '100%', minHeight: '4px', background: UNSCORED, opacity: '0.28' },
        bar: { height: pct(120, 200), minHeight: '8px', background: NOTICE, outline: 'none' },
        strip: {
          hidden: 'true',
          height: '6px',
          segments: ['70 rgb(53, 220, 255)', '50 rgb(255, 210, 31)'],
        },
      },
    ]);
  });

  it('draws score bars from the summed score without a host strip', () => {
    renderHistogram({
      histogramMode: 'score',
      scoreBuckets: SCORE_FILTERED,
      baselineScoreBuckets: SCORE_BASELINE,
      comparedHostnames: ['gamma', 'alpha'],
    });

    expect(bucketCells().map(describeBar)).toEqual([
      {
        label: '2024-03-01 UTC, 10 selected of 40 total timeline points, selected score 250, highest selected score 85, host distribution is based on timeline-point counts, host breakdown: gamma 4 timeline points, 40%; alpha 5 timeline points, 50%; Other hosts 1 timeline point, 10%',
        tabIndex: 0,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: pct(600, 900), minHeight: '4px', background: UNSCORED, opacity: '0.28' },
        bar: { height: pct(250.4, 900), minHeight: '4px', background: ALERT, outline: 'none' },
        strip: null,
      },
      {
        label: '2024-03-02 UTC, 0 selected of 1 total timeline points, selected score 0, highest selected score 0, host distribution is based on timeline-point counts, no host breakdown available',
        tabIndex: -1,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: pct(30, 900), minHeight: '4px', background: UNSCORED, opacity: '0.28' },
        bar: { height: '0%', minHeight: '0px', background: UNSCORED, outline: 'none' },
        strip: null,
      },
      {
        label: '2024-03-03 UTC, 0 selected of 0 total timeline points, selected score 0, highest selected score 0, host distribution is based on timeline-point counts, no host breakdown available',
        tabIndex: -1,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: '0%', minHeight: '0px', background: UNSCORED, opacity: '0.28' },
        bar: { height: '0%', minHeight: '0px', background: UNSCORED, outline: 'none' },
        strip: null,
      },
      {
        label: '2024-03-04 UTC, 120 selected of 200 total timeline points, selected score 540, highest selected score 45, host distribution is based on timeline-point counts, host breakdown: gamma 70 timeline points, 58%; alpha 50 timeline points, 42%; Other hosts 0 timeline points, 0%',
        tabIndex: -1,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: '100%', minHeight: '4px', background: UNSCORED, opacity: '0.28' },
        bar: { height: pct(540, 900), minHeight: '4px', background: NOTICE, outline: 'none' },
        strip: null,
      },
    ]);
  });

  it('outlines the bars of a committed selection and dims the others', () => {
    renderHistogram({
      buckets: COUNT_FILTERED,
      baselineBuckets: COUNT_BASELINE,
      brushSelection: { from: '2024-03-02T00:00:00', to: '2024-03-03T23:59:59.999999999' },
    });

    expect(selectionState()).toEqual([
      '0.3 none',
      `1 ${OUTLINE}`,
      `1 ${OUTLINE}`,
      '0.3 none',
    ]);
  });

  it('does not mark a selection that is already the visible range', () => {
    renderHistogram({
      buckets: COUNT_FILTERED,
      baselineBuckets: COUNT_BASELINE,
      from: '2024-03-02T00:00:00',
      to: '2024-03-03T23:59:59.999999999',
      brushSelection: { from: '2024-03-02T00:00:00', to: '2024-03-03T23:59:59.999999999' },
    });

    expect(selectionState()).toEqual(['0.8 none', '0.8 none', '0.8 none', '0.8 none']);
  });

  it('marks the dragged bars while dragging and reports the range on release', () => {
    const onBrushSelectionChange = vi.fn();
    renderHistogram({
      histogramMode: 'score',
      scoreBuckets: SCORE_FILTERED,
      baselineScoreBuckets: SCORE_BASELINE,
      onBrushSelectionChange,
    });
    const { container, xOf } = stubContainerBox();

    fireEvent.mouseDown(container, { button: 0, clientX: xOf(3) });
    fireEvent.mouseMove(container, { clientX: xOf(2) });
    fireEvent.mouseMove(container, { clientX: xOf(1) });

    expect(selectionState()).toEqual([
      '0.3 none',
      `1 ${OUTLINE}`,
      `1 ${OUTLINE}`,
      `1 ${OUTLINE}`,
    ]);
    expect(bucketCells().map((cell) => cell.style.transition)).toEqual(['none', 'none', 'none', 'none']);

    fireEvent.mouseUp(document);

    expect(onBrushSelectionChange).toHaveBeenCalledWith({
      from: '2024-03-02T00:00:00',
      to: '2024-03-04T23:59:59.999999999',
    });
    expect(selectionState()).toEqual(['0.8 none', '0.8 none', '0.8 none', '0.8 none']);
    expect(bucketCells().map((cell) => cell.style.transition)).toEqual([
      'opacity 0.15s', 'opacity 0.15s', 'opacity 0.15s', 'opacity 0.15s',
    ]);
  });

  it('moves the one tabbable bar with the arrow keys', () => {
    renderHistogram({ buckets: COUNT_FILTERED, baselineBuckets: COUNT_BASELINE });
    const tabIndexes = () => bucketCells().map((cell) => cell.tabIndex);

    act(() => bucketCells()[0].focus());
    fireEvent.keyDown(bucketCells()[0], { key: 'ArrowRight' });
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowRight' });

    expect(tabIndexes()).toEqual([-1, -1, 0, -1]);
    expect(document.activeElement).toBe(bucketCells()[2]);

    fireEvent.keyDown(document.activeElement!, { key: 'End' });
    expect(tabIndexes()).toEqual([-1, -1, -1, 0]);
    expect(document.activeElement).toBe(bucketCells()[3]);
  });

  it('shows the bucket details when the pointer rests on a bar', async () => {
    renderHistogram({
      buckets: COUNT_FILTERED,
      baselineBuckets: COUNT_BASELINE,
      comparedHostnames: ['gamma', 'alpha'],
    });

    fireEvent.mouseEnter(bucketCells()[0]);

    expect(await screen.findByText('10 selected / 40 total')).toBeTruthy();
    expect(screen.getByText('Host breakdown (timeline-point share)')).toBeTruthy();
  });

  it('shows the score details when the pointer rests on a score bar', async () => {
    renderHistogram({
      histogramMode: 'score',
      scoreBuckets: SCORE_FILTERED,
      baselineScoreBuckets: SCORE_BASELINE,
    });

    fireEvent.mouseEnter(bucketCells()[3]);

    expect(await screen.findByText('120 / 200')).toBeTruthy();
    expect(screen.getByText('Timeline points by host (not score)')).toBeTruthy();
  });
});

// Hourly buckets with timeline points from three hosts.
function hourlyBuckets(count: number): TimeBucket[] {
  return Array.from({ length: count }, (_, index) => {
    const hostname_counts = { alpha: (index * 7) % 11, beta: (index * 5) % 13, gamma: index % 3 };
    const total = hostname_counts.alpha + hostname_counts.beta + hostname_counts.gamma;
    return {
      bucket: new Date(Date.UTC(2024, 2, 1, index)).toISOString().replace('.000Z', 'Z'),
      total,
      type_counts: { file: total },
      hostname_counts,
      max_score: (index * 17) % 100,
    };
  });
}

describe('TimelineHistogram bar re-renders', () => {
  function renderHourly() {
    // Two days of hourly bars.
    renderHistogram({ buckets: hourlyBuckets(48), bucketSize: 'hour', comparedHostnames: ['gamma', 'alpha'] });
    expect(bucketCells()).toHaveLength(48);
  }

  it('re-renders only the bar that a drag step adds to the selection', () => {
    renderHourly();
    const { container, xOf } = stubContainerBox();
    fireEvent.mouseDown(container, { button: 0, clientX: xOf(10) });

    renders.bars = 0;
    fireEvent.mouseMove(container, { clientX: xOf(11) });
    fireEvent.mouseMove(container, { clientX: xOf(12) });
    fireEvent.mouseMove(container, { clientX: xOf(13) });

    expect(renders.bars).toBe(3);
    expect(selectionState().filter((state) => state.startsWith('1 '))).toHaveLength(4);
  });

  it('re-renders only the two bars whose tab stop moves', () => {
    renderHourly();
    act(() => bucketCells()[0].focus());

    renders.bars = 0;
    fireEvent.keyDown(bucketCells()[0], { key: 'ArrowRight' });
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowRight' });
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowRight' });

    expect(renders.bars).toBe(6);
    expect(document.activeElement).toBe(bucketCells()[3]);
  });

  it('does not re-render the bars when the chart height changes', () => {
    renderHourly();

    renders.bars = 0;
    fireEvent.keyDown(screen.getByRole('separator', { name: 'Resize timeline height' }), { key: 'ArrowDown' });

    expect(renders.bars).toBe(0);
    expect(bucketCells()[0].parentElement!.style.height).toBe('130px');
  });
});
