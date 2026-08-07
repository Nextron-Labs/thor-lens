export type ThorScoreBand = 'unscored' | 'info' | 'notice' | 'warning' | 'alert';

export const THOR_ALERT_SCORE_MIN = 81;

export const THOR_SCORE_LEGEND: ReadonlyArray<{
  band: ThorScoreBand;
  label: string;
}> = [
  { band: 'unscored', label: 'Unscored' },
  { band: 'info', label: '<40' },
  { band: 'notice', label: '40–59' },
  { band: 'warning', label: '60–80' },
  { band: 'alert', label: '81–100' },
];

export function getThorScoreBand(score: number): ThorScoreBand {
  const displayedScore = Math.round(score);
  if (displayedScore <= 0) return 'unscored';
  if (displayedScore < 40) return 'info';
  if (displayedScore < 60) return 'notice';
  if (displayedScore < THOR_ALERT_SCORE_MIN) return 'warning';
  return 'alert';
}
