import { useEffect, useMemo, useState } from 'react';
import { getPresetAnchor } from '../utils/timelineRange';

/**
 * The time the timeline histogram's range presets count back from: the
 * latest evidence in the last bar of the configured view. It is kept while a
 * range is set, so a preset does not count back from a zoomed view, and it is
 * the current time until the first bars load.
 */
export function usePresetAnchor({
  currentBuckets,
  bucketSize,
  caseMaxDate,
  from,
  to,
}: {
  currentBuckets: ReadonlyArray<{ bucket: string; latest_ts?: string }>;
  bucketSize: string;
  caseMaxDate: string | null;
  from: string | null;
  to: string | null;
}): Date {
  const [presetAnchorTimestamp, setPresetAnchorTimestamp] = useState<string | null>(null);

  useEffect(() => {
    if (from || to || currentBuckets.length === 0) return;
    setPresetAnchorTimestamp(getPresetAnchor(currentBuckets[currentBuckets.length - 1], bucketSize, caseMaxDate));
  }, [bucketSize, caseMaxDate, currentBuckets, from, to]);

  return useMemo(
    () => presetAnchorTimestamp ? new Date(presetAnchorTimestamp) : new Date(),
    [presetAnchorTimestamp],
  );
}
