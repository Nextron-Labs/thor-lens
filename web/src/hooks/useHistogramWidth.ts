import { useLayoutEffect, useState, type RefObject } from 'react';
import { maxBarsForWidth } from '../utils/histogramLayout';

/**
 * The measured width of the timeline histogram's chart, 800 px until it is
 * measured. Each measurement also reports how many bars of the smallest width
 * fit, which sizes the buckets the histogram asks for. The chart is measured
 * when it is shown, before it is drawn: drawn at the default width first, its
 * axis made a phone's page wider than the screen.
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

    const resizeObserver = new ResizeObserver((entries) => {
      for (const entry of entries) {
        report(entry.contentRect.width);
      }
    });

    resizeObserver.observe(container);
    return () => resizeObserver.disconnect();
  }, [histogramContainerRef, onMaxBucketsChange, shown]);

  return containerWidth;
}
