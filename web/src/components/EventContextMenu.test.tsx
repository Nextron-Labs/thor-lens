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

const items = () => within(screen.getByRole('menu')).getAllByRole('menuitem')
  .map((item) => `${item.textContent}${item.hasAttribute('data-disabled') ? ' (disabled)' : ''}`);

describe('EventContextMenu', () => {
  it('opens at the pointer with the related-event pivots', () => {
    const { container } = renderMenu();

    const anchor = container.querySelector<HTMLElement>('[style*="position: fixed"]');
    expect({ left: anchor?.style.left, top: anchor?.style.top, transform: anchor?.style.transform })
      .toEqual({ left: '40px', top: '60px', transform: '' });
    expect(within(screen.getByRole('menu')).getByText('Dropped payload')).toBeTruthy();
    expect(items()).toEqual([
      'Based on location', 'Based on time', 'Filename: payload.exe', 'Copy event ID', 'Copy entity',
    ]);
  });

  it('disables the pivots an event has no value for', () => {
    renderMenu({ ...EVENT, object_type: 'mutex', entity: 'PendingRenameMutex' });
    expect(items()).toEqual([
      'Based on location (disabled)', 'Based on time', 'Based on element (no data) (disabled)',
      'Copy event ID', 'Copy entity',
    ]);
  });

  it('disables the entity copy for an event without an entity', () => {
    renderMenu({ ...EVENT, object_type: 'mutex', entity: '' });
    expect(items().slice(-2)).toEqual(['Copy event ID', 'Copy entity (disabled)']);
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
