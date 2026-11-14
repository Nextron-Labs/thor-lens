import type { ExclusionFilter, ExclusionMatches } from '../api/types';
import { formatUtcDateTime } from './eventTime';
import { formatCount } from './format';
import { getThorScoreLabel } from './thorScore';

// Who saved an exclusion filter, for the line under its pattern:
// "Added by agent · claude-code · run 3f2a9c1b · 2026-11-14 10:02:11 UTC",
// "Added by analyst · web · …", or "Origin not recorded · …" for a filter
// saved before the origin was recorded, which counts as the analyst's.
export function exclusionOrigin(filter: ExclusionFilter): { agent: boolean; label: string } {
  const parts = filter.origin === 'agent'
    ? ['Added by agent', filter.client || 'client not named', ...(filter.run_id ? [`run ${filter.run_id.slice(0, 8)}`] : [])]
    : filter.origin === 'analyst'
      ? ['Added by analyst', filter.client || 'web']
      : ['Origin not recorded'];
  if (filter.created_at && !Number.isNaN(Date.parse(filter.created_at))) parts.push(formatUtcDateTime(filter.created_at));
  return { agent: filter.origin === 'agent', label: parts.join(' · ') };
}

// "1 row", "1,864,102 rows".
export function formatRows(count: number): string {
  return `${formatCount(count)} ${count === 1 ? 'row' : 'rows'}`;
}

// " (highest score 92, Alert)", or nothing when no row is hidden.
export function highestHiddenScore(matches: ExclusionMatches): string {
  const score = matches.hidden_max_score;
  if (matches.hidden_events === 0 || score === null) return '';
  return ` (highest score ${Math.round(score)}, ${getThorScoreLabel(score)})`;
}
