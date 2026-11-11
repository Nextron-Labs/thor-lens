import { describe, expect, it } from 'vitest';
import { formatUtcTime, getEventTimeState } from './eventTime';

describe('getEventTimeState', () => {
  const event = (ts: string, overrides: { ts_precision?: string; time_kind?: string } = {}) => ({
    ts,
    ts_precision: 'second',
    time_kind: 'MODIFIED',
    ...overrides,
  });

  it.each([
    ['2026-07-20T20:28:16Z', 'timed'],
    ['2026-07-20T20:28:16.67223+02:00', 'timed'],
    // Without a zone the value is UTC; a space may separate date and time.
    ['2026-07-20 20:28:16', 'timed'],
    ['1602-01-01T00:00:00Z', 'timed'],
    ['', 'invalid'],
    ['not a time', 'invalid'],
    // Go's zero time and the Windows FILETIME epoch are placeholders.
    ['0001-01-01T00:00:00Z', 'invalid'],
    ['1601-01-01T00:00:00Z', 'invalid'],
    ['1601-12-31T23:59:59Z', 'invalid'],
    // The year is checked in UTC.
    ['1602-01-01T00:30:00+01:00', 'invalid'],
  ])('ts %j -> %s', (ts, expected) => {
    expect(getEventTimeState(event(ts))).toBe(expected);
  });

  it('reads an UNTIMED record or one without precision as untimed, whatever its ts', () => {
    expect(getEventTimeState(event('2026-07-20T20:28:16Z', { time_kind: 'UNTIMED' }))).toBe('untimed');
    expect(getEventTimeState(event('2026-07-20T20:28:16Z', { ts_precision: 'none' }))).toBe('untimed');
    expect(getEventTimeState(event('0001-01-01T00:00:00Z', { ts_precision: 'none' }))).toBe('untimed');
  });
});

describe('formatUtcTime', () => {
  it('shows the time of day in UTC and says so', () => {
    expect(formatUtcTime('2026-08-28T09:13:16Z')).toBe('09:13:16 UTC');
    expect(formatUtcTime('2026-08-28T01:55:03.5+02:00')).toBe('23:55:03 UTC');
    expect(formatUtcTime('not a time')).toBe('not a time');
  });
});
