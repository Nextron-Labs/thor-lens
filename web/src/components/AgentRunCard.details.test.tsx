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

// The trace panel of a card: a finished run's stored trace, loaded when the
// panel opens, and a running run's live log.
describe('AgentRunCard trace panel', () => {
  const finishedRun: AgentRun = {
    run_id: 'run-panel',
    scenario_name: 'Triage',
    scenario_path: 'triage.yaml',
    status: 'completed',
    started_at: '2026-08-05T10:00:00Z',
    completed_at: '2026-08-05T10:30:00Z',
    dry_run: true,
  };

  function answerTrace(answer: () => Response) {
    const requests: string[] = [];
    vi.stubGlobal('fetch', vi.fn((input: RequestInfo | URL) => {
      requests.push(String(input));
      return String(input).includes('/thinking') ? Promise.resolve(answer()) : new Promise<Response>(() => {});
    }));
    return requests;
  }

  function traceAnswer(count: number): Response {
    const entries = Array.from({ length: count }, (_, index) => ({
      sequence: index + 1,
      timestamp: '2026-08-05T10:00:00Z',
      phase: 'analyzing',
      summary: `Step ${index + 1}`,
    }));
    return new Response(JSON.stringify({ entries, count }), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    });
  }

  it('shows the latest 200 entries of a longer stored trace, newest first', async () => {
    const requests = answerTrace(() => traceAnswer(201));
    renderCard(finishedRun);
    fireEvent.click(screen.getByRole('button', { name: 'Investigation Trace' }));

    expect(await screen.findByRole('button', { name: 'Investigation Trace (latest 200 entries)' })).toBeTruthy();
    expect(requests).toEqual(['/api/agents/runs/run-panel/thinking?limit=201']);
    expect(screen.getByText('Showing the latest 200 trace entries.')).toBeTruthy();
    const steps = texts(/^Step \d+$/);
    expect(steps).toHaveLength(200);
    expect([steps[0], steps[199]]).toEqual(['Step 201', 'Step 2']);
  });

  it('counts a complete stored trace and says when it is empty', async () => {
    answerTrace(() => traceAnswer(3));
    renderCard(finishedRun);
    fireEvent.click(screen.getByRole('button', { name: 'Investigation Trace' }));
    expect(await screen.findByRole('button', { name: 'Investigation Trace (3 entries)' })).toBeTruthy();
    expect(screen.queryByText(/Showing the latest/)).toBeNull();
    cleanup();

    answerTrace(() => traceAnswer(0));
    renderCard(finishedRun);
    fireEvent.click(screen.getByRole('button', { name: 'Investigation Trace' }));
    expect(await screen.findByText('No persisted trace entries.')).toBeTruthy();
  });

  it('shows why a stored trace did not load', async () => {
    answerTrace(() => new Response(JSON.stringify({ error: 'status store closed' }), {
      status: 500,
      statusText: 'Internal Server Error',
      headers: { 'Content-Type': 'application/json' },
    }));
    renderCard(finishedRun);
    fireEvent.click(screen.getByRole('button', { name: 'Investigation Trace' }));
    expect(await screen.findByText(/status store closed/)).toBeTruthy();
  });

  it('shows the live log of a running run once it has entries', async () => {
    vi.stubGlobal('fetch', vi.fn((input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes('/thinking')) return Promise.resolve(traceAnswer(2));
      if (url.includes('/progress')) {
        return Promise.resolve(new Response(JSON.stringify({
          control_state: 'running', total_discovered: 0, processed: 0, pending: 0, skipped: 0, failed: 0, current_todo: '',
        }), { status: 200, headers: { 'Content-Type': 'application/json' } }));
      }
      return new Promise<Response>(() => {});
    }));
    renderCard({ ...finishedRun, status: 'running', completed_at: undefined });
    fireEvent.click(await screen.findByRole('button', { name: 'Thinking Log (2 entries)' }));
    expect(texts(/^Step \d+$/)).toEqual(['Step 2', 'Step 1']);
  });
});
