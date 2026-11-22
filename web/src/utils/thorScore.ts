export type ThorScoreBand = 'unscored' | 'info' | 'notice' | 'warning' | 'alert';

// The score bands, in rising order. Notice, Warning and Alert start where
// THOR's levels of the same name start: THOR 11 writes Notice from 40,
// Warning from 60 and Alert from 81. For an Alert THOR also needs one reason
// that scores 80 or more, so a record that weaker reasons score 81 to 90 is a
// Warning in THOR's log and in the Alert band here. THOR writes Info for every
// score below 40; Lens draws the scores up to 20 as no score and starts Info
// at 21. The colours are those of THOR's levels, which analysts know from its
// console and reports: green for Info, blue for Notice, amber for Warning and
// red for Alert, and grey without a score. They are pastels: light, with
// little chroma, so that a timeline full of them stays calm and the red of an
// Alert is a lightened red. Their shades are chosen so that every two bands
// stay apart without full colour vision too, which the green and the amber do
// by their lightness, and so that black text reads on every band from Info
// up.
export const THOR_SCORE_BANDS: ReadonlyArray<{
  band: ThorScoreBand;
  label: string;
  min: number;
  color: string;
}> = [
  { band: 'unscored', label: 'Unscored', min: 0, color: '#68757b' },
  { band: 'info', label: 'Info', min: 21, color: '#a3f5b4' },
  { band: 'notice', label: 'Notice', min: 40, color: '#82b1ed' },
  { band: 'warning', label: 'Warning', min: 60, color: '#efab5c' },
  { band: 'alert', label: 'Alert', min: 81, color: '#ec7b79' },
];

// The highest score drawn as no score.
export const THOR_UNSCORED_SCORE_MAX = THOR_SCORE_BANDS[1].min - 1;

function bandRange(index: number): string {
  const { band, min } = THOR_SCORE_BANDS[index];
  const next = THOR_SCORE_BANDS[index + 1];
  const range = next ? `${min}–${next.min - 1}` : `${min}+`;
  return band === 'unscored' ? `No score / ${range}` : range;
}

export const THOR_SCORE_LEGEND: ReadonlyArray<{
  band: ThorScoreBand;
  label: string;
}> = THOR_SCORE_BANDS.map(({ band }, index) => ({ band, label: bandRange(index) }));

export const THOR_SCORE_BAND_LABELS: Readonly<Record<ThorScoreBand, string>> = Object.fromEntries(
  THOR_SCORE_BANDS.map(({ band, label }) => [band, label]),
) as Record<ThorScoreBand, string>;

// The Mantine colour each band registers in the theme, such as `scoreInfo`.
export function scoreBandColorName(band: ThorScoreBand): string {
  return `score${band[0].toUpperCase()}${band.slice(1)}`;
}

const SCORE_COLOR_NAMES = new Set(THOR_SCORE_BANDS.map(({ band }) => scoreBandColorName(band)));

// Whether a Mantine colour prop, such as `scoreAlert.6`, is a score colour.
export function isScoreBandColor(color: string | undefined): boolean {
  return color !== undefined && SCORE_COLOR_NAMES.has(color.split('.')[0]);
}

export function getThorScoreBand(score: number): ThorScoreBand {
  const displayedScore = Math.round(score);
  let band: ThorScoreBand = 'unscored';
  for (const entry of THOR_SCORE_BANDS) {
    if (displayedScore >= entry.min) band = entry.band;
  }
  return band;
}

// The band a THOR level names, such as `Warning`, or null for another level.
export function getThorLevelBand(level: string): ThorScoreBand | null {
  const entry = THOR_SCORE_BANDS.find(({ band, label }) => band !== 'unscored' && label === level);
  return entry ? entry.band : null;
}

/**
 * The colour of a score band: a Mantine colour token such as `scoreInfo.6`
 * for a component's `color` prop, or the matching CSS variable for a style.
 */
export function scoreBandColor(band: ThorScoreBand, format: 'token' | 'css'): string {
  const color = scoreBandColorName(band);
  return format === 'token' ? `${color}.6` : `var(--mantine-color-${color}-6)`;
}

export function getThorScoreColor(score: number, format: 'token' | 'css'): string {
  return scoreBandColor(getThorScoreBand(score), format);
}

export function getThorScoreLabel(score: number): string {
  return THOR_SCORE_BAND_LABELS[getThorScoreBand(score)];
}

// The band a minimum score starts, or null for a minimum between two starts.
export function thorScoreBandStartingAt(minScore: number): ThorScoreBand | null {
  return THOR_SCORE_BANDS.find(({ min }) => min === minScore)?.band ?? null;
}

// A minimum score as the filters show it: `40+ (Notice)` at a band start,
// `55+` between two.
export function formatMinScore(minScore: number): string {
  const band = thorScoreBandStartingAt(minScore);
  return band && band !== 'unscored' ? `${minScore}+ (${THOR_SCORE_BAND_LABELS[band]})` : `${minScore}+`;
}

// A minimum score as an empty table names it among its filters.
export function minScoreFilterLabel(minScore: number): string {
  return `the minimum score ${minScore}`;
}
