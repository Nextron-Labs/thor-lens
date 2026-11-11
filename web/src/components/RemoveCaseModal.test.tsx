// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import { theme } from '../theme';
import { RemoveCaseModal } from './RemoveCaseModal';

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

describe('RemoveCaseModal', () => {
  // Deleting is permanent, so the dialog says Delete (never Remove), names
  // the case and says that it cannot be undone.
  it('names the case to delete and says that it cannot be undone', () => {
    const onConfirm = vi.fn();
    render(
      <MantineProvider theme={theme} env="test">
        <RemoveCaseModal
          caseToRemove={{ name: 'alpha', removal_token: 'token' }}
          removingCase={false}
          removeCaseError="API error: 500 Internal Server Error: could not prepare case removal"
          importBlocked={false}
          activeServiceCase={null}
          returnFocus
          onClose={() => {}}
          onConfirm={onConfirm}
        />
      </MantineProvider>,
    );

    const dialog = screen.getByRole('dialog', { name: 'Permanently delete case?' });
    const text = dialog.textContent ?? '';
    expect(text).toContain('You are about to permanently delete:alpha');
    expect(text).toContain('The original source log is not deleted when it is stored outside the case folder.');
    expect(within(dialog).getAllByRole('alert').map((alert) => alert.textContent)).toEqual([
      'This action cannot be undone.',
      'The case could not be deleted: API error: 500 Internal Server Error: could not prepare case removal',
    ]);
    expect(text.replace('could not prepare case removal', '')).not.toMatch(/\bremov/i);
    fireEvent.click(within(dialog).getByRole('button', { name: 'Permanently delete case' }));
    expect(onConfirm).toHaveBeenCalledTimes(1);
  });

  it('lists everything in the case folder that removal deletes', () => {
    render(
      <MantineProvider theme={theme} env="test">
        <RemoveCaseModal
          caseToRemove={{ name: 'alpha', removal_token: 'token' }}
          removingCase={false}
          removeCaseError={null}
          importBlocked={false}
          activeServiceCase={null}
          returnFocus
          onClose={() => {}}
          onConfirm={() => {}}
        />
      </MantineProvider>,
    );

    const dialog = screen.getByRole('dialog', { name: 'Permanently delete case?' });
    expect(within(dialog).getAllByRole('listitem').map((item) => item.textContent)).toEqual([
      'Normalized timeline and event files',
      'Import metadata and diagnostics',
      'Tags, comments, bookmarks, selections, and exclusion filters',
      'Structured AI assessments, evidence references, and human dispositions',
      'Agent run history, traces, logs, and status',
    ]);
  });

  // The warning is an alert, read at once; the pause is a status message,
  // read when the user is idle.
  it('reports a deletion paused by the open case as a status', () => {
    render(
      <MantineProvider theme={theme} env="test">
        <RemoveCaseModal
          caseToRemove={{ name: 'alpha', removal_token: 'token' }}
          removingCase={false}
          removeCaseError={null}
          importBlocked
          activeServiceCase={{ name: 'bravo' }}
          returnFocus
          onClose={() => {}}
          onConfirm={() => {}}
        />
      </MantineProvider>,
    );

    const dialog = screen.getByRole('dialog', { name: 'Permanently delete case?' });
    expect({
      alerts: within(dialog).queryAllByRole('alert').map((alert) => alert.textContent),
      statuses: within(dialog).queryAllByRole('status').map((status) => status.textContent),
    }).toEqual({
      alerts: ['This action cannot be undone.'],
      statuses: ['Deleting cases is paused while bravo is open.'],
    });
  });
});
