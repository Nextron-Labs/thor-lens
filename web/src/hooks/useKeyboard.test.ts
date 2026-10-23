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

  const press = (key: string, target: Element = document.body, init: KeyboardEventInit = {}) => {
    const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...init });
    target.dispatchEvent(event);
    return event;
  };

  it('runs the shortcut for a key and stops listening once unmounted', () => {
    const calls = handlers();
    const { unmount } = renderHook(() => useKeyboard(calls));

    expect(press('j').defaultPrevented).toBe(true);
    press('p');
    expect(calls.onNext).toHaveBeenCalledTimes(1);
    expect(calls.onAddPathToExclusion).toHaveBeenCalledTimes(1);

    unmount();
    press('j');
    expect(calls.onNext).toHaveBeenCalledTimes(1);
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
});
