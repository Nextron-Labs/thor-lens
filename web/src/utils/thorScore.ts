export type ThorScoreBand = 'unscored' | 'info' | 'notice' | 'warning' | 'alert';

export const THOR_ALERT_SCORE_MIN = 81;

export const THOR_SCORE_LEGEND: ReadonlyArray<{
  band: ThorScoreBand;
  label: string;
}> = [
  { band: 'unscored', label: 'No score / 0–20' },
  { band: 'info', label: '21–39' },
  { band: 'notice', label: '40–59' },
  { band: 'warning', label: '60–80' },
  { band: 'alert', label: '81–100' },
];

export const THOR_SCORE_BAND_LABELS: Readonly<Record<ThorScoreBand, string>> = {
  unscored: 'Unscored',
  info: 'Info',
  notice: 'Notice',
  warning: 'Warning',
  alert: 'Alert',
};

// One palette for every score badge, bar and border. The unscored shade
// stays readable under black and white text and visible on the dark panels.
const SCORE_BAND_COLORS = {
  unscored: ['dark', 3],
  info: ['forensicGreen', 4],
  notice: ['forensicBlue', 4],
  warning: ['forensicYellow', 5],
  alert: ['red', 6],
} as const satisfies Record<ThorScoreBand, readonly [string, number]>;

export function getThorScoreBand(score: number): ThorScoreBand {
  const displayedScore = Math.round(score);
  if (displayedScore <= 20) return 'unscored';
  if (displayedScore < 40) return 'info';
  if (displayedScore < 60) return 'notice';
  if (displayedScore < THOR_ALERT_SCORE_MIN) return 'warning';
  return 'alert';
}

/**
 * The colour of a score band: a Mantine colour token such as
 * `forensicGreen.4` for a component's `color` prop, or the matching CSS
 * variable for a style.
 */
export function scoreBandColor(band: ThorScoreBand, format: 'token' | 'css'): string {
  const [color, shade] = SCORE_BAND_COLORS[band];
  return format === 'token' ? `${color}.${shade}` : `var(--mantine-color-${color}-${shade})`;
}

export function getThorScoreColor(score: number, format: 'token' | 'css'): string {
  return scoreBandColor(getThorScoreBand(score), format);
}

export function getThorScoreLabel(score: number): string {
  return THOR_SCORE_BAND_LABELS[getThorScoreBand(score)];
}
