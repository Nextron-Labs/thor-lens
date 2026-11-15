// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import type { IngestScanSummary, NetworkIngestSnapshot } from '../api/types';
import { theme } from '../theme';
import { ReceivedScansTable } from './ReceivedScansTable';
import { ReceiverHealthAcknowledgement } from './ReceiverHealthAcknowledgement';

const acknowledge = vi.hoisted(() => vi.fn());
vi.mock('../api/client', () => ({ acknowledgeNetworkIngestHealth: acknowledge }));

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
  window.ResizeObserver ??= class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
});

afterEach(() => {
  cleanup();
  acknowledge.mockReset();
});

function renderAcknowledgement(snapshot: NetworkIngestSnapshot, onAcknowledged = vi.fn()) {
  render(
    <MantineProvider theme={theme}>
      <ReceiverHealthAcknowledgement snapshot={snapshot} onAcknowledged={onAcknowledged} />
    </MantineProvider>,
  );
  return onAcknowledged;
}

describe('ReceiverHealthAcknowledgement', () => {
  it('names the session causes and acknowledges the ones shown', async () => {
    acknowledge.mockResolvedValue({ enabled: true });
    const onAcknowledged = renderAcknowledgement({
      lifecycle: 'open',
      health: 'degraded',
      health_causes: { refused_records: 2, unidentified_records: 1 },
    });
    const notice = screen.getByRole('status');
    expect(notice.textContent).toContain('Receiver health needs review');
    expect(notice.textContent).toContain('2 records refused by a scan limit');
    expect(notice.textContent).toContain('1 record that names no host or scan');
    fireEvent.click(screen.getByRole('button', { name: 'Acknowledge' }));
    await waitFor(() => expect(onAcknowledged).toHaveBeenCalledOnce());
    expect(acknowledge).toHaveBeenCalledWith({ refused_records: 2, unidentified_records: 1 });
  });

  it('shows why an acknowledgement failed', async () => {
    acknowledge.mockRejectedValue(new Error('API error: 409 Conflict: the receiver health changed'));
    const onAcknowledged = renderAcknowledgement({ lifecycle: 'open', health: 'degraded' });
    expect(screen.getByRole('status').textContent).toContain('without its causes');
    fireEvent.click(screen.getByRole('button', { name: 'Acknowledge' }));
    expect(await screen.findByRole('alert')).toBeTruthy();
    expect(onAcknowledged).not.toHaveBeenCalled();
    expect(acknowledge).toHaveBeenCalledWith({});
  });

  it('shows the last acknowledgement once the health is clean, and nothing before one', () => {
    renderAcknowledgement({ lifecycle: 'open', health: 'healthy' });
    expect(screen.queryByRole('status')).toBeNull();
    cleanup();
    renderAcknowledgement({
      lifecycle: 'open',
      health: 'healthy',
      health_acknowledgements: [{ acknowledged_at: '2026-11-15T10:00:00Z', by: 'analyst', client: 'web', health: 'degraded' }],
    });
    expect(screen.getByRole('status').textContent).toContain('acknowledged by analyst (web)');
    expect(screen.queryByRole('button')).toBeNull();
  });

  it('offers nothing once the case is sealed', () => {
    renderAcknowledgement({ lifecycle: 'published', health: 'degraded', health_causes: { refused_records: 1 } });
    expect(screen.queryByRole('button')).toBeNull();
  });
});

describe('ReceivedScansTable senders', () => {
  const scan = (fields: Partial<IngestScanSummary>): IngestScanSummary => ({
    scan_ref: `ref-${fields.scan_id}`,
    hostname: 'HOST-A',
    records: 5,
    finish_observed: true,
    first_received_at: '2026-11-15T10:00:00Z',
    ...fields,
  });

  it('shows the sender of each scan and flags several senders and rejected frames', () => {
    render(
      <MantineProvider theme={theme}>
        <ReceivedScansTable
          title="Received scans"
          description="Each received scan"
          scrollLabel="Received scans"
          order="stable"
          layout="card"
          minWidth={400}
          scans={[
            scan({ scan_id: 'one', first_peer: '192.0.2.10', last_peer: '192.0.2.10' }),
            scan({ scan_id: 'two', first_peer: '192.0.2.20', last_peer: '198.51.100.7', several_peers: true, rejected_frames: 2 }),
            scan({ scan_id: 'file' }),
          ]}
          columns={[{ kind: 'hostAndScanId' }]}
          onRequestRemoval={() => {}}
        />
      </MantineProvider>,
    );
    const text = document.body.textContent ?? '';
    expect(text).toContain('from 192.0.2.10');
    expect(text).toContain('from 192.0.2.20 and others');
    expect(screen.getByLabelText(/first 192\.0\.2\.20, last 198\.51\.100\.7/)).toBeTruthy();
    expect(text).toContain('2 rejected frames on its connection');
  });
});
