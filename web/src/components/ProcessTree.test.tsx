// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { EventDetail, ProcessTreeNode, ProcessTreeResponse } from '../api/types';
import { theme } from '../theme';
import { ProcessTreeSection } from './ProcessTree';

function node(id: number, overrides: Partial<ProcessTreeNode> = {}): ProcessTreeNode {
  return { id, depth: 0, relation: 'other', source: 'object', score: 0, child_count: 0, ...overrides };
}

// explorer.exe > httpd.exe (not logged) > cmd.exe > the pivot test.exe beside
// conhost.exe; the pivot started ten children. wininit.exe is unrelated.
function tree(): ProcessTreeResponse {
  const children = Array.from({ length: 10 }, (_, index) => node(8 + index, {
    parent_id: 6,
    depth: 4,
    pid: 100 + index,
    name: `child-${index}.exe`,
    relation: 'child',
    event_id: `event-child-${index}`,
  }));
  return {
    event_id: 'event-test',
    pivot_node_id: 6,
    process_count: 15,
    truncated: false,
    nodes: [
      node(1, { pid: 600, name: 'wininit.exe', owner: 'NT AUTHORITY\\SYSTEM', event_id: 'event-wininit' }),
      node(2, { pid: 10, name: 'explorer.exe', relation: 'ancestor', score: 80, event_id: 'event-explorer' }),
      node(3, {
        parent_id: 2,
        depth: 1,
        pid: 7284,
        name: 'httpd.exe',
        relation: 'ancestor',
        source: 'parent_info',
        parent_inferred: true,
        command: 'httpd.exe -d C:/xampp/apache',
      }),
      node(4, { parent_id: 3, depth: 2, pid: 30, name: 'cmd.exe', relation: 'ancestor', event_id: 'event-cmd' }),
      node(5, { parent_id: 4, depth: 3, pid: 40, name: 'conhost.exe', relation: 'sibling', event_id: 'event-conhost' }),
      node(6, {
        parent_id: 4,
        depth: 3,
        pid: 50,
        name: 'test.exe',
        relation: 'pivot',
        score: 89,
        owner: 'HOST\\wpadmin',
        created: '2026-08-03T21:04:01+02:00',
        event_id: 'event-test',
      }),
      ...children,
    ],
  };
}

let treeAnswer: () => Response;
let requests: string[];

function renderSection(onSelectEvent: (event: EventDetail) => void | Promise<void> = () => {}) {
  return render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <ProcessTreeSection eventId="event-test" onSelectEvent={onSelectEvent} />
    </MantineProvider>,
  );
}

// The rows of a tree, each as its accessible name; a button's begins "Open".
const rowNames = (list: HTMLElement) => within(list).getAllByRole('listitem')
  .map((item) => (item.querySelector('button') ?? item).getAttribute('aria-label'));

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
});

beforeEach(() => {
  requests = [];
  treeAnswer = () => new Response(JSON.stringify(tree()), { headers: { 'Content-Type': 'application/json' } });
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), window.location.origin);
    requests.push(url.pathname);
    if (url.pathname === '/api/event/event-test/process-tree') return treeAnswer();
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

describe('ProcessTreeSection', () => {
  it('shows what started the process, the process and what it started', async () => {
    renderSection();
    const section = await screen.findByRole('region', { name: 'Process tree' });
    const list = await within(section).findByRole('list');

    expect(within(section).getByText('15 processes in this scan')).toBeTruthy();
    expect(rowNames(list)).toEqual([
      'Open explorer.exe, PID 10, score 80',
      // A process THOR did not log has no event to open.
      'httpd.exe, PID 7284, not logged',
      'Open cmd.exe, PID 30',
      'test.exe, PID 50, score 89',
      ...Array.from({ length: 8 }, (_, index) => `Open child-${index}.exe, PID ${100 + index}`),
    ]);
    // The pivot is the current row, and the unrelated process is not listed.
    expect(within(list).getByLabelText('test.exe, PID 50, score 89').getAttribute('aria-current')).toBe('true');
    expect(within(list).queryByText('wininit.exe')).toBeNull();
    expect(within(list).getByLabelText('httpd.exe, PID 7284, not logged').getAttribute('title'))
      .toContain('httpd.exe -d C:/xampp/apache');
  });

  it('lists the remaining children and the siblings on request', async () => {
    renderSection();
    const list = await screen.findByRole('list');

    fireEvent.click(within(list).getByRole('button', { name: 'Show all 10 child processes' }));
    expect(within(list).getByRole('button', { name: 'Open child-9.exe, PID 109' })).toBeTruthy();
    expect(within(list).queryByRole('button', { name: /Show all/ })).toBeNull();

    const siblings = within(list).getByRole('button', { name: '1 other process started by cmd.exe' });
    expect(siblings.getAttribute('aria-expanded')).toBe('false');
    expect(within(list).queryByRole('button', { name: 'Open conhost.exe, PID 40' })).toBeNull();
    fireEvent.click(siblings);
    expect(siblings.getAttribute('aria-expanded')).toBe('true');
    expect(within(list).getByRole('button', { name: 'Open conhost.exe, PID 40' })).toBeTruthy();
  });

  it('opens the event of a process', async () => {
    const onSelectEvent = vi.fn();
    renderSection(onSelectEvent);
    const list = await screen.findByRole('list');

    fireEvent.click(within(list).getByRole('button', { name: 'Open cmd.exe, PID 30' }));
    await waitFor(() => expect(onSelectEvent).toHaveBeenCalledTimes(1));
    expect(onSelectEvent.mock.calls[0][0]).toMatchObject({ event_id: 'event-cmd' });
    expect(requests).toEqual(['/api/event/event-test/process-tree', '/api/event/event-cmd']);
  });

  it('lists every process in the full tree and filters it', async () => {
    renderSection();
    fireEvent.click(await screen.findByRole('button', { name: 'Open full tree' }));
    const dialog = await screen.findByRole('dialog');
    const list = within(dialog).getByRole('list');

    expect(rowNames(list)).toHaveLength(16);
    expect(rowNames(list)[0]).toBe('Open wininit.exe, PID 600');
    expect(within(list).getByText('2026-08-03 19:04:01 UTC')).toBeTruthy();

    fireEvent.change(within(dialog).getByRole('textbox', { name: 'Filter processes' }), { target: { value: 'conhost' } });
    expect(rowNames(list)).toEqual([
      'Open explorer.exe, PID 10, score 80',
      'httpd.exe, PID 7284, not logged',
      'Open cmd.exe, PID 30',
      'Open conhost.exe, PID 40',
    ]);
    expect(within(dialog).getByText('1 process matches, shown with the processes that started them.')).toBeTruthy();

    fireEvent.change(within(dialog).getByRole('textbox', { name: 'Filter processes' }), { target: { value: 'nothing' } });
    expect(within(dialog).getByText('No process matches.')).toBeTruthy();
  });

  it('says why the tree could not be loaded', async () => {
    treeAnswer = () => new Response(JSON.stringify({ error: 'The process has no PID, so it cannot be placed in a process tree' }), { status: 400 });
    renderSection();
    const alert = await screen.findByRole('alert');
    expect(alert.textContent).toContain('The process has no PID');
    expect(screen.queryByRole('button', { name: 'Open full tree' })).toBeNull();
  });
});
