// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it } from 'vitest';
import type { ScenarioInfo, ScenarioLimits } from '../api/types';
import { theme } from '../theme';
import { ScenarioOverview } from './ScenarioOverview';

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

afterEach(() => {
  cleanup();
});

function renderOverview(limits: ScenarioLimits) {
  const scenario: ScenarioInfo = {
    path: 'scenarios/cap.yaml',
    name: 'Cap',
    description: 'Discovery cap',
    version: '1',
    steps: 0,
    goal_count: 0,
    annotation_context: 'all',
    limits,
  };
  return render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <ScenarioOverview scenario={scenario} />
    </MantineProvider>,
  );
}

// The text of the limit tile labelled label: its value, or "Default".
function limitTile(label: string): string | null {
  return screen.getByText(label).parentElement?.textContent ?? null;
}

describe('ScenarioOverview', () => {
  it('shows the discovery cap the scenario declares', () => {
    renderOverview({ max_total_actions: 10, max_todos: 2500 } as ScenarioLimits);

    expect(limitTile('Max todos')).toBe('Max todos2500');
  });

  it('shows the default discovery cap when the scenario declares none', () => {
    renderOverview({ max_total_actions: 10 });

    expect(limitTile('Max todos')).toBe('Max todosDefault');
  });
});
