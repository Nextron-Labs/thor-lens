// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { SystemScan, SystemTreeTab } from '../api/types';
import { theme } from '../theme';
import { SystemView } from './SystemView';

const SYSTEMS: SystemScan[] = [
  { key: 'host-a|scan-a|', hostname: 'HOST-A', scan_id: 'scan-a', rows: 1865314, max_score: 92, process_count: 2, process_event_id: 'a-test' },
  { key: 'host-b|scan-b|', hostname: 'HOST-B', scan_id: 'scan-b', rows: 8718, max_score: 60, process_count: 0 },
];

let systems: SystemScan[];
let requests: string[];
let onTreeChange: ReturnType<typeof vi.fn<(tree: SystemTreeTab) => void>>;
let onSystemChange: ReturnType<typeof vi.fn<(key: string) => void>>;

function view(tree: SystemTreeTab, systemKey: string | null = null, visit = 0) {
  return (
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <SystemView
        tree={tree}
        onTreeChange={onTreeChange}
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
  onTreeChange = vi.fn<(tree: SystemTreeTab) => void>();
  onSystemChange = vi.fn<(key: string) => void>();
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), window.location.origin);
    requests.push(`${url.pathname}${url.search}`);
    if (url.pathname === '/api/systems') return json({ systems, truncated: false });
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
        nodes: [{ id: 1, depth: 0, relation: 'pivot', source: 'object', score: 0, child_count: 0, pid: 4, name: 'test.exe', event_id: 'a-test' }],
      });
    }
    throw new Error(`unexpected request ${url.pathname}`);
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe('SystemView', () => {
  it('shows the process tree of the system with the highest score', async () => {
    render(view('processes'));
    await screen.findByRole('button', { name: 'test.exe' });

    expect(requests).toEqual(['/api/systems', '/api/event/a-test/process-tree']);
    expect((screen.getByRole('textbox', { name: 'System' }) as HTMLInputElement).value).toBe('HOST-A · 1,865,314 rows');
    expect((screen.getByRole('radio', { name: 'Processes' }) as HTMLInputElement).checked).toBe(true);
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

  it('asks for another tree and another system', async () => {
    render(view('processes'));
    await screen.findByRole('button', { name: 'test.exe' });

    fireEvent.click(screen.getByRole('radio', { name: 'File system' }));
    expect(onTreeChange).toHaveBeenCalledWith('files');

    fireEvent.click(screen.getByRole('textbox', { name: 'System' }));
    fireEvent.click(await screen.findByRole('option', { name: 'HOST-B · 8,718 rows' }));
    expect(onSystemChange).toHaveBeenCalledWith('host-b|scan-b|');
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
  });

  it('says that a case has no events', async () => {
    systems = [];
    render(view('files'));
    expect(await screen.findByText('This case has no events yet.')).toBeTruthy();
  });
});
