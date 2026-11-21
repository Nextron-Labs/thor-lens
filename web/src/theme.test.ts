import { DEFAULT_THEME, mergeMantineTheme } from '@mantine/core';
import { describe, expect, it } from 'vitest';
import { getComparisonHostnameColor, getHostnameColor, getObjectTypeColor, theme } from './theme';
import { colorDistance, contrastRatio, hueDistance, oklch, VISIONS } from './utils/colorChecks';
import { scoreBandColor, THOR_SCORE_LEGEND } from './utils/thorScore';

const mergedTheme = mergeMantineTheme(DEFAULT_THEME, theme);
const BANDS = THOR_SCORE_LEGEND.map(({ band }) => {
  const [color, shade] = scoreBandColor(band, 'token').split('.');
  return { band, hex: mergedTheme.colors[color][Number(shade)] };
});
const PANELS = [6, 7, 8].map((shade) => mergedTheme.colors.dark[shade]);
// Below this OKLCH chroma a colour reads as grey, such as the blue grey of
// log lines at 0.031, and has no hue to compare.
const CHROMATIC = 0.04;
// The score bands are THOR's green, blue, amber and red, which leave four
// gaps of hue between them. A colour with a hue at least this far from a
// band's hue sits in a gap: it is not that band's colour, and not the pink
// next to red either.
const BAND_HUE_MARGIN = 30;
// The bands of a high score. An object type may be green or blue, as Info and
// Notice are, but never looks like a Warning or an Alert.
const HIGH_BANDS = ['warning', 'alert'];

function pairs<T>(items: readonly T[]): Array<[T, T]> {
  return items.flatMap((first, index) => items.slice(index + 1).map((second): [T, T] => [first, second]));
}

function expectOffBandHues(label: string, hex: string, bands: readonly string[] = BANDS.map(({ band }) => band)) {
  const { chroma, hue } = oklch(hex);
  expect(chroma, `${label} ${hex} has a hue`).toBeGreaterThan(CHROMATIC);
  for (const band of BANDS) {
    if (!bands.includes(band.band) || oklch(band.hex).chroma <= CHROMATIC) continue;
    expect(hueDistance(hue, oklch(band.hex).hue), `${label} ${hex} and ${band.band}`)
      .toBeGreaterThanOrEqual(BAND_HUE_MARGIN);
  }
}

// The smallest distance of two colours of the set with each vision.
function expectApart(colors: ReadonlyArray<[string, string]>, normal: number, dichromacy: number) {
  for (const [[firstLabel, first], [secondLabel, second]] of pairs(colors)) {
    for (const vision of VISIONS) {
      expect(colorDistance(first, second, vision), `${firstLabel} ${first} and ${secondLabel} ${second}, ${vision}`)
        .toBeGreaterThanOrEqual(vision === 'normal' ? normal : dichromacy);
    }
  }
}

describe('host swatch colours', () => {
  const HOSTS = Array.from({ length: 256 }, (_, index) => `host-${index}`);
  const hostColors = [...new Set(HOSTS.map(getHostnameColor))];

  it('hashes host names into eight colours', () => {
    expect(hostColors).toHaveLength(8);
  });

  it('uses no score band hue', () => {
    for (const color of hostColors) expectOffBandHues('host', color);
  });

  // The timeline draws the hosts it compares on the score colours, so their
  // four colours keep a distance from every band with any vision. The other
  // four swatches stand in lists, away from scores: beside pastel score
  // colours there is no room to keep all eight that far.
  it('keeps the colours of compared hosts away from every band with any vision', () => {
    const compared = [...new Set(HOSTS.map((hostname) => getComparisonHostnameColor(hostname, [hostname])))];
    expect(compared).toHaveLength(4);
    for (const color of compared) {
      for (const band of BANDS) {
        for (const vision of VISIONS) {
          expect(colorDistance(color, band.hex, vision), `${color} and ${band.band}, ${vision}`).toBeGreaterThanOrEqual(9);
        }
      }
    }
  });

  it('tells every two host colours apart with normal vision and each dichromacy', () => {
    expectApart(hostColors.map((color): [string, string] => ['host', color]), 9, 4.5);
  });

  it('shows every host colour on the dark panels', () => {
    for (const color of hostColors) {
      for (const panel of PANELS) {
        expect(contrastRatio(color, panel), `${color} on ${panel}`).toBeGreaterThanOrEqual(3);
      }
    }
  });

  it('gives a name the same colour every time, whatever its case and blanks', () => {
    expect(getHostnameColor(' COLOSSUS ')).toBe(getHostnameColor('colossus'));
    expect(HOSTS.map(getHostnameColor)).toEqual(HOSTS.map(getHostnameColor));
    expect(getHostnameColor('  ')).toBe('#8da2b0');
    // Two hosts of the review's network case and two that hash to comparison colours.
    expect(['colossus', 'rune', 'ws-042', 'gamma'].map(getHostnameColor))
      .toEqual(['#b990f2', '#75728f', '#9653b5', '#439cb9']);
  });

  it('gives a host the colour it prefers in the timeline, or a shade of that colour', () => {
    let same = 0;
    for (const hostname of HOSTS) {
      const swatch = getHostnameColor(hostname);
      const timeline = getComparisonHostnameColor(hostname, [hostname]);
      if (swatch === timeline) same += 1;
      expect(hueDistance(oklch(swatch).hue, oklch(timeline).hue), `${hostname}: ${swatch} and ${timeline}`)
        .toBeLessThanOrEqual(20);
    }
    expect(same).toBeGreaterThan(0);
    expect(same).toBeLessThan(HOSTS.length);
  });
});

describe('object type colours', () => {
  const OBJECT_TYPES = [
    'file',
    'process',
    'registry key',
    'registry value',
    'registry scheduled task',
    'windows service',
    'scheduled task',
    'autorun entry',
    'eventlog entry',
    'log line',
    'wmi element',
    'amcache entry',
    'powershell module analysis cache module entry',
    'shim cache entry',
    'shim cache',
    'shim database entry',
    'shellbag entry',
    'srum resource usage entry',
    'jump list entry',
    'web page visit',
    'web download',
  ];
  const typeColors = OBJECT_TYPES.map((type): [string, string] => [type, getObjectTypeColor(type)]);

  it('keeps log lines and the types it does not know grey', () => {
    expect(getObjectTypeColor('log line')).toBe('#8da2b0');
    expect(getObjectTypeColor('mutex')).toBe('#8da2b0');
    expect(oklch('#8da2b0').chroma).toBeLessThanOrEqual(CHROMATIC);
  });

  it('gives every other type a colour off the hues of Warning and Alert', () => {
    for (const [type, color] of typeColors) {
      if (type !== 'log line') expectOffBandHues(type, color, HIGH_BANDS);
    }
  });

  it('tells every two types apart with normal vision and each dichromacy', () => {
    expectApart(typeColors, 6, 2);
  });

  it('keeps the black text of the Type column readable', () => {
    for (const [type, color] of typeColors) {
      expect(contrastRatio(color, '#000000'), type).toBeGreaterThanOrEqual(4.5);
    }
  });

  it('colours a type it does not list by the words in its name', () => {
    const color = (type: string) => getObjectTypeColor(type);
    expect(color(' Process start ')).toBe(color('process'));
    expect(color('MFT entry')).toBe(color('file'));
    expect(color('systemd service')).toBe(color('windows service'));
    expect(color('registry value data')).toBe(color('registry value'));
    expect(color('registry run key')).toBe(color('registry key'));
  });
});
