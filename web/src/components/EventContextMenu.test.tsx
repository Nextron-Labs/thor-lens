// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { EventSummary } from '../api/types';
import { theme } from '../theme';
import { EventContextMenu } from './EventContextMenu';

const EVENT: EventSummary = {
  event_id: '0000000000000001',
  ts: '2024-01-10T12:00:00Z',
  ts_precision: 'second',
  object_type: 'file',
  time_kind: 'MODIFIED',
  title: 'Dropped payload',
  entity: 'C:\\Users\\Admin\\payload.exe',
  score: 80,
};

beforeAll(() => {
  // Mantine needs browser APIs that jsdom does not implement.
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

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function renderMenu(event: EventSummary = EVENT) {
  const handlers = {
    onClose: vi.fn(),
    onShowRelatedLocation: vi.fn(),
    onShowRelatedTime: vi.fn(),
    onShowRelatedElement: vi.fn(),
    onToggleBookmark: vi.fn(),
    onTag: vi.fn(),
    onExcludeEntity: vi.fn(),
    onExcludePath: vi.fn(),
  };
  const menuAt = (position: { x: number; y: number } | null) => (
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <EventContextMenu event={position ? event : null} position={position} {...handlers} />
    </MantineProvider>
  );
  const { container, rerender } = render(menuAt({ x: 40, y: 60 }));
  // App keeps the menu mounted and passes no event while it is closed.
  const reopen = () => {
    rerender(menuAt(null));
    rerender(menuAt({ x: 40, y: 60 }));
  };
  return { ...handlers, container, reopen };
}

// Each item's label, its key in brackets, and whether it is disabled.
const items = () => within(screen.getByRole('menu')).getAllByRole('menuitem').map((item) => {
  const key = item.getAttribute('aria-keyshortcuts');
  const label = key ? item.textContent!.slice(0, -key.length) : item.textContent;
  return `${label}${key ? ` [${key}]` : ''}${item.hasAttribute('data-disabled') ? ' (disabled)' : ''}`;
});

describe('EventContextMenu', () => {
  it('opens at the pointer with the annotation actions, pivots, copies and exclusions', () => {
    const { container } = renderMenu();

    const anchor = container.querySelector<HTMLElement>('[style*="position: fixed"]');
    expect({ left: anchor?.style.left, top: anchor?.style.top, transform: anchor?.style.transform })
      .toEqual({ left: '40px', top: '60px', transform: '' });
    expect(within(screen.getByRole('menu')).getByText('Dropped payload')).toBeTruthy();
    expect(items()).toEqual([
      'Bookmark [b]', 'Tag… [t]',
      'Based on location', 'Based on time', 'Filename: payload.exe',
      'Copy event ID', 'Copy entity',
      'Exclude entity [Shift+F]', 'Exclude path [Shift+P]',
    ]);
  });

  it('disables the pivots and the exclusion an event has no value for', () => {
    renderMenu({ ...EVENT, object_type: 'mutex', entity: 'PendingRenameMutex' });
    expect(items()).toEqual([
      'Bookmark [b]', 'Tag… [t]',
      'Based on location (disabled)', 'Based on time', 'Based on element (no data) (disabled)',
      'Copy event ID', 'Copy entity',
      'Exclude entity [Shift+F]', 'Exclude path [Shift+P] (disabled)',
    ]);
  });

  // As the details' ±30 min: an untimed row's ts is the Unix epoch, and an
  // invalid one is no time either.
  it.each<[string, Partial<EventSummary>]>([
    ['untimed', { ts: '1970-01-01T00:00:00Z', ts_precision: 'none', time_kind: 'UNTIMED' }],
    ['invalid', { ts: '0001-01-01T00:00:00Z' }],
  ])('disables Based on time for an %s event', (_state, time) => {
    const handlers = renderMenu({ ...EVENT, ...time });

    fireEvent.click(screen.getByRole('menuitem', { name: 'Based on time' }));

    expect({ item: items()[3], pivots: handlers.onShowRelatedTime.mock.calls.length })
      .toEqual({ item: 'Based on time (disabled)', pivots: 0 });
  });

  it('disables the entity copy and exclusions for an event without an entity', () => {
    renderMenu({ ...EVENT, object_type: 'mutex', entity: '' });
    expect(items().slice(-4)).toEqual([
      'Copy event ID', 'Copy entity (disabled)', 'Exclude entity [Shift+F] (disabled)', 'Exclude path [Shift+P] (disabled)',
    ]);
  });

  it('says Remove bookmark for an event the analyst bookmarked', () => {
    renderMenu({ ...EVENT, bookmarked: true, bookmark_categories: ['agent', 'human'] });
    expect(items()[0]).toBe('Remove bookmark [b]');
  });

  // Each action and its key act on the menu's event, and the menu closes
  // afterwards.
  it.each<[string, 'onToggleBookmark' | 'onTag' | 'onExcludeEntity' | 'onExcludePath']>([
    ['Bookmark', 'onToggleBookmark'],
    ['Tag…', 'onTag'],
    ['Exclude entity', 'onExcludeEntity'],
    ['Exclude path', 'onExcludePath'],
  ])('"%s" and its key act on the menu\'s event, then close the menu', (name, handler) => {
    const handlers = renderMenu();
    const calls: string[] = [];
    handlers[handler].mockImplementation((event: EventSummary) => { calls.push(`${handler} ${event.event_id}`); });
    handlers.onClose.mockImplementation(() => { calls.push('onClose'); });
    const item = screen.getByRole('menuitem', { name });

    fireEvent.click(item);
    const [, shift, key] = item.getAttribute('aria-keyshortcuts')!.match(/^(Shift\+)?(.+)$/)!;
    const notTaken = fireEvent.keyDown(screen.getByRole('menu'), { key, shiftKey: Boolean(shift) });

    expect({ calls: [...new Set(calls)], actions: handlers[handler].mock.calls.length, keyTaken: !notTaken })
      .toEqual({ calls: [`${handler} ${EVENT.event_id}`, 'onClose'], actions: 2, keyTaken: true });
  });

  // Each pivot acts within its click, and the menu closes afterwards.
  it.each<[string, 'onShowRelatedLocation' | 'onShowRelatedTime' | 'onShowRelatedElement', string]>([
    ['Based on location', 'onShowRelatedLocation', 'C:\\Users\\Admin\\'],
    ['Based on time', 'onShowRelatedTime', '2024-01-10T12:00:00Z'],
    ['Filename: payload.exe', 'onShowRelatedElement', 'payload.exe'],
  ])('"%s" shows the related events, then closes the menu', (name, handler, value) => {
    const handlers = renderMenu();
    const calls: string[] = [];
    handlers[handler].mockImplementation((argument: string) => { calls.push(`${handler} ${argument}`); });
    handlers.onClose.mockImplementation(() => { calls.push('onClose'); });

    fireEvent.click(screen.getByRole('menuitem', { name }));

    expect([...new Set(calls)]).toEqual([`${handler} ${value}`, 'onClose']);
  });

  // Entities from the Windows and Linux cases (user and file names replaced):
  // the element is the program or file they name, and the location its
  // directory. Command-line switches (/2, /QuitInfo:, -k, --preload) are not
  // paths.
  it.each<[string, string, string | null, string | null]>([
    ['eventlog entry', 'Sigma rule System Processes CLI Anomaly · \\ctfmon.exe · /QuitInfo:', 'ctfmon.exe', null],
    ['process', '/QuitInfo:00000000000002B0;000000000000029C; ', null, null],
    ['process', 'C:\\WINDOWS\\System32\\svchost.exe -k netsvcs -p -s Themes', 'svchost.exe', 'C:\\WINDOWS\\System32\\'],
    ['process', '"C:\\WINDOWS\\System32\\Taskmgr.exe" /2', 'Taskmgr.exe', 'C:\\WINDOWS\\System32\\'],
    [
      'process', '"C:\\WINDOWS\\system32\\DllHost.exe" /Processid:{E6950302-61F0-4FEB-97DB-855E30D4A991}',
      'DllHost.exe', 'C:\\WINDOWS\\system32\\',
    ],
    ['process', 'cmd.exe /s /c "test.exe"', 'cmd.exe', null],
    [
      'process', '"c:\\xampp\\mysql\\bin\\mysqld.exe" --defaults-file="c:\\xampp\\mysql\\bin\\my.ini" --standalone',
      'mysqld.exe', 'c:\\xampp\\mysql\\bin\\',
    ],
    [
      'process start', 'C:\\Program Files (x86)\\Microsoft\\EdgeUpdate\\MicrosoftEdgeUpdate.exe',
      'MicrosoftEdgeUpdate.exe', 'C:\\Program Files (x86)\\Microsoft\\EdgeUpdate\\',
    ],
    [
      'WMI startup command', '"C:\\Program Files\\KeePass Password Safe 2\\KeePass.exe" --preload',
      'KeePass.exe', 'C:\\Program Files\\KeePass Password Safe 2\\',
    ],
    [
      'AmCache entry', 'c:\\xampp\\filezillaftp\\filezilla server interface.exe',
      'filezilla server interface.exe', 'c:\\xampp\\filezillaftp\\',
    ],
    [
      'firewall rule',
      'Network Discovery (WSD-Out) · OUT · UDP · remote:3702 · %SystemRoot%\\system32\\svchost.exe',
      'svchost.exe', '%SystemRoot%\\system32\\',
    ],
    [
      'firewall rule',
      'Firefox (C:\\Program Files\\Mozilla Firefox) · IN · TCP · C:\\Program Files\\Mozilla Firefox\\firefox.exe',
      'firefox.exe', 'C:\\Program Files\\Mozilla Firefox\\',
    ],
    [
      'registry value',
      'SOFTWARE\\Wow6432Node\\Microsoft\\Active Setup\\Installed Components\\{6BF52A52-394A-11d3-B153-00C04F79FAA6}'
        + '\\StubPath = %SystemRoot%\\system32\\unregmp2.exe /FirstLogon',
      'unregmp2.exe', '%SystemRoot%\\system32\\',
    ],
    [
      'registry scheduled task', '\\Microsoft\\Windows\\UpdateOrchestrator\\Schedule Wake To Work\u0000',
      'Schedule Wake To Work', '\\Microsoft\\Windows\\UpdateOrchestrator\\',
    ],
    ['named pipe', 'PIPE_EVENTROOT\\CIMV2SCM EVENT PROVIDER', 'CIMV2SCM EVENT PROVIDER', 'PIPE_EVENTROOT\\'],
    ['eventlog entry', 'Sigma rule Suspicious Process By Web Server Process · \\cmd.exe · \\httpd.exe', 'cmd.exe', null],
    [
      'eventlog entry', 'Sigma rule Explorer Process Tree Break · /factory,{75dff2b7-6936-4c06-a8bb-676a7b00b24b} · explorer.exe',
      null, null,
    ],
    [
      'eventlog entry', 'Sigma rule Tor Client/Browser Execution · \\Tor Browser\\Browser\\firefox.exe',
      'firefox.exe', '\\Tor Browser\\Browser\\',
    ],
    ['log line', 'Path:C:\\Windows\\System32\\cmd.exe /c echo oxhgad > \\\\.\\pipe\\oxhgad', 'cmd.exe', 'C:\\Windows\\System32\\'],
    ['process', '/usr/sbin/wpa_supplicant -c /etc/wpa_supplicant/wpa_supplicant.conf -u -s', 'wpa_supplicant', '/usr/sbin/'],
    ['process', '/usr/lib/systemd/systemd --user', 'systemd', '/usr/lib/systemd/'],
    ['process', 'sshd: /usr/sbin/sshd -D [listener] 0 of 10-100 startups', 'sshd', '/usr/sbin/'],
    ['process', 'sudo ./thor-linux-64 --remote-log 192.168.178.36:9443:JSON:TCP', 'thor-linux-64', null],
    ['systemd service', '/usr/bin/curl -s http://localhost:11434/api/generate', 'curl', '/usr/bin/'],
    ['systemd service', '-/bin/sh', 'sh', '/bin/'],
    [
      'cron job', '/home/analyst/scans/daily-scan.sh >> /home/analyst/scans/cron.log 2>&1',
      'daily-scan.sh', '/home/analyst/scans/',
    ],
    [
      'file', '/home/analyst/.cache/gh/run-log.zip/Windows scripts (PowerShell_Batch)/8_Run Windows collectors.txt',
      '8_Run Windows collectors.txt', '/home/analyst/.cache/gh/run-log.zip/Windows scripts (PowerShell_Batch)/',
    ],
  ])('%s %j: element %j, location %j', (objectType, entity, filename, location) => {
    const handlers = renderMenu({ ...EVENT, object_type: objectType, entity });

    const locationItem = screen.getByRole('menuitem', { name: 'Based on location' });
    fireEvent.click(locationItem);
    expect({
      element: items().find((item) => item.startsWith('Filename: ') || item.startsWith('Based on element')),
      location: handlers.onShowRelatedLocation.mock.calls[0]?.[0] ?? null,
    }).toEqual({
      element: filename === null ? 'Based on element (no data) (disabled)' : `Filename: ${filename}`,
      location,
    });
  });

  // THOR kept ctfmon.exe's command line without its program. The title of a
  // process is its name; the arguments stay the entity, and no path.
  it('offers the title as the element of a process whose entity is only arguments', () => {
    const ctfmon = {
      ...EVENT, object_type: 'process', title: 'ctfmon.exe', entity: '/QuitInfo:00000000000002B0;000000000000029C; ',
    };
    const handlers = renderMenu(ctfmon);
    const menuItems = items();
    const element = screen.queryByRole('menuitem', { name: 'Filename: ctfmon.exe' });

    if (element) fireEvent.click(element);
    fireEvent.click(screen.getByRole('menuitem', { name: 'Exclude entity' }));

    expect({
      menuItems,
      element: handlers.onShowRelatedElement.mock.calls,
      excluded: handlers.onExcludeEntity.mock.calls.map(([event]) => event.entity),
    }).toEqual({
      menuItems: [
        'Bookmark [b]', 'Tag… [t]',
        'Based on location (disabled)', 'Based on time', 'Filename: ctfmon.exe',
        'Copy event ID', 'Copy entity',
        'Exclude entity [Shift+F]', 'Exclude path [Shift+P] (disabled)',
      ],
      element: [['ctfmon.exe']],
      excluded: ['/QuitInfo:00000000000002B0;000000000000029C; '],
    });
  });

  // A command line starts with its program. The element of one that names a
  // path stays the path's program or file.
  it.each<[string, string, string | null]>([
    ['svchost.exe', '-k netsvcs -p', 'svchost.exe'],
    ['bash', '-bash', 'bash'],
    ['wpa_supplicant', '-c /etc/wpa_supplicant/wpa_supplicant.conf', 'wpa_supplicant.conf'],
    // A process without a name is titled by its type, and a standard log's
    // finding by its message; neither names the program.
    ['process', '/QuitInfo:00000000000002B0;000000000000029C;', null],
    ['Suspicious process found', '/QuitInfo:00000000000002B0;000000000000029C;', null],
  ])('process titled %j with the entity %j: element %j', (title, entity, filename) => {
    renderMenu({ ...EVENT, object_type: 'process', title, entity });

    expect(items()[4]).toBe(filename === null ? 'Based on element (no data) (disabled)' : `Filename: ${filename}`);
  });

  // Other objects' titles are not their program: a named pipe's is "pipe".
  it('offers no title as element for an object other than a process', () => {
    renderMenu({ ...EVENT, object_type: 'named pipe', title: 'pipe', entity: '/QuitInfo:00000000000002B0;000000000000029C;' });

    expect(items()[4]).toBe('Based on element (no data) (disabled)');
  });

  it('closes on Escape', () => {
    const handlers = renderMenu();

    fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' });

    expect(handlers.onClose).toHaveBeenCalled();
  });
});

describe('EventContextMenu copy', () => {
  let writes: string[];

  beforeEach(() => {
    writes = [];
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: async (text: string) => { writes.push(text); } },
      configurable: true,
    });
  });

  afterEach(() => {
    delete (navigator as { clipboard?: unknown }).clipboard;
  });

  it.each([
    ['Copy event ID', '0000000000000001'],
    ['Copy entity', 'C:\\Users\\Admin\\payload.exe'],
  ])('"%s" copies it, then closes the menu', async (name, value) => {
    const handlers = renderMenu();

    fireEvent.click(screen.getByRole('menuitem', { name }));

    await waitFor(() => expect(handlers.onClose).toHaveBeenCalled());
    expect(writes).toEqual([value]);
  });

  // navigator.clipboard is undefined outside a secure context, so the write
  // throws there.
  it('keeps the menu open with the value selected to copy by hand when the copy fails', async () => {
    delete (navigator as { clipboard?: unknown }).clipboard;
    const handlers = renderMenu();
    // The menu focuses itself after it opens, before a user can click.
    await act(() => new Promise((resolve) => setTimeout(resolve, 0)));

    fireEvent.click(screen.getByRole('menuitem', { name: 'Copy event ID' }));

    const alert = await within(screen.getByRole('menu')).findByRole('alert');
    const field = within(screen.getByRole('menu')).getByRole<HTMLInputElement>('textbox', { name: 'Event ID' });
    expect({
      alert: alert.textContent,
      value: field.value,
      selected: field.value.slice(field.selectionStart ?? 0, field.selectionEnd ?? 0),
      focused: document.activeElement === field,
      closed: handlers.onClose.mock.calls.length,
    }).toEqual({
      alert: 'Could not copy automatically. Press Ctrl+C (Cmd+C on macOS) to copy the selected event ID.',
      value: '0000000000000001',
      selected: '0000000000000001',
      focused: true,
      closed: 0,
    });
  });

  it('opens again without the failure of the previous menu', async () => {
    delete (navigator as { clipboard?: unknown }).clipboard;
    const { reopen } = renderMenu();
    fireEvent.click(screen.getByRole('menuitem', { name: 'Copy entity' }));
    await within(screen.getByRole('menu')).findByRole('alert');

    reopen();

    expect(within(await screen.findByRole('menu')).queryByRole('alert')).toBeNull();
  });
});
