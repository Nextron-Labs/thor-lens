import type { ExclusionMatches } from '../api/types';
import { formatCount } from './format';
import { getThorScoreLabel } from './thorScore';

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
