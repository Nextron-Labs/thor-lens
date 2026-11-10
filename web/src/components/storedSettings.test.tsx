// @vitest-environment jsdom
import { useLayoutEffect, useRef, type ReactNode } from 'react';
import { MantineProvider } from '@mantine/core';
import { cleanup, render } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest';
import { theme } from '../theme';
import { KeyboardHints } from './KeyboardHints';
import { ResizableLayout } from './ResizableLayout';
import { TimelineHistogram } from './TimelineHistogram';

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

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(() => {
  cleanup();
});

// Reads the DOM of the first commit, which the browser paints before any
// passive effect runs (useLocalStorage reads storage in one by default), and
// again once every effect has run. A parent's layout effect runs after its
// children are in the DOM and before their passive effects.
function readFirstAndFinal<T>(ui: ReactNode, read: (container: HTMLElement) => T) {
  let first: T | undefined;
  function FirstCommit({ children }: { children: ReactNode }) {
    const ref = useRef<HTMLDivElement>(null);
    useLayoutEffect(() => {
      first = read(ref.current!);
    }, []);
    return <div ref={ref}>{children}</div>;
  }
  const { container } = render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <FirstCommit>{ui}</FirstCommit>
    </MantineProvider>,
  );
  return { first, final: read(container) };
}

const separatorValue = (container: HTMLElement, name: string) => container
  .querySelector(`[role="separator"][aria-label="${name}"]`)
  ?.getAttribute('aria-valuenow');

const noop = () => {};

describe('stored settings on the first render', () => {
  it('lays out the stored panel widths', () => {
    window.localStorage.setItem('thor-lens:left-panel-width:v1', '300');
    window.localStorage.setItem('thor-lens:right-panel-width:v1', '500');

    const widths = readFirstAndFinal(
      <ResizableLayout leftPanel="Filters" centerPanel="Timeline" rightPanel="Details" />,
      (container) => ({
        left: separatorValue(container, 'Resize filters panel'),
        right: separatorValue(container, 'Resize evidence detail panel'),
      }),
    );

    expect(widths).toEqual({
      first: { left: '300', right: '500' },
      final: { left: '300', right: '500' },
    });
  });

  it('draws the timeline at its stored height', () => {
    window.localStorage.setItem('thor-lens:histogram-height:v1', '200');

    const heights = readFirstAndFinal(
      <TimelineHistogram
        buckets={[]}
        scoreBuckets={[]}
        baselineBuckets={[]}
        baselineScoreBuckets={[]}
        bucketSize="day"
        bucketSizeOverride="auto"
        bucketSizeAvailability={{ minute: true, hour: true, day: true, week: true, month: true, year: true }}
        onBucketSizeChange={noop}
        onMaxBucketsChange={noop}
        histogramMode="count"
        onHistogramModeChange={noop}
        loading={false}
        error={null}
        onRetry={noop}
        from={null}
        to={null}
        onDateRangeChange={noop}
        brushSelection={null}
        onBrushSelectionChange={noop}
        canNavigateSelectionBack={false}
        canNavigateSelectionForward={false}
        onNavigateSelectionBack={noop}
        onNavigateSelectionForward={noop}
        caseMinDate="2024-03-01T00:00:00Z"
        caseMaxDate="2024-03-04T12:00:00Z"
        fullCaseRange
        configuredRangeExcludedCount={null}
        configuredRangeCountLoading={false}
        availableHostnames={[]}
        comparedHostnames={[]}
        onComparedHostnamesChange={noop}
        onReset={noop}
        configuredWindowDescription="2000-01-01 to 2026-11-15"
        histogramFit={null}
        fitOffered={false}
        onFitToResult={noop}
        onShowCaseRange={noop}
      />,
      (container) => separatorValue(container, 'Resize timeline height'),
    );

    expect(heights).toEqual({ first: '200', final: '200' });
  });

  it('keeps collapsed keyboard hints collapsed', () => {
    window.localStorage.setItem('thor-lens:keyboard-hints-collapsed:v1', 'true');

    const hints = readFirstAndFinal(
      <KeyboardHints />,
      (container) => ({
        collapsed: Boolean(container.querySelector('[aria-label="Show keyboard shortcuts"]')),
        shown: Boolean(container.querySelector('[aria-label="Collapse keyboard shortcuts"]')),
      }),
    );

    expect(hints).toEqual({
      first: { collapsed: true, shown: false },
      final: { collapsed: true, shown: false },
    });
  });
});
