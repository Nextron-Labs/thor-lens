import { DEFAULT_THEME, mergeMantineTheme } from '@mantine/core';
import { describe, expect, it } from 'vitest';
import { theme } from '../theme';
import { colorDistance, contrastRatio, oklch, VISIONS } from './colorChecks';
import {
  getThorScoreBand,
  getThorScoreColor,
  getThorScoreLabel,
  scoreBandColor,
  THOR_SCORE_BAND_LABELS,
  THOR_SCORE_LEGEND,
  type ThorScoreBand,
} from './thorScore';

const mergedTheme = mergeMantineTheme(DEFAULT_THEME, theme);

// The hex colour a band's CSS variable stands for in the theme.
function bandHex(band: ThorScoreBand): string {
  const css = scoreBandColor(band, 'css');
  const match = /^var\(--mantine-color-([A-Za-z]+)-(\d)\)$/.exec(css);
  if (!match) throw new Error(`not a theme colour variable: ${css}`);
  return mergedTheme.colors[match[1]][Number(match[2])];
}

const BANDS = THOR_SCORE_LEGEND.map(({ band }) => band);
const SCORED_BANDS = BANDS.filter((band) => band !== 'unscored');
const PANELS = [6, 7, 8].map((shade) => mergedTheme.colors.dark[shade]);

describe('THOR score bands', () => {
  // Notice, Warning and Alert start where THOR's levels start: 40, 60 and
  // 81. THOR writes Info for every score below 40; the scores up to 20 are
  // drawn as no score.
  it.each([
    [0, 'unscored', 'Unscored'],
    [12, 'unscored', 'Unscored'],
    [20, 'unscored', 'Unscored'],
    [20.4, 'unscored', 'Unscored'],
    [20.5, 'info', 'Info'],
    [21, 'info', 'Info'],
    [39, 'info', 'Info'],
    [39.5, 'notice', 'Notice'],
    [40, 'notice', 'Notice'],
    [59, 'notice', 'Notice'],
    [60, 'warning', 'Warning'],
    [80, 'warning', 'Warning'],
    [80.4, 'warning', 'Warning'],
    [80.5, 'alert', 'Alert'],
    [81, 'alert', 'Alert'],
    [100, 'alert', 'Alert'],
    [140, 'alert', 'Alert'],
  ])('puts %s in the %s band, labelled %s', (score, band, label) => {
    expect(getThorScoreBand(score)).toBe(band);
    expect(getThorScoreLabel(score)).toBe(label);
  });

  it('names each band and its range in the legend', () => {
    expect(THOR_SCORE_LEGEND.map(({ band, label }) => [band, THOR_SCORE_BAND_LABELS[band], label])).toEqual([
      ['unscored', 'Unscored', 'No score / 0–20'],
      ['info', 'Info', '21–39'],
      ['notice', 'Notice', '40–59'],
      ['warning', 'Warning', '60–80'],
      ['alert', 'Alert', '81+'],
    ]);
  });

  it('gives each band one colour as a Mantine token and as the matching CSS variable', () => {
    for (const band of BANDS) {
      const [color, shade] = scoreBandColor(band, 'token').split('.');
      expect(scoreBandColor(band, 'css')).toBe(`var(--mantine-color-${color}-${shade})`);
    }
    expect(new Set(BANDS.map(bandHex)).size).toBe(BANDS.length);
  });

  it('colours a score by its band', () => {
    expect(getThorScoreColor(80.5, 'token')).toBe(scoreBandColor('alert', 'token'));
    expect(getThorScoreColor(21, 'css')).toBe(scoreBandColor('info', 'css'));
    expect(getThorScoreColor(20, 'css')).toBe(scoreBandColor('unscored', 'css'));
  });
});

describe('THOR score palette', () => {
  // The colours of THOR's levels, as its console and reports show them. The
  // hue ranges are OKLCH degrees: red around 25, amber 55 to 90, green 130 to
  // 155 and blue 235 to 270.
  it('is a neutral grey without a score, then THOR\'s green, blue, amber and red', () => {
    expect(oklch(bandHex('unscored')).chroma).toBeLessThan(0.03);
    const hueRange: Record<string, [number, number]> = {
      info: [130, 155],
      notice: [235, 270],
      warning: [55, 90],
      alert: [15, 35],
    };
    for (const band of SCORED_BANDS) {
      const { hue, chroma } = oklch(bandHex(band));
      const [from, to] = hueRange[band];
      expect(hue, band).toBeGreaterThanOrEqual(from);
      expect(hue, band).toBeLessThanOrEqual(to);
      // A pastel: light, with enough chroma to be a colour and no more.
      expect(chroma, band).toBeGreaterThanOrEqual(0.09);
      expect(chroma, band).toBeLessThanOrEqual(0.15);
      expect(oklch(bandHex(band)).lightness, band).toBeGreaterThanOrEqual(0.7);
    }
  });

  it('keeps black badge text readable and every band visible on the dark panels', () => {
    for (const band of SCORED_BANDS) {
      expect(contrastRatio(bandHex(band), '#000000'), band).toBeGreaterThanOrEqual(4.5);
    }
    for (const band of BANDS) {
      for (const panel of PANELS) {
        expect(contrastRatio(bandHex(band), panel), `${band} on ${panel}`).toBeGreaterThanOrEqual(3);
      }
    }
  });

  // A score band also colours text: the `81+` shortcut and the minimum of the
  // filters, a run's top scores on the Agents view. Those sit on the panels
  // of dark 7 and 8, where text needs 4.5:1.
  it('keeps score text readable on the panels it sits on', () => {
    for (const band of SCORED_BANDS) {
      for (const panel of [7, 8].map((shade) => mergedTheme.colors.dark[shade])) {
        expect(contrastRatio(bandHex(band), panel), `${band} on ${panel}`).toBeGreaterThanOrEqual(4.5);
      }
    }
  });

  it('tells every two bands apart with normal vision and with each dichromacy', () => {
    for (const vision of VISIONS) {
      for (const [index, first] of BANDS.entries()) {
        for (const second of BANDS.slice(index + 1)) {
          expect(colorDistance(bandHex(first), bandHex(second), vision), `${first} and ${second}, ${vision}`)
            .toBeGreaterThanOrEqual(9);
        }
      }
    }
  });

  it('draws a filled badge in a score colour with black text, as the table does', () => {
    const resolve = mergedTheme.variantColorResolver;
    for (const band of BANDS) {
      expect(resolve({ color: scoreBandColor(band, 'token'), theme: mergedTheme, variant: 'filled' }).color, band)
        .toBe('var(--mantine-color-black)');
    }
    expect(resolve({ color: 'forensicBlue', theme: mergedTheme, variant: 'filled' }).color)
      .toBe('var(--mantine-color-white)');
  });
});
