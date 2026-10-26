import { describe, expect, it } from 'vitest';
import {
  getThorScoreBand,
  getThorScoreColor,
  getThorScoreLabel,
  scoreBandColor,
  THOR_SCORE_LEGEND,
} from './thorScore';

describe('THOR score bands', () => {
  it.each([
    [0, 'unscored', 'Unscored'],
    [20.4, 'unscored', 'Unscored'],
    [20.5, 'info', 'Info'],
    [39, 'info', 'Info'],
    [40, 'notice', 'Notice'],
    [59, 'notice', 'Notice'],
    [60, 'warning', 'Warning'],
    [80.4, 'warning', 'Warning'],
    [80.5, 'alert', 'Alert'],
    [100, 'alert', 'Alert'],
  ])('puts %s in the %s band, labelled %s', (score, band, label) => {
    expect(getThorScoreBand(score)).toBe(band);
    expect(getThorScoreLabel(score)).toBe(label);
  });

  it('gives each band one colour as a Mantine token and as a CSS variable', () => {
    expect(THOR_SCORE_LEGEND.map(({ band }) => [
      band,
      scoreBandColor(band, 'token'),
      scoreBandColor(band, 'css'),
    ])).toEqual([
      ['unscored', 'dark.3', 'var(--mantine-color-dark-3)'],
      ['info', 'forensicGreen.4', 'var(--mantine-color-forensicGreen-4)'],
      ['notice', 'forensicBlue.4', 'var(--mantine-color-forensicBlue-4)'],
      ['warning', 'forensicYellow.5', 'var(--mantine-color-forensicYellow-5)'],
      ['alert', 'red.6', 'var(--mantine-color-red-6)'],
    ]);
  });

  it('colours a score by its band', () => {
    expect(getThorScoreColor(80.5, 'token')).toBe('red.6');
    expect(getThorScoreColor(35, 'css')).toBe('var(--mantine-color-forensicGreen-4)');
  });
});
