// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { EventDetail, SystemListResponse } from '../api/types';
import { theme } from '../theme';
import { SystemList } from './SystemList';

function services(): SystemListResponse {
  return {
    system: 'host-a|scan-a|',
    list: 'services',
    label: 'Services',
    columns: [
      { id: 'name', label: 'Service', kind: 'text' },
      { id: 'image', label: 'Image or command', kind: 'text', link: 'path' },
      { id: 'modified', label: 'Modified', kind: 'time' },
      { id: 'pid', label: 'PID', kind: 'number' },
    ],
    rows: [
      { event_id: 'e-evil', score: 80, object_type: 'Windows service', cells: ['oxhgad', 'C:\\Windows\\Temp\\x.exe', '2026-08-03T20:42:41+02:00', '900'] },
      { event_id: 'e-bits', score: 0, object_type: 'Windows service', cells: ['BITS', 'C:\\Windows\\System32\\qmgr.dll', '2026-08-03T11:12:28+02:00', '1000'] },
      // THOR writes a year before 1971 for "never", and a row can lack values.
      { event_id: 'e-spool', score: 0, object_type: 'Windows service', cells: ['Spooler', null, '0001-01-01T00:00:00Z', null] },
    ],
    offset: 0,
    total: 3,
    truncated: false,
  };
}

let answer: () => Response;

let onUser: ReturnType<typeof vi.fn<(account: string, at: { x: number; y: number }) => void>>;
let onShowPath: ReturnType<typeof vi.fn<(path: string) => void>>;

function list(onSelectEvent: (event: EventDetail) => void = () => {}, user: string | null = null) {
  return (
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <SystemList
        system="host-a|scan-a|"
        list="services"
        label="Services"
        user={user}
        onUser={onUser}
        onShowPath={onShowPath}
        onSelectEvent={onSelectEvent}
      />
    </MantineProvider>
  );
}

// The services again, with the account each runs as.
function servicesWithUsers(): SystemListResponse {
  const listed = services();
  listed.columns.push({ id: 'user', label: 'Runs as', kind: 'text', link: 'user' });
  listed.rows[0].cells.push('HOST\\wpadmin');
  listed.rows[1].cells.push('LocalSystem');
  listed.rows[2].cells.push(null);
  return listed;
}

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
}

const tableRows = () => within(screen.getByRole('table')).getAllByRole('row').slice(1)
  .map((row) => within(row).getAllByRole('cell').map((cell) => cell.textContent ?? ''));
const names = () => tableRows().map((cells) => cells[0]);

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
  window.localStorage.clear();
  onUser = vi.fn<(account: string, at: { x: number; y: number }) => void>();
  onShowPath = vi.fn<(path: string) => void>();
  answer = () => json(services());
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), window.location.origin);
    if (url.pathname === '/api/system-list') {
      const offset = Number(url.searchParams.get('offset') ?? 0);
      if (offset > 0) {
        return json({
          ...services(),
          offset,
          total: 6200,
          truncated: true,
          rows: [{ event_id: 'e-next', score: 0, object_type: 'Windows service', cells: [`Next${offset}`, null, null, null] }],
        });
      }
      return answer();
    }
    const event = /^\/api\/event\/(.+)$/.exec(url.pathname);
    if (event) return json({ event_id: event[1], title: 'opened', object_type: 'Windows service' });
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

describe('SystemList', () => {
  it('shows a row for each object with the columns of the list, the highest score first', async () => {
    render(list());
    await screen.findByRole('table');

    expect(within(screen.getByRole('table')).getAllByRole('columnheader').map((heading) => heading.textContent))
      .toEqual(['Service', 'Score', 'Image or command', 'Modified', 'PID']);
    expect(tableRows()).toEqual([
      ['oxhgad', '80', 'C:\\Windows\\Temp\\x.exe', '2026-08-03 18:42:41', '900'],
      ['BITS', '', 'C:\\Windows\\System32\\qmgr.dll', '2026-08-03 09:12:28', '1000'],
      ['Spooler', '', '', '', ''],
    ]);
    expect(screen.getByText('3 rows')).toBeTruthy();
    expect(screen.getByText(/Only what the log names is shown/)).toBeTruthy();
  });

  it('opens the event of a row and marks it', async () => {
    const onSelectEvent = vi.fn();
    render(list(onSelectEvent));
    fireEvent.click(await screen.findByRole('button', { name: 'BITS' }));
    await waitFor(() => expect(onSelectEvent).toHaveBeenCalledTimes(1));
    expect(onSelectEvent.mock.calls[0][0]).toMatchObject({ event_id: 'e-bits' });
    expect(screen.getByRole('button', { name: 'BITS' }).getAttribute('aria-current')).toBe('true');
  });

  it('sorts by a column, the other way round, and by score again', async () => {
    render(list());
    await screen.findByRole('table');

    const byName = screen.getByRole('button', { name: 'Sort by Service' });
    fireEvent.click(byName);
    expect(names()).toEqual(['BITS', 'oxhgad', 'Spooler']);
    fireEvent.click(byName);
    expect(names()).toEqual(['Spooler', 'oxhgad', 'BITS']);
    fireEvent.click(byName);
    expect(names()).toEqual(['oxhgad', 'BITS', 'Spooler']);

    // Numbers by their value, and a row without one last in either direction.
    const byPid = screen.getByRole('button', { name: 'Sort by PID' });
    fireEvent.click(byPid);
    expect(names()).toEqual(['oxhgad', 'BITS', 'Spooler']);
    fireEvent.click(byPid);
    expect(names()).toEqual(['BITS', 'oxhgad', 'Spooler']);
  });

  it('filters by text and by score', async () => {
    render(list());
    await screen.findByRole('table');

    fireEvent.change(screen.getByRole('textbox', { name: 'Filter services' }), { target: { value: 'QMGR' } });
    expect(names()).toEqual(['BITS']);
    expect(screen.getByText('1 of 3 match')).toBeTruthy();

    fireEvent.change(screen.getByRole('textbox', { name: 'Filter services' }), { target: { value: '' } });
    await chooseMinScore('Minimum score 60+: Warning and above');
    expect(names()).toEqual(['oxhgad']);
    expect(screen.getByRole('button', { name: 'Minimum score: 60+ (Warning)' }).textContent).toBe('Score 60+');
    // A score the service does not reach leaves nothing.
    await chooseMinScore('Minimum score 81+: Alert');
    expect(screen.getByText('No row matches.')).toBeTruthy();
    await chooseMinScore('Minimum score 60+: Warning and above');

    fireEvent.change(screen.getByRole('textbox', { name: 'Filter services' }), { target: { value: 'bits' } });
    expect(screen.getByText('No row matches.')).toBeTruthy();
    // The empty list names what narrows it, and clears it on request.
    expect(screen.getByRole('status').textContent).toContain('2 filters narrow this view: the text “bits”, the minimum score 60.');
    fireEvent.click(screen.getByRole('button', { name: 'Clear the filters' }));
    expect(names()).toEqual(['oxhgad', 'BITS', 'Spooler']);
  });

  it('says which object type a row is in a list of several, and that it was cut', async () => {
    const mixed = services();
    mixed.rows[2].object_type = 'systemd service';
    mixed.total = 6200;
    mixed.truncated = true;
    answer = () => json(mixed);
    render(list());
    await screen.findByRole('table');

    expect(within(screen.getByRole('table')).getAllByRole('columnheader').map((heading) => heading.textContent))
      .toEqual(['Service', 'Score', 'Image or command', 'Modified', 'PID', 'Logged as']);
    expect(tableRows()[2][5]).toBe('systemd service');
    expect(screen.getByText(/The 3 rows with the highest score of 6,200/)).toBeTruthy();
  });

  it('loads the next rows of a list that has more than one page', async () => {
    const first = services();
    first.total = 6200;
    first.truncated = true;
    answer = () => json(first);
    render(list());
    await screen.findByRole('table');
    expect(screen.getByText('6,200 rows')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Load 5,000 more' }));
    await screen.findByRole('button', { name: 'Next3' });
    expect(names()).toEqual(['oxhgad', 'BITS', 'Spooler', 'Next3']);
    expect(screen.getByText(/The 4 rows with the highest score of 6,200/)).toBeTruthy();
    // The filter covers what is loaded, and says so.
    fireEvent.change(screen.getByRole('textbox', { name: 'Filter services' }), { target: { value: 'next' } });
    expect(screen.getByText('1 of 4 loaded match')).toBeTruthy();
  });

  it('leads from an account to its other traces and from a path to the file tree', async () => {
    const onSelectEvent = vi.fn();
    answer = () => json(servicesWithUsers());
    render(list(onSelectEvent));
    await screen.findByRole('table');

    fireEvent.click(screen.getByRole('button', { name: 'HOST\\wpadmin' }));
    expect(onUser).toHaveBeenCalledWith('HOST\\wpadmin', expect.objectContaining({ y: expect.any(Number) }));
    fireEvent.click(screen.getByRole('button', { name: 'Show C:\\Windows\\Temp\\x.exe in the file tree' }));
    expect(onShowPath).toHaveBeenCalledWith('C:\\Windows\\Temp\\x.exe');
    // Neither opens the row.
    expect(onSelectEvent).not.toHaveBeenCalled();
  });

  it('offers the ways from an account that is the first column of its list', async () => {
    const users: SystemListResponse = {
      ...services(),
      list: 'users',
      label: 'Users',
      columns: [{ id: 'user', label: 'User', kind: 'text', link: 'user' }],
      rows: [{ event_id: 'u1', score: 0, object_type: 'Windows user', cells: ['wpadmin'] }],
      total: 1,
    };
    answer = () => json(users);
    const onSelectEvent = vi.fn();
    render(list(onSelectEvent));
    await screen.findByRole('table');

    fireEvent.click(screen.getByRole('button', { name: 'Where else wpadmin appears in this system' }));
    expect(onUser).toHaveBeenCalledWith('wpadmin', expect.objectContaining({ x: expect.any(Number) }));
    expect(onSelectEvent).not.toHaveBeenCalled();
  });

  it('keeps the rows of the account the system is narrowed to', async () => {
    answer = () => json(servicesWithUsers());
    render(list(() => {}, 'WPADMIN'));
    await screen.findByRole('table');
    expect(names()).toEqual(['oxhgad']);
    expect(screen.getByText('1 of 3 match')).toBeTruthy();
  });

  it('shows every row of a list that names no account, whatever the system is narrowed to', async () => {
    render(list(() => {}, 'wpadmin'));
    await screen.findByRole('table');
    expect(names()).toEqual(['oxhgad', 'BITS', 'Spooler']);
    expect(screen.getByText('3 rows')).toBeTruthy();
  });

  it('says that the log has no such objects, and why a list could not be loaded', async () => {
    answer = () => json({ ...services(), rows: [], total: 0 });
    const { unmount } = render(list());
    expect(await screen.findByText('The log of this system has no such objects.')).toBeTruthy();
    unmount();

    answer = () => json({ error: 'list must be an id from GET /api/system-sections' }, 400);
    render(list());
    expect((await screen.findByRole('alert')).textContent).toContain('list must be an id');
  });
});
