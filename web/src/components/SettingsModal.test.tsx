// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { DatesProvider } from '@mantine/dates';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { UIConfig } from '../api/types';
import { theme } from '../theme';
import { SettingsModal } from './SettingsModal';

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
  window.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
});

beforeEach(() => {
  vi.spyOn(console, 'error').mockImplementation(() => {});
});

// A console error, a React warning among them, fails the test that logged
// it. React logs each warning once per test file, for the first render that
// causes it, so every test checks its own.
afterEach(() => {
  const errors = vi.mocked(console.error).mock.calls.map(([message, ...args]) => String(message)
    .replace(/%s/g, () => String(args.shift() ?? ''))
    .split('\n')[0]);
  cleanup();
  vi.restoreAllMocks();
  expect(errors).toEqual([]);
});

function renderSettings(config: UIConfig = { timeline_min_date: '', timeline_future_days: 7 }) {
  const noop = () => {};
  const onSave = vi.fn<(saved: UIConfig) => void>();
  render(
    <MantineProvider theme={theme} env="test">
      {/* The settings of the app's provider in main.tsx. */}
      <DatesProvider settings={{ firstDayOfWeek: 1, timezone: 'UTC' }}>
        <SettingsModal
          opened
          config={config}
          exclusionFilters={[]}
          onClose={noop}
          onSave={onSave}
          onRemoveExclusionFilter={noop}
          onClearAllTags={noop}
        />
      </DatesProvider>
    </MantineProvider>,
  );
  return onSave;
}

// The rows of the shortcuts tab: the keys of a row and its action.
function shortcutRows() {
  fireEvent.click(screen.getByRole('tab', { name: 'Shortcuts' }));
  const panel = screen.getByRole('tabpanel', { name: 'Shortcuts' });
  return within(panel).getAllByRole('row').slice(1).map((row) => {
    const [keys, action] = within(row).getAllByRole('cell');
    return [[...keys.querySelectorAll('kbd')].map((key) => key.textContent).join(' '), action.textContent];
  });
}

// A loaded runner takes longer than Vitest's 5 s default for these renders.
describe('SettingsModal shortcuts', { timeout: 15_000 }, () => {
  it('lists every timeline shortcut once', () => {
    renderSettings();
    expect(shortcutRows()).toEqual([
      ['k ↑', 'Previous event'],
      ['j ↓', 'Next event'],
      ['Enter →', 'Show detail pane'],
      ['← Esc', 'Go back in reference inspection or hide detail pane'],
      ['b', 'Toggle bookmark'],
      ['t', 'Focus tag input'],
      ['f', 'Add entity to exclusion filters'],
      ['p', 'Add parent path to exclusion filters'],
      ['d', 'Clear the histogram time range'],
      ['c', 'Clear search'],
      ['/', 'Focus search'],
    ]);
  });
});

// The browser's time zone. Node applies a new TZ environment value to every
// Date created after the assignment.
function useTimeZone(zone: string) {
  beforeEach(() => {
    vi.stubEnv('TZ', zone);
  });
  afterEach(() => {
    vi.unstubAllEnvs();
  });
}

function minDateField(): HTMLInputElement {
  return screen.getByPlaceholderText('Select date') as HTMLInputElement;
}

function save(onSave: ReturnType<typeof renderSettings>): string {
  fireEvent.click(screen.getByRole('button', { name: 'Save Settings' }));
  expect(onSave).toHaveBeenCalledTimes(1);
  return onSave.mock.calls[0][0].timeline_min_date;
}

// The day the analyst picks is the day saved, as UTC midnight, and the day
// shown when the dialog opens again, wherever the browser is.
describe.each([
  'Europe/Berlin',
  'Asia/Tokyo',
  'America/New_York',
])('SettingsModal minimum date in %s', { timeout: 15_000 }, (zone) => {
  useTimeZone(zone);

  it('runs in the zone', () => {
    expect(Intl.DateTimeFormat().resolvedOptions().timeZone).toBe(zone);
    expect(new Date(2025, 2, 14).getTimezoneOffset()).not.toBe(0);
  });

  // Ordinary days, the first and last day of a year, and the days European
  // and North American clocks spring forward or European clocks fall back.
  it.each([
    '2025-03-14',
    '2025-01-01',
    '2024-12-31',
    '2025-07-22',
    '2025-03-09',
    '2025-03-30',
    '2025-10-26',
  ])('saves and shows the typed day %s', (day) => {
    const onSave = renderSettings();
    fireEvent.change(minDateField(), { target: { value: day } });
    fireEvent.blur(minDateField());
    expect(save(onSave)).toBe(`${day}T00:00:00Z`);

    cleanup();
    renderSettings({ timeline_min_date: `${day}T00:00:00Z`, timeline_future_days: 7 });
    expect(minDateField().value).toBe(day);
  });

  it('saves the day clicked in the calendar', () => {
    const onSave = renderSettings({ timeline_min_date: '2025-07-10T00:00:00Z', timeline_future_days: 7 });
    fireEvent.click(minDateField());
    fireEvent.click(screen.getByRole('button', { name: '22 July 2025' }));
    expect(minDateField().value).toBe('2025-07-22');
    expect(save(onSave)).toBe('2025-07-22T00:00:00Z');
  });

  it('shows and keeps the stored day when nothing is changed', () => {
    const onSave = renderSettings({ timeline_min_date: '2000-01-01T00:00:00Z', timeline_future_days: 7 });
    expect(minDateField().value).toBe('2000-01-01');
    expect(save(onSave)).toBe('2000-01-01T00:00:00Z');
  });

  it('saves no minimum date after the field is cleared', () => {
    const onSave = renderSettings({ timeline_min_date: '2025-03-14T00:00:00Z', timeline_future_days: 7 });
    fireEvent.change(minDateField(), { target: { value: '' } });
    expect(save(onSave)).toBe('');
  });
});
