// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AgentRun, AgentRunLimits } from '../api/types';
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

// A run of a scenario with a token budget, as the server records it.
const limits = {
  max_runtime_seconds: 14_400,
  max_llm_calls: 400,
  max_llm_tokens: 3_000_000,
  max_actions: 4500,
  max_steps: 1440,
  max_depth: 4,
} as AgentRunLimits;

function budgetRun(totalTokens: number): AgentRun {
  return {
    run_id: 'run-budget',
    scenario_name: 'Persistence sweep',
    scenario_path: 'built-in/persistence-sweep.yaml',
    status: 'completed',
    started_at: '2026-08-28T09:13:15Z',
    completed_at: '2026-08-28T09:51:04Z',
    dry_run: false,
    limits,
    stats: {
      events_analyzed: 106,
      tags_applied: 33,
      comments_added: 12,
      bookmarks_set: 0,
      llm_calls: 212,
      http_requests: 212,
      input_tokens: totalTokens - 61_910,
      output_tokens: 61_910,
      total_tokens: totalTokens,
      mcp_calls: 900,
      todos_processed: 123,
      todos_skipped: 0,
      todos_failed: 0,
      steps_taken: 129,
      max_depth_reached: 4,
    },
  };
}

beforeEach(() => {
  vi.stubGlobal('fetch', vi.fn(async () => new Response('{}', { status: 404 })));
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

describe('AgentRunCard token budget', () => {
  it('shows the tokens used against the run token budget', () => {
    renderCard(budgetRun(1_225_978));
    const counters = screen.getByRole('group', { name: 'Run budget' });
    expect(within(counters).getByText('1.2 M / 3.0 M')).toBeTruthy();
    expect(within(counters).getByText('212 / 400')).toBeTruthy();
  });

  it('shows the tokens alone for a run recorded without a token budget', () => {
    const run = budgetRun(1_225_978);
    run.limits = { ...limits, max_llm_tokens: 0 } as AgentRunLimits;
    renderCard(run);
    const counters = screen.getByRole('group', { name: 'Run budget' });
    expect(within(counters).getByText('1.2 M')).toBeTruthy();
  });
});
