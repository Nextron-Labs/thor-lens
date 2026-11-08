import { useEffect, useMemo, useState } from 'react';
import { parseAsUtc } from '../utils/eventTime';
import { getPresetAnchor } from '../utils/timelineRange';

/**
 * The time the timeline histogram's range presets count back from: the
 * newest observed evidence, so that a future scheduled run does not move the
 * presets past the activity. Until that is known, or if there is none, it is
 * the latest evidence in the last bar of the configured view. That is kept
 * while a range is set, so a preset does not count back from a zoomed view,
 * and it is the current time until the first bars load.
 */
export function usePresetAnchor({
  latestEvidence,
  currentBuckets,
  bucketSize,
  caseMaxDate,
  from,
  to,
}: {
  latestEvidence: string | null;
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

  return useMemo(() => {
    if (latestEvidence) {
      const observed = parseAsUtc(latestEvidence);
      if (Number.isFinite(observed.getTime())) return observed;
    }
    return presetAnchorTimestamp ? new Date(presetAnchorTimestamp) : new Date();
  }, [latestEvidence, presetAnchorTimestamp]);
}
