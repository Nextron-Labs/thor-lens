import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { formatAbsoluteTime, formatBytes, formatCount, formatRelativeTime } from './format';

describe('formatCount', () => {
  it('shows a dash for a missing value', () => {
    expect(formatCount(undefined)).toBe('—');
  });

  it('groups digits in the browser locale', () => {
    expect(formatCount(1234567)).toBe((1234567).toLocaleString());
  });
});

describe('formatBytes', () => {
  it.each([
    [undefined, '—'],
    [Number.NaN, '—'],
    [Number.POSITIVE_INFINITY, '—'],
    [-1, '—'],
    [0, '0 B'],
    [1, '1 B'],
    [1023, '1023 B'],
    [1024, '1.0 KiB'],
    [1536, '1.5 KiB'],
    [10 * 1024, '10 KiB'],
    [1024 ** 2, '1.0 MiB'],
    [1.5 * 1024 ** 3, '1.5 GiB'],
    [1024 ** 4, '1.0 TiB'],
    [1024 ** 5, '1.0 PiB'],
    // PiB is the largest unit.
    [1024 ** 6, '1024 PiB'],
  ])('formats %s as %j', (value, expected) => {
    expect(formatBytes(value)).toBe(expected);
  });
});

describe('formatAbsoluteTime', () => {
  // A browser zone behind UTC, so that a local time would read differently.
  beforeEach(() => {
    vi.stubEnv('TZ', 'America/New_York');
  });
  afterEach(() => {
    vi.unstubAllEnvs();
  });

  it('returns a value that is not a date unchanged', () => {
    expect(formatAbsoluteTime('not a date')).toBe('not a date');
  });

  it('shows the time in UTC and says so', () => {
    expect(formatAbsoluteTime('2026-08-28T09:13:16Z')).toBe('2026-08-28 09:13:16 UTC');
    expect(formatAbsoluteTime('2026-08-28T11:55:03.5+02:00')).toBe('2026-08-28 09:55:03 UTC');
  });
});

describe('formatRelativeTime', () => {
  const now = new Date('2026-10-23T12:00:00Z');
  const before = (milliseconds: number) => new Date(now.getTime() - milliseconds).toISOString();

  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(now);
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('shows a dash for a missing value and returns an unparseable one unchanged', () => {
    expect(formatRelativeTime(undefined)).toBe('—');
    expect(formatRelativeTime('')).toBe('—');
    expect(formatRelativeTime('yesterday')).toBe('yesterday');
  });

  it.each([
    [0, 'just now', 'just now'],
    [4_000, 'just now', 'just now'],
    // A timestamp in the future reads as now.
    [-60_000, 'just now', 'just now'],
    [5_000, '5 seconds ago', '5s ago'],
    [59_000, '59 seconds ago', '59s ago'],
    [60_000, '1 minute ago', '1m ago'],
    [59 * 60_000, '59 minutes ago', '59m ago'],
    [60 * 60_000, '1 hour ago', '1h ago'],
    [23 * 3_600_000, '23 hours ago', '23h ago'],
    [24 * 3_600_000, '1 day ago', '1d ago'],
    [3 * 86_400_000, '3 days ago', '3d ago'],
  ])('formats %i ms ago as %j, or %j when short', (elapsed, long, short) => {
    expect(formatRelativeTime(before(elapsed))).toBe(long);
    expect(formatRelativeTime(before(elapsed), { short: true })).toBe(short);
  });
});
