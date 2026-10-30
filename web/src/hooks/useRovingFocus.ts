import { useCallback, useEffect, useRef, useState } from 'react';
import type { HistogramMode } from './useAppState';

/**
 * The one tab stop among the timeline histogram's bars. The arrow keys, Home
 * and End move it and the focus. It stays on the last bar when the bars get
 * fewer, and goes back to the first bar when the histogram mode changes.
 */
export function useRovingFocus(bucketCount: number, histogramMode: HistogramMode) {
  const [focusedBucketIndex, setFocusedBucketIndex] = useState(0);
  const bucketRefs = useRef<Array<HTMLDivElement | null>>([]);
  const tabbableBucketIndex = bucketCount === 0
    ? 0
    : Math.min(focusedBucketIndex, bucketCount - 1);

  useEffect(() => {
    bucketRefs.current.length = bucketCount;
    setFocusedBucketIndex((current) => (
      bucketCount === 0 ? 0 : Math.min(current, bucketCount - 1)
    ));
  }, [bucketCount]);

  useEffect(() => {
    setFocusedBucketIndex(0);
  }, [histogramMode]);

  const registerBucket = useCallback((index: number, node: HTMLDivElement | null) => {
    bucketRefs.current[index] = node;
  }, []);

  // Moves the tab stop and the focus on an arrow key, Home or End, and
  // returns the bar it moved to, or null when the key did not move them.
  const moveBucketFocus = useCallback((
    event: React.KeyboardEvent<HTMLDivElement>,
    index: number,
  ): number | null => {
    let nextIndex = index;
    if (event.key === 'ArrowRight') nextIndex = Math.min(bucketCount - 1, index + 1);
    if (event.key === 'ArrowLeft') nextIndex = Math.max(0, index - 1);
    if (event.key === 'Home') nextIndex = 0;
    if (event.key === 'End') nextIndex = bucketCount - 1;

    if (nextIndex === index) return null;
    event.preventDefault();
    setFocusedBucketIndex(nextIndex);
    bucketRefs.current[nextIndex]?.focus();
    return nextIndex;
  }, [bucketCount]);

  return { tabbableBucketIndex, setFocusedBucketIndex, registerBucket, moveBucketFocus };
}
