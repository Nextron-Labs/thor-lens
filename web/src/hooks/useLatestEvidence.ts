import { useEffect, useRef, useState } from 'react';
import * as api from '../api/client';
import type { EventsFilter } from '../api/types';

// A scheduled time says when something is planned, not that it happened, and
// an untimed row has no place on the axis. Imports without a time basis mark
// these rows by their time kind only.
const OBSERVED_EVIDENCE: EventsFilter = {
  timeKinds: ['NEXTRUN', 'UNTIMED'],
  timeKindMode: 'exclude',
  timeBases: ['scheduled', 'none'],
  timeBasisMode: 'exclude',
  sortBy: 'timestamp',
  sortDescending: true,
  limit: 1,
};

/**
 * The time of the newest observed evidence in the configured window, whatever
 * the current filters select. It is null until it has loaded, when the window
 * holds no such evidence, and when the request fails: callers then have to
 * choose another time, so a failure needs no message of its own. It loads only
 * while `active`, and again only when `dataKey` or the window changes.
 */
export function useLatestEvidence({
  active,
  minDate,
  maxDate,
  dataKey,
}: {
  active: boolean;
  minDate: string;
  maxDate: string | undefined;
  // Identifies the case's data. Null while no case data is known.
  dataKey: string | null;
}): string | null {
  const [latestEvidence, setLatestEvidence] = useState<string | null>(null);
  const loadedKeyRef = useRef<string | null>(null);
  const key = dataKey === null ? null : `${dataKey}|${minDate}|${maxDate ?? ''}`;

  useEffect(() => {
    if (key === null) {
      loadedKeyRef.current = null;
      setLatestEvidence(null);
      return undefined;
    }
    if (!active || loadedKeyRef.current === key) return undefined;

    const controller = new AbortController();
    api.getEvents({ ...OBSERVED_EVIDENCE, minDate, maxDate }, controller.signal)
      .then((response) => {
        loadedKeyRef.current = key;
        setLatestEvidence(response.events[0]?.ts ?? null);
      })
      .catch(() => {
        if (!controller.signal.aborted) setLatestEvidence(null);
      });
    return () => controller.abort();
  }, [active, key, minDate, maxDate]);

  return latestEvidence;
}
