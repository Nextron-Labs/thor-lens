import { useLayoutEffect, useState, type RefObject } from 'react';
import { maxBarsForWidth } from '../utils/histogramLayout';

// How long the chart's width must stay put before a resize that is still
// going on is measured again.
const RESIZE_SETTLE_MS = 150;

/**
 * The measured width of the timeline histogram's chart, 800 px until it is
 * measured. Each measurement also reports how many bars of the smallest width
 * fit, which sizes the buckets the histogram asks for. The chart is measured
 * when it is shown, before it is drawn: drawn at the default width first, its
 * axis made a phone's page wider than the screen.
 *
 * A resize is measured at once, and one that goes on (dragging a pane's edge
 * resizes the chart in every frame) again only once it has stopped for
 * RESIZE_SETTLE_MS. Each measurement draws the chart and, through the bucket
 * count, the whole Timeline again: measured in every frame, a pane drag took
 * the median frame from 7 to 30 ms. Until the drag stops, the bars keep their
 * width, centred and clipped by the chart.
 */
export function useHistogramWidth(
  histogramContainerRef: RefObject<HTMLDivElement>,
  onMaxBucketsChange: (maxBuckets: number) => void,
  shown = true,
): number {
  const [containerWidth, setContainerWidth] = useState(800);

  // Track container width for responsive bar sizing
  useLayoutEffect(() => {
    const container = histogramContainerRef.current;
    if (!shown || !container) return;

    const report = (width: number) => {
      setContainerWidth(width);
      onMaxBucketsChange(maxBarsForWidth(width));
    };
    // The content box, as ResizeObserver reports it. A chart that is not laid
    // out yet has no width to report.
    const style = window.getComputedStyle(container);
    const width = container.clientWidth
      - Number.parseFloat(style.paddingLeft)
      - Number.parseFloat(style.paddingRight);
    if (width > 0) report(width);

    // While a timer runs, the chart is resizing: the latest width waits for
    // it.
    let settleTimer: number | undefined;
    let pendingWidth: number | null = null;
    const resizeObserver = new ResizeObserver((entries) => {
      const { width: observedWidth } = entries[entries.length - 1].contentRect;
      if (settleTimer === undefined) {
        report(observedWidth);
      } else {
        window.clearTimeout(settleTimer);
        pendingWidth = observedWidth;
      }
      settleTimer = window.setTimeout(() => {
        settleTimer = undefined;
        if (pendingWidth !== null) report(pendingWidth);
        pendingWidth = null;
      }, RESIZE_SETTLE_MS);
    });

    resizeObserver.observe(container);
    return () => {
      resizeObserver.disconnect();
      window.clearTimeout(settleTimer);
    };
  }, [histogramContainerRef, onMaxBucketsChange, shown]);

  return containerWidth;
}
