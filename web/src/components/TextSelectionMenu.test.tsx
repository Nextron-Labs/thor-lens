// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import { theme } from '../theme';
import { TextSelectionMenu } from './TextSelectionMenu';

const PATH = 'C:\\Temp\\payload.exe';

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
  window.getSelection()?.removeAllRanges();
  delete (navigator as { clipboard?: unknown }).clipboard;
  cleanup();
  vi.restoreAllMocks();
});

function renderPage() {
  const handlers = { onAddToExclusion: vi.fn(), onSearchFor: vi.fn() };
  const { container } = render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <p>{PATH}</p>
      <p>Unselected text</p>
      {/* Like a table row or the evidence details, which open the event menu. */}
      <p onContextMenu={(event) => event.preventDefault()}>Evidence row</p>
      <TextSelectionMenu {...handlers} />
    </MantineProvider>,
  );
  return { ...handlers, container };
}

function select(text: string) {
  const range = document.createRange();
  range.selectNodeContents(screen.getByText(text));
  const selection = window.getSelection()!;
  selection.removeAllRanges();
  selection.addRange(range);
}

// A right-click on the selected text at (100, 50).
function openMenu() {
  select(PATH);
  return fireEvent.contextMenu(screen.getByText(PATH), { clientX: 100, clientY: 50 });
}

const menu = () => screen.queryByRole('menu');
const selectedText = () => window.getSelection()?.toString() ?? '';

describe('TextSelectionMenu', () => {
  it('replaces the native menu on a right-click with selected text', () => {
    const { container } = renderPage();

    const nativeMenuShown = openMenu();

    const anchor = container.querySelector<HTMLElement>('[style*="position: fixed"]');
    expect({
      nativeMenuShown,
      left: anchor?.style.left,
      top: anchor?.style.top,
      transform: anchor?.style.transform,
      label: within(menu()!).getByText(`"${PATH}"`).textContent,
      items: within(menu()!).getAllByRole('menuitem').map((item) => item.textContent),
    }).toEqual({
      nativeMenuShown: false,
      left: '100px',
      top: '58px',
      transform: 'translateX(-50%)',
      label: `"${PATH}"`,
      // A saved exclusion hides rows in every view: its items come last,
      // below what only reads the selection.
      items: ['Search for this', 'Copy string', 'Add to exclusion filters', 'Add parent path to exclusions'],
    });
  });

  it('leaves a right-click without selected text to the browser', () => {
    renderPage();
    openMenu();
    window.getSelection()?.removeAllRanges();

    const nativeMenuShown = fireEvent.contextMenu(screen.getByText('Unselected text'));

    expect({ nativeMenuShown, menu: menu() }).toEqual({ nativeMenuShown: true, menu: null });
  });

  it('leaves a right-click on selected text to an element that opens its own menu', () => {
    renderPage();
    select('Evidence row');

    fireEvent.contextMenu(screen.getByText('Evidence row'));

    expect(menu()).toBeNull();
  });

  it('closes when an element opens its own menu', () => {
    renderPage();
    openMenu();

    fireEvent.contextMenu(screen.getByText('Evidence row'));

    expect(menu()).toBeNull();
  });

  it.each<[string, (handlers: ReturnType<typeof renderPage>) => unknown[][]]>([
    ['Add to exclusion filters', ({ onAddToExclusion }) => onAddToExclusion.mock.calls],
    ['Add parent path to exclusions', ({ onAddToExclusion }) => onAddToExclusion.mock.calls],
    ['Search for this', ({ onSearchFor }) => onSearchFor.mock.calls],
  ])('"%s" acts on the selected text and closes the menu', (name, calls) => {
    const handlers = renderPage();
    openMenu();

    fireEvent.click(screen.getByRole('menuitem', { name }));

    expect({ calls: calls(handlers), menu: menu(), selection: selectedText() }).toEqual({
      calls: [{
        'Add to exclusion filters': [PATH, 'entity'],
        'Add parent path to exclusions': ['C:\\Temp\\', 'path'],
        'Search for this': [PATH],
      }[name]],
      menu: null,
      selection: '',
    });
  });

  it('"Copy string" copies the selected text and closes the menu', async () => {
    const writes: string[] = [];
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: async (text: string) => { writes.push(text); } },
      configurable: true,
    });
    renderPage();
    openMenu();

    fireEvent.click(screen.getByRole('menuitem', { name: 'Copy string' }));

    await waitFor(() => expect(menu()).toBeNull());
    expect({ writes, selection: selectedText() }).toEqual({ writes: [PATH], selection: '' });
  });

  // jsdom has no navigator.clipboard, so the write throws.
  it('keeps the menu open with a message when the copy fails', async () => {
    renderPage();
    openMenu();

    fireEvent.click(screen.getByRole('menuitem', { name: 'Copy string' }));

    expect((await within(menu()!).findByRole('alert')).textContent).toMatch(/^Could not copy automatically/);
  });

  it('closes on Escape', async () => {
    renderPage();
    openMenu();

    fireEvent.keyDown(menu()!, { key: 'Escape' });

    await waitFor(() => expect(menu()).toBeNull());
  });
});
