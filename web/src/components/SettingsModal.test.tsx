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
  vi.unstubAllGlobals();
  expect(errors).toEqual([]);
});

// The dialog with its callbacks; setOpened opens or closes it as the app
// does, keeping it mounted.
function mountSettings(config: UIConfig = { timeline_min_date: '', timeline_future_days: 7 }) {
  const noop = () => {};
  const onSave = vi.fn<(saved: UIConfig) => void>();
  const onClose = vi.fn<() => void>();
  const onClearAllTags = vi.fn<() => void>();
  const dialog = (opened: boolean) => (
    <MantineProvider theme={theme} env="test">
      {/* The settings of the app's provider in main.tsx. */}
      <DatesProvider settings={{ firstDayOfWeek: 1, timezone: 'UTC' }}>
        <SettingsModal
          opened={opened}
          config={config}
          exclusionFilters={[]}
          onClose={onClose}
          onSave={onSave}
          onRemoveExclusionFilter={noop}
          onClearAllTags={onClearAllTags}
        />
      </DatesProvider>
    </MantineProvider>
  );
  const { rerender } = render(dialog(true));
  return {
    onSave,
    onClose,
    onClearAllTags,
    setOpened: (opened: boolean) => rerender(dialog(opened)),
  };
}

function renderSettings(config?: UIConfig) {
  return mountSettings(config).onSave;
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
      ['Shift+F', 'Add entity to exclusion filters (asks first)'],
      ['Shift+P', 'Add parent path to exclusion filters (asks first)'],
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

function daysField(): HTMLInputElement {
  return screen.getByPlaceholderText('Days') as HTMLInputElement;
}

// A screen reader names each field of the time window by its visible label,
// not by its placeholder.
describe('SettingsModal time window fields', { timeout: 15_000 }, () => {
  it('names the minimum date and the future days buffer', () => {
    mountSettings({ timeline_min_date: '2000-01-01T00:00:00Z', timeline_future_days: 7 });
    expect(screen.getByRole('textbox', { name: 'Timeline minimum date' })).toBe(minDateField());
    expect(screen.getByRole('textbox', { name: 'Future days buffer' })).toBe(daysField());
  });
});

// The reset clears the form; Save applies it and Cancel keeps the saved
// window, also when the dialog opens again.
describe('SettingsModal time window reset', { timeout: 15_000 }, () => {
  const saved: UIConfig = { timeline_min_date: '2000-01-01T00:00:00Z', timeline_future_days: 7 };

  it('clears both fields and says that Save applies it', () => {
    const { onSave } = mountSettings(saved);
    expect(screen.queryByRole('button', { name: 'Show All' })).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Reset time window' }));

    expect([minDateField().value, daysField().value]).toEqual(['', '']);
    expect(onSave).not.toHaveBeenCalled();
    expect(screen.getByText(
      'Clears the minimum date and the future days buffer. Save Settings applies it; Cancel keeps the saved window.',
    )).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Save Settings' }));
    expect(onSave).toHaveBeenCalledWith({ timeline_min_date: '', timeline_future_days: -1 });
  });

  it('keeps the saved window after a reset is cancelled', () => {
    const { onSave, onClose, setOpened } = mountSettings(saved);
    fireEvent.click(screen.getByRole('button', { name: 'Reset time window' }));
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(onClose).toHaveBeenCalledTimes(1);
    setOpened(false);

    setOpened(true);

    expect([minDateField().value, daysField().value]).toEqual(['2000-01-01', '7 days']);
    expect(onSave).not.toHaveBeenCalled();
  });
});

// GET /api/tags?include=origin answers `answer`; the dialog asks for nothing
// else.
function serveTags(answer: () => Response) {
  const requests: string[] = [];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(input instanceof Request ? input.url : String(input), window.location.origin);
    requests.push(`${url.pathname}${url.search}`);
    if (url.pathname === '/api/tags' && url.searchParams.get('include') === 'origin') return answer();
    return json({ error: 'not served' }, 404, 'Not Found');
  }));
  return requests;
}

function json(body: unknown, status = 200, statusText = 'OK'): Response {
  return new Response(JSON.stringify(body), {
    status,
    statusText,
    headers: { 'Content-Type': 'application/json' },
  });
}

// Two human tags on dropper and one on lateral-movement. Agent tags and the
// case:not-relevant tag of dismissed events are kept, so they do not count.
const HUMAN_TAGS = {
  dropper: { count: 3, human: 2, agent: 1 },
  'lateral-movement': { count: 1, human: 1, agent: 0 },
  'cobalt-strike': { count: 140, human: 0, agent: 140 },
  'case:not-relevant': { count: 4, human: 4, agent: 0 },
};

function openDangerZone(): HTMLElement {
  fireEvent.click(screen.getByRole('tab', { name: 'Danger zone' }));
  return screen.getByRole('tabpanel', { name: 'Danger zone' });
}

function deleteTagsDialog(): HTMLElement {
  return screen.getByRole('dialog', { name: 'Delete all human tags?' });
}

describe('SettingsModal danger zone', { timeout: 15_000 }, () => {
  it('keeps deleting tags out of the General tab', () => {
    mountSettings();
    const general = screen.getByRole('tabpanel', { name: 'General' });
    expect(within(general).queryByRole('button', { name: /tags/i })).toBeNull();

    const panel = openDangerZone();

    expect(within(panel).getByText(
      'Deletes every tag an analyst added to an event in this case. Tags added by AI agents and the case:not-relevant tag of dismissed events are kept. This cannot be undone.',
    )).toBeTruthy();
    expect(within(panel).getByRole('button', { name: 'Delete human tags…' })).toBeTruthy();
  });

  it('confirms in the app with the number of tags it deletes', async () => {
    const confirm = vi.spyOn(window, 'confirm');
    const requests = serveTags(() => json(HUMAN_TAGS));
    const { onClearAllTags } = mountSettings();
    fireEvent.click(within(openDangerZone()).getByRole('button', { name: 'Delete human tags…' }));

    const dialog = deleteTagsDialog();
    expect(within(dialog).getByText('This action cannot be undone.')).toBeTruthy();
    expect(await within(dialog).findByText('3 human tags on 2 tag names will be deleted.')).toBeTruthy();
    expect(requests).toEqual(['/api/tags?include=origin']);
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    expect(screen.queryByRole('dialog', { name: 'Delete all human tags?' })).toBeNull();
    expect(onClearAllTags).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole('button', { name: 'Delete human tags…' }));
    fireEvent.click(await within(deleteTagsDialog()).findByRole('button', { name: 'Delete 3 human tags' }));

    expect(onClearAllTags).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole('dialog', { name: 'Delete all human tags?' })).toBeNull();
    expect(screen.getByRole('dialog', { name: 'Settings' })).toBeTruthy();
    expect(confirm).not.toHaveBeenCalled();
  });

  it('offers nothing to delete when there are no human tags', async () => {
    serveTags(() => json({
      'cobalt-strike': HUMAN_TAGS['cobalt-strike'],
      'case:not-relevant': HUMAN_TAGS['case:not-relevant'],
    }));
    mountSettings();
    fireEvent.click(within(openDangerZone()).getByRole('button', { name: 'Delete human tags…' }));

    const dialog = deleteTagsDialog();
    expect(await within(dialog).findByText('This case has no human tags to delete.')).toBeTruthy();
    expect(within(dialog).getByRole<HTMLButtonElement>('button', { name: 'Delete human tags' }).disabled).toBe(true);
  });

  it('still deletes when the tags cannot be counted', async () => {
    serveTags(() => json({ error: 'database is locked' }, 500, 'Internal Server Error'));
    const { onClearAllTags } = mountSettings();
    fireEvent.click(within(openDangerZone()).getByRole('button', { name: 'Delete human tags…' }));

    const dialog = deleteTagsDialog();
    expect(await within(dialog).findByText(
      'The human tags could not be counted (API error: 500 Internal Server Error: database is locked). Deleting still deletes all of them.',
    )).toBeTruthy();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete human tags' }));
    expect(onClearAllTags).toHaveBeenCalledTimes(1);
  });
});
