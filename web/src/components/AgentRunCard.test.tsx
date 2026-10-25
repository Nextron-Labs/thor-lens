// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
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

const run: AgentRun = {
  run_id: 'run-1',
  scenario_name: 'Triage',
  scenario_path: 'triage.yaml',
  status: 'completed',
  started_at: '2026-08-05T10:00:00Z',
  completed_at: '2026-08-05T10:30:00Z',
  dry_run: true,
};

let deleteAnswer: Response;
let requests: string[];
let alertMessages: string[];

function errorAnswer(status: number, statusText: string, error: string): Response {
  return new Response(JSON.stringify({ error }), {
    status,
    statusText,
    headers: { 'Content-Type': 'application/json' },
  });
}

beforeEach(() => {
  requests = [];
  alertMessages = [];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    requests.push(`${(init.method ?? 'GET').toUpperCase()} ${String(input)}`);
    return deleteAnswer;
  }));
  vi.stubGlobal('confirm', vi.fn(() => true));
  vi.stubGlobal('alert', vi.fn((message: string) => {
    alertMessages.push(message);
  }));
  vi.spyOn(console, 'error').mockImplementation(() => {});
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

async function deleteRun(): Promise<() => void> {
  const onDelete = vi.fn();
  render(
    <MantineProvider theme={theme} env="test">
      <AgentRunCard run={run} onDelete={onDelete} />
    </MantineProvider>,
  );
  fireEvent.click(screen.getByRole('button', { name: 'Delete run' }));
  await waitFor(() => expect(requests).toEqual(['DELETE /api/agents/runs/run-1']));
  return onDelete;
}

describe('AgentRunCard delete', () => {
  it('removes a run that was deleted elsewhere first', async () => {
    // Another tab deleted the run; the server no longer knows it.
    deleteAnswer = errorAnswer(404, 'Not Found', 'run not found: run-1');
    const onDelete = await deleteRun();
    await waitFor(() => expect(onDelete).toHaveBeenCalledTimes(1));
    expect(alertMessages).toEqual([]);
  });

  it('reports a failed delete', async () => {
    deleteAnswer = errorAnswer(500, 'Internal Server Error', 'failed to delete run: disk I/O error');
    const onDelete = await deleteRun();
    await waitFor(() => expect(alertMessages).toEqual(['Failed to delete agent run. Please try again.']));
    expect(onDelete).not.toHaveBeenCalled();
  });

  it('reports a 404 that is not about the run', async () => {
    // A server without the agent routes answers 404 for every agent request.
    deleteAnswer = errorAnswer(404, 'Not Found', 'API endpoint not found');
    const onDelete = await deleteRun();
    await waitFor(() => expect(alertMessages).toEqual(['Failed to delete agent run. Please try again.']));
    expect(onDelete).not.toHaveBeenCalled();
  });
});
