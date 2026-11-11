// @vitest-environment jsdom
import type { ComponentProps } from 'react';
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { TimeBucket } from '../api/types';
import { theme } from '../theme';
import { TimelineHistogram } from './TimelineHistogram';

// The histogram on a phone: its chart folds away behind a toggle, which the
// viewer's browser remembers, so that the event list starts on the first
// screen.

type HistogramProps = ComponentProps<typeof TimelineHistogram>;

const COLLAPSED_KEY = 'thor-lens:histogram-chart-collapsed:v1';
const NARROW_QUERY = '(max-width: 47.99em)';

// Three days with data and the empty day between them: four bars.
const DAYS: TimeBucket[] = [
  { bucket: '2024-03-01T00:00:00Z', total: 40, type_counts: { file: 40 }, hostname_counts: {}, max_score: 85 },
  { bucket: '2024-03-02T00:00:00Z', total: 1, type_counts: { file: 1 }, hostname_counts: {}, max_score: 30 },
  { bucket: '2024-03-04T00:00:00Z', total: 200, type_counts: { process: 200 }, hostname_counts: {}, max_score: 65 },
];

const noop = () => {};

function histogramProps(overrides: Partial<HistogramProps> = {}): HistogramProps {
  return {
    buckets: DAYS,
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
    fullCaseRange: false,
    configuredRangeExcludedCount: 1806,
    configuredRangeCountLoading: false,
    availableHostnames: [],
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
    <MantineProvider theme={theme} defaultColorScheme="dark" env="test">
      <TimelineHistogram {...histogramProps(overrides)} />
    </MantineProvider>,
  );
}

let narrowScreen = false;
// The callbacks of the connected ResizeObservers, so a test can report a width.
const resizeCallbacks = new Set<ResizeObserverCallback>();

beforeAll(() => {
  window.matchMedia = (query: string) => ({
    matches: query === NARROW_QUERY && narrowScreen,
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  });
  window.ResizeObserver = class {
    callback: ResizeObserverCallback;
    constructor(callback: ResizeObserverCallback) {
      this.callback = callback;
      resizeCallbacks.add(callback);
    }
    observe() {}
    unobserve() {}
    disconnect() {
      resizeCallbacks.delete(this.callback);
    }
  };
});

beforeEach(() => {
  narrowScreen = false;
  resizeCallbacks.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

function reportWidth(width: number) {
  act(() => {
    for (const callback of resizeCallbacks) {
      callback([{ contentRect: { width } } as ResizeObserverEntry], {} as ResizeObserver);
    }
  });
}

const bars = () => document.querySelectorAll('[data-timeline-bucket]').length;
const toggle = () => screen.queryByRole('button', { name: /^(Show|Hide) chart$/ });

describe('TimelineHistogram on a narrow screen', () => {
  it('folds the chart and its controls away, and keeps the date-window status', () => {
    narrowScreen = true;
    renderHistogram();

    expect(toggle()?.textContent).toBe('Show chart');
    expect(toggle()?.getAttribute('aria-expanded')).toBe('false');
    expect(bars()).toBe(0);
    expect(screen.queryByRole('textbox', { name: 'Bar size' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Last 7 days' })).toBeNull();
    expect(screen.getByText('Evidence over time')).toBeTruthy();
    expect(screen.getByText(/1,806 outside date window/)).toBeTruthy();
  });

  it('shows the chart on request and remembers the choice', () => {
    narrowScreen = true;
    renderHistogram();

    fireEvent.click(toggle()!);
    expect(toggle()?.textContent).toBe('Hide chart');
    expect(toggle()?.getAttribute('aria-expanded')).toBe('true');
    expect(bars()).toBe(4);
    expect(screen.getByRole('button', { name: 'Last 7 days' })).toBeTruthy();
    expect(window.localStorage.getItem(COLLAPSED_KEY)).toBe('false');

    cleanup();
    renderHistogram();
    expect(bars()).toBe(4);
    expect(toggle()?.textContent).toBe('Hide chart');
  });

  it('folds the chart again on request and remembers that too', () => {
    narrowScreen = true;
    window.localStorage.setItem(COLLAPSED_KEY, 'false');
    renderHistogram();

    fireEvent.click(screen.getByRole('button', { name: 'Hide chart' }));
    expect(bars()).toBe(0);
    expect(window.localStorage.getItem(COLLAPSED_KEY)).toBe('true');
  });

  it('keeps the bucket count it last had room for while the chart is folded', () => {
    narrowScreen = true;
    window.localStorage.setItem(COLLAPSED_KEY, 'false');
    const onMaxBucketsChange = vi.fn();
    renderHistogram({ onMaxBucketsChange });
    reportWidth(335);
    expect(onMaxBucketsChange).toHaveBeenLastCalledWith(109);

    fireEvent.click(screen.getByRole('button', { name: 'Hide chart' }));
    // A chart that is not displayed would measure 0 px: room for one bar.
    reportWidth(0);
    expect(onMaxBucketsChange).toHaveBeenLastCalledWith(109);
  });
});

describe('TimelineHistogram on a wide screen', () => {
  it('shows the chart without a toggle, whatever a narrow screen stored', () => {
    window.localStorage.setItem(COLLAPSED_KEY, 'true');
    renderHistogram();

    expect(toggle()).toBeNull();
    expect(bars()).toBe(4);
  });
});
