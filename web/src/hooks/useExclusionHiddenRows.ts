import { useEffect, useState } from 'react';
import * as api from '../api/client';
import type { ExclusionFilter, ExclusionMatches } from '../api/types';

// The rows the saved exclusion filters hide together.
export interface ExclusionHiddenRows {
  // The last count, until a newer one answers; none after a failed count.
  matches?: ExclusionMatches;
  // A newer count is on its way.
  counting: boolean;
  // Why the last count failed.
  error?: string;
}

/**
 * Counts the rows the saved exclusion filters hide, again whenever the
 * filters or the case's row count change, but only while `enabled` (the
 * Timeline, which shows the count, is shown). Null without saved filters.
 */
export function useExclusionHiddenRows(
  exclusionFilters: ExclusionFilter[],
  caseRows: number | undefined,
  enabled: boolean,
): ExclusionHiddenRows | null {
  const saved = exclusionFilters.length > 0;
  const key = JSON.stringify([exclusionFilters.map(({ pattern }) => pattern).sort(), caseRows ?? null]);
  const [counted, setCounted] = useState<{ key: string; matches?: ExclusionMatches; error?: string } | null>(null);

  useEffect(() => {
    if (!saved || !enabled) return;
    const controller = new AbortController();
    api.getExclusionHiddenRows(controller.signal).then(
      (matches) => setCounted({ key, matches }),
      (error: unknown) => {
        if (controller.signal.aborted) return;
        setCounted({ key, error: error instanceof Error ? error.message : String(error) });
      },
    );
    return () => controller.abort();
  }, [enabled, key, saved]);

  if (!saved) return null;
  return { matches: counted?.matches, error: counted?.error, counting: counted?.key !== key };
}
