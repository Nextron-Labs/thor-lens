// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import type { ScanInitResponse } from '../api/types';
import { theme } from '../theme';
import { ScanInitDetails } from './ScanInitDetails';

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
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const init: ScanInitResponse = {
  file_name: 'WS-A_S-a.jsonl',
  hostname: 'WS-A',
  scan_id: 'S-a',
  system: {
    hostname: 'WS-A',
    platform: { type: 'Windows platform information', name: 'Windows 11 Pro', arch: 'amd64' },
    cpu_count: 8,
    memory: 16 * 1024 ** 3,
    interfaces: [
      { name: 'Ethernet0', ip_address: '10.20.3.7', mac_address: '00:50:56:aa:bb:cc' },
      { name: 'Loopback', ip_address: '', ipv6_address: 'fe80::1' },
    ],
    mount_points: [{ fs_type: 'NTFS', source: 'Volume{1}', target: 'C:\\', class: 'local' }],
  },
  scan: {
    versions: { thor: '11.0.0' },
    user: 'jdoe',
    elevated: false,
    arguments: ['--portal-api-key', '(not shown)', '--soft'],
    outputs: [{ kind: 'Syslog', output: 'tcp://192.0.2.1:9443' }],
    active_modules: ['Autoruns', 'Filescan'],
    active_features: ['Amcache'],
  },
  disabled_components: { reason: 'Component unavailable for this platform', modules: ['Rootkit'], features: ['ETL'] },
  messages: [
    { level: 'Info', module: 'Startup', message: 'Thor Version: 11.0.0' },
    { level: 'Warning', module: 'Startup', message: 'THOR was started without administrative privileges.' },
    { level: 'Info', module: 'Init', message: 'Loaded IOCs from custom IOC file', fields: { file: 'c2.txt', type: 'domain' } },
  ],
};

// Answers the request for the startup details with each of `answers` in turn.
function serve(...answers: Array<ScanInitResponse | Error>) {
  const requested: string[] = [];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    requested.push(new URL(String(input), window.location.href).pathname);
    const answer = answers[Math.min(requested.length, answers.length) - 1];
    if (answer instanceof Error) {
      return new Response(JSON.stringify({ error: answer.message }), { status: 500, headers: { 'Content-Type': 'application/json' } });
    }
    return new Response(JSON.stringify(answer), { status: 200, headers: { 'Content-Type': 'application/json' } });
  }));
  return requested;
}

function renderDetails() {
  return render(
    <MantineProvider theme={theme} env="test">
      <ScanInitDetails caseName="case a" fileName="WS-A_S-a.jsonl" />
    </MantineProvider>,
  );
}

// The heading of a section, by its whole text.
function heading(title: string): HTMLElement {
  const found = [...document.querySelectorAll<HTMLElement>('h4')].find((element) => element.textContent === title);
  if (!found) throw new Error(`no section "${title}"`);
  return found;
}

function facts(title: string): Record<string, string | null | undefined> {
  const section = heading(title).closest('section')!;
  return Object.fromEntries([...section.querySelectorAll('dt')].map((term) => [term.textContent, term.nextElementSibling?.textContent]));
}

describe('ScanInitDetails', () => {
  it('reads the start of the scan from its log and shows the system and how THOR was started', async () => {
    const requested = serve(init);
    renderDetails();
    expect(screen.getByRole('status').textContent).toContain('Reading the start of the scan');

    await screen.findByRole('heading', { name: 'System' });
    expect(requested).toEqual(['/api/cases/case%20a/received-logs/files/WS-A_S-a.jsonl/init']);
    expect(facts('System')).toEqual({
      Hostname: 'WS-A',
      'Operating system': 'Windows 11 Pro',
      Architecture: 'amd64',
      Processor: '8 logical CPUs',
      Memory: '16 GiB',
    });
    expect(facts('Scan')).toEqual({ 'THOR version': '11.0.0', 'Run as': 'jdoe', Elevated: 'No' });
    // A scan without elevated rights is marked.
    expect(screen.getByText('No').getAttribute('data-value')).toBe('No');
    expect(facts('Network addresses')).toEqual({ Ethernet0: '10.20.3.7 · MAC 00:50:56:aa:bb:cc' });
    expect(screen.getByText('1 interface without a routable address is not listed.')).toBeTruthy();
    expect(facts('Volumes')).toEqual({ 'C:\\': 'NTFS · Volume{1}' });
    expect({
      command: heading('Command line').nextElementSibling?.textContent,
      outputs: heading('Outputs').nextElementSibling?.textContent,
      modules: heading('Active modules · 2').nextElementSibling?.textContent,
      features: heading('Active features · 1').nextElementSibling?.textContent,
      disabled: heading('Disabled components · 2').closest('section')?.textContent,
    }).toEqual({
      command: '--portal-api-key (not shown) --soft',
      outputs: 'Syslog: tcp://192.0.2.1:9443',
      modules: 'Autoruns, Filescan',
      features: 'Amcache',
      disabled: 'Disabled components · 2Component unavailable for this platformModules: RootkitFeatures: ETL',
    });
  });

  it('leads with the startup warnings and keeps the other messages one click away', async () => {
    serve(init);
    renderDetails();
    await screen.findByRole('heading', { name: 'System' });
    const warnings = heading('Startup warnings · 1').closest('section')!;
    expect(within(warnings).getByRole('listitem').textContent).toBe('WarningStartupTHOR was started without administrative privileges.');

    const others = screen.getByRole('button', { name: 'Other startup messages · 2' });
    expect(others.getAttribute('aria-expanded')).toBe('false');
    fireEvent.click(others);
    const list = document.getElementById(others.getAttribute('aria-controls')!)!;
    expect([...list.querySelectorAll('li')].map((item) => item.textContent)).toEqual([
      'InfoStartupThor Version: 11.0.0',
      'InfoInitLoaded IOCs from custom IOC file · file c2.txt · type domain',
    ]);
  });

  it('shows the startup messages of a scan that sent no system and scan objects', async () => {
    // THOR 10 writes its start as messages.
    serve({ file_name: 'f', messages: [{ level: 'Info', module: 'Startup', message: 'Thor Version: 10.7.20' }], more_messages: true });
    renderDetails();
    const others = await screen.findByRole('button', { name: 'Other startup messages · 1+' });
    expect(others.getAttribute('aria-expanded')).toBe('true');
    expect(screen.queryByRole('heading', { name: 'System' })).toBeNull();
    expect(screen.getByText('Later startup messages are in the scan\u2019s log.')).toBeTruthy();
  });

  it('says when the log holds no startup records', async () => {
    serve({ file_name: 'f', messages: [] });
    renderDetails();
    expect(await screen.findByText(/holds no startup records/)).toBeTruthy();
  });

  it('offers to try again when the details cannot be loaded', async () => {
    const requested = serve(new Error('could not read the received THOR log'), init);
    renderDetails();
    const alert = await screen.findByRole('alert', undefined, { timeout: 5000 });
    expect(alert.textContent).toContain('could not read the received THOR log');
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }));
    await waitFor(() => expect(screen.getByRole('heading', { name: 'System' })).toBeTruthy());
    expect(requested.length).toBeGreaterThan(1);
  });
});
