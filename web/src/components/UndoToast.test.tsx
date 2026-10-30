// @vitest-environment jsdom
import type { ComponentProps } from 'react';
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { theme } from '../theme';
import { UndoToast } from './UndoToast';

beforeAll(() => {
  // Mantine needs browser APIs that jsdom does not implement.
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    value: (query: string) => ({
      matches: false,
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
  vi.useFakeTimers();
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

function renderToast(props: Omit<ComponentProps<typeof UndoToast>, 'id'>) {
  return render(
    <MantineProvider theme={theme} env="test">
      <UndoToast id={1} {...props} />
    </MantineProvider>,
  );
}

describe('UndoToast', () => {
  it('offers an Undo and dismisses itself after six seconds', () => {
    const onDismiss = vi.fn();
    renderToast({ message: 'Tag “dropper” added', onUndo: async () => {}, onDismiss });

    expect({
      status: screen.getByRole('status').textContent?.includes('Tag “dropper” added'),
      undo: Boolean(screen.queryByRole('button', { name: 'Undo' })),
      alerts: screen.queryAllByRole('alert').length,
    }).toEqual({ status: true, undo: true, alerts: 0 });
    act(() => { vi.advanceTimersByTime(5999); });
    expect(onDismiss).not.toHaveBeenCalled();
    act(() => { vi.advanceTimersByTime(1); });
    expect(onDismiss).toHaveBeenCalledTimes(1);
  });

  // A failed write must not go unnoticed: it stays until it is dismissed.
  it('reports a failure as an alert without an Undo until it is dismissed', () => {
    const onDismiss = vi.fn();
    renderToast({ message: 'Tags could not be cleared: API error: 500', onDismiss });

    act(() => { vi.advanceTimersByTime(60_000); });
    expect({
      alert: screen.getByRole('alert').textContent?.includes('Tags could not be cleared: API error: 500'),
      undo: screen.queryByRole('button', { name: 'Undo' }),
      dismissed: onDismiss.mock.calls.length,
    }).toEqual({ alert: true, undo: null, dismissed: 0 });

    fireEvent.click(screen.getByRole('button', { name: 'Dismiss notification' }));
    expect(onDismiss).toHaveBeenCalledTimes(1);
  });
});
