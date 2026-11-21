import { useEffect, useState } from 'react';
import * as api from '../api/client';
import type { ReceivedLogsResponse } from '../api/types';

// How often, and how long apart, the logs are read again while they list
// fewer scans than the receiver reports: a new scan is in the receiver's
// status before its next checkpoint lists the scan's log.
const MISSING_LOG_RETRIES = 5;
const MISSING_LOG_RETRY_MS = 2_000;

/**
 * The THOR logs that the case `caseName` was received as, or null while they
 * are unknown and for a case that has none (one imported from files). They
 * are read again whenever `scanCount`, the number of scans the case has,
 * changes. Sizes in the answer are those of the receiver's last checkpoint at
 * that moment.
 */
export function useReceivedLogs(caseName: string | undefined, scanCount: number): ReceivedLogsResponse | null {
  const [state, setState] = useState<ReceivedLogsResponse | null>(null);

  useEffect(() => {
    if (!caseName) {
      setState(null);
      return undefined;
    }
    const controller = new AbortController();
    let timer: number | undefined;
    const load = (attempt: number) => {
      api.getReceivedLogs(caseName, controller.signal)
        .then((response) => {
          if (controller.signal.aborted) return;
          if (!Array.isArray(response?.logs)) throw new Error('unexpected answer');
          setState(response);
          const listed = response.logs.filter((log) => log.scan_ref).length;
          if (listed < scanCount && attempt < MISSING_LOG_RETRIES) {
            timer = window.setTimeout(() => load(attempt + 1), MISSING_LOG_RETRY_MS);
          }
        })
        .catch(() => {
          // Without a receive session there is nothing to download. Keep what
          // an earlier answer for this case listed when a later one fails.
          if (!controller.signal.aborted) {
            setState((current) => (current?.case_name === caseName ? current : null));
          }
        });
    };
    load(0);
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [caseName, scanCount]);

  return state?.case_name === caseName ? state : null;
}
