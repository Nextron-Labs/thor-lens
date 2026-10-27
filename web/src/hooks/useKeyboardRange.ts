import { useCallback, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { bucketKeyRange, type BucketIndexRange } from './useBrushDrag';

/**
 * A run of the timeline histogram's bars marked from the keyboard: Shift with
 * an arrow key, Home or End marks the bars from the one where the marking
 * started to the focused one. Like a drag, it holds its bars by bucket, so a
 * refresh that adds or removes bars leaves it on the same bars, and it marks
 * nothing once a refresh removes one of them.
 */
export function useKeyboardRange(currentBuckets: ReadonlyArray<{ bucket: string }>) {
  const [marked, setMarked] = useState<{ anchorKey: string; endKey: string } | null>(null);

  const keyRange = useMemo(
    () => (marked ? bucketKeyRange(currentBuckets, marked.anchorKey, marked.endKey) : null),
    [currentBuckets, marked],
  );

  // The bars' key handler reads the marked bars through this getter, so the
  // handler, and with it every bar, does not change on each step.
  const keyRangeRef = useRef<BucketIndexRange | null>(null);
  useLayoutEffect(() => {
    keyRangeRef.current = keyRange;
  }, [keyRange]);
  const getKeyRange = useCallback(() => keyRangeRef.current, []);

  // Marks the bars up to the one at `endIndex`: from where the marked bars
  // start, or from the one at `startIndex` when none are marked.
  const extendKeyRange = useCallback((startIndex: number, endIndex: number) => {
    const startKey = currentBuckets[startIndex]?.bucket;
    const endKey = currentBuckets[endIndex]?.bucket;
    if (startKey === undefined || endKey === undefined) return;
    setMarked((current) => ({
      anchorKey: current && bucketKeyRange(currentBuckets, current.anchorKey, current.endKey)
        ? current.anchorKey
        : startKey,
      endKey,
    }));
  }, [currentBuckets]);

  const clearKeyRange = useCallback(() => setMarked(null), []);

  return { keyRange, getKeyRange, extendKeyRange, clearKeyRange };
}
