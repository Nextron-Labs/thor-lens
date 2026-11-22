// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { SystemScan, SystemSection } from '../api/types';
import { theme } from '../theme';
import { SystemView } from './SystemView';

const SYSTEMS: SystemScan[] = [
  { key: 'host-a|scan-a|', hostname: 'HOST-A', scan_id: 'scan-a', rows: 1865314, max_score: 92, process_count: 2, process_event_id: 'a-test' },
  { key: 'host-b|scan-b|', hostname: 'HOST-B', scan_id: 'scan-b', rows: 8718, max_score: 60, process_count: 0 },
];

const SECTIONS: SystemSection[] = [
  { id: 'services', label: 'Services', group: 'Persistence', count: 1923 },
  { id: 'connections', label: 'Network connections', group: 'Network' },
  { id: 'users', label: 'Users', group: 'Accounts', count: 6 },
];

let systems: SystemScan[];
let requests: string[];
let onSectionChange: ReturnType<typeof vi.fn<(section: string) => void>>;
let onSystemChange: ReturnType<typeof vi.fn<(key: string) => void>>;

function view(section: string, systemKey: string | null = null, visit = 0) {
  return (
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <SystemView
        section={section}
        onSectionChange={onSectionChange}
        systemKey={systemKey}
        onSystemChange={onSystemChange}
        focusEventId={null}
        visit={visit}
        onSelectProcess={() => {}}
        onSelectEvent={() => {}}
      />
    </MantineProvider>
  );
}

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
}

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
  window.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
  Element.prototype.scrollIntoView = () => {};
});

beforeEach(() => {
  systems = SYSTEMS;
  requests = [];
  onSectionChange = vi.fn<(section: string) => void>();
  onSystemChange = vi.fn<(key: string) => void>();
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), window.location.origin);
    requests.push(`${url.pathname}${url.search}`);
    if (url.pathname === '/api/systems') return json({ systems, truncated: false });
    if (url.pathname === '/api/system-sections') {
      // Host B's log has users only.
      const key = url.searchParams.get('system');
      return json({ system: key, sections: key === 'host-a|scan-a|' ? SECTIONS : [SECTIONS[2]] });
    }
    if (url.pathname === '/api/system-list') {
      return json({
        system: url.searchParams.get('system'),
        list: url.searchParams.get('list'),
        label: 'Users',
        columns: [{ id: 'user', label: 'User', kind: 'text' }],
        rows: [{ event_id: 'u1', score: 0, object_type: 'Windows user', cells: ['Administrator'] }],
        total: 1,
        truncated: false,
      });
    }
    if (url.pathname === '/api/system-tree') {
      return json({ kind: url.searchParams.get('kind'), system: url.searchParams.get('system'), path: '', nodes: [], total: 0, truncated: false });
    }
    if (url.pathname.endsWith('/process-tree')) {
      return json({
        event_id: 'a-test',
        pivot_node_id: 1,
        scan_key: 'host-a|scan-a|',
        process_count: 1,
        truncated: false,
        nodes: [
          { id: 1, depth: 0, relation: 'pivot', source: 'object', score: 0, child_count: 0, pid: 4, name: 'test.exe', event_id: 'a-test', owner: 'HOST-A\\wpadmin' },
          { id: 2, depth: 0, relation: 'other', source: 'object', score: 0, child_count: 0, pid: 8, name: 'lsass.exe', event_id: 'a-lsass', owner: 'NT AUTHORITY\\SYSTEM' },
        ],
      });
    }
    throw new Error(`unexpected request ${url.pathname}`);
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

// The sections of the navigation, each group with its items.
function navigation(): string[] {
  const nav = screen.getByRole('navigation', { name: 'Sections of the system' });
  return within(nav).getAllByRole('group').map((group) => (
    `${group.getAttribute('aria-label')}: ${within(group).getAllByRole('button').map((button) => button.textContent).join(', ')}`
  ));
}

describe('SystemView', () => {
  it('shows the process tree of the system with the highest score, and its sections', async () => {
    render(view('processes'));
    await screen.findByRole('button', { name: 'test.exe' });

    expect(requests.slice(0, 2)).toEqual(['/api/systems', '/api/event/a-test/process-tree']);
    expect((screen.getByRole('textbox', { name: 'System' }) as HTMLInputElement).value).toBe('HOST-A · 1,865,314 rows');
    // The trees, then the lists the system has objects for, by group and
    // with the number of objects.
    await waitFor(() => expect(navigation()).toEqual([
      'Trees: Processes2, File system, Registry',
      'Persistence: Services1,923',
      'Network: Network connections',
      'Accounts: Users6',
    ]));
    expect(screen.getByRole('button', { name: /^Processes/ }).getAttribute('aria-current')).toBe('page');
  });

  it('shows the file system and the registry of the chosen system', async () => {
    const { rerender } = render(view('files', 'host-b|scan-b|'));
    await screen.findByRole('region', { name: 'File system' });
    expect(requests).toContain('/api/system-tree?kind=files&system=host-b%7Cscan-b%7C');
    expect(await screen.findByText('The log of this system names no file paths.')).toBeTruthy();

    rerender(view('registry', 'host-b|scan-b|'));
    await screen.findByRole('region', { name: 'Registry' });
    await waitFor(() => expect(requests).toContain('/api/system-tree?kind=registry&system=host-b%7Cscan-b%7C'));

    // A system whose log has no processes says so.
    rerender(view('processes', 'host-b|scan-b|'));
    expect(await screen.findByText('The log of this system has no process objects.')).toBeTruthy();
  });

  it('keeps the minimum score from one section to the next', async () => {
    const { rerender } = render(view('files'));
    await screen.findByRole('region', { name: 'File system' });
    fireEvent.click(screen.getByRole('button', { name: 'Minimum score: none' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Minimum score 60+: Warning and above' }));
    await waitFor(() => expect(requests).toContain('/api/system-tree?kind=files&system=host-a%7Cscan-a%7C&min_score=60'));

    // The registry is asked for with it, and the lists and the process tree
    // start with it.
    rerender(view('registry'));
    await waitFor(() => expect(requests).toContain('/api/system-tree?kind=registry&system=host-a%7Cscan-a%7C&min_score=60'));
    rerender(view('users'));
    await screen.findByRole('region', { name: 'Users' });
    expect(await screen.findByText('No row matches.')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Minimum score: 60+ (Warning)' })).toBeTruthy();
    rerender(view('processes'));
    await screen.findByRole('region', { name: 'Processes' });
    expect(await screen.findByRole('button', { name: 'Minimum score: 60+ (Warning)' })).toBeTruthy();
  });

  it('shows a list of the system', async () => {
    render(view('users', 'host-b|scan-b|'));
    await screen.findByRole('region', { name: 'Users' });
    expect(await screen.findByRole('button', { name: 'Administrator' })).toBeTruthy();
    expect(requests).toContain('/api/system-list?system=host-b%7Cscan-b%7C&list=users');
    await waitFor(() => expect(navigation()).toEqual(['Trees: Processes, File system, Registry', 'Accounts: Users6']));
    expect(screen.getByRole('button', { name: /^Users/ }).getAttribute('aria-current')).toBe('page');
  });

  it('asks for another section and another system', async () => {
    render(view('processes'));
    await screen.findByRole('button', { name: 'test.exe' });

    fireEvent.click(screen.getByRole('button', { name: 'File system' }));
    expect(onSectionChange).toHaveBeenCalledWith('files');
    fireEvent.click(await screen.findByRole('button', { name: /^Services/ }));
    expect(onSectionChange).toHaveBeenCalledWith('services');

    fireEvent.click(screen.getByRole('textbox', { name: 'System' }));
    fireEvent.click(await screen.findByRole('option', { name: 'HOST-B · 8,718 rows' }));
    expect(onSystemChange).toHaveBeenCalledWith('host-b|scan-b|');
  });

  it('narrows the system to an account chosen in a table and opens the section asked for', async () => {
    const { rerender } = render(view('processes'));
    await screen.findByRole('button', { name: 'lsass.exe' });
    await waitFor(() => expect(navigation()).toHaveLength(4));

    fireEvent.click(screen.getByRole('button', { name: 'HOST-A\\wpadmin' }));
    // The trees and the lists of this system that name accounts.
    expect((await screen.findAllByRole('menuitem')).map((item) => item.textContent)).toEqual([
      'Processes of this account',
      'Files and folders it owns',
      'Its network connections',
      'Services that run as it',
      'The account in Users',
    ]);
    fireEvent.click(screen.getByRole('menuitem', { name: 'Files and folders it owns' }));
    expect(onSectionChange).toHaveBeenCalledWith('files');

    // The process tree keeps the account's processes, and the bar names it.
    expect(screen.getByText('Account: HOST-A\\wpadmin')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'lsass.exe' })).toBeNull();
    // The file tree asks for the account's files.
    rerender(view('files'));
    await waitFor(() => expect(requests.some((path) => path.includes('owner=HOST-A%5Cwpadmin'))).toBe(true));

    // Every account again.
    rerender(view('processes'));
    fireEvent.click(screen.getByRole('button', { name: 'Show every account again, not only HOST-A\\wpadmin' }));
    expect(await screen.findByRole('button', { name: 'lsass.exe' })).toBeTruthy();
    expect(screen.queryByText(/^Account:/)).toBeNull();
  });

  it('names the system of a case that has one, and lists the systems again on a later visit', async () => {
    systems = [SYSTEMS[0]];
    const { rerender } = render(view('processes'));
    await screen.findByRole('button', { name: 'test.exe' });
    expect(screen.queryByRole('textbox', { name: 'System' })).toBeNull();
    expect(screen.getByText('HOST-A')).toBeTruthy();

    // A receiver added the scan of another host meanwhile.
    systems = SYSTEMS;
    rerender(view('processes', null, 1));
    await screen.findByRole('textbox', { name: 'System' });
    expect(requests.filter((path) => path === '/api/systems')).toHaveLength(2);
    expect(requests.filter((path) => path.startsWith('/api/system-sections'))).toHaveLength(2);
  });

  it('says that a case has no events', async () => {
    systems = [];
    render(view('files'));
    expect(await screen.findByText('This case has no events yet.')).toBeTruthy();
  });
});
