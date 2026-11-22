// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { EventDetail, SystemTreeNode } from '../api/types';
import { theme } from '../theme';
import { SystemPathTree, type SystemTreeReveal } from './SystemPathTree';

function node(path: string, overrides: Partial<SystemTreeNode> = {}): SystemTreeNode {
  return {
    name: path.slice(path.lastIndexOf('/') + 1),
    path,
    display_path: path.replace(/\//g, '\\'),
    descendants: 0,
    objects: 1,
    types: ['file'],
    score: 0,
    max_score: 0,
    event_id: `event:${path}`,
    ...overrides,
  };
}

// C: > xampp > htdocs > (shell.php, test.exe), and Windows beside xampp.
const LEVELS: Record<string, { nodes: SystemTreeNode[]; total?: number }> = {
  '': { nodes: [node('c:', { name: 'C:', display_path: 'C:', descendants: 5, objects: 0, types: undefined, event_id: undefined, max_score: 84 })] },
  'c:': {
    nodes: [
      node('c:/windows', { name: 'Windows', descendants: 2, objects: 0, types: undefined, event_id: undefined }),
      node('c:/xampp', { descendants: 3, max_score: 84 }),
    ],
  },
  'c:/xampp': { nodes: [node('c:/xampp/htdocs', { descendants: 2, max_score: 84 })] },
  'c:/xampp/htdocs': {
    nodes: [
      node('c:/xampp/htdocs/shell.php', { types: ['MFT entry', 'file'], objects: 2, score: 70, max_score: 70 }),
      node('c:/xampp/htdocs/test.exe', { score: 84, max_score: 84, owner: 'HOST\\wpadmin' }),
      // The shim cache remembers a program the log has no file for.
      node('c:/xampp/htdocs/gone.exe', { types: ['shim cache entry'], referenced: true }),
    ],
  },
  // A folder with more entries than one level holds.
  'c:/windows': { nodes: [node('c:/windows/a.dll')], total: 4413 },
};

let requests: string[];
let fail: Set<string>;

let onUser: ReturnType<typeof vi.fn<(account: string, at: { x: number; y: number }) => void>>;
let onMinScoreChange: ReturnType<typeof vi.fn<(minScore: number) => void>>;

function tree(
  reveal: SystemTreeReveal | null = null,
  onSelectEvent: (event: EventDetail) => void = () => {},
  standardLog = false,
  owner: string | null = null,
) {
  return (
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <SystemPathTree
        kind="files"
        system="host-a|scan-a|"
        reveal={reveal}
        owner={owner}
        onUser={onUser}
        onMinScoreChange={onMinScoreChange}
        standardLog={standardLog}
        onSelectEvent={onSelectEvent}
      />
    </MantineProvider>
  );
}

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
}

// The entries of the table in order, each as its first cell.
const names = () => within(screen.getByRole('table')).getAllByRole('row').slice(1)
  .map((row) => within(row).getAllByRole('cell')[0].textContent ?? '');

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
  requests = [];
  fail = new Set();
  onUser = vi.fn<(account: string, at: { x: number; y: number }) => void>();
  onMinScoreChange = vi.fn<(minScore: number) => void>();
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), window.location.origin);
    if (url.pathname === '/api/system-tree') {
      const params = url.searchParams;
      const minScore = Number(params.get('min_score') ?? 0);
      const scored = minScore > 0;
      const referenced = params.get('referenced') === '1';
      const search = params.get('q');
      const owned = params.get('owner');
      const flags = `${scored ? ` score ${minScore}+` : ''}${referenced ? ' referenced' : ''}${owned ? ` owner=${owned}` : ''}`;
      requests.push(search ? `search ${search}${flags}` : `level ${params.get('path') ?? ''}${flags}`);
      if (search) {
        const all = Object.values(LEVELS).flatMap((level) => level.nodes)
          .filter((entry) => entry.path.includes(search.toLowerCase()) && (!scored || entry.score >= minScore))
          .map((entry) => ({ ...entry, name: entry.display_path }));
        return json({ kind: 'files', system: params.get('system'), path: '', search, nodes: all, total: all.length, truncated: false });
      }
      const path = params.get('path') ?? '';
      if (fail.has(path)) return json({ error: 'Failed to load the tree' }, 500);
      const offset = Number(params.get('offset') ?? 0);
      if (offset > 0) {
        // The next page of a level that has more entries than one page.
        requests[requests.length - 1] += ` from ${offset}`;
        const more = [node(`${path}/page-${offset}.dll`)];
        return json({ kind: 'files', system: params.get('system'), path, nodes: more, offset, total: LEVELS[path]?.total ?? 0, truncated: true });
      }
      const level = params.get('system') === 'empty' ? { nodes: [] } : LEVELS[path] ?? { nodes: [] };
      // Referenced only keeps the folders that lead to gone.exe.
      const nodes = level.nodes.filter((entry) => (!scored || entry.max_score >= minScore)
        && (!referenced || entry.referenced || 'c:/xampp/htdocs/gone.exe'.startsWith(`${entry.path}/`)));
      return json({ kind: 'files', system: params.get('system'), path, nodes, total: level.total ?? nodes.length, truncated: false });
    }
    const event = /^\/api\/event\/(.+)$/.exec(url.pathname);
    if (event) return json({ event_id: decodeURIComponent(event[1]), title: 'opened', object_type: 'file' });
    throw new Error(`unexpected request ${url.pathname}`);
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

// Sets the minimum score with the shortcut of a score band.
async function chooseMinScore(shortcut: string) {
  // The slider's popover stays open after the first choice.
  if (!screen.queryByRole('button', { name: shortcut })) {
    fireEvent.click(screen.getByRole('button', { name: /^Minimum score: / }));
  }
  fireEvent.click(await screen.findByRole('button', { name: shortcut }));
}

describe('SystemPathTree', () => {
  it('shows the roots and reads a level when its entry is expanded', async () => {
    render(tree());
    await screen.findByRole('button', { name: 'Expand C:' });
    expect(names()).toEqual(['C:']);
    expect(requests).toEqual(['level ']);
    expect(screen.getByText(/Only the files and folders in the log are shown/)).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Expand C:' }));
    await screen.findByRole('button', { name: 'Expand xampp' });
    expect(names()).toEqual(['C:', 'Windows', 'xampp']);
    expect(requests).toEqual(['level ', 'level c:']);

    // What an entry was logged as, what is below it, and its score.
    const row = screen.getByRole('button', { name: 'xampp' }).closest('tr') as HTMLElement;
    expect(within(row).getAllByRole('cell').map((cell) => cell.textContent)).toEqual(['xampp', 'file', '', '3', '84']);

    fireEvent.click(screen.getByRole('button', { name: 'Collapse C:' }));
    expect(names()).toEqual(['C:']);
    // A level that was read is not read again.
    fireEvent.click(screen.getByRole('button', { name: 'Expand C:' }));
    expect(names()).toEqual(['C:', 'Windows', 'xampp']);
    expect(requests).toEqual(['level ', 'level c:']);
  });

  it('opens the event of an entry, and expands a folder that has none', async () => {
    const onSelectEvent = vi.fn();
    render(tree(null, onSelectEvent));
    fireEvent.click(await screen.findByRole('button', { name: 'Expand C:' }));

    // Windows was not logged as an object of its own: its name expands it.
    fireEvent.click(await screen.findByRole('button', { name: 'Windows' }));
    await screen.findByRole('button', { name: 'a.dll' });
    expect(onSelectEvent).not.toHaveBeenCalled();
    expect(screen.getByText(/The first 1 of 4,413 entries\./)).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'xampp' }));
    await waitFor(() => expect(onSelectEvent).toHaveBeenCalledTimes(1));
    expect(onSelectEvent.mock.calls[0][0]).toMatchObject({ event_id: 'event:c:/xampp' });
    expect(screen.getByRole('button', { name: 'xampp' }).getAttribute('aria-current')).toBe('true');
    // Opening a folder does not expand it.
    expect(screen.queryByRole('button', { name: 'htdocs' })).toBeNull();
  });

  it('expands down to an entry it is asked to show and marks it', async () => {
    const { rerender } = render(tree({ kind: 'files', path: 'c:/xampp/htdocs/test.exe', token: 1 }));
    const marked = await screen.findByRole('button', { name: 'test.exe' });
    expect(marked.getAttribute('aria-current')).toBe('true');
    expect(names()).toEqual(['C:', 'Windows', 'xampp', 'htdocs', 'shell.php', 'test.exe', 'gone.exereferenced']);

    // A request for the registry tree is not for this tree.
    rerender(tree({ kind: 'registry', path: 'software\\run', token: 2 }));
    expect(screen.getByRole('button', { name: 'test.exe' }).getAttribute('aria-current')).toBe('true');
  });

  it('searches for an entry that its folder holds too many entries to show', async () => {
    render(tree({ kind: 'files', path: 'c:/windows/zz.dll', displayPath: 'C:\\Windows\\zz.dll', token: 1 }));
    await waitFor(() => expect(requests).toContain('search C:\\Windows\\zz.dll'));
    expect((screen.getByRole('textbox') as HTMLInputElement).value).toBe('C:\\Windows\\zz.dll');
  });

  it('lists the paths a search finds and shows one of them in the tree', async () => {
    render(tree());
    await screen.findByRole('button', { name: 'Expand C:' });

    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'htdocs' } });
    await screen.findByRole('button', { name: 'c:\\xampp\\htdocs\\test.exe' });
    expect(names()).toEqual([
      'c:\\xampp\\htdocs',
      'c:\\xampp\\htdocs\\shell.php',
      'c:\\xampp\\htdocs\\test.exe',
      'c:\\xampp\\htdocs\\gone.exereferenced',
    ]);

    fireEvent.click(screen.getByRole('button', { name: 'Show c:\\xampp\\htdocs\\shell.php in the tree' }));
    const marked = await screen.findByRole('button', { name: 'shell.php' });
    expect(marked.getAttribute('aria-current')).toBe('true');
    expect((screen.getByRole('textbox') as HTMLInputElement).value).toBe('');
    expect(names()).toEqual(['C:', 'Windows', 'xampp', 'htdocs', 'shell.php', 'test.exe', 'gone.exereferenced']);
  });

  it('keeps the entries with a score on request, and what is expanded', async () => {
    render(tree());
    fireEvent.click(await screen.findByRole('button', { name: 'Expand C:' }));
    await screen.findByRole('button', { name: 'Expand xampp' });

    await chooseMinScore('Minimum score 60+: Warning and above');
    expect(screen.getByRole('button', { name: 'Minimum score: 60+ (Warning)' }).textContent).toBe('Score 60+');
    await waitFor(() => expect(requests).toContain('level c: score 60+'));
    await waitFor(() => expect(names()).toEqual(['C:', 'xampp']));
    expect(onMinScoreChange).toHaveBeenLastCalledWith(60);
  });

  it('marks a path that is referenced only and keeps those paths on request', async () => {
    render(tree({ kind: 'files', path: 'c:/xampp/htdocs/test.exe', token: 1 }));
    const gone = await screen.findByRole('button', { name: 'gone.exe' });
    const tag = within(gone.closest('tr') as HTMLElement).getByText('referenced');
    expect(tag.getAttribute('title')).toContain('neither a file nor an MFT entry');

    const referenced = screen.getByRole('button', { name: 'Referenced only' });
    fireEvent.click(referenced);
    expect(referenced.getAttribute('aria-pressed')).toBe('true');
    await waitFor(() => expect(requests).toContain('level c:/xampp/htdocs referenced'));
    await waitFor(() => expect(names()).toEqual(['C:', 'xampp', 'htdocs', 'gone.exereferenced']));

    // Showing an entry that is not referenced only leaves the filter.
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'xampp' } });
    await waitFor(() => expect(requests).toContain('search xampp referenced'));
  });

  it('has neither the mark nor the filter for a standard log, where most paths have no file object', async () => {
    render(tree({ kind: 'files', path: 'c:/xampp/htdocs/test.exe', token: 1 }, () => {}, true));
    const gone = await screen.findByRole('button', { name: 'gone.exe' });
    expect(within(gone.closest('tr') as HTMLElement).queryByText('referenced')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Referenced only' })).toBeNull();
  });

  it('lets a column be widened by its right edge, with the keys, and reset', async () => {
    window.localStorage.clear();
    render(tree());
    await screen.findByRole('button', { name: 'Expand C:' });
    const handle = screen.getByRole('separator', { name: 'Resize Below column' });
    const width = (resized = handle) => (resized.closest('th') as HTMLElement).style.width;
    const typesWidth = () => width(screen.getByRole('separator', { name: 'Resize Logged as column' }));
    expect(width()).toBe('88px');

    // The edge moved 40 px to the right: this column is 40 px wider, and no
    // other column changed.
    fireEvent.mouseDown(handle, { clientX: 500 });
    fireEvent.mouseMove(document, { clientX: 540 });
    fireEvent.mouseUp(document);
    expect(width()).toBe('128px');
    expect(handle.getAttribute('aria-valuenow')).toBe('128');
    expect(typesWidth()).toBe('240px');

    fireEvent.keyDown(handle, { key: 'ArrowLeft' });
    expect(width()).toBe('118px');
    // Not below its minimum.
    fireEvent.mouseDown(handle, { clientX: 500 });
    fireEvent.mouseMove(document, { clientX: 100 });
    fireEvent.mouseUp(document);
    expect(width()).toBe('36px');

    fireEvent.doubleClick(handle);
    expect(width()).toBe('88px');

    // The tree itself is a column like the others.
    const name = screen.getByRole('separator', { name: 'Resize Name column' });
    fireEvent.mouseDown(name, { clientX: 400 });
    fireEvent.mouseMove(document, { clientX: 500 });
    fireEvent.mouseUp(document);
    expect(width(name)).toBe('520px');
    expect(width()).toBe('88px');
  });

  it('names the filters that leave the tree empty and clears them', async () => {
    const onClearUser = vi.fn();
    render(
      <MantineProvider theme={theme} defaultColorScheme="dark">
        <SystemPathTree kind="files" system="empty" owner="nobody" onClearUser={onClearUser} onSelectEvent={() => {}} />
      </MantineProvider>,
    );
    const empty = await screen.findByRole('status');
    expect(empty.textContent).toContain('No entry of this tree matches.');
    expect(empty.textContent).toContain('One filter narrows this view: the owner nobody.');

    await chooseMinScore('Minimum score 40+: Notice and above');
    await waitFor(() => expect(screen.getByRole('status').textContent).toContain('2 filters narrow this view: the minimum score 40, the owner nobody.'));
    fireEvent.click(screen.getByRole('button', { name: 'Clear the filters' }));
    expect(onClearUser).toHaveBeenCalledTimes(1);
    expect(screen.getByRole('button', { name: 'Minimum score: none' }).textContent).toBe('Min score');
  });

  it('loads the next entries of a level that has more than one page', async () => {
    render(tree());
    fireEvent.click(await screen.findByRole('button', { name: 'Expand C:' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Windows' }));
    await screen.findByRole('button', { name: 'a.dll' });

    fireEvent.click(screen.getByRole('button', { name: 'Load 2,000 more' }));
    await screen.findByRole('button', { name: 'page-1.dll' });
    expect(requests).toContain('level c:/windows from 1');
    expect(names().slice(0, 4)).toEqual(['C:', 'Windows', 'a.dll', 'page-1.dll']);
    expect(screen.getByText(/The first 2 of 4,413 entries\./)).toBeTruthy();
  });

  it('names the owner of a file and leads from it to the account', async () => {
    render(tree({ kind: 'files', path: 'c:/xampp/htdocs/test.exe', token: 1 }));
    const row = (await screen.findByRole('button', { name: 'test.exe' })).closest('tr') as HTMLElement;
    fireEvent.click(within(row).getByRole('button', { name: 'HOST\\wpadmin' }));
    expect(onUser).toHaveBeenCalledWith('HOST\\wpadmin', expect.objectContaining({ x: expect.any(Number) }));
  });

  it('asks for the files of the account the system is narrowed to', async () => {
    render(tree(null, () => {}, false, 'wpadmin'));
    await screen.findByRole('button', { name: 'Expand C:' });
    expect(requests).toEqual(['level  owner=wpadmin']);
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'htdocs' } });
    await waitFor(() => expect(requests).toContain('search htdocs owner=wpadmin'));
  });

  it('says that the log names no object where it is asked to show one', async () => {
    render(tree({ kind: 'files', path: 'c:/xampp/gone/tool.exe', displayPath: 'C:\\xampp\\gone\\tool.exe', token: 1 }));
    expect((await screen.findByRole('status')).textContent).toContain('The log names no object at C:\\xampp\\gone\\tool.exe');
    // The tree is open as far as it reaches.
    expect(names()).toEqual(['C:', 'Windows', 'xampp', 'htdocs']);
  });

  it('says why a level could not be read and reads it again on request', async () => {
    fail.add('c:');
    render(tree());
    fireEvent.click(await screen.findByRole('button', { name: 'Expand C:' }));
    expect((await screen.findByRole('alert')).textContent).toContain('Failed to load the tree');

    fail.clear();
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    await screen.findByRole('button', { name: 'Expand xampp' });
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('says that a standard log names only the files with findings', async () => {
    render(tree(null, () => {}, true));
    expect(await screen.findByText(/A standard log names the files with findings/)).toBeTruthy();
  });
});
