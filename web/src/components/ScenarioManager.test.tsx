// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { theme } from '../theme';
import { ScenarioManager } from './ScenarioManager';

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

function scenario(name: string, path: string) {
  return {
    name,
    path,
    description: `${name} scenario`,
    version: '1.0',
    goal_count: 1,
    annotation_context: 'all',
  };
}

beforeEach(() => {
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), window.location.href);
    const body = url.pathname === '/api/agents/scenarios'
      ? { scenarios: [scenario('Triage', 'triage.yaml'), scenario('Hunt', 'hunt.yaml')], directory: 'scenarios', count: 2, errors: [] }
      : { path: url.searchParams.get('path'), content: 'name: scenario\n' };
    return new Response(JSON.stringify(body), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    });
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe('ScenarioManager', () => {
  it('marks the selected scenario as the current one', async () => {
    render(
      <MantineProvider theme={theme} env="test">
        <ScenarioManager />
      </MantineProvider>,
    );
    const triage = await screen.findByRole('button', { name: /^Triage/ });
    const hunt = screen.getByRole('button', { name: /^Hunt/ });
    await waitFor(() => expect(triage.getAttribute('aria-current')).toBe('true'));
    expect(hunt.getAttribute('aria-current')).toBeNull();

    fireEvent.click(hunt);
    await waitFor(() => expect(hunt.getAttribute('aria-current')).toBe('true'));
    expect(triage.getAttribute('aria-current')).toBeNull();
  });
});
