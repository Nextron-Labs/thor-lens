// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import type { NetworkIngestResponse, NetworkIngestSnapshot } from '../api/types';
import { theme } from '../theme';
import { StopReceivingControl } from './StopReceivingControl';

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

// GET /api/ingest for an open session that is receiving.
function receiving(session: NetworkIngestSnapshot = {}): NetworkIngestResponse {
  return {
    enabled: true,
    accepting: true,
    case_name: 'live',
    session: {
      case_name: 'live',
      lifecycle: 'open',
      transport: 'receiving',
      active_connections: 3,
      idle_connections: 2,
      ...session,
    },
  };
}

function renderControl(ingestResponse: NetworkIngestResponse) {
  const onStopped = vi.fn();
  const announce = vi.fn();
  render(
    <MantineProvider theme={theme} env="test">
      <StopReceivingControl ingestResponse={ingestResponse} onStopped={onStopped} announce={announce} />
    </MantineProvider>,
  );
  return { onStopped, announce };
}

describe('StopReceivingControl', () => {
  it('asks for confirmation and stops nothing when receiving is kept', () => {
    const fetch = vi.fn();
    vi.stubGlobal('fetch', fetch);
    const { onStopped } = renderControl(receiving());

    fireEvent.click(screen.getByRole('button', { name: 'Stop receiving…' }));
    const dialog = screen.getByRole('dialog', { name: 'Stop receiving?' });
    const text = dialog.textContent ?? '';
    expect(text).toContain('closes every sender connection, without sealing the case');
    expect(text).toContain('3 THOR sender connections are open, 2 of them without sending anything for a minute or longer.');
    expect(text).toContain('Receiving resumes only when THOR Lens restarts.');

    fireEvent.click(within(dialog).getByRole('button', { name: 'Keep receiving' }));
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(fetch).not.toHaveBeenCalled();
    expect(onStopped).not.toHaveBeenCalled();
  });

  it('stops receiving once confirmed', async () => {
    const fetch = vi.fn(async () => new Response(
      JSON.stringify(receiving({ transport: 'closed', receipt_stopped: true, active_connections: 0 })),
      { status: 200, headers: { 'Content-Type': 'application/json' } },
    ));
    vi.stubGlobal('fetch', fetch);
    const { onStopped, announce } = renderControl(receiving());

    fireEvent.click(screen.getByRole('button', { name: 'Stop receiving…' }));
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Stop receiving' }));

    await waitFor(() => expect(onStopped).toHaveBeenCalledTimes(1));
    expect(fetch).toHaveBeenCalledTimes(1);
    const [url, init] = fetch.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe('/api/ingest/stop');
    expect(init.method).toBe('POST');
    expect(new Headers(init.headers).get('X-THOR-Lens-Request')).toBe('1');
    expect(announce).toHaveBeenCalledWith('Receiving stopped. The received case can be sealed.');
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  });

  it('keeps the dialog open with the reason when stopping fails', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(
      JSON.stringify({ error: 'the network ingestion service is closed' }),
      { status: 409, statusText: 'Conflict', headers: { 'Content-Type': 'application/json' } },
    )));
    const { onStopped } = renderControl(receiving());

    fireEvent.click(screen.getByRole('button', { name: 'Stop receiving…' }));
    const dialog = screen.getByRole('dialog');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Stop receiving' }));

    await waitFor(() => expect(within(dialog).getAllByRole('alert').map((alert) => alert.textContent)).toContain(
      'Receiving could not be stopped: API error: 409 Conflict: the network ingestion service is closed',
    ));
    expect(onStopped).not.toHaveBeenCalled();
  });

  it('says that receiving stopped instead of offering to stop it again', () => {
    renderControl(receiving({ transport: 'closed', receipt_stopped: true, active_connections: 0 }));
    expect(screen.getByText('Receiving stopped')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Stop receiving…' })).toBeNull();
  });

  it('offers nothing for a sealed or failed session', () => {
    for (const lifecycle of ['published', 'finalizing', 'receive_failed'] as const) {
      renderControl(receiving({ lifecycle }));
      expect(screen.queryByRole('button', { name: 'Stop receiving…' })).toBeNull();
      cleanup();
    }
  });
});
