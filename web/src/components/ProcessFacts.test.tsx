// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { EventDetail, ProcessDetail } from '../api/types';
import { theme } from '../theme';
import { connectionLabel } from '../utils/processTree';
import { ProcessFactsSection } from './ProcessFacts';

function detail(overrides: Partial<ProcessDetail> = {}): ProcessDetail {
  return {
    event_id: 'event-httpd',
    pid: 5008,
    name: 'httpd.exe',
    image: 'C:\\xampp\\apache\\bin\\httpd.exe',
    session: 'Console',
    signed: false,
    description: 'Apache HTTP Server',
    company: 'Apache Software Foundation',
    connections: [
      { status: 'LISTEN', ip: '0.0.0.0', port: 80, protocol: 'TCP' },
      { status: 'LISTEN', ip: '::', port: 443, protocol: 'TCP' },
      { status: 'ESTABLISHED', ip: '10.0.0.5', port: 80, remote_ip: '203.0.113.7', remote_port: 51000, protocol: 'TCP' },
    ],
    connection_count: 3,
    handles: [{ name: '\\BaseNamedObjects\\ap_mutex', type: 'Mutant', handle: '412' }],
    handle_count: 1,
    thread_count: 4,
    memory_scanned: true,
    memory_findings: [{ kind: 'implanted', count: 2 }, { kind: 'iat_hooked', count: 1 }, { kind: 'errors', count: 4 }],
    sections: [{ address: 0x405000, size: 4096, permissions: 'rwx', has_data: true }],
    section_count: 1,
    related: [
      { object_type: 'file', objects: 1, rows: 3, max_score: 84, event_id: 'event-file', title: 'httpd.exe' },
      { object_type: 'Windows service', objects: 2, rows: 2, max_score: 0, event_id: 'event-service' },
    ],
    ...overrides,
  };
}

let answer: () => Response;

function renderSection(
  onSelectEvent: (event: EventDetail) => void = () => {},
  onShowInTimeline?: (path: string) => void,
  onShowInFileTree?: () => void,
) {
  return render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <ProcessFactsSection
        eventId="event-httpd"
        onSelectEvent={onSelectEvent}
        onShowInTimeline={onShowInTimeline}
        onShowInFileTree={onShowInFileTree}
      />
    </MantineProvider>,
  );
}

const items = (name: string) => within(screen.getByRole('list', { name })).getAllByRole('listitem')
  .map((item) => Array.from(item.querySelectorAll('span')).map((part) => part.textContent).join(' | '));

beforeAll(() => {
  window.matchMedia = (query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  });
});

beforeEach(() => {
  answer = () => new Response(JSON.stringify(detail()), { headers: { 'Content-Type': 'application/json' } });
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), window.location.origin);
    if (url.pathname === '/api/event/event-httpd/process') return answer();
    const event = /^\/api\/event\/([^/]+)$/.exec(url.pathname);
    if (event) {
      return new Response(JSON.stringify({ event_id: event[1], title: event[1] }), {
        headers: { 'Content-Type': 'application/json' },
      });
    }
    throw new Error(`unexpected request ${url.pathname}`);
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe('connectionLabel', () => {
  it('writes the local end and the peer of a connection', () => {
    expect(connectionLabel({ ip: '0.0.0.0', port: 80 })).toBe('0.0.0.0:80');
    expect(connectionLabel({ ip: '::', port: 443 })).toBe('[::]:443');
    expect(connectionLabel({ port: 8080 })).toBe(':8080');
    expect(connectionLabel({ ip: '10.0.0.5', port: 80, remote_ip: '203.0.113.7', remote_port: 51000 }))
      .toBe('10.0.0.5:80 → 203.0.113.7:51000');
  });
});

describe('ProcessFactsSection', () => {
  it('shows the sockets, handles and memory findings of a process', async () => {
    renderSection();
    const section = await screen.findByRole('region', { name: 'Process details' });
    await within(section).findByText('Session');

    const fact = (label: string) => within(section)
      .getByText(label, { selector: '.process-facts-label' }).nextElementSibling?.textContent;
    expect(fact('Session')).toBe('Console');
    expect(fact('Signature')).toBe('No embedded signature');
    expect(fact('Product')).toBe('Apache HTTP Server · Apache Software Foundation');
    expect(fact('Threads')).toBe('4');
    expect(fact('Sockets')).toBe('3');
    expect(fact('Handles')).toBe('1');
    // What PE-Sieve could not look at is no finding.
    expect(fact('Memory')).toBe('2 implanted, 1 IAT hooked (4 errors)');

    expect(items('Sockets')).toEqual([
      'LISTEN | 0.0.0.0:80 | TCP',
      'LISTEN | [::]:443 | TCP',
      'ESTABLISHED | 10.0.0.5:80 → 203.0.113.7:51000 | TCP',
    ]);
    expect(items('Handles')).toEqual(['Mutant | \\BaseNamedObjects\\ap_mutex']);
    expect(items('Memory ranges')).toEqual(['rwx | 0x405000 | 4.0 KiB | no mapped file']);
  });

  it('says what THOR did not log instead of showing empty lists', async () => {
    answer = () => new Response(JSON.stringify(detail({
      signed: undefined, description: '', company: '', connections: [], connection_count: 0, handles: [],
      handle_count: 0, memory_scanned: false, memory_findings: [], sections: [], section_count: 0, related: [],
    })), { headers: { 'Content-Type': 'application/json' } });
    renderSection();
    const section = await screen.findByRole('region', { name: 'Process details' });
    await within(section).findByText('Session');

    const fact = (label: string) => within(section)
      .getByText(label, { selector: '.process-facts-label' }).nextElementSibling?.textContent;
    expect(fact('Sockets')).toBe('none logged');
    expect(fact('Handles')).toBe('none logged');
    expect(fact('Memory')).toBe('no PE-Sieve report');
    expect(within(section).queryByText('Signature')).toBeNull();
    expect(within(section).queryAllByRole('list')).toHaveLength(0);
  });

  it('opens what the scan holds for the image and shows it in the Timeline', async () => {
    const onSelectEvent = vi.fn();
    const onShowInTimeline = vi.fn();
    renderSection(onSelectEvent, onShowInTimeline);
    const related = await screen.findByRole('list', { name: 'Objects that name the image' });

    expect(within(related).getAllByRole('button').map((button) => button.textContent)).toEqual([
      'file843 timeline rows',
      'Windows service2 objects2 timeline rows',
    ]);
    fireEvent.click(within(related).getByRole('button', { name: 'Open file' }));
    await waitFor(() => expect(onSelectEvent).toHaveBeenCalledTimes(1));
    expect(onSelectEvent.mock.calls[0][0]).toMatchObject({ event_id: 'event-file' });

    fireEvent.click(screen.getByRole('button', { name: 'Show in Timeline' }));
    expect(onShowInTimeline).toHaveBeenCalledWith('C:\\xampp\\apache\\bin\\httpd.exe');
  });

  it('leads from the process to its image in the file tree', async () => {
    const onShowInFileTree = vi.fn();
    renderSection(() => {}, undefined, onShowInFileTree);
    fireEvent.click(await screen.findByRole('button', { name: 'Image in file tree' }));
    expect(onShowInFileTree).toHaveBeenCalledTimes(1);
  });

  it('has no link to the file tree for a process without an image', async () => {
    answer = () => new Response(JSON.stringify(detail({ image: '' })), { headers: { 'Content-Type': 'application/json' } });
    renderSection(() => {}, undefined, () => {});
    await screen.findByText('Session');
    expect(screen.queryByRole('button', { name: 'Image in file tree' })).toBeNull();
  });

  it('says why the details could not be loaded', async () => {
    answer = () => new Response(JSON.stringify({ error: 'Failed to load the process details' }), { status: 500 });
    renderSection();
    expect((await screen.findByRole('alert')).textContent).toContain('Failed to load the process details');
  });
});
