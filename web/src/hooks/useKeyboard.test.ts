// @vitest-environment jsdom
import { cleanup, renderHook } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { extractParentPath, useKeyboard } from './useKeyboard';

describe('extractParentPath', () => {
  it.each([
    ['', ''],
    ['C:\\Users\\Admin\\test.exe', 'C:\\Users\\Admin\\'],
    ['C:\\x.exe', 'C:\\'],
    ['/var/log/app.log', '/var/log/'],
    ['/var/log/', '/var/'],
    ['relative/dir/file', 'relative/dir/'],
    // Mixed separators: the one that comes last splits the path.
    ['C:\\Users\\a/b.txt', 'C:\\Users\\a/'],
    ['C:\\a/b\\c.txt', 'C:\\a/b\\'],
    // Without a parent the input comes back unchanged.
    ['file.txt', 'file.txt'],
    ['/etc', '/etc'],
    ['C:\\', 'C:\\'],
  ])('%j -> %j', (path, expected) => {
    expect(extractParentPath(path)).toBe(expected);
  });

  // The server matches a path exclusion as a substring, so the parent must
  // keep every separator of the input: `https:/example.com/` matches nothing.
  it.each([
    ['https://example.com/a/b/c.js', 'https://example.com/a/b/'],
    ['https://example.com/c.js', 'https://example.com/'],
    ['file:///C:/Users/a/b.txt', 'file:///C:/Users/a/'],
    ['\\\\server\\share\\dir\\a.docx', '\\\\server\\share\\dir\\'],
    ['\\\\server\\share', '\\\\server\\'],
    ['//server/share/a.txt', '//server/share/'],
    ['\\\\?\\C:\\Windows\\x.exe', '\\\\?\\C:\\Windows\\'],
    ['\\\\.\\C:\\Windows\\x.exe', '\\\\.\\C:\\Windows\\'],
    ['\\Windows\\x.exe', '\\Windows\\'],
    ['C:\\Windows\\\\System32\\x.dll', 'C:\\Windows\\\\System32\\'],
    // A bare scheme, separator run or \\?\ prefix names no directory and
    // would exclude every path of its kind: there is no parent.
    ['https://example.com', 'https://example.com'],
    ['https://example.com/', 'https://example.com/'],
    ['file:///x.txt', 'file:///x.txt'],
    ['\\\\?\\C:', '\\\\?\\C:'],
    ['\\\\.\\PhysicalDrive0', '\\\\.\\PhysicalDrive0'],
  ])('keeps the prefix: %j -> %j', (path, expected) => {
    const parent = extractParentPath(path);
    expect(parent).toBe(expected);
    expect(path.startsWith(parent)).toBe(true);
  });

  // Entities from the Windows and Linux cases (user and file names replaced):
  // the parent is the directory of the program or file they name, still a
  // part of the entity, so that it matches it as a search or a path
  // exclusion. Command-line switches are not paths; a plain path keeps its
  // spaces.
  it.each([
    ['"C:\\WINDOWS\\System32\\Taskmgr.exe" /2', 'C:\\WINDOWS\\System32\\'],
    ['"C:\\Program Files\\KeePass Password Safe 2\\KeePass.exe" --preload', 'C:\\Program Files\\KeePass Password Safe 2\\'],
    [
      'C:\\ProgramData\\Microsoft\\Windows Defender\\Platform\\4.18.26060.3008-0\\MpCmdRun.exe -IdleTask -TaskName WdVerification',
      'C:\\ProgramData\\Microsoft\\Windows Defender\\Platform\\4.18.26060.3008-0\\',
    ],
    ['C:\\WINDOWS\\system32\\svchost.exe -k netsvcs -p -s Schedule', 'C:\\WINDOWS\\system32\\'],
    ['\\??\\C:\\WINDOWS\\system32\\conhost.exe 0x4', '\\??\\C:\\WINDOWS\\system32\\'],
    ['Path:C:\\Windows\\System32\\cmd.exe /c echo oxhgad > \\\\.\\pipe\\oxhgad', 'C:\\Windows\\System32\\'],
    [
      'Firefox (C:\\Program Files\\Mozilla Firefox) · IN · TCP · C:\\Program Files\\Mozilla Firefox\\firefox.exe',
      'C:\\Program Files\\Mozilla Firefox\\',
    ],
    [
      'Sigma rule Uncommon New Firewall Rule Added In Windows Firewall Exception List · C:\\Windows\\System32\\dllhost.exe',
      'C:\\Windows\\System32\\',
    ],
    ['C:\\Users\\Admin\\Documents\\Quarterly report final.docx', 'C:\\Users\\Admin\\Documents\\'],
    ['/usr/sbin/wpa_supplicant -c /etc/wpa_supplicant/wpa_supplicant.conf -u -s', '/usr/sbin/'],
    ['/usr/bin/curl -s http://localhost:11434/api/generate', '/usr/bin/'],
    ['/home/analyst/scans/daily-scan.sh >> /home/analyst/scans/cron.log 2>&1', '/home/analyst/scans/'],
    ['sshd: /usr/sbin/sshd -D [listener] 0 of 10-100 startups', '/usr/sbin/'],
    ['-/bin/sh', '/bin/'],
    [
      '/home/analyst/.cache/gh/run-log.zip/Windows scripts (PowerShell_Batch)/8_Run Windows collectors.txt',
      '/home/analyst/.cache/gh/run-log.zip/Windows scripts (PowerShell_Batch)/',
    ],
  ])('the parent of what %j names is %j', (entity, expected) => {
    const parent = extractParentPath(entity);
    expect(parent).toBe(expected);
    expect(entity.includes(parent)).toBe(true);
  });

  // A switch, a program without a directory or a root alone has no parent:
  // the input comes back unchanged.
  it.each([
    '/QuitInfo:00000000000002B0;000000000000029C; ',
    'Sigma rule System Processes CLI Anomaly · \\ctfmon.exe · /QuitInfo:',
    'Sigma rule PUA - AdvancedRun Suspicious Execution · /EXEFilename · /CommandLine · /RunAs 8',
    'cmd.exe /s /c "test.exe"',
    'sudo ./thor-linux-64 --remote-log 192.168.178.36:9443:JSON:TCP',
    'Scanning / RECURSIVE',
  ])('%j has no parent', (entity) => {
    expect(extractParentPath(entity)).toBe(entity);
  });
});

describe('useKeyboard', () => {
  // Vitest globals are off, so Testing Library cannot register its automatic
  // cleanup: unmount every rendered hook here instead.
  afterEach(cleanup);

  const handlers = () => ({
    onNext: vi.fn(),
    onPrev: vi.fn(),
    onToggleBookmark: vi.fn(),
    onFocusSearch: vi.fn(),
    onFocusTag: vi.fn(),
    onOpenDetail: vi.fn(),
    onCloseDetail: vi.fn(),
    onClearBrushSelection: vi.fn(),
    onAddEntityToExclusion: vi.fn(),
    onAddPathToExclusion: vi.fn(),
    onClearSearch: vi.fn(),
  });

  // Presses a key as Shortcut.keys names it: Shift+F is F with Shift held.
  const press = (name: string, target: Element = document.body, init: KeyboardEventInit = {}) => {
    const shifted = name.startsWith('Shift+');
    const key = shifted ? name.slice('Shift+'.length) : name;
    const event = new KeyboardEvent('keydown', { key, shiftKey: shifted, bubbles: true, cancelable: true, ...init });
    target.dispatchEvent(event);
    return event;
  };

  it('runs the shortcut for a key and stops listening once unmounted', () => {
    const calls = handlers();
    const { unmount } = renderHook(() => useKeyboard(calls));

    expect(press('j').defaultPrevented).toBe(true);
    press('Shift+P');
    expect(calls.onNext).toHaveBeenCalledTimes(1);
    expect(calls.onAddPathToExclusion).toHaveBeenCalledTimes(1);

    unmount();
    press('j');
    expect(calls.onNext).toHaveBeenCalledTimes(1);
  });

  // A saved exclusion hides rows in every view, so one stray letter must not
  // ask for it: the exclusion shortcuts take Shift. Caps Lock alone makes an
  // upper-case letter without Shift and asks for nothing.
  it('asks for an exclusion on Shift+F and Shift+P only', () => {
    const calls = handlers();
    renderHook(() => useKeyboard(calls));

    const plain = ['f', 'p'].map((key) => press(key).defaultPrevented);
    const capsLock = ['F', 'P'].map((key) => press(key).defaultPrevented);
    const ranBeforeShift = ran(calls);
    const shifted = ['F', 'P'].map((key) => press(key, document.body, { shiftKey: true }).defaultPrevented);

    expect({ plain, capsLock, ranBeforeShift, shifted, ran: ran(calls) }).toEqual({
      plain: [false, false],
      capsLock: [false, false],
      ranBeforeShift: {},
      shifted: [true, true],
      ran: { onAddEntityToExclusion: 1, onAddPathToExclusion: 1 },
    });
  });

  it('uses the handlers of the latest render', () => {
    const first = handlers();
    const second = handlers();
    const { rerender } = renderHook(({ calls }) => useKeyboard(calls), {
      initialProps: { calls: first },
    });

    rerender({ calls: second });
    press('k');
    expect(first.onPrev).not.toHaveBeenCalled();
    expect(second.onPrev).toHaveBeenCalledTimes(1);
  });

  it('ignores keys while disabled, with a modifier, or typed into a text field', () => {
    const disabled = handlers();
    renderHook(() => useKeyboard(disabled, false));
    press('j');
    expect(disabled.onNext).not.toHaveBeenCalled();
    cleanup();

    const calls = handlers();
    renderHook(() => useKeyboard(calls));
    const input = document.createElement('input');
    document.body.append(input);
    press('j', input);
    press('j', document.body, { ctrlKey: true });
    input.remove();
    expect(calls.onNext).not.toHaveBeenCalled();
  });

  const SHORTCUTS: Array<[string, keyof ReturnType<typeof handlers>]> = [
    ['j', 'onNext'],
    ['ArrowDown', 'onNext'],
    ['k', 'onPrev'],
    ['ArrowUp', 'onPrev'],
    ['b', 'onToggleBookmark'],
    ['/', 'onFocusSearch'],
    ['t', 'onFocusTag'],
    ['d', 'onClearBrushSelection'],
    ['Shift+F', 'onAddEntityToExclusion'],
    ['Shift+P', 'onAddPathToExclusion'],
    ['c', 'onClearSearch'],
    ['Enter', 'onOpenDetail'],
    ['ArrowRight', 'onOpenDetail'],
    ['ArrowLeft', 'onCloseDetail'],
    ['Escape', 'onCloseDetail'],
  ];

  // The names of the handlers that ran, with their call counts.
  const ran = (calls: ReturnType<typeof handlers>) => Object.fromEntries(
    Object.entries(calls)
      .filter(([, handler]) => handler.mock.calls.length > 0)
      .map(([name, handler]) => [name, handler.mock.calls.length]),
  );

  it.each([
    ['the page body', () => document.body],
    ['an event table cell', () => {
      const table = document.createElement('table');
      table.innerHTML = '<tbody><tr tabindex="0"><td><span>C:\\Temp\\a.exe</span></td></tr></tbody>';
      document.body.append(table);
      return table.querySelector('span')!;
    }],
  ])('runs every shortcut from %s', (_, target) => {
    const calls = handlers();
    renderHook(() => useKeyboard(calls));
    const element = target();

    for (const [key, handler] of SHORTCUTS) {
      for (const mock of Object.values(calls)) mock.mockClear();
      press(key, element);
      expect(ran(calls), key).toEqual({ [handler]: 1 });
    }
    element.closest('table')?.remove();
  });

  // The arrow keys that open and close the details and Escape keep their
  // default action (scrolling, closing); the other shortcuts take theirs.
  it('prevents the default action of every shortcut but ArrowRight, ArrowLeft and Escape', () => {
    renderHook(() => useKeyboard(handlers()));

    expect(Object.fromEntries(SHORTCUTS.map(([key]) => [key, press(key).defaultPrevented]))).toEqual({
      j: true,
      ArrowDown: true,
      k: true,
      ArrowUp: true,
      b: true,
      '/': true,
      t: true,
      d: true,
      'Shift+F': true,
      'Shift+P': true,
      c: true,
      Enter: true,
      ArrowRight: false,
      ArrowLeft: false,
      Escape: false,
    });
  });

  it('leaves every other key alone', () => {
    const calls = handlers();
    renderHook(() => useKeyboard(calls));

    // Shift makes a letter upper case: J is not j. f and p alone exclude
    // nothing.
    for (const key of ['J', 'K', 'B', 'T', 'Shift+J', 'f', 'p', 'x', '?', ' ', 'Tab', 'Home', 'End', 'PageDown', 'Backspace', 'Delete']) {
      expect(press(key).defaultPrevented, key).toBe(false);
    }
    expect(ran(calls)).toEqual({});
  });

  // CompactDetailDrawer marks its dialog; while it is open only the shortcuts
  // for the event it shows run, from the dialog and from the page alike.
  it.each([
    ['the page body', () => document.body],
    ['the evidence dialog', () => document.querySelector('[data-evidence-dialog]')!],
  ])('runs only b and t from %s while the evidence dialog is open', (_, target) => {
    const calls = handlers();
    renderHook(() => useKeyboard(calls));
    const dialog = document.createElement('div');
    dialog.setAttribute('data-evidence-dialog', '');
    dialog.tabIndex = -1;
    document.body.append(dialog);

    const prevented: Record<string, boolean> = {};
    for (const [key] of SHORTCUTS) prevented[key] = press(key, target()).defaultPrevented;
    dialog.remove();

    expect(ran(calls)).toEqual({ onToggleBookmark: 1, onFocusTag: 1 });
    expect(Object.keys(prevented).filter((key) => prevented[key])).toEqual(['b', 't']);
  });

  // App marks the filters drawer of narrow screens while it is open; then
  // only the shortcuts for the search box it shows run.
  it.each([
    ['the page body', () => document.body],
    ['the filters drawer', () => document.querySelector('[data-filters-drawer]')!],
  ])('runs only / and c from %s while the filters drawer is open', (_, target) => {
    const calls = handlers();
    renderHook(() => useKeyboard(calls));
    const drawer = document.createElement('section');
    drawer.setAttribute('data-filters-drawer', '');
    drawer.tabIndex = -1;
    document.body.append(drawer);

    const prevented: Record<string, boolean> = {};
    for (const [key] of SHORTCUTS) prevented[key] = press(key, target()).defaultPrevented;
    drawer.remove();

    expect(ran(calls)).toEqual({ onFocusSearch: 1, onClearSearch: 1 });
    expect(Object.keys(prevented).filter((key) => prevented[key])).toEqual(['/', 'c']);
  });

  it('leaves a key that another handler already used', () => {
    const calls = handlers();
    renderHook(() => useKeyboard(calls));
    const takeKey = (event: Event) => event.preventDefault();
    document.body.addEventListener('keydown', takeKey);

    for (const [key] of SHORTCUTS) press(key);
    document.body.removeEventListener('keydown', takeKey);
    expect(ran(calls)).toEqual({});
  });

  // A focused widget owns Enter, Escape and the arrow keys; the letter
  // shortcuts stay global, so j and k still work after clicking a button.
  it.each([
    ['a button', '<button type="button"><span data-target>Last 30 days</span></button>'],
    ['a link', '<a data-target href="#refs">Refs</a>'],
    ['a summary', '<details><summary data-target>Raw event</summary></details>'],
    ['a timeline bucket', '<div data-target role="button" tabindex="0" aria-label="2024-01-10 UTC, 3 timeline points"></div>'],
    ['a tab', '<div data-target role="tab" tabindex="0">Comments</div>'],
    ['a slider', '<div data-target role="slider" tabindex="0" aria-valuenow="5"></div>'],
    ['a separator', '<div data-target role="separator" tabindex="0" aria-valuenow="120"></div>'],
  ])('leaves Enter, Escape and the arrow keys to %s', (_, html) => {
    const calls = handlers();
    renderHook(() => useKeyboard(calls));
    const host = document.createElement('div');
    host.innerHTML = html;
    document.body.append(host);
    const widget = host.querySelector('[data-target]')!;

    for (const key of ['Enter', 'Escape', 'ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight']) {
      expect(press(key, widget).defaultPrevented, key).toBe(false);
    }
    press('j', widget);
    host.remove();
    expect(ran(calls)).toEqual({ onNext: 1 });
  });

  // An open menu keeps every key: the event menu's b, t, Shift+F and Shift+P
  // act on the event it opened on, and j or k would move the selection
  // behind it.
  it.each([
    ['a menu item', '<div role="menu"><div data-target role="menuitem" tabindex="-1">Copy value</div></div>'],
    ['the menu itself', '<div data-target role="menu" tabindex="-1"><div tabindex="-1"></div></div>'],
  ])('leaves every key to %s', (_, html) => {
    const calls = handlers();
    renderHook(() => useKeyboard(calls));
    const host = document.createElement('div');
    host.innerHTML = html;
    document.body.append(host);
    const widget = host.querySelector('[data-target]')!;

    for (const [key] of SHORTCUTS) {
      expect(press(key, widget).defaultPrevented, key).toBe(false);
    }
    host.remove();
    expect(ran(calls)).toEqual({});
  });
});
