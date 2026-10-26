import { getComparisonHostnameColor, NEUTRAL_HOST_COLOR } from '../theme';

// How the timeline histogram splits a bucket's timeline points by host: the
// hosts ranked by their count, the compared hosts with the others grouped,
// and the text a screen reader reads for a bar.

// At most this many hosts get their own colour in a breakdown.
export const MAX_COMPARED_HOSTS = 4;

// The hosts a breakdown compares: the chosen hosts that the case has, each
// once and at most four. A case with one host has nothing to compare.
export function resolveComparedHostnames(availableHostnames: string[], comparedHostnames: string[]): string[] {
  if (availableHostnames.length <= 1) return [];
  const available = new Set(availableHostnames);
  return [...new Set(comparedHostnames)]
    .filter((hostname) => available.has(hostname))
    .slice(0, MAX_COMPARED_HOSTS);
}

type HostCountEntry = readonly [hostname: string, count: number];

export function rankedHostCounts(counts: Record<string, number> | undefined): HostCountEntry[] {
  return Object.entries(counts || {})
    .filter(([, count]) => count > 0)
    .sort((left, right) => right[1] - left[1] || left[0].localeCompare(right[0]));
}

export function hostAccessibleSummary(
  counts: Record<string, number> | undefined,
  comparedHostnames: string[] = [],
  includeOther = false,
): string {
  const entries = rankedHostCounts(counts);
  if (entries.length === 0) return 'no host breakdown available';
  const total = entries.reduce((sum, [, count]) => sum + count, 0);

  if (comparedHostnames.length > 0) {
    const breakdown = comparedHostComposition(counts, comparedHostnames, includeOther);
    return `host breakdown: ${breakdown.map((entry) => {
      const percentage = total > 0 ? Math.round((entry.count / total) * 100) : 0;
      return `${entry.label} ${entry.count.toLocaleString()} timeline ${entry.count === 1 ? 'point' : 'points'}, ${percentage}%`;
    }).join('; ')}`;
  }

  const [largestHost, largestCount] = entries[0];
  const percentage = total > 0 ? Math.round((largestCount / total) * 100) : 0;
  return `${entries.length} ${entries.length === 1 ? 'host' : 'hosts'}; largest contributor ${largestHost} with ${largestCount.toLocaleString()} timeline ${largestCount === 1 ? 'point' : 'points'}, ${percentage}%`;
}

export function comparedHostComposition(
  counts: Record<string, number> | undefined,
  comparedHostnames: string[],
  includeOther: boolean,
): Array<{ key: string; label: string; count: number; color: string }> {
  const compared = new Set(comparedHostnames);
  const entries = comparedHostnames.map((hostname) => ({
    key: hostname,
    label: hostname,
    count: counts?.[hostname] || 0,
    color: getComparisonHostnameColor(hostname, comparedHostnames),
  }));
  if (includeOther) {
    const otherCount = Object.entries(counts || {}).reduce(
      (sum, [hostname, count]) => sum + (compared.has(hostname) ? 0 : count),
      0,
    );
    entries.push({
      key: '__other__',
      label: 'Other hosts',
      count: otherCount,
      color: NEUTRAL_HOST_COLOR,
    });
  }
  return entries;
}
