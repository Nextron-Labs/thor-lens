// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { IngestScanSummary, ReceivedLogsResponse } from '../api/types';
import { theme } from '../theme';
import { ReceiverLiveView, type ReceiverLiveViewProps } from './ReceiverLiveView';

const NOW = Date.parse('2026-08-24T12:00:00.000Z');
const ago = (seconds: number) => new Date(NOW - seconds * 1000).toISOString();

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
  vi.useFakeTimers();
  vi.setSystemTime(NOW);
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

const scans: IngestScanSummary[] = [
  {
    scan_ref: 'ref-a', hostname: 'WS-A', scan_id: 'S-a', records: 1200, connected: true,
    first_received_at: ago(600), startup_observed_at: ago(605), last_received_at: ago(3),
    last_module: 'WER', active_modules: ['Autoruns', 'ProcessCheck', 'Filescan', 'Users'],
    finished_modules: ['Autoruns', 'ProcessCheck'], running_modules: ['Filescan'], os_family: 'windows',
    os_name: 'Windows 11 Pro', thor_version: '11.0.0', first_peer: '192.0.2.10',
    assessments: { alerts: 2, warnings: 5, notices: 40, infos: 900 },
  },
  {
    scan_ref: 'ref-b', hostname: 'srv-b', scan_id: 'S-b', records: 800, finish_observed: true,
    first_received_at: ago(500), startup_observed_at: ago(500), last_received_at: ago(200),
    finish_end_time: ago(200), active_modules: ['Autoruns', 'Filescan'], finished_modules: ['Autoruns', 'Filescan'],
    os_family: 'linux',
    os_name: 'Ubuntu 24.04',
  },
  {
    scan_ref: 'ref-c', hostname: 'mac-c', scan_id: 'S-c', records: 30, connected: true,
    first_received_at: ago(4000), last_received_at: ago(1200), last_module: 'ProcessCheck', os_family: 'macos',
  },
  { scan_ref: 'ref-d', hostname: 'old-d', scan_id: 'S-d', records: 7, first_received_at: ago(3000), last_received_at: ago(2900) },
  {
    scan_ref: 'ref-e', hostname: 'bad-e', scan_id: 'S-e', records: 9, first_received_at: ago(2000),
    last_received_at: ago(1900), last_error_message: 'out of memory',
  },
];

const logs: ReceivedLogsResponse = {
  case_name: 'case-a',
  location: '.incoming/case-a/sources',
  records: 1200,
  bytes: 4096,
  logs: [{ file_name: 'WS-A_S-a.jsonl', hostname: 'WS-A', scan_id: 'S-a', scan_ref: 'ref-a', records: 1200, bytes: 4096 }],
};

function props(overrides: Partial<ReceiverLiveViewProps> = {}): ReceiverLiveViewProps {
  return {
    caseName: 'case-a',
    scans,
    sources: [{ hostname: 'WS-A', scan_id: 'S-a', records: 1200, bytes: 3 * 1024 * 1024 }],
    logs,
    receiver: { status: { label: 'Receiving', color: 'blue' }, address: 'tcp://192.0.2.1:9443', records: 2046, bytes: 5 * 1024 * 1024 },
    mcp: { status: { label: 'Ready', color: 'green' }, activeRequests: 2, agentRuns: 1 },
    readAt: new Date(NOW),
    ...overrides,
  };
}

function renderView(overrides: Partial<ReceiverLiveViewProps> = {}) {
  const view = render(
    <MantineProvider theme={theme} env="test">
      <ReceiverLiveView {...props(overrides)} />
    </MantineProvider>,
  );
  const rerender = (next: Partial<ReceiverLiveViewProps>) => view.rerender(
    <MantineProvider theme={theme} env="test">
      <ReceiverLiveView {...props(next)} />
    </MantineProvider>,
  );
  return { ...view, rerender };
}

const hostButtons = () => [...document.querySelectorAll<HTMLButtonElement>('.lens-live-node')];
const hostButton = (name: string) => hostButtons().find((button) => button.getAttribute('aria-label')?.startsWith(`${name} `))!;

describe('ReceiverLiveView', () => {
  it('draws the service and each host with the state of its link', () => {
    renderView();

    const canvas = screen.getByRole('group', { name: '5 hosts around the THOR Lens service' });
    expect(hostButtons().map((button) => [
      button.getAttribute('aria-label'),
      button.getAttribute('data-state'),
      button.getAttribute('data-density'),
    ])).toEqual([
      // In the order in which each host first sent a record.
      ['mac-c · macOS · Quiet for 20m, ProcessCheck · 30 records', 'quiet', 'card'],
      ['old-d · No data for 48m · 7 records', 'silent', 'card'],
      ['bad-e · Error, no data for 31m · 9 records', 'error', 'card'],
      ['WS-A · Windows 11 Pro · Sending, Filescan · 1,200 records · 3.0 MiB', 'sending', 'card'],
      ['srv-b · Ubuntu 24.04 · Complete, ran 5m 00s · 800 records', 'complete', 'card'],
    ]);
    // One link for each host, in the state of its host.
    expect([...canvas.querySelectorAll('.lens-live-link')].map((link) => link.getAttribute('data-state')))
      .toEqual(['quiet', 'silent', 'error', 'sending', 'complete']);

    const hub = canvas.querySelector('.lens-live-hub') as HTMLElement;
    expect({
      figures: hub.querySelector('.lens-live-hub-figures')?.textContent,
      states: [...hub.querySelectorAll('.lens-live-hub-states')[0].children].map((item) => item.textContent),
      address: hub.querySelector('.lens-live-hub-address')?.textContent,
      service: within(hub).getByText('Receiving').textContent,
      mcp: hub.querySelectorAll('.lens-live-hub-states')[1].textContent,
    }).toEqual({
      figures: '2,046records · 5.0 MiB',
      states: ['1 sending', '1 connected, quiet', '1 error', '1 no data', '1 complete'],
      address: 'tcp://192.0.2.1:9443',
      service: 'Receiving',
      mcp: 'MCP ready · 2 active1 AI worker',
    });
  });

  it('shows on a card the findings of a scan and how many of its modules are done', () => {
    renderView();
    const card = hostButton('WS-A');
    expect({
      findings: [...card.querySelectorAll('.lens-live-findings > span')].map((item) => [item.getAttribute('data-level'), item.textContent]),
      // One segment for each module THOR said it runs.
      modules: [...card.querySelectorAll('.lens-live-modules > span')].map((segment) => segment.getAttribute('data-module')),
      count: card.querySelector('.lens-live-foot .lens-live-count')?.textContent,
      note: card.querySelector('.lens-live-foot')?.getAttribute('title'),
    }).toEqual({
      findings: [['alert', '2'], ['warning', '5'], ['notice', '40']],
      modules: ['finished', 'finished', 'running', 'pending'],
      count: '2/4',
      note: '2 of 4 modules finished; Filescan runs now. THOR runs its modules one after another; the count says how many are done, not how long the others take.',
    });
  });

  it('runs dots along a link only while its records arrive', () => {
    const view = renderView();
    // One reading gives no rate.
    expect(document.querySelectorAll('.lens-live-canvas .lens-live-flow')).toHaveLength(0);

    vi.setSystemTime(NOW + 5_000);
    const grown = scans.map((scan) => (
      scan.scan_ref === 'ref-a' ? { ...scan, records: 1300, last_received_at: new Date(NOW + 4_000).toISOString() } : scan
    ));
    view.rerender({ scans: grown, readAt: new Date(NOW + 5_000) });

    // 100 records in five seconds on WS-A; nothing new on the others.
    expect([...document.querySelectorAll('.lens-live-canvas .lens-live-flow')].map((flow) => flow.getAttribute('data-speed'))).toEqual(['medium']);
    expect(hostButton('WS-A').getAttribute('aria-label')).toContain('20/s');
    expect(document.querySelector('.lens-live-hub-rate')?.textContent).toBe('20/s');
  });

  it('shows the details of a selected host, with its modules and its log', () => {
    const onShowScans = vi.fn();
    renderView({ onShowScans });
    fireEvent.click(hostButton('WS-A'));

    const details = screen.getByRole('complementary', { name: 'WS-A' });
    const facts = Object.fromEntries(
      [...details.querySelectorAll('.lens-live-facts dt')].map((term) => [term.textContent, term.nextElementSibling?.textContent]),
    );
    expect(facts).toMatchObject({
      State: 'Sending · Filescan',
      System: 'Windows 11 Pro',
      THOR: '11.0.0',
      Sender: '192.0.2.10',
      'Scan ID': 'S-a',
      Records: '1,200',
      'Log size': '3.0 MiB',
      Findings: '2 alerts · 5 warnings · 40 notices',
    });
    expect({
      pressed: hostButton('WS-A').getAttribute('aria-pressed'),
      heading: within(details).getByText('Modules · 2 of 4').tagName,
      modules: [...within(details).getByRole('list').children].map((item) => [item.textContent, item.getAttribute('data-module')]),
      download: within(details).getByRole('link', { name: 'Download log' }).getAttribute('href'),
    }).toEqual({
      pressed: 'true',
      heading: 'H4',
      modules: [['Autoruns', 'finished'], ['ProcessCheck', 'finished'], ['Filescan', 'running'], ['Users', 'pending']],
      download: '/api/cases/case-a/received-logs/files/WS-A_S-a.jsonl',
    });

    fireEvent.click(within(details).getByRole('button', { name: 'Received scans' }));
    expect(onShowScans).toHaveBeenCalledTimes(1);

    // Escape closes the details; so does selecting the host again.
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByRole('complementary')).toBeNull();
    fireEvent.click(hostButton('srv-b'));
    expect(screen.getByRole('complementary', { name: 'srv-b' })).toBeTruthy();
    fireEvent.click(hostButton('srv-b'));
    expect(screen.queryByRole('complementary')).toBeNull();
  });

  it('shows names only on request and remembers it', () => {
    const view = renderView();
    fireEvent.click(screen.getByRole('radio', { name: 'Names only' }));
    expect(hostButtons().map((button) => [button.getAttribute('data-density'), button.textContent])).toEqual([
      ['chip', 'mac-c'], ['chip', 'old-d'], ['chip', 'bad-e'], ['chip', 'WS-A'], ['chip', 'srv-b'],
    ]);
    // A chip names its host's state on hover.
    expect(hostButton('old-d').getAttribute('title')).toBe('old-d · No data for 48m · 7 records');

    view.unmount();
    renderView();
    expect(hostButtons()[0].getAttribute('data-density')).toBe('chip');
  });

  it('shows one host for several scans of it', () => {
    renderView({
      scans: [
        ...scans,
        { scan_ref: 'ref-a0', hostname: 'ws-a', scan_id: 'S-a0', records: 50, finish_observed: true, first_received_at: ago(9000), last_received_at: ago(8000) },
      ],
    });
    expect(hostButtons()).toHaveLength(5);
    const card = hostButton('WS-A');
    expect(card.getAttribute('aria-label')).toContain('2 scans');
    fireEvent.click(card);
    const details = screen.getByRole('complementary', { name: 'WS-A' });
    expect(within(details).getByText('Other scans of this host').tagName).toBe('H4');
    expect(within(details).getByText('Complete · 50 records')).toBeTruthy();
  });

  it('leads to the sender instructions while no host has sent a scan', () => {
    const onShowSenders = vi.fn();
    renderView({ scans: [], sources: [], logs: null, onShowSenders });
    expect(screen.getByRole('group', { name: '0 hosts around the THOR Lens service' })).toBeTruthy();
    expect(screen.getByText('No host has sent a scan yet. A host appears here with its first record.')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'THOR sender command' }));
    expect(onShowSenders).toHaveBeenCalledTimes(1);
  });

  it('draws the hosts that send first when the canvas cannot hold all', () => {
    const many: IngestScanSummary[] = Array.from({ length: 2000 }, (_, index) => ({
      scan_ref: `ref-${index}`,
      hostname: `host-${String(index).padStart(4, '0')}`,
      scan_id: `S-${index}`,
      records: 1,
      finish_observed: index !== 1999,
      first_received_at: ago(5000 - index),
      last_received_at: index === 1999 ? ago(2) : ago(4000),
    }));
    renderView({ scans: many, sources: [], logs: null });

    const drawn = hostButtons();
    expect(drawn.length).toBeGreaterThan(200);
    expect(drawn.length).toBeLessThan(2000);
    expect(drawn.every((button) => button.getAttribute('data-density') === 'dot')).toBe(true);
    // The only host that sends was the last to appear, and it is drawn.
    expect(drawn.some((button) => button.getAttribute('data-state') === 'sending')).toBe(true);
    expect(screen.getByRole('status').textContent).toBe(
      `${(2000 - drawn.length).toLocaleString('en-US')} more hosts are not drawn: this window has room for ${drawn.length}. `
      + 'The hosts that send are drawn first; Received scans lists all.',
    );
  });
});
