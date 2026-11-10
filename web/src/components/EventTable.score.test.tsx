// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it } from 'vitest';
import type { EventSummary } from '../api/types';
import { DEFAULT_FILTERS } from '../hooks/useAppState';
import { theme } from '../theme';
import { scoreBandColor } from '../utils/thorScore';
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
});

afterEach(cleanup);

function event(score: number): EventSummary {
  return {
    event_id: `event-${score}`,
    ts: '2024-03-01T12:00:00Z',
    ts_precision: 'second',
    object_type: 'file',
    time_kind: 'MODIFIED',
    title: `Score ${score} event`,
    entity: `C:\\Temp\\score-${score}.exe`,
    score,
  };
}

function renderTable(events: EventSummary[]) {
  const noop = () => {};
  render(
    <MantineProvider theme={theme} env="test">
      <EventTable
        events={events}
        selectedEventId={null}
        loading={false}
        loadingMore={false}
        hasMore={false}
        filters={DEFAULT_FILTERS}
        sortMode="score-desc"
        exclusionFilters={[]}
        onSelectEvent={noop}
        onLoadMore={noop}
        onSortModeChange={noop}
        caseStorageKey={null}
        multiHost={false}
        comparedHostnames={[]}
        hostnameAvailable={false}
        semanticTimeAvailable={false}
        recordRoleSemanticsAvailable={false}
        observationTimeAvailable={false}
        observationFocused={false}
        standardLog={false}
      />
    </MantineProvider>,
  );
}

describe('EventTable score column', () => {
  it('colours each score badge by its band and shows a dash for no score', () => {
    const scores = [0, 12, 35, 45, 75, 90];
    renderTable(scores.map(event));
    const scoreCells = scores.map((score) => screen.getByText(`Score ${score} event`).closest('tr')!.querySelector('td')!);
    expect(scoreCells.map((cell) => [cell.textContent, cell.querySelector<HTMLElement>('.mantine-Badge-root')?.style.backgroundColor])).toEqual([
      ['-', undefined],
      ['12', scoreBandColor('unscored', 'css')],
      ['35', scoreBandColor('info', 'css')],
      ['45', scoreBandColor('notice', 'css')],
      ['75', scoreBandColor('warning', 'css')],
      ['90', scoreBandColor('alert', 'css')],
    ]);
  });
});
