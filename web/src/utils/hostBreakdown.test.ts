import { describe, expect, it } from 'vitest';
import { getComparisonHostnameColor, NEUTRAL_HOST_COLOR } from '../theme';
import {
  comparedHostComposition,
  hostAccessibleSummary,
  rankedHostCounts,
  resolveComparedHostnames,
} from './hostBreakdown';

describe('resolveComparedHostnames', () => {
  const hosts = ['alpha', 'beta', 'gamma', 'delta', 'epsilon'];

  it('keeps the chosen hosts of the case in the order they were chosen, each once', () => {
    expect(resolveComparedHostnames(hosts, ['gamma', 'omega', 'alpha', 'gamma'])).toEqual(['gamma', 'alpha']);
  });

  it('keeps at most four hosts', () => {
    expect(resolveComparedHostnames(hosts, ['epsilon', 'delta', 'gamma', 'beta', 'alpha'])).toEqual(['epsilon', 'delta', 'gamma', 'beta']);
  });

  it('compares nothing in a case with one host', () => {
    expect(resolveComparedHostnames(['alpha'], ['alpha'])).toEqual([]);
    expect(resolveComparedHostnames([], ['alpha'])).toEqual([]);
  });
});

describe('rankedHostCounts', () => {
  it('ranks the hosts with timeline points by count, then by name', () => {
    expect(rankedHostCounts({ gamma: 5, beta: 0, alpha: 5, delta: 9, omega: -1 })).toEqual([
      ['delta', 9],
      ['alpha', 5],
      ['gamma', 5],
    ]);
  });

  it('has no hosts without counts', () => {
    expect(rankedHostCounts(undefined)).toEqual([]);
    expect(rankedHostCounts({})).toEqual([]);
  });
});

describe('comparedHostComposition', () => {
  const counts = { alpha: 5, beta: 1, gamma: 4 };
  const color = (hostname: string) => getComparisonHostnameColor(hostname, ['gamma', 'delta']);

  it('lists the compared hosts in their order, with their counts and colours', () => {
    expect(comparedHostComposition(counts, ['gamma', 'delta'], false)).toEqual([
      { key: 'gamma', label: 'gamma', count: 4, color: color('gamma') },
      { key: 'delta', label: 'delta', count: 0, color: color('delta') },
    ]);
  });

  it('groups the other hosts', () => {
    expect(comparedHostComposition(counts, ['gamma', 'delta'], true)[2]).toEqual({
      key: '__other__',
      label: 'Other hosts',
      count: 6,
      color: NEUTRAL_HOST_COLOR,
    });
    expect(comparedHostComposition(undefined, ['gamma'], true).map((entry) => entry.count)).toEqual([0, 0]);
  });
});

describe('hostAccessibleSummary', () => {
  it('names the largest of the hosts', () => {
    expect(hostAccessibleSummary({ alpha: 20, beta: 15, gamma: 5 })).toBe(
      '3 hosts; largest contributor alpha with 20 timeline points, 50%',
    );
    expect(hostAccessibleSummary({ beta: 1, alpha: 0 })).toBe(
      '1 host; largest contributor beta with 1 timeline point, 100%',
    );
  });

  it('reads out the compared hosts and the others', () => {
    expect(hostAccessibleSummary({ alpha: 5, beta: 1, gamma: 4 }, ['gamma', 'alpha'], true)).toBe(
      'host breakdown: gamma 4 timeline points, 40%; alpha 5 timeline points, 50%; Other hosts 1 timeline point, 10%',
    );
    expect(hostAccessibleSummary({ alpha: 5 }, ['beta'])).toBe('host breakdown: beta 0 timeline points, 0%');
  });

  it('says when a bucket has no host counts', () => {
    expect(hostAccessibleSummary(undefined, ['alpha'], true)).toBe('no host breakdown available');
    expect(hostAccessibleSummary({ alpha: 0 })).toBe('no host breakdown available');
  });
});
