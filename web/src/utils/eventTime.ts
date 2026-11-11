import type { EventSummary } from '../api/types';

type EventTimeFields = Pick<EventSummary, 'ts' | 'ts_precision' | 'time_kind' | 'observed_at'>;

type EventTimeState = 'timed' | 'untimed' | 'invalid';

// Older case files may contain Go's zero time or the Windows FILETIME epoch.
// Neither value is usable as forensic timeline evidence.
const LATEST_SENTINEL_YEAR = 1601;
const TIME_ZONE_SUFFIX = /(?:Z|[+-]\d{2}:?\d{2})$/;

export function parseAsUtc(value: string): Date {
  const normalized = value.trim().replace(' ', 'T');
  return new Date(TIME_ZONE_SUFFIX.test(normalized) ? normalized : `${normalized}Z`);
}

export function formatUtcDateTime(value: string, includeSeconds = true): string {
  const date = parseAsUtc(value);
  if (Number.isNaN(date.getTime())) return value;

  const length = includeSeconds ? 19 : 16;
  return `${date.toISOString().slice(0, length).replace('T', ' ')} UTC`;
}

export function formatUtcDate(value: string): string {
  const date = parseAsUtc(value);
  return Number.isNaN(date.getTime()) ? value : date.toISOString().slice(0, 10);
}

// The time of day of formatUtcDateTime, for a line under its date or in a
// list of one day.
export function formatUtcTime(value: string): string {
  const date = parseAsUtc(value);
  return Number.isNaN(date.getTime()) ? value : `${date.toISOString().slice(11, 19)} UTC`;
}

export function getEventTimeState(event: EventTimeFields): EventTimeState {
  if (event.time_kind === 'UNTIMED' || event.ts_precision === 'none') {
    return 'untimed';
  }

  if (!event.ts) return 'invalid';

  const timestamp = parseAsUtc(event.ts);
  if (Number.isNaN(timestamp.getTime()) || timestamp.getUTCFullYear() <= LATEST_SENTINEL_YEAR) {
    return 'invalid';
  }

  return 'timed';
}

export function formatEventTime(event: EventTimeFields, compact = false): string {
  const state = getEventTimeState(event);
  if (state === 'untimed') {
    const observedAt = event.observed_at ? parseAsUtc(event.observed_at) : null;
    return observedAt && !Number.isNaN(observedAt.getTime()) && observedAt.getUTCFullYear() > LATEST_SENTINEL_YEAR
      ? 'Observed only'
      : 'No timeline time';
  }
  if (state === 'invalid') return 'Invalid time';

  if (!compact) return parseAsUtc(event.ts).toISOString();
  return formatUtcDateTime(event.ts).replace(' UTC', '');
}
