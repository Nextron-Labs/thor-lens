// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it } from 'vitest';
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

    const dialog = screen.getByRole('dialog', { name: 'Permanently remove case?' });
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
  it('reports a removal paused by the active service case as a status', () => {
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

    const dialog = screen.getByRole('dialog', { name: 'Permanently remove case?' });
    expect({
      alerts: within(dialog).queryAllByRole('alert').map((alert) => alert.textContent),
      statuses: within(dialog).queryAllByRole('status').map((status) => status.textContent),
    }).toEqual({
      alerts: ['This action cannot be undone.'],
      statuses: ['Case removal is paused because bravo is active.'],
    });
  });
});
