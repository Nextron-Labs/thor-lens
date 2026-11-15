// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import type { IngestScanSummary } from '../api/types';
import { useScanRemoval } from '../hooks/useScanRemoval';
import { theme } from '../theme';
import { ScanRemovalModal } from './ScanRemovalModal';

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

const scan: IngestScanSummary = {
  scan_ref: 'scan-a',
  hostname: 'HOST-A',
  scan_id: 'S-1',
  records: 3,
  first_received_at: '2026-08-24T12:00:00.000Z',
};

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
}

// The receiver's removal of scan-a: the check confirms it, and the removal
// answers `removal`.
function serveRemoval(removal: unknown) {
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const { pathname } = new URL(String(input), window.location.href);
    if (init?.method === 'POST' && pathname === '/api/ingest/scans/scan-a/removal-preview') {
      return json({ scan, removable: true, affected_events: 3, confirmation_token: 'token-a' });
    }
    if (init?.method === 'DELETE' && pathname === '/api/ingest/scans/scan-a') {
      return json(removal);
    }
    return new Response(JSON.stringify({ error: 'no route' }), { status: 404 });
  }));
}

function Harness({ onRemoved }: { onRemoved: () => void }) {
  const removal = useScanRemoval({ announce: () => {}, onRemoved });
  return (
    <>
      <button type="button" onClick={() => void removal.requestScanRemoval(scan)}>Ask to delete</button>
      <ScanRemovalModal removal={removal} />
    </>
  );
}

function renderHarness() {
  const onRemoved = vi.fn();
  render(
    <MantineProvider theme={theme} env="test">
      <Harness onRemoved={onRemoved} />
    </MantineProvider>,
  );
  return onRemoved;
}

describe('ScanRemovalModal', () => {
  // The server removes the scan from analysis and then deletes its raw
  // spool. When that last step fails it says so; the dialog must not report
  // a clean deletion.
  it('shows the warning of a removal whose raw records could not all be deleted', async () => {
    const warning = 'The scan was deleted from the case, but the receiver could not delete its raw records yet. THOR Lens tries again at the next scan deletion and at the next start.';
    serveRemoval({ removed_scan: scan, warning });
    const onRemoved = renderHarness();

    fireEvent.click(screen.getByRole('button', { name: 'Ask to delete' }));
    const dialog = await screen.findByRole('dialog', { name: 'Delete received scan?' });
    const remove = await within(dialog).findByRole('button', { name: 'Delete scan' });
    await vi.waitFor(() => expect((remove as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(remove);

    const shown = await screen.findByText((_, element) => element?.getAttribute('role') === 'alert'
      && (element.textContent ?? '').includes(warning));
    expect(shown).toBeTruthy();
    expect(onRemoved).toHaveBeenCalledTimes(1);
  });

  it('closes after a removal without a warning', async () => {
    serveRemoval({ removed_scan: scan });
    const onRemoved = renderHarness();

    fireEvent.click(screen.getByRole('button', { name: 'Ask to delete' }));
    const dialog = await screen.findByRole('dialog', { name: 'Delete received scan?' });
    const remove = await within(dialog).findByRole('button', { name: 'Delete scan' });
    await vi.waitFor(() => expect((remove as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(remove);

    await vi.waitFor(() => expect(onRemoved).toHaveBeenCalledTimes(1));
    await vi.waitFor(() => expect(screen.queryByRole('dialog', { name: 'Delete received scan?' })).toBeNull());
  });
});
