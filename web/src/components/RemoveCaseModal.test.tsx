// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import type { CaseSummary } from '../api/types';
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

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

// GET /api/cases/alpha/removal-preview answers `preview`.
function servePreview(preview: Record<string, unknown>) {
  const fetch = vi.fn(async (input: RequestInfo | URL) => {
    const { pathname } = new URL(String(input), window.location.href);
    if (pathname === '/api/cases/alpha/removal-preview') {
      return new Response(JSON.stringify({ name: 'alpha', ...preview }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    return new Response(JSON.stringify({ error: 'no route' }), { status: 404 });
  });
  vi.stubGlobal('fetch', fetch);
  return fetch;
}

const noWork = { tags: 0, comments: 0, verdicts: 0, bookmarks: 0, agent_runs: 0 };

const receivedCase: CaseSummary = {
  name: 'alpha',
  removal_token: 'token',
  source_records: 1200,
  hostnames: ['HOST-A', 'HOST-B'],
  import_time: '2026-08-24T13:30:00Z',
  ingestion: { network_received: true },
};

function renderModal(caseToRemove: CaseSummary, onConfirm = () => {}) {
  render(
    <MantineProvider theme={theme} env="test">
      <RemoveCaseModal
        caseToRemove={caseToRemove}
        removingCase={false}
        removeCaseError={null}
        importBlocked={false}
        activeServiceCase={null}
        returnFocus
        onClose={() => {}}
        onConfirm={onConfirm}
      />
    </MantineProvider>,
  );
  return screen.getByRole('dialog', { name: 'Permanently delete case?' });
}

describe('RemoveCaseModal', () => {
  // Deleting is permanent, so the dialog says Delete (never Remove), names
  // the case and says that it cannot be undone.
  it('names the case to delete and says that it cannot be undone', async () => {
    servePreview({ saved_work: noWork });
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
    await within(dialog).findByText('No tags, comments, verdicts, bookmarks or agent runs.');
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

  it('names its close button', () => {
    servePreview({ saved_work: noWork });
    renderModal({ name: 'alpha', removal_token: 'token' });
    const dialog = screen.getByRole('dialog', { name: 'Permanently delete case?' });
    expect(within(dialog).getByRole('button', { name: 'Close dialog' })).toBeTruthy();
  });

  it('lists everything in the case folder that removal deletes', () => {
    servePreview({ saved_work: noWork });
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
  it('reports a deletion paused by the open case as a status', async () => {
    // A case open in this process has its work not counted.
    servePreview({});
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
    await within(dialog).findByText(/could not be counted/);
    expect(within(dialog).queryByRole('textbox')).toBeNull();
    expect({
      alerts: within(dialog).queryAllByRole('alert').map((alert) => alert.textContent),
      statuses: within(dialog).queryAllByRole('status').map((status) => status.textContent),
    }).toEqual({
      alerts: ['This action cannot be undone.'],
      statuses: ['Deleting cases is paused while bravo is open.'],
    });
  });

  // Cases with auto-generated names look alike. The dialog repeats what the
  // case card says, counts the analyst's work it destroys and, when there is
  // any, asks for the case name.
  it('shows the case facts and saved work and asks for the name when there is work', async () => {
    const fetch = servePreview({
      min_ts: '2026-08-24T12:00:00Z',
      max_ts: '2026-08-24T13:00:00Z',
      receive_session: true,
      saved_work: { tags: 3, comments: 1, verdicts: 2, bookmarks: 0, agent_runs: 4 },
    });
    const onConfirm = vi.fn();
    const dialog = renderModal(receivedCase, onConfirm);

    await within(dialog).findByText(/3 tags/);
    const text = dialog.textContent ?? '';
    for (const fact of [
      'Network receiver', '1,200 records', '2 hosts',
      '2026-08-24 12:00 UTC', '2026-08-24 13:00 UTC',
      '3 tags', '1 comment', '2 verdicts', '0 bookmarks', '4 agent runs',
      'raw records received over the network',
    ]) {
      expect(text).toContain(fact);
    }
    expect(fetch).toHaveBeenCalledTimes(1);
    const button = within(dialog).getByRole('button', { name: 'Permanently delete case' }) as HTMLButtonElement;
    const name = within(dialog).getByRole('textbox', { name: 'Type the case name to confirm' });
    expect(button.disabled).toBe(true);
    fireEvent.change(name, { target: { value: 'alph' } });
    expect(button.disabled).toBe(true);
    fireEvent.change(name, { target: { value: 'alpha' } });
    expect(button.disabled).toBe(false);
    fireEvent.click(button);
    expect(onConfirm).toHaveBeenCalledTimes(1);
  });

  it('deletes a case without saved work without asking for its name', async () => {
    servePreview({ saved_work: noWork });
    const onConfirm = vi.fn();
    const dialog = renderModal({ name: 'alpha', removal_token: 'token', source_records: 5 }, onConfirm);

    await within(dialog).findByText(/No tags, comments, verdicts, bookmarks or agent runs/);
    expect(within(dialog).queryByRole('textbox')).toBeNull();
    expect(dialog.textContent).toContain('File import');
    expect(dialog.textContent).not.toContain('raw records received over the network');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Permanently delete case' }));
    expect(onConfirm).toHaveBeenCalledTimes(1);
  });

  // The counts are not read from a case that another THOR Lens process has
  // open, and the server refuses to delete it.
  it('does not offer to delete a case another process has open', async () => {
    servePreview({ open_elsewhere: true });
    const dialog = renderModal(receivedCase);

    const status = await within(dialog).findByText(/Another THOR Lens process has this case open/);
    expect(status.closest('[role]')?.getAttribute('role')).toBe('status');
    expect((within(dialog).getByRole('button', { name: 'Permanently delete case' }) as HTMLButtonElement).disabled).toBe(true);
  });
});
