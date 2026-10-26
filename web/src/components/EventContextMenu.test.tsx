// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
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
  const { container } = render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <EventContextMenu event={event} position={{ x: 40, y: 60 }} {...handlers} />
    </MantineProvider>,
  );
  return { ...handlers, container };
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
    expect(items()).toEqual(['Based on location', 'Based on time', 'Filename: payload.exe']);
  });

  it('disables the pivots an event has no value for', () => {
    renderMenu({ ...EVENT, object_type: 'mutex', entity: 'PendingRenameMutex' });
    expect(items()).toEqual(['Based on location (disabled)', 'Based on time', 'Based on element (no data) (disabled)']);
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
