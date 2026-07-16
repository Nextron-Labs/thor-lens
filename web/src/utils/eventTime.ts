import type { EventSummary } from '../api/types';

type EventTimeFields = Pick<EventSummary, 'ts' | 'ts_precision' | 'time_kind'>;

export type EventTimeState = 'timed' | 'untimed' | 'invalid';

// Older case files may contain Go's zero time or the Windows FILETIME epoch.
// Neither value is usable as forensic timeline evidence.
const LATEST_SENTINEL_YEAR = 1601;

export function getEventTimeState(event: EventTimeFields): EventTimeState {
  if (event.time_kind === 'UNTIMED' || event.ts_precision === 'none') {
    return 'untimed';
  }

  if (!event.ts) return 'invalid';

  const timestamp = new Date(event.ts);
  if (Number.isNaN(timestamp.getTime()) || timestamp.getUTCFullYear() <= LATEST_SENTINEL_YEAR) {
    return 'invalid';
  }

  return 'timed';
}

export function formatEventTime(event: EventTimeFields, compact = false): string {
  const state = getEventTimeState(event);
  if (state === 'untimed') return 'Untimed';
  if (state === 'invalid') return 'Invalid time';

  if (!compact) return event.ts;
  return new Date(event.ts).toISOString().slice(0, 19).replace('T', ' ');
}
