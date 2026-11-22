// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { EventDetail, ProcessTreeNode, ProcessTreeResponse } from '../api/types';
import { theme } from '../theme';
import { ProcessesView } from './ProcessesView';

function node(id: number, overrides: Partial<ProcessTreeNode> = {}): ProcessTreeNode {
  return { id, depth: 0, relation: 'other', source: 'object', score: 0, child_count: 0, ...overrides };
}

// Host A: explorer.exe > httpd.exe (listens) > cmd.exe (not logged) > test.exe,
// and svchost.exe with a connection and a memory finding.
function hostATree(pivot = 'a-test'): ProcessTreeResponse {
  return {
    event_id: pivot,
    pivot_node_id: 4,
    scan_key: 'host-a|scan-a|',
    process_count: 4,
    truncated: false,
    nodes: [
      node(1, { pid: 10, name: 'explorer.exe', owner: 'HOST-A\\admin', session: 'Console', event_id: 'a-explorer', child_count: 1 }),
      node(2, {
        parent_id: 1, depth: 1, pid: 20, name: 'httpd.exe', event_id: 'a-httpd', child_count: 1,
        listen_ports: [80, 443], created: '2026-08-03T18:43:25Z', command: 'httpd.exe -d C:/xampp',
      }),
      node(3, { parent_id: 2, depth: 2, pid: 30, name: 'cmd.exe', source: 'parent_info', child_count: 1 }),
      node(4, { parent_id: 3, depth: 3, pid: 40, name: 'test.exe', event_id: 'a-test', score: 89, memory_findings: 13 }),
      node(5, { pid: 50, name: 'svchost.exe', event_id: 'a-svchost', remote_connections: 2, memory_findings: 1 }),
    ],
  };
}

function hostBTree(): ProcessTreeResponse {
  return {
    event_id: 'b-init',
    pivot_node_id: 1,
    scan_key: 'host-b|scan-b|',
    process_count: 1,
    truncated: false,
    nodes: [node(1, { pid: 1, name: 'init', event_id: 'b-init' })],
  };
}

// The chosen system: its scan key and the process event that opens its tree.
interface Chosen {
  key: string;
  event: string | null;
}
const HOST_A: Chosen = { key: 'host-a|scan-a|', event: 'a-test' };
const HOST_B: Chosen = { key: 'host-b|scan-b|', event: 'b-init' };

let requests: string[];
let onTreeScan: ReturnType<typeof vi.fn<(scanKey: string) => void>>;
let onUser: ReturnType<typeof vi.fn<(account: string, at: { x: number; y: number }) => void>>;

function view(
  focusEventId: string | null,
  onSelectProcess: (event: EventDetail) => void = () => {},
  system: Chosen = HOST_A,
  user: string | null = null,
) {
  return (
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <ProcessesView
        systemKey={system.key}
        scanEventId={system.event}
        focusEventId={focusEventId}
        user={user}
        onUser={onUser}
        onSelectProcess={onSelectProcess}
        onTreeScan={onTreeScan}
      />
    </MantineProvider>
  );
}

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
}

// The processes of the table in order, each with its cells.
function tableRows(): string[][] {
  return within(screen.getByRole('table')).getAllByRole('row').slice(1)
    .map((row) => within(row).getAllByRole('cell').map((cell) => cell.textContent ?? ''));
}
const processNames = () => tableRows().map((cells) => cells[0]);

beforeAll(() => {
  // jsdom has no layout: Mantine needs these to mount.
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
  requests = [];
  onTreeScan = vi.fn<(scanKey: string) => void>();
  onUser = vi.fn<(account: string, at: { x: number; y: number }) => void>();
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), window.location.origin);
    requests.push(url.pathname);
    const tree = /^\/api\/event\/([^/]+)\/process-tree$/.exec(url.pathname);
    if (tree) {
      if (tree[1].startsWith('a-')) return json(hostATree(tree[1]));
      if (tree[1].startsWith('b-')) return json(hostBTree());
      return json({ error: 'The event is not a process, so it has no process tree' }, 400);
    }
    const event = /^\/api\/event\/([^/]+)$/.exec(url.pathname);
    if (event) return json({ event_id: event[1], title: event[1], object_type: 'process' });
    throw new Error(`unexpected request ${url.pathname}`);
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe('ProcessesView', () => {
  it('shows the processes of the chosen system as a tree', async () => {
    render(view(null));
    await screen.findByRole('table');

    expect(requests).toEqual(['/api/event/a-test/process-tree']);
    expect(tableRows()).toEqual([
      ['explorer.exe', '10', 'HOST-A\\admin', 'Console', '', '', '', ''],
      ['httpd.exe', '20', '', '', '2026-08-03 18:43:25', ':80 :443', '', ''],
      ['cmd.exenot logged', '30', '', '', '', '', '', ''],
      ['test.exe', '40', '', '', '', '', '13', '89'],
      ['svchost.exe', '50', '', '', '', '2 remote', '1', ''],
    ]);
    expect(screen.getByText('4 processes · 1 more not logged')).toBeTruthy();
    // A process THOR did not log has no event to open.
    expect(screen.queryByRole('button', { name: 'cmd.exe' })).toBeNull();
    expect(onTreeScan).not.toHaveBeenCalled();
  });

  it('marks the process it is about and opens the event of a chosen one', async () => {
    const onSelectProcess = vi.fn();
    render(view('a-httpd', onSelectProcess));
    const marked = await screen.findByRole('button', { name: 'httpd.exe' });

    expect(requests).toEqual(['/api/event/a-httpd/process-tree']);
    expect(marked.getAttribute('aria-current')).toBe('true');
    expect(screen.getByRole('button', { name: 'test.exe' }).getAttribute('aria-current')).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'test.exe' }));
    await waitFor(() => expect(onSelectProcess).toHaveBeenCalledTimes(1));
    expect(onSelectProcess.mock.calls[0][0]).toMatchObject({ event_id: 'a-test' });
  });

  it('keeps the tree for a focus inside it and shows the scan of one outside', async () => {
    const { rerender } = render(view('a-httpd'));
    await screen.findByRole('table');
    const trees = () => requests.filter((path) => path.endsWith('/process-tree'));

    rerender(view('a-test'));
    await waitFor(() => expect(screen.getByRole('button', { name: 'test.exe' }).getAttribute('aria-current')).toBe('true'));
    expect(trees()).toHaveLength(1);

    // A process of another system: its tree is shown, and the view says
    // which system that is.
    rerender(view('b-init'));
    await screen.findByRole('button', { name: 'init' });
    expect(trees()).toEqual(['/api/event/a-httpd/process-tree', '/api/event/b-init/process-tree']);
    expect(processNames()).toEqual(['init']);
    await waitFor(() => expect(onTreeScan).toHaveBeenCalledWith('host-b|scan-b|'));
  });

  it('shows the tree of another system when one is chosen, whatever the focus', async () => {
    const { rerender } = render(view('a-httpd'));
    await screen.findByRole('table');

    rerender(view('a-httpd', () => {}, HOST_B));
    await screen.findByRole('button', { name: 'init' });
    expect(processNames()).toEqual(['init']);
    expect(onTreeScan).not.toHaveBeenCalled();
  });

  it('shows the tree of the chosen system when its focus is no process', async () => {
    render(view('file-event'));
    await screen.findByRole('table');
    expect(requests.filter((path) => path.endsWith('/process-tree'))).toEqual([
      '/api/event/file-event/process-tree',
      '/api/event/a-test/process-tree',
    ]);
    expect(processNames()).toContain('test.exe');
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('filters by text and by flag, keeping the processes that started a match', async () => {
    render(view(null));
    await screen.findByRole('table');

    fireEvent.change(screen.getByRole('textbox', { name: 'Filter processes' }), { target: { value: 'test' } });
    expect(processNames()).toEqual(['explorer.exe', 'httpd.exe', 'cmd.exenot logged', 'test.exe']);
    expect(screen.getByText('1 of 5 match')).toBeTruthy();

    fireEvent.change(screen.getByRole('textbox', { name: 'Filter processes' }), { target: { value: '' } });
    const network = screen.getByRole('button', { name: /^Network/ });
    expect(network.textContent).toBe('Network2');
    fireEvent.click(network);
    expect(network.getAttribute('aria-pressed')).toBe('true');
    expect(processNames()).toEqual(['explorer.exe', 'httpd.exe', 'svchost.exe']);

    fireEvent.click(screen.getByRole('button', { name: /^Memory findings/ }));
    expect(processNames()).toEqual(['svchost.exe']);

    fireEvent.change(screen.getByRole('textbox', { name: 'Filter processes' }), { target: { value: 'nothing' } });
    expect(screen.getByText('No process matches.')).toBeTruthy();
    // The empty table names what narrows it, and clears it on request.
    expect(screen.getByRole('status').textContent)
      .toContain('3 filters narrow this view: the text “nothing”, Network, Memory findings.');
    fireEvent.click(screen.getByRole('button', { name: 'Clear the filters' }));
    expect(processNames()).toHaveLength(5);
    expect((screen.getByRole('textbox', { name: 'Filter processes' }) as HTMLInputElement).value).toBe('');
  });

  it('keeps the processes that reach a minimum score, with their parents', async () => {
    render(view(null));
    await screen.findByRole('table');

    fireEvent.click(screen.getByRole('button', { name: 'Minimum score: none' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Minimum score 81+: Alert' }));
    // test.exe has the score 89; the processes above it lead to it.
    expect(processNames()).toEqual(['explorer.exe', 'httpd.exe', 'cmd.exenot logged', 'test.exe']);
    expect(screen.getByText('1 of 5 match')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Minimum score: 81+ (Alert)' }).textContent).toBe('Score 81+');

    fireEvent.change(screen.getByRole('textbox', { name: 'Filter processes' }), { target: { value: 'svchost' } });
    expect(screen.getByRole('status').textContent)
      .toContain('2 filters narrow this view: the text “svchost”, the minimum score 81.');
    fireEvent.click(screen.getByRole('button', { name: 'Clear the filters' }));
    expect(processNames()).toHaveLength(5);
    expect(screen.getByRole('button', { name: 'Minimum score: none' })).toBeTruthy();
  });

  it('says that the account the system is narrowed to leaves the tree empty', async () => {
    const onClearUser = vi.fn();
    render(
      <MantineProvider theme={theme} defaultColorScheme="dark">
        <ProcessesView
          systemKey={HOST_A.key}
          scanEventId={HOST_A.event}
          focusEventId={null}
          user={'BUILTIN\\Administrators'}
          onClearUser={onClearUser}
          onSelectProcess={() => {}}
          onTreeScan={onTreeScan}
        />
      </MantineProvider>,
    );
    const empty = await screen.findByRole('status');
    expect(empty.textContent).toContain('One filter narrows this view: the account BUILTIN\\Administrators.');
    fireEvent.click(screen.getByRole('button', { name: 'Clear the filter' }));
    expect(onClearUser).toHaveBeenCalledTimes(1);
  });

  it('collapses and expands a process, also with the arrow keys', async () => {
    render(view(null));
    await screen.findByRole('table');

    fireEvent.click(screen.getByRole('button', { name: 'Collapse httpd.exe' }));
    expect(processNames()).toEqual(['explorer.exe', 'httpd.exe', 'svchost.exe']);
    expect(screen.getByRole('button', { name: 'Expand httpd.exe' }).getAttribute('aria-expanded')).toBe('false');

    const httpd = screen.getByRole('button', { name: 'httpd.exe' });
    fireEvent.keyDown(httpd, { key: 'ArrowRight' });
    expect(processNames()).toHaveLength(5);
    fireEvent.keyDown(screen.getByRole('button', { name: 'explorer.exe' }), { key: 'ArrowLeft' });
    expect(processNames()).toEqual(['explorer.exe', 'svchost.exe']);

    // Down and Up move between the processes that have an event.
    const explorer = screen.getByRole('button', { name: 'explorer.exe' });
    explorer.focus();
    fireEvent.keyDown(explorer, { key: 'ArrowDown' });
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'svchost.exe' }));
    fireEvent.keyDown(document.activeElement as HTMLElement, { key: 'ArrowUp' });
    expect(document.activeElement).toBe(explorer);
  });

  it('leads from the owner of a process to the account, and keeps the processes of one', async () => {
    const { rerender } = render(view(null));
    await screen.findByRole('table');
    fireEvent.click(screen.getByRole('button', { name: 'HOST-A\\admin' }));
    expect(onUser).toHaveBeenCalledWith('HOST-A\\admin', expect.objectContaining({ x: expect.any(Number) }));

    // Only explorer.exe runs as admin; nothing started it.
    rerender(view(null, () => {}, HOST_A, 'ADMIN'));
    expect(processNames()).toEqual(['explorer.exe']);
    expect(screen.getByText('1 of 5 match')).toBeTruthy();
  });

  it('says that the log of a system has no processes', async () => {
    render(view(null, () => {}, { key: 'host-c|scan-c|', event: null }));
    expect(await screen.findByText('The log of this system has no process objects.')).toBeTruthy();
    expect(requests).toEqual([]);
    expect(screen.queryByRole('table')).toBeNull();
  });
});
