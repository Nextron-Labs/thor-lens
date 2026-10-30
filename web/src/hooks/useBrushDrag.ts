import { useCallback, useEffect, useMemo, useState, type RefObject } from 'react';
import { bucketIndexAtX } from '../utils/histogramLayout';

/** The positions of the first and the last of a run of bars. */
export type BucketIndexRange = { startIdx: number; endIdx: number };

/**
 * The run of bars between the bars of two buckets, in either order, or null
 * when a refresh removed either of them.
 */
export function bucketKeyRange(
  buckets: ReadonlyArray<{ bucket: string }>,
  anchorKey: string,
  endKey: string,
): BucketIndexRange | null {
  const keys = buckets.map((bucket) => bucket.bucket);
  const anchorIdx = keys.indexOf(anchorKey);
  const endIdx = keys.indexOf(endKey);
  if (anchorIdx < 0 || endIdx < 0) return null;
  return { startIdx: Math.min(anchorIdx, endIdx), endIdx: Math.max(anchorIdx, endIdx) };
}

/**
 * A brush drag across the timeline histogram's bars. It starts with the main
 * button on the chart, follows the pointer over the whole page while it runs,
 * and ends on a release anywhere, which hands the dragged bars to
 * `onBrushEnd`.
 */
export function useBrushDrag({
  histogramContainerRef,
  currentBuckets,
  barWidth,
  onBrushEnd,
}: {
  histogramContainerRef: RefObject<HTMLDivElement>;
  // The bars as the chart draws them.
  currentBuckets: ReadonlyArray<{ bucket: string }>;
  barWidth: number;
  onBrushEnd: (range: BucketIndexRange) => void;
}) {
  // The bars a drag started and ends on, by bucket: a refresh that adds or
  // removes bars during the drag leaves it on the same bars.
  const [drag, setDrag] = useState<{ anchorKey: string; endKey: string } | null>(null);
  const isDragging = drag !== null;

  // The bucket of the bar under the pointer, or of the edge bar when the
  // pointer is past it.
  const getBucketKeyAtClientX = useCallback((clientX: number) => {
    const container = histogramContainerRef.current;
    if (!container || currentBuckets.length === 0) return null;

    const rect = container.getBoundingClientRect();
    return currentBuckets[bucketIndexAtX(clientX - rect.left, rect.width, currentBuckets.length, barWidth)].bucket;
  }, [histogramContainerRef, currentBuckets, barWidth]);

  // The dragged bars, or null when a refresh removed a bar the drag started
  // or ends on.
  const dragRange = useMemo(
    () => (drag ? bucketKeyRange(currentBuckets, drag.anchorKey, drag.endKey) : null),
    [currentBuckets, drag],
  );

  // A drag starts on the chart.
  const handleContainerMouseDown = useCallback((e: React.MouseEvent) => {
    // Only start brush on left mouse button
    if (e.button !== 0) return;
    e.preventDefault();

    const key = getBucketKeyAtClientX(e.clientX);
    if (key !== null) setDrag({ anchorKey: key, endKey: key });
  }, [getBucketKeyAtClientX]);

  const handleBrushEnd = useCallback(() => {
    if (dragRange) {
      onBrushEnd(dragRange);
    }
    setDrag(null);
  }, [dragRange, onBrushEnd]);

  // While dragging, follow the pointer over the whole page: past an edge of
  // the chart the selection reaches the edge bar, and a release anywhere
  // ends the drag.
  useEffect(() => {
    if (!isDragging) return;
    const handleMouseMove = (event: MouseEvent) => {
      const endKey = getBucketKeyAtClientX(event.clientX);
      if (endKey === null) return;
      setDrag((current) => (current && current.endKey !== endKey ? { ...current, endKey } : current));
    };

    document.addEventListener('mousemove', handleMouseMove);
    document.addEventListener('mouseup', handleBrushEnd);
    return () => {
      document.removeEventListener('mousemove', handleMouseMove);
      document.removeEventListener('mouseup', handleBrushEnd);
    };
  }, [isDragging, getBucketKeyAtClientX, handleBrushEnd]);

  return { isDragging, dragRange, handleContainerMouseDown };
}
