// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { theme } from '../theme';
import { AppErrorBoundary } from './AppErrorBoundary';
import { KeyboardHints } from './KeyboardHints';

const VISITS_KEY = 'thor-lens:keyboard-hint-visits:v1';
const COLLAPSED_KEY = 'thor-lens:keyboard-hints-collapsed:v1';
const SESSION_KEY = 'thor-lens:keyboard-hints-session-counted:v1';

// Whether the primary pointer is a finger, as on a phone or a tablet.
let coarsePointer = false;

beforeAll(() => {
  // Mantine needs browser APIs that jsdom does not implement.
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    value: (query: string) => ({
      matches: query === '(pointer: coarse)' && coarsePointer,
      media: query,
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    }),
  });
});

beforeEach(() => {
  coarsePointer = false;
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

// The app wraps everything in AppErrorBoundary, so an exception here replaces
// the whole page with its error screen.
function renderHints() {
  return render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <AppErrorBoundary>
        <KeyboardHints />
      </AppErrorBoundary>
    </MantineProvider>,
  );
}

const shown = () => Boolean(screen.queryByRole('button', { name: 'Collapse keyboard shortcuts' }));
const collapsed = () => Boolean(screen.queryByRole('button', { name: 'Show keyboard shortcuts' }));

// Each hint as its reader sees it: the keys and the label.
const hints = () => [...new Set([...document.querySelectorAll('kbd')].map((key) => key.parentElement!))]
  .map((hint) => [...hint.children].map((part) => part.textContent).join(' '));

describe('KeyboardHints', () => {
  it('shows the main timeline shortcuts', () => {
    renderHints();
    expect(hints()).toEqual([
      '↑ / ↓ nav',
      'b bookmark',
      't tag',
      'Shift+F exclude',
      'Shift+P excl. path',
      // d clears the time range of the histogram, not the selected event.
      'd clear range',
      'c clear search',
      '/ search',
    ]);
  });

  it('counts one visit per browser session', () => {
    renderHints();
    expect(shown()).toBe(true);
    expect(window.localStorage.getItem(VISITS_KEY)).toBe('1');
    expect(window.sessionStorage.getItem(SESSION_KEY)).toBe('true');

    // Another mount in the same session does not count.
    cleanup();
    renderHints();
    expect(window.localStorage.getItem(VISITS_KEY)).toBe('1');
  });

  it('counts each browser session and collapses on the third visit', () => {
    const visits: Array<{ count: string | null; collapsed: boolean }> = [];
    for (let session = 0; session < 3; session += 1) {
      // A new browser session starts with empty session storage.
      window.sessionStorage.clear();
      renderHints();
      visits.push({ count: window.localStorage.getItem(VISITS_KEY), collapsed: collapsed() });
      cleanup();
    }

    expect(visits).toEqual([
      { count: '1', collapsed: false },
      { count: '2', collapsed: false },
      { count: '3', collapsed: true },
    ]);
  });

  it('shows neither the hints nor their toggle on a touch screen', () => {
    coarsePointer = true;
    renderHints();
    expect(shown()).toBe(false);
    expect(collapsed()).toBe(false);
    expect(document.querySelector('kbd')).toBeNull();
  });

  it('hides the collapsed toggle on a touch screen too', () => {
    coarsePointer = true;
    window.localStorage.setItem(COLLAPSED_KEY, 'true');
    renderHints();
    expect(collapsed()).toBe(false);
  });

  it('wraps the hints within the viewport', () => {
    renderHints();
    let bar = screen.getByRole('button', { name: 'Collapse keyboard shortcuts' }).parentElement;
    while (bar && bar.style.position !== 'fixed') bar = bar.parentElement;
    expect(bar?.style.maxWidth).toBe('calc(100vw - 16px)');
    expect(bar?.querySelector('.mantine-Group-root')?.getAttribute('style')).toContain('--group-wrap: wrap');
  });

  it('stays collapsed once collapsed', () => {
    window.localStorage.setItem(COLLAPSED_KEY, 'true');
    renderHints();
    expect(collapsed()).toBe(true);
    expect(shown()).toBe(false);
  });

  it('shows the hints without counting a visit when session storage is blocked', () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    // Browsers that block site data throw on the property access itself.
    vi.spyOn(window, 'sessionStorage', 'get').mockImplementation(() => {
      throw new DOMException('Access is denied for this document.', 'SecurityError');
    });

    renderHints();
    expect(screen.queryByText('Something went wrong')).toBeNull();
    expect(shown()).toBe(true);
    // useLocalStorage stores its default; the visit itself is not counted.
    expect(window.localStorage.getItem(VISITS_KEY)).toBe('0');
  });

  it('shows the hints when session storage refuses the write', () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(function setItem(this: Storage) {
      if (this === window.sessionStorage) {
        throw new DOMException('The quota has been exceeded.', 'QuotaExceededError');
      }
    });

    renderHints();
    expect(screen.queryByText('Something went wrong')).toBeNull();
    expect(shown()).toBe(true);
    expect(window.sessionStorage.getItem(SESSION_KEY)).toBeNull();
  });
});
