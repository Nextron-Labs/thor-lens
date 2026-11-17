// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest';
import type { EventSummary } from '../api/types';
import { DEFAULT_FILTERS } from '../hooks/useAppState';
import { theme } from '../theme';
import { EventTable } from './EventTable';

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
  window.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
  Element.prototype.scrollIntoView = () => {};
});

beforeEach(() => {
  window.localStorage.clear();
  window.localStorage.setItem('thor-lens:table-columns:v3:case', JSON.stringify(['score', 'time', 'title']));
  window.localStorage.setItem(
    'thor-lens:table-recommended-columns:v2:case',
    JSON.stringify(['multi-host', 'semantic-time', 'observation', 'standard-log', 'multi-host-compact']),
  );
});

afterEach(cleanup);

const EVENTS: EventSummary[] = Array.from({ length: 500 }, (_, index) => ({
  event_id: `event-${index}`,
  ts: new Date(Date.UTC(2024, 2, 1, 0, 0, index)).toISOString(),
  ts_precision: 'second',
  object_type: 'file',
  time_kind: 'MODIFIED',
  title: `Event ${index}`,
  entity: `C:\\Temp\\${index}.exe`,
  score: 0,
}));

function table(selectedEventId: string | null) {
  const noop = () => {};
  return (
    <MantineProvider theme={theme} env="test">
      <EventTable
        events={EVENTS}
        selectedEventId={selectedEventId}
        loading={false}
        loadingMore={false}
        hasMore={false}
        filters={DEFAULT_FILTERS}
        sortMode="time-asc"
        exclusionFilters={[]}
        onSelectEvent={noop}
        onLoadMore={noop}
        onSortModeChange={noop}
        caseStorageKey="case"
        multiHost={false}
        comparedHostnames={[]}
        hostnameAvailable={false}
        semanticTimeAvailable={false}
        recordRoleSemanticsAvailable={false}
        observationTimeAvailable={false}
        observationFocused={false}
        standardLog={false}
      />
    </MantineProvider>
  );
}

const shownTitles = () => screen.getAllByRole('row').slice(1)
  .map((row) => row.querySelector('td:last-child')?.textContent);

// jsdom has no layout: the viewport says how high it is and where it is
// scrolled to.
function scrollTo(scrollTop: number, clientHeight = 600) {
  const viewport = screen.getByRole('table', { name: 'Evidence' }).closest<HTMLElement>('.mantine-ScrollArea-viewport')!;
  Object.defineProperty(viewport, 'clientHeight', { configurable: true, value: clientHeight });
  Object.defineProperty(viewport, 'scrollHeight', { configurable: true, value: 100_000 });
  Object.defineProperty(viewport, 'scrollTop', { configurable: true, writable: true, value: scrollTop });
  fireEvent.scroll(viewport);
}

// A loaded runner takes longer than Vitest's 5 s default for these renders.
describe('EventTable window', { timeout: 15_000 }, () => {
  it('renders only the rows near the viewport of 500 loaded rows', () => {
    render(table(null));

    const titles = shownTitles();
    expect(titles[0]).toBe('Event 0');
    expect(titles.length).toBeLessThan(100);
    // The rows left out keep their height, and are no rows to assistive
    // technology.
    const spacer = document.querySelector<HTMLElement>('tbody tr[aria-hidden="true"]');
    expect(spacer?.style.height).toMatch(/^\d+px$/);
  });

  it('moves the window with the scroll position', () => {
    render(table(null));

    scrollTo(300 * 29);

    const titles = shownTitles();
    expect(titles).toContain('Event 300');
    expect(titles).not.toContain('Event 0');
    expect(titles.length).toBeLessThan(100);
  });

  it('keeps the selected row, and the keyboard on it, across the window edge', () => {
    const { rerender } = render(table('event-0'));
    const first = screen.getByText('Event 0').closest('tr')!;
    first.focus();

    // The selection moves past the rendered rows, as j does at the edge.
    for (const index of [1, 2, 120, 450]) {
      rerender(table(`event-${index}`));
      const selected = screen.getByText(`Event ${index}`).closest('tr')!;
      expect(selected.getAttribute('aria-current')).toBe('true');
      expect(document.activeElement).toBe(selected);
    }
    // Scrolled away, the selected row stays rendered and focused.
    scrollTo(0);
    expect(shownTitles()).toContain('Event 450');
    expect(document.activeElement?.textContent).toContain('Event 450');
  });
});
