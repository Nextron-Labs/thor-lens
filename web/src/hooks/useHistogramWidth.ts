import { useEffect, useState, type RefObject } from 'react';
import { maxBarsForWidth } from '../utils/histogramLayout';

/**
 * The measured width of the timeline histogram's chart, 800 px until it is
 * measured. Each measurement also reports how many bars of the smallest width
 * fit, which sizes the buckets the histogram asks for.
 */
export function useHistogramWidth(
  histogramContainerRef: RefObject<HTMLDivElement>,
  onMaxBucketsChange: (maxBuckets: number) => void,
): number {
  const [containerWidth, setContainerWidth] = useState(800);

  // Track container width for responsive bar sizing
  useEffect(() => {
    const container = histogramContainerRef.current;
    if (!container) return;

    const resizeObserver = new ResizeObserver((entries) => {
      for (const entry of entries) {
        const width = entry.contentRect.width;
        setContainerWidth(width);
        onMaxBucketsChange(maxBarsForWidth(width));
      }
    });

    resizeObserver.observe(container);
    return () => resizeObserver.disconnect();
  }, [histogramContainerRef, onMaxBucketsChange]);

  return containerWidth;
}
