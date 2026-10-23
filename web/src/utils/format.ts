// Display formatters shared by the Receiver, Operations, setup and live case
// screens, so the same value reads the same everywhere.

const NUMBER_FORMAT = new Intl.NumberFormat();
// Constructing an Intl formatter costs far more than formatting with one, and
// the scan tables format timestamps per row on every render.
const DATE_TIME_FORMAT = new Intl.DateTimeFormat(undefined, {
  dateStyle: 'medium',
  timeStyle: 'medium',
});
const BYTE_UNITS = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];

export function formatCount(value: number | undefined): string {
  return value === undefined ? '—' : NUMBER_FORMAT.format(value);
}

// Binary units: the divisor is 1024, so the label is KiB, MiB, ...
export function formatBytes(value: number | undefined): string {
  if (value === undefined || !Number.isFinite(value) || value < 0) return '—';
  if (value === 0) return '0 B';
  const exponent = Math.min(Math.floor(Math.log(value) / Math.log(1024)), BYTE_UNITS.length - 1);
  const scaled = value / (1024 ** exponent);
  return `${scaled >= 10 || exponent === 0 ? scaled.toFixed(0) : scaled.toFixed(1)} ${BYTE_UNITS[exponent]}`;
}

export function formatAbsoluteTime(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return DATE_TIME_FORMAT.format(date);
}

// "5 minutes ago", or "5m ago" with `short` where space is tight.
export function formatRelativeTime(
  value: string | undefined,
  { short = false }: { short?: boolean } = {},
): string {
  if (!value) return '—';
  const timestamp = Date.parse(value);
  if (!Number.isFinite(timestamp)) return value;
  const elapsedSeconds = Math.max(0, Math.round((Date.now() - timestamp) / 1_000));
  if (elapsedSeconds < 5) return 'just now';
  const elapsedMinutes = Math.floor(elapsedSeconds / 60);
  const elapsedHours = Math.floor(elapsedMinutes / 60);
  const [amount, unit] = elapsedSeconds < 60
    ? [elapsedSeconds, 'second']
    : elapsedMinutes < 60
      ? [elapsedMinutes, 'minute']
      : elapsedHours < 24
        ? [elapsedHours, 'hour']
        : [Math.floor(elapsedHours / 24), 'day'];
  if (short) return `${amount}${unit[0]} ago`;
  return `${amount} ${unit}${amount === 1 ? '' : 's'} ago`;
}
