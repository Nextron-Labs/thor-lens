// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { DatesProvider } from '@mantine/dates';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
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

function renderSettings() {
  const noop = () => {};
  render(
    <MantineProvider theme={theme} env="test">
      <DatesProvider settings={{ timezone: 'UTC' }}>
        <SettingsModal
          opened
          config={{ timeline_min_date: '', timeline_future_days: 7 }}
          exclusionFilters={[]}
          onClose={noop}
          onSave={noop}
          onRemoveExclusionFilter={noop}
          onClearAllTags={noop}
        />
      </DatesProvider>
    </MantineProvider>,
  );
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
