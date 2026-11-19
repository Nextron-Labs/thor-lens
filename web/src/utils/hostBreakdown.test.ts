import { DEFAULT_THEME, mergeMantineTheme } from '@mantine/core';
import { describe, expect, it } from 'vitest';
import { getComparisonHostnameColor, NEUTRAL_HOST_COLOR, theme } from '../theme';
import { colorDistance, hueDistance, oklch, VISIONS } from './colorChecks';
import {
  comparedHostComposition,
  hostAccessibleSummary,
  rankedHostCounts,
  resolveComparedHostnames,
} from './hostBreakdown';
import { scoreBandColor, THOR_SCORE_LEGEND } from './thorScore';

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

describe('host breakdown colours', () => {
  const mergedTheme = mergeMantineTheme(DEFAULT_THEME, theme);
  const scoreColors = THOR_SCORE_LEGEND.map(({ band }) => {
    const [color, shade] = scoreBandColor(band, 'token').split('.');
    return { band, hex: mergedTheme.colors[color][Number(shade)] };
  });
  // Five hosts, of which host-1 and host-5 prefer the same colour, and every
  // comparison of up to four of them.
  const hosts = ['host-1', 'host-2', 'host-3', 'host-4', 'host-5'];
  const comparisons = Array.from({ length: 2 ** hosts.length }, (_, mask) => (
    hosts.filter((_, index) => mask & (1 << index))
  )).filter((compared) => compared.length > 0 && compared.length <= 4);
  const colorsOf = (compared: string[]) => compared.map((hostname) => getComparisonHostnameColor(hostname, compared));

  it('shares no colour and no hue family with the score bands, with any vision', () => {
    const hostColors = [...new Set([...comparisons.flatMap(colorsOf), NEUTRAL_HOST_COLOR])];
    for (const hostColor of hostColors) {
      const host = oklch(hostColor);
      for (const score of scoreColors) {
        for (const vision of VISIONS) {
          expect(colorDistance(hostColor, score.hex, vision), `${hostColor} and ${score.band}, ${vision}`)
            .toBeGreaterThanOrEqual(9);
        }
        if (host.chroma > 0.03 && oklch(score.hex).chroma > 0.03) {
          expect(hueDistance(host.hue, oklch(score.hex).hue), `${hostColor} and ${score.band}`).toBeGreaterThanOrEqual(30);
        }
      }
    }
  });

  it('gives the compared hosts and Other colours that differ with any vision', () => {
    for (const compared of comparisons) {
      const colors = [...colorsOf(compared), NEUTRAL_HOST_COLOR];
      for (const [index, first] of colors.entries()) {
        for (const second of colors.slice(index + 1)) {
          for (const vision of VISIONS) {
            expect(colorDistance(first, second, vision), `${compared.join(', ')}: ${first} and ${second}, ${vision}`)
              .toBeGreaterThanOrEqual(9);
          }
        }
      }
    }
  });

  it('keeps the colours of the compared hosts when a host joins or leaves the comparison', () => {
    const color = (hostname: string, compared: string[]) => getComparisonHostnameColor(hostname, compared);
    const all = ['host-1', 'host-2', 'host-3', 'host-5'];
    for (let count = 1; count < all.length; count += 1) {
      const before = all.slice(0, count);
      const after = all.slice(0, count + 1);
      expect(before.map((hostname) => color(hostname, after))).toEqual(before.map((hostname) => color(hostname, before)));
    }
    // host-1 leaves: host-2 and host-3 keep their colours.
    expect(['host-2', 'host-3'].map((hostname) => color(hostname, ['host-2', 'host-3'])))
      .toEqual(['host-2', 'host-3'].map((hostname) => color(hostname, ['host-1', 'host-2', 'host-3'])));
  });
});
