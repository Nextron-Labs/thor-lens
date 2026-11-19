// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { maxBarsForWidth } from '../utils/histogramLayout';
import { useHistogramWidth } from './useHistogramWidth';

// The callback of the connected ResizeObserver, so a test can report a width
// as the browser does: at most once per frame.
let resizeCallback: ResizeObserverCallback | null = null;

beforeAll(() => {
  window.ResizeObserver = class {
    constructor(callback: ResizeObserverCallback) {
      resizeCallback = callback;
    }
    observe() {}
    unobserve() {}
    disconnect() {
      resizeCallback = null;
    }
  };
});

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

const FRAME_MS = 16;

function frame(width: number) {
  act(() => {
    resizeCallback?.([{ contentRect: { width } } as ResizeObserverEntry], {} as ResizeObserver);
    vi.advanceTimersByTime(FRAME_MS);
  });
}

function wait(ms: number) {
  act(() => {
    vi.advanceTimersByTime(ms);
  });
}

// A chart laid out at `width` px, measured on mount.
function mount(width: number) {
  const container = document.createElement('div');
  Object.defineProperty(container, 'clientWidth', { value: width });
  document.body.appendChild(container);
  const containerRef = { current: container };
  const onMaxBucketsChange = vi.fn();
  let renders = 0;
  const hook = renderHook(() => {
    renders += 1;
    return useHistogramWidth(containerRef, onMaxBucketsChange);
  });
  return { ...hook, onMaxBucketsChange, renders: () => renders };
}

describe('useHistogramWidth', () => {
  // Dragging the inspector's edge resizes the chart in every frame. Each
  // report draws the chart again and, through the bucket count, the whole
  // Timeline.
  it('measures a drag of the chart edge when it starts and when it has stopped, not in every frame', () => {
    const { result, onMaxBucketsChange, renders } = mount(1014);
    onMaxBucketsChange.mockClear();
    const rendersBefore = renders();

    for (let step = 1; step <= 60; step += 1) frame(1014 - 3 * step);
    const duringDrag = { width: result.current, reports: onMaxBucketsChange.mock.calls.length };
    wait(1000);

    expect({
      duringDrag,
      reports: onMaxBucketsChange.mock.calls.map(([buckets]) => buckets),
      renders: renders() - rendersBefore,
      width: result.current,
    }).toEqual({
      duringDrag: { width: 1011, reports: 1 },
      reports: [maxBarsForWidth(1011), maxBarsForWidth(834)],
      renders: 2,
      width: 834,
    });
  });

  it('measures a single resize at once', () => {
    const { result, onMaxBucketsChange } = mount(1014);
    wait(1000);

    frame(700);

    expect({ width: result.current, buckets: onMaxBucketsChange.mock.lastCall?.[0] })
      .toEqual({ width: 700, buckets: maxBarsForWidth(700) });
  });

  it('reports nothing after the chart is gone', () => {
    const { onMaxBucketsChange, unmount } = mount(1014);
    frame(1000);
    frame(900);
    onMaxBucketsChange.mockClear();

    unmount();
    wait(1000);

    expect(onMaxBucketsChange).not.toHaveBeenCalled();
  });
});
