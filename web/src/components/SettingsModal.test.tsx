// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { DatesProvider } from '@mantine/dates';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it } from 'vitest';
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

afterEach(cleanup);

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
  it('lists the timeline shortcuts', () => {
    renderSettings();
    expect(shortcutRows()).toEqual([
      ['↑', 'Previous event'],
      ['↓', 'Next event'],
      ['←', 'Hide detail pane'],
      ['→', 'Show detail pane'],
      ['b', 'Toggle bookmark'],
      ['t', 'Focus tag input'],
      ['/', 'Focus search'],
      ['d', 'Clear brush selection'],
      ['c', 'Clear search'],
      ['f', 'Add entity to exclusion filters'],
      ['p', 'Add parent path to exclusion filters'],
      ['Esc', 'Hide detail pane'],
    ]);
  });
});
