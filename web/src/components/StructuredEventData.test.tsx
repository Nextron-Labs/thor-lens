// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it } from 'vitest';
import { theme } from '../theme';
import { scoreBandColor } from '../utils/thorScore';
import { OverviewDetails, ReasonsDetails } from './StructuredEventData';

beforeAll(() => {
  // Mantine needs browser APIs that jsdom does not implement.
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    value: (query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    }),
  });
});

afterEach(cleanup);

function renderOverview(score: number, timeKind = 'MODIFIED', level?: string) {
  render(
    <MantineProvider theme={theme} env="test">
      <OverviewDetails
        score={score}
        objectType="file"
        time="2024-01-10T12:00:00Z"
        timeKind={timeKind}
        level={level}
        comparedHostnames={[]}
        entity="C:\Temp\loader.exe"
        objectId="object-1"
      />
    </MantineProvider>,
  );
}

// The score card at the top of the overview: its border, the score badge and
// the label next to it.
function scoreCard() {
  const card = document.querySelector<HTMLElement>('.overview-score-card');
  if (!card) throw new Error('the overview shows no score card');
  const badge = card.querySelector<HTMLElement>('.overview-score-badge')!;
  const label = within(card).getByText('Aggregated score from findings').previousElementSibling;
  return {
    score: badge.textContent,
    label: label?.textContent,
    badge: badge.style.backgroundColor,
    border: card.style.borderLeftColor,
  };
}

const UNSCORED = scoreBandColor('unscored', 'css');
const INFO = scoreBandColor('info', 'css');
const NOTICE = scoreBandColor('notice', 'css');
const WARNING = scoreBandColor('warning', 'css');
const ALERT = scoreBandColor('alert', 'css');

describe('OverviewDetails score card', () => {
  // The label names the band whose colour the card shows, at the bounds of
  // the histogram legend: 0–20, 21–39, 40–59, 60–80, 81 and above.
  it.each([
    { score: 12, shown: '12', label: 'Unscored', color: UNSCORED },
    { score: 20, shown: '20', label: 'Unscored', color: UNSCORED },
    { score: 20.4, shown: '20', label: 'Unscored', color: UNSCORED },
    { score: 21, shown: '21', label: 'Info', color: INFO },
    { score: 35, shown: '35', label: 'Info', color: INFO },
    { score: 39, shown: '39', label: 'Info', color: INFO },
    { score: 40, shown: '40', label: 'Notice', color: NOTICE },
    { score: 45, shown: '45', label: 'Notice', color: NOTICE },
    { score: 59, shown: '59', label: 'Notice', color: NOTICE },
    { score: 60, shown: '60', label: 'Warning', color: WARNING },
    { score: 75, shown: '75', label: 'Warning', color: WARNING },
    { score: 80, shown: '80', label: 'Warning', color: WARNING },
    { score: 80.5, shown: '81', label: 'Alert', color: ALERT },
    { score: 90, shown: '90', label: 'Alert', color: ALERT },
    { score: 100, shown: '100', label: 'Alert', color: ALERT },
  ])('labels $score "$label" in the colour of its band', ({ score, shown, label, color }) => {
    renderOverview(score);
    expect(scoreCard()).toEqual({ score: shown, label, badge: color, border: color });
  });

  it('shows no score card for an unscored event', () => {
    renderOverview(0);
    expect(document.querySelector('.overview-score-card')).toBeNull();
  });
});

describe('OverviewDetails THOR level', () => {
  const levelLine = () => document.querySelector<HTMLElement>('.overview-score-card .overview-score-level');

  // THOR writes an Alert only for a reason that scores 80 or more, so weaker
  // reasons that add up to 81–90 stay a Warning in its log; and it writes
  // Info for every score below 40, also the ones the card draws as no score.
  it.each([
    { score: 85, level: 'Warning', band: 'Alert', color: WARNING },
    { score: 90, level: 'Warning', band: 'Alert', color: WARNING },
    { score: 12, level: 'Info', band: 'Unscored', color: INFO },
    { score: 70, level: 'Alert', band: 'Warning', color: ALERT },
  ])('names THOR level $level on the $band card of $score', ({ score, level, band, color }) => {
    renderOverview(score, 'MODIFIED', level);
    expect(scoreCard().label).toBe(band);
    expect(levelLine()?.textContent).toBe(`THOR level: ${level}`);
    expect(within(levelLine()!).getByText(level).style.color).toBe(color);
  });

  it.each([
    { score: 85, level: 'Alert' },
    { score: 70, level: 'Warning' },
    { score: 45, level: 'Notice' },
    { score: 30, level: 'Info' },
    // An audit trail stores no level, and a level that names no band.
    { score: 85, level: undefined },
    { score: 85, level: 'Error' },
  ])('says nothing more for THOR level $level and a score of $score', ({ score, level }) => {
    renderOverview(score, 'MODIFIED', level);
    expect(document.querySelector('.overview-score-card')).not.toBeNull();
    expect(levelLine()).toBeNull();
    expect(screen.queryByText(/THOR level/)).toBeNull();
  });
});

describe('OverviewDetails time kind', () => {
  it('names the time kind as the Time Kind filter does, with the stored value on hover', () => {
    renderOverview(0, 'LASTRUN');
    const value = screen.getByText('Last run');
    expect(value.closest('dd')?.getAttribute('title')).toBe('LASTRUN');
    expect(screen.queryByText('LASTRUN')).toBeNull();
  });
});

describe('ReasonsDetails score badges', () => {
  it('colours each finding score by its band', () => {
    render(
      <MantineProvider theme={theme} env="test">
        <ReasonsDetails
          raw={JSON.stringify([10, 30, 50, 70, 90].map((score) => ({ summary: `Score ${score} rule`, score })))}
        />
      </MantineProvider>,
    );
    const colors = [10, 30, 50, 70, 90].map((score) => screen.getByLabelText(`Score ${score}`).style.backgroundColor);
    expect(colors).toEqual([UNSCORED, INFO, NOTICE, WARNING, ALERT]);
  });
});
