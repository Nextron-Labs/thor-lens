// @vitest-environment jsdom
import type { ComponentProps, ReactElement } from 'react';
import { DEFAULT_THEME, MantineProvider, mergeMantineTheme } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import type { ScoreBucket, TimeBucket } from '../api/types';
import { getComparisonHostnameColor, NEUTRAL_HOST_COLOR, theme } from '../theme';
import { colorDistance, VISIONS } from '../utils/colorChecks';
import { scoreBandColor, THOR_SCORE_LEGEND } from '../utils/thorScore';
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
    configuredWindowDescription: '2000-01-01 to 2026-11-15',
    histogramFit: null,
    fitOffered: false,
    onFitToResult: noop,
    onShowCaseRange: noop,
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

const ALERT = scoreBandColor('alert', 'css');
const WARNING = scoreBandColor('warning', 'css');
const NOTICE = scoreBandColor('notice', 'css');
const INFO = scoreBandColor('info', 'css');
const UNSCORED = scoreBandColor('unscored', 'css');
const BASELINE = 'var(--mantine-color-dark-3)';

// A colour as jsdom reports a style's background.
function rgb(color: string): string {
  const value = Number.parseInt(color.slice(1), 16);
  return `rgb(${value >> 16}, ${(value >> 8) & 0xff}, ${value & 0xff})`;
}

function hex(rgbColor: string): string {
  const [red, green, blue] = rgbColor.match(/\d+/g)!.map(Number);
  return `#${[red, green, blue].map((channel) => channel.toString(16).padStart(2, '0')).join('')}`;
}

// A strip segment: its timeline points and colour.
const segment = (count: number, hostname: string | null, compared: string[]) => (
  `${count} ${rgb(hostname ? getComparisonHostnameColor(hostname, compared) : NEUTRAL_HOST_COLOR)}`
);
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
        baseline: { hidden: 'true', height: pct(40, 200), minHeight: '4px', background: BASELINE, opacity: '0' },
        bar: { height: pct(40, 200), minHeight: '4px', background: ALERT, outline: 'none' },
        strip: null,
      },
      {
        label: '2024-03-02 UTC, 1 selected of 1 total timeline points, highest selected score 30, 1 host; largest contributor beta with 1 timeline point, 100%',
        tabIndex: -1,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: pct(1, 200), minHeight: '4px', background: BASELINE, opacity: '0' },
        bar: { height: pct(1, 200), minHeight: '4px', background: INFO, outline: 'none' },
        strip: null,
      },
      {
        label: '2024-03-03 UTC, 0 selected of 0 total timeline points, highest selected score 0, no host breakdown available',
        tabIndex: -1,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: '0%', minHeight: '0px', background: BASELINE, opacity: '0' },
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
        baseline: { hidden: 'true', height: '100%', minHeight: '4px', background: BASELINE, opacity: '0' },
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
        baseline: { hidden: 'true', height: pct(40, 200), minHeight: '4px', background: BASELINE, opacity: '0.28' },
        bar: { height: pct(10, 200), minHeight: '8px', background: ALERT, outline: 'none' },
        // Compared hosts in their chosen order, then the remaining hosts.
        strip: {
          hidden: 'true',
          height: '6px',
          segments: [segment(4, 'gamma', ['gamma', 'alpha']), segment(5, 'alpha', ['gamma', 'alpha']), segment(1, null, [])],
        },
      },
      {
        label: '2024-03-02 UTC, 0 selected of 1 total timeline points, highest selected score 0, no host breakdown available',
        tabIndex: -1,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: pct(1, 200), minHeight: '4px', background: BASELINE, opacity: '0.28' },
        bar: { height: '0%', minHeight: '0px', background: UNSCORED, outline: 'none' },
        strip: null,
      },
      {
        label: '2024-03-03 UTC, 0 selected of 0 total timeline points, highest selected score 0, no host breakdown available',
        tabIndex: -1,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: '0%', minHeight: '0px', background: BASELINE, opacity: '0.28' },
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
        baseline: { hidden: 'true', height: '100%', minHeight: '4px', background: BASELINE, opacity: '0.28' },
        bar: { height: pct(120, 200), minHeight: '8px', background: NOTICE, outline: 'none' },
        strip: {
          hidden: 'true',
          height: '6px',
          segments: [segment(70, 'gamma', ['gamma', 'alpha']), segment(50, 'alpha', ['gamma', 'alpha'])],
        },
      },
    ]);
  });

  it('draws the strip for one compared host', () => {
    renderHistogram({
      buckets: COUNT_FILTERED,
      baselineBuckets: COUNT_BASELINE,
      comparedHostnames: ['alpha'],
    });

    const { bar, strip } = describeBar(bucketCells()[0]);
    expect(bar.minHeight).toBe('8px');
    expect(strip?.segments).toEqual([segment(5, 'alpha', ['alpha']), segment(5, null, [])]);
  });

  it('draws the host strip in colours that no score colour comes near, with any vision', () => {
    const mergedTheme = mergeMantineTheme(DEFAULT_THEME, theme);
    const scoreHexes = THOR_SCORE_LEGEND.map(({ band }) => {
      const [color, shade] = scoreBandColor(band, 'token').split('.');
      return mergedTheme.colors[color][Number(shade)];
    });
    for (const compared of [['alpha'], ['gamma', 'alpha'], ['alpha', 'beta', 'gamma']]) {
      const view = renderHistogram({ buckets: COUNT_FILTERED, baselineBuckets: COUNT_BASELINE, comparedHostnames: compared });
      const segments = bucketCells().flatMap((cell) => describeBar(cell).strip?.segments ?? []);
      expect(segments.length).toBeGreaterThan(0);
      for (const segmentColor of segments.map((entry) => hex(entry.slice(entry.indexOf(' ') + 1)))) {
        for (const scoreHex of scoreHexes) {
          for (const vision of VISIONS) {
            expect(colorDistance(segmentColor, scoreHex, vision), `${segmentColor} and ${scoreHex}, ${vision}`)
              .toBeGreaterThanOrEqual(9);
          }
        }
      }
      view.unmount();
    }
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
        baseline: { hidden: 'true', height: pct(600, 900), minHeight: '4px', background: BASELINE, opacity: '0.28' },
        bar: { height: pct(250.4, 900), minHeight: '4px', background: ALERT, outline: 'none' },
        strip: null,
      },
      {
        label: '2024-03-02 UTC, 0 selected of 1 total timeline points, selected score 0, highest selected score 0, host distribution is based on timeline-point counts, no host breakdown available',
        tabIndex: -1,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: pct(30, 900), minHeight: '4px', background: BASELINE, opacity: '0.28' },
        bar: { height: '0%', minHeight: '0px', background: UNSCORED, outline: 'none' },
        strip: null,
      },
      {
        label: '2024-03-03 UTC, 0 selected of 0 total timeline points, selected score 0, highest selected score 0, host distribution is based on timeline-point counts, no host breakdown available',
        tabIndex: -1,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: '0%', minHeight: '0px', background: BASELINE, opacity: '0.28' },
        bar: { height: '0%', minHeight: '0px', background: UNSCORED, outline: 'none' },
        strip: null,
      },
      {
        label: '2024-03-04 UTC, 120 selected of 200 total timeline points, selected score 540, highest selected score 45, host distribution is based on timeline-point counts, host breakdown: gamma 70 timeline points, 58%; alpha 50 timeline points, 42%; Other hosts 0 timeline points, 0%',
        tabIndex: -1,
        width: '24px',
        opacity: '0.8',
        transition: 'opacity 0.15s',
        baseline: { hidden: 'true', height: '100%', minHeight: '4px', background: BASELINE, opacity: '0.28' },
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

  it('re-renders only the two bars that a Shift step marks and moves the tab stop between', () => {
    renderHourly();
    act(() => bucketCells()[0].focus());
    fireEvent.keyDown(bucketCells()[0], { key: 'ArrowRight', shiftKey: true });

    renders.bars = 0;
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowRight', shiftKey: true });
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowRight', shiftKey: true });
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowRight', shiftKey: true });

    expect(renders.bars).toBe(6);
    expect(selectionState().filter((state) => state.startsWith('1 '))).toHaveLength(5);
  });

  it('does not re-render the bars when the chart height changes', () => {
    renderHourly();

    renders.bars = 0;
    fireEvent.keyDown(screen.getByRole('separator', { name: 'Resize timeline height' }), { key: 'ArrowDown' });

    expect(renders.bars).toBe(0);
    expect(bucketCells()[0].parentElement!.style.height).toBe('130px');
  });
});

// The server returns only the buckets that hold timeline points.
function pointsAt(...buckets: string[]): TimeBucket[] {
  return buckets.map((bucket) => ({
    bucket,
    total: 5,
    type_counts: { file: 5 },
    hostname_counts: { alpha: 5 },
    max_score: 40,
  }));
}

// Each bar's time and timeline points, from the start of its label.
function barTimes() {
  return bucketCells().map((cell) => cell.getAttribute('aria-label')!.split(', ').slice(0, 2).join(', '));
}

describe('TimelineHistogram empty buckets', () => {
  it('draws the empty days between the days with timeline points', () => {
    renderHistogram({ buckets: pointsAt('2024-02-28T00:00:00Z', '2024-03-02T00:00:00Z') });

    expect(barTimes()).toEqual([
      '2024-02-28 UTC, 5 selected of 5 total timeline points',
      '2024-02-29 UTC, 0 selected of 0 total timeline points',
      '2024-03-01 UTC, 0 selected of 0 total timeline points',
      '2024-03-02 UTC, 5 selected of 5 total timeline points',
    ]);
  });

  it.each([
    ['minute', ['2024-03-01T23:58:00Z', '2024-03-02T00:01:00Z'], [
      '2024-03-01 23:58 UTC', '2024-03-01 23:59 UTC', '2024-03-02 00:00 UTC', '2024-03-02 00:01 UTC',
    ]],
    ['hour', ['2024-03-01T22:00:00Z', '2024-03-02T01:00:00Z'], [
      '2024-03-01 22:00 UTC', '2024-03-01 23:00 UTC', '2024-03-02 00:00 UTC', '2024-03-02 01:00 UTC',
    ]],
    // Week buckets start on Monday.
    ['week', ['2024-02-19T00:00:00Z', '2024-03-11T00:00:00Z'], [
      'Week of 2024-02-19 UTC', 'Week of 2024-02-26 UTC', 'Week of 2024-03-04 UTC', 'Week of 2024-03-11 UTC',
    ]],
    ['month', ['2023-11-01T00:00:00Z', '2024-02-01T00:00:00Z'], [
      'November 2023 UTC', 'December 2023 UTC', 'January 2024 UTC', 'February 2024 UTC',
    ]],
    ['year', ['2019-01-01T00:00:00Z', '2022-01-01T00:00:00Z'], ['2019 UTC', '2020 UTC', '2021 UTC', '2022 UTC']],
  ])('steps through the empty %s buckets', (bucketSize, buckets, labels) => {
    renderHistogram({ buckets: pointsAt(...buckets), bucketSize });

    expect(bucketCells().map((cell) => cell.getAttribute('aria-label')!.split(', ')[0])).toEqual(labels);
  });

  it('draws the whole range the investigator set', () => {
    renderHistogram({
      buckets: pointsAt('2024-03-03T00:00:00Z'),
      from: '2024-03-01T12:00:00',
      to: '2024-03-05T23:59:59.999999999',
    });

    expect(barTimes()).toEqual([
      '2024-03-01 UTC, 0 selected of 0 total timeline points',
      '2024-03-02 UTC, 0 selected of 0 total timeline points',
      '2024-03-03 UTC, 5 selected of 5 total timeline points',
      '2024-03-04 UTC, 0 selected of 0 total timeline points',
      '2024-03-05 UTC, 0 selected of 0 total timeline points',
    ]);
  });

  it.each([
    ['minute', '2024-03-01T10:01:00Z', '2024-03-01T10:00:30', '2024-03-01T10:02:10', [
      '2024-03-01 10:00 UTC', '2024-03-01 10:01 UTC', '2024-03-01 10:02 UTC',
    ]],
    ['hour', '2024-03-01T11:00:00Z', '2024-03-01T10:30:00', '2024-03-01T12:10:00', [
      '2024-03-01 10:00 UTC', '2024-03-01 11:00 UTC', '2024-03-01 12:00 UTC',
    ]],
    // 2024-03-01 is a Friday: its week starts on Monday, 2024-02-26.
    ['week', '2024-03-04T00:00:00Z', '2024-03-01T00:00:00', '2024-03-12T00:00:00', [
      'Week of 2024-02-26 UTC', 'Week of 2024-03-04 UTC', 'Week of 2024-03-11 UTC',
    ]],
    ['month', '2024-02-01T00:00:00Z', '2024-01-15T00:00:00', '2024-03-02T00:00:00', [
      'January 2024 UTC', 'February 2024 UTC', 'March 2024 UTC',
    ]],
    ['year', '2020-01-01T00:00:00Z', '2019-06-01T00:00:00', '2021-02-01T00:00:00', ['2019 UTC', '2020 UTC', '2021 UTC']],
  ])('starts and ends a %s range with the buckets that hold its ends', (bucketSize, bucket, from, to, labels) => {
    renderHistogram({ buckets: pointsAt(bucket), bucketSize, from, to });

    expect(bucketCells().map((cell) => cell.getAttribute('aria-label')!.split(', ')[0])).toEqual(labels);
  });

  it('draws a bucket missing from the baseline like an empty one', () => {
    renderHistogram({ buckets: COUNT_FILTERED, baselineBuckets: COUNT_BASELINE });
    const explicit = bucketCells().map(describeBar);
    cleanup();

    renderHistogram({
      buckets: COUNT_FILTERED,
      baselineBuckets: COUNT_BASELINE.filter((bucket) => bucket.total > 0),
    });

    expect(bucketCells().map(describeBar)).toEqual(explicit);
  });

  it('draws the empty score buckets between the scored ones', () => {
    renderHistogram({ histogramMode: 'score', scoreBuckets: SCORE_FILTERED });

    expect(barTimes()).toEqual([
      '2024-03-01 UTC, 10 selected of 10 total timeline points',
      '2024-03-02 UTC, 0 selected of 0 total timeline points',
      '2024-03-03 UTC, 0 selected of 0 total timeline points',
      '2024-03-04 UTC, 120 selected of 120 total timeline points',
    ]);
  });

  // 800 px hold 264 bars of 2 px with 1 px gaps.
  it.each([
    [263, 264],
    [264, 2],
  ])("keeps the server's bars when the empty ones would not fit: %i hours apart", (hours, bars) => {
    const last = new Date(Date.UTC(2024, 2, 1, hours)).toISOString().replace('.000Z', 'Z');
    renderHistogram({ buckets: pointsAt('2024-03-01T00:00:00Z', last), bucketSize: 'hour' });

    expect(bucketCells()).toHaveLength(bars);
  });

  it('selects only the days the dragged bars cover', () => {
    const onBrushSelectionChange = vi.fn();
    renderHistogram({
      buckets: pointsAt('2024-03-01T00:00:00Z', '2024-03-04T00:00:00Z'),
      onBrushSelectionChange,
    });
    const { container, xOf } = stubContainerBox();

    fireEvent.mouseDown(container, { button: 0, clientX: xOf(0) });
    fireEvent.mouseMove(container, { clientX: xOf(1) });
    fireEvent.mouseUp(document);

    expect(onBrushSelectionChange).toHaveBeenCalledWith({
      from: '2024-03-01T00:00:00',
      to: '2024-03-02T23:59:59.999999999',
    });
  });
});

// The axis labels sit in a box that is centred under the bars like the bars
// themselves and is at least as wide as they are. Each label: its text, its
// column (start, centre, end), its alignment and its shift.
function axisLabels(firstLabel: string) {
  const box = screen.getByText(firstLabel).parentElement!;
  return {
    box,
    row: box.parentElement!,
    labels: [...box.children].map((label) => {
      const style = (label as HTMLElement).style;
      return [label.textContent, style.gridColumn, style.textAlign, style.left];
    }),
  };
}

describe('TimelineHistogram axis', () => {
  it('names the first, middle and last bar at the edges and the centre of the bars', () => {
    // Four bars of 24 px with 1 px gaps. The centre lies between the second
    // and the third bar: the middle label moves half a bar to the second.
    renderHistogram({ buckets: COUNT_BASELINE });

    const { box, row, labels } = axisLabels('2024-03-01 UTC');
    expect(labels).toEqual([
      ['2024-03-01 UTC', '1', 'left', ''],
      ['2024-03-02 UTC', '2', 'center', '-12.5px'],
      ['2024-03-04 UTC', '3', 'right', ''],
    ]);
    expect(box.style.minWidth).toBe('99px');
    // The same centre as the bars: the chart's 4 px padding, centred content.
    expect(row.style.justifyContent).toBe('center');
    expect(row.style.padding).toBe('0px 4px');
  });

  it('spans the chart when the bars fill it', () => {
    renderHistogram({ buckets: hourlyBuckets(48), bucketSize: 'hour' });

    const { box, labels } = axisLabels('2024-03-01 00:00 UTC');
    expect(labels.map(([text]) => text)).toEqual([
      '2024-03-01 00:00 UTC',
      '2024-03-01 23:00 UTC',
      '2024-03-02 23:00 UTC',
    ]);
    expect(Number.parseFloat(box.style.minWidth)).toBeCloseTo(792);
  });

  it.each([
    [1, [['2024-03-01 UTC', '2', 'center', '']]],
    [2, [['2024-03-01 UTC', '1', 'left', ''], ['2024-03-02 UTC', '3', 'right', '']]],
    [3, [['2024-03-01 UTC', '1', 'left', ''], ['2024-03-02 UTC', '2', 'center', ''], ['2024-03-03 UTC', '3', 'right', '']]],
  ])('places the labels of %i bars', (count, expected) => {
    renderHistogram({ buckets: COUNT_BASELINE.slice(0, count) });

    expect(axisLabels('2024-03-01 UTC').labels).toEqual(expected);
  });

  it('shows the dragged range and its length under the chart, outside the box that clips the bars', () => {
    renderHistogram({ buckets: COUNT_BASELINE });
    const { container, xOf } = stubContainerBox();

    fireEvent.mouseDown(container, { button: 0, clientX: xOf(1) });
    fireEvent.mouseMove(container, { clientX: xOf(2) });

    const length = screen.getByText('2 days');
    expect(container.style.overflow).toBe('hidden');
    expect(container.contains(length)).toBe(false);
    const { row } = axisLabels('2024-03-01 UTC');
    expect(row.contains(length)).toBe(true);
    expect(row.textContent).toContain('2024-03-02 00:00 UTC2 days2024-03-03 23:59 UTC');

    fireEvent.mouseUp(document);
    expect(screen.queryByText('2 days')).toBeNull();
  });

  it('shows a selection that is not the visible range under the chart', () => {
    renderHistogram({
      buckets: COUNT_BASELINE,
      brushSelection: { from: '2024-03-02T00:00:00', to: '2024-03-02T23:59:59.999999999' },
    });

    const length = screen.getByText('1 day');
    expect(bucketCells()[0].parentElement!.contains(length)).toBe(false);
    expect(axisLabels('2024-03-01 UTC').row.contains(length)).toBe(true);
  });
});
