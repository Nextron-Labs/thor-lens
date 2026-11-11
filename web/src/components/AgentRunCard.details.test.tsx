// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AgentRun } from '../api/types';
import { theme } from '../theme';
import { AgentRunCard } from './AgentRunCard';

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

beforeEach(() => {
  // The live trace and progress of a running run never answer, so the card
  // shows what it has before its first poll returns.
  vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>(() => {})));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function renderCard(run: AgentRun) {
  render(
    <MantineProvider theme={theme} env="test">
      <AgentRunCard run={run} />
    </MantineProvider>,
  );
}

const texts = (pattern: RegExp) => screen.queryAllByText(pattern).map((element) => element.textContent);

// A worker run has exactly one step, which the run list does not send and
// GET /api/agents/runs/{id} sends for the running runs the page refreshes.
const investigationStep = {
  step_index: 0,
  step_name: 'Dynamic Investigation',
  step_type: 'mission',
  status: 'running',
} as const;

describe('AgentRunCard details', () => {
  it('lists no steps for a finished run', () => {
    renderCard({
      run_id: 'run-1',
      scenario_name: 'Triage',
      scenario_path: 'triage.yaml',
      status: 'completed',
      started_at: '2026-08-05T10:00:00Z',
      completed_at: '2026-08-05T10:30:00Z',
      dry_run: true,
    });
    // The collapsed details stay mounted.
    expect(screen.getByText(/^Started:/)).toBeTruthy();
    expect(screen.getByText(/^Finished:/)).toBeTruthy();
    expect(texts(/^(Steps:|No steps yet)$/)).toEqual([]);
  });

  it('shows no step bar or step list for a running run', () => {
    renderCard({
      run_id: 'run-2',
      scenario_name: 'Triage',
      scenario_path: 'triage.yaml',
      status: 'running',
      started_at: '2026-08-05T10:00:00Z',
      dry_run: true,
      steps: [investigationStep],
    });
    expect(screen.getByText(/^Started:/)).toBeTruthy();
    expect(texts(/Dynamic Investigation|^0 \/ 1$/)).toEqual([]);
  });
});

// The run times read in UTC, labelled, wherever the browser is: here, behind
// UTC. The server sends them in UTC or with the offset of its own zone.
describe('AgentRunCard times', () => {
  beforeEach(() => {
    vi.stubEnv('TZ', 'America/New_York');
  });
  afterEach(() => {
    vi.unstubAllEnvs();
  });

  const finishedRun: AgentRun = {
    run_id: 'run-utc',
    scenario_name: 'Triage',
    scenario_path: 'triage.yaml',
    status: 'completed',
    started_at: '2026-08-28T09:13:16Z',
    completed_at: '2026-08-28T11:55:03+02:00',
    dry_run: true,
  };

  it('shows when the run started and finished in UTC', () => {
    renderCard(finishedRun);
    expect(texts(/^(Started|Finished):/)).toEqual([
      'Started: 2026-08-28 09:13:16 UTC',
      'Finished: 2026-08-28 09:55:03 UTC',
    ]);
  });

  it('shows the time of each trace entry in UTC, with the date on hover', async () => {
    vi.stubGlobal('fetch', vi.fn((input: RequestInfo | URL) => (
      String(input).includes('/agents/runs/run-utc/thinking')
        ? Promise.resolve(new Response(JSON.stringify({
          entries: [{ timestamp: '2026-08-28T01:20:00Z', phase: 'analyzing', summary: 'Looked at an event' }],
        }), { status: 200, headers: { 'Content-Type': 'application/json' } }))
        : new Promise<Response>(() => {})
    )));
    renderCard(finishedRun);
    fireEvent.click(screen.getByRole('button', { name: /Investigation Trace/ }));

    const time = await screen.findByText('01:20:00 UTC');
    expect(time.getAttribute('title')).toBe('2026-08-28 01:20:00 UTC');
  });
});
