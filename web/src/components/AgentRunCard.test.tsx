// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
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
let answers: Map<string, () => Response>;
let requests: string[];
let alertMessages: string[];

function jsonAnswer(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { 'Content-Type': 'application/json' },
  });
}

function errorAnswer(status: number, statusText: string, error: string): Response {
  return new Response(JSON.stringify({ error }), {
    status,
    statusText,
    headers: { 'Content-Type': 'application/json' },
  });
}

function progress(controlState: string) {
  return {
    control_state: controlState,
    total_discovered: 0,
    processed: 0,
    pending: 0,
    skipped: 0,
    failed: 0,
    current_todo: '',
  };
}

beforeEach(() => {
  requests = [];
  alertMessages = [];
  answers = new Map();
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    const request = `${(init.method ?? 'GET').toUpperCase()} ${String(input)}`;
    requests.push(request);
    return answers.get(request.split('?')[0])?.() ?? deleteAnswer;
  }));
  vi.stubGlobal('confirm', vi.fn(() => true));
  vi.stubGlobal('alert', vi.fn((message: string) => {
    alertMessages.push(message);
  }));
  vi.spyOn(console, 'error').mockImplementation(() => {});
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

function renderCard(props: Partial<React.ComponentProps<typeof AgentRunCard>> & { run: AgentRun }) {
  render(
    <MantineProvider theme={theme} env="test">
      <AgentRunCard {...props} />
    </MantineProvider>,
  );
}

// Opens the delete dialog and confirms it there.
async function deleteRun(): Promise<() => void> {
  const onDelete = vi.fn();
  renderCard({ run, onDelete });
  fireEvent.click(screen.getByRole('button', { name: 'Delete run' }));
  const dialog = screen.getByRole('dialog', { name: 'Delete this agent run?' });
  fireEvent.click(within(dialog).getByRole('button', { name: 'Delete run' }));
  await waitFor(() => expect(requests).toEqual(['DELETE /api/agents/runs/run-1']));
  return onDelete;
}

describe('AgentRunCard delete', () => {
  it('asks in a dialog, not a browser prompt, before it deletes', () => {
    const onDelete = vi.fn();
    renderCard({ run, onDelete });
    fireEvent.click(screen.getByRole('button', { name: 'Delete run' }));

    const dialog = screen.getByRole('dialog', { name: 'Delete this agent run?' });
    expect(within(dialog).getByText('Triage')).toBeTruthy();
    expect(within(dialog).getByText('run-1')).toBeTruthy();
    expect(within(dialog).getByText('This action cannot be undone.')).toBeTruthy();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));

    expect(screen.queryByRole('dialog')).toBeNull();
    expect(requests).toEqual([]);
    expect(onDelete).not.toHaveBeenCalled();
    expect(confirm).not.toHaveBeenCalled();
  });

  it('warns that the annotations of a run that was not undone remain', () => {
    renderCard({ run: { ...run, dry_run: false } });
    fireEvent.click(screen.getByRole('button', { name: 'Delete run' }));
    expect(within(screen.getByRole('dialog')).getByText(
      'This deletes only the run history. Its case annotations will remain. Use “Undo run changes” first if you also want to clean up the case.',
    )).toBeTruthy();
  });

  it('removes a run that was deleted elsewhere first', async () => {
    // Another tab deleted the run; the server no longer knows it.
    deleteAnswer = errorAnswer(404, 'Not Found', 'run not found: run-1');
    const onDelete = await deleteRun();
    await waitFor(() => expect(onDelete).toHaveBeenCalledTimes(1));
    expect(alertMessages).toEqual([]);
  });

  it('reports a failed delete in the dialog', async () => {
    deleteAnswer = errorAnswer(500, 'Internal Server Error', 'failed to delete run: disk I/O error');
    const onDelete = await deleteRun();
    const dialog = screen.getByRole('dialog', { name: 'Delete this agent run?' });
    await waitFor(() => expect(within(dialog).getByRole('alert').textContent)
      .toBe('Failed to delete agent run. Please try again.'));
    expect(alertMessages).toEqual([]);
    expect(onDelete).not.toHaveBeenCalled();
  });

  it('reports a 404 that is not about the run', async () => {
    // A server without the agent routes answers 404 for every agent request.
    deleteAnswer = errorAnswer(404, 'Not Found', 'API endpoint not found');
    const onDelete = await deleteRun();
    const dialog = screen.getByRole('dialog', { name: 'Delete this agent run?' });
    await waitFor(() => expect(within(dialog).getByRole('alert').textContent)
      .toBe('Failed to delete agent run. Please try again.'));
    expect(alertMessages).toEqual([]);
    expect(onDelete).not.toHaveBeenCalled();
  });
});

describe('AgentRunCard undo', () => {
  const recordedRun: AgentRun = {
    ...run,
    dry_run: false,
    stats: {
      events_analyzed: 40,
      tags_applied: 3,
      comments_added: 1,
      bookmarks_set: 2,
      llm_calls: 5,
    },
  };

  const emptyPreview = {
    run_id: 'run-1',
    result: {
      run_id: 'run-1',
      assessments_reverted: 0,
      tags_removed: 0,
      tags_preserved: 0,
      comments_removed: 0,
      bookmarks_removed: 0,
      bookmarks_restored: 0,
      bookmarks_preserved: 0,
      skipped: 0,
    },
    lane_exits: {},
  };
  beforeEach(() => {
    answers.set('GET /api/agents/runs/run-1/revert-preview', () => jsonAnswer(emptyPreview));
  });

  function openUndoDialog(onAnnotationsReverted = vi.fn()) {
    renderCard({ run: recordedRun, onAnnotationsReverted });
    fireEvent.click(screen.getByRole('button', { name: 'Undo run changes' }));
    return screen.getByRole('dialog', { name: 'Undo this run’s changes to the case?' });
  }

  it('lists the exclusion filters an undo withdraws only when the run saved some', async () => {
    answers.set('POST /api/agents/runs/run-1/revert-annotations', () => jsonAnswer({
      status: 'completed',
      result: {
        run_id: 'run-1',
        assessments_reverted: 0,
        tags_removed: 1,
        tags_preserved: 0,
        comments_removed: 0,
        bookmarks_removed: 0,
        bookmarks_restored: 0,
        bookmarks_preserved: 0,
        exclusion_filters_removed: 2,
        skipped: 0,
      },
    }));
    const dialog = openUndoDialog(vi.fn());
    await waitFor(() => expect(within(dialog).getByText('Case view: no event changes its lane.')).toBeTruthy());
    expect(within(dialog).queryByText(/Exclusion filters/)).toBeNull();

    fireEvent.click(within(dialog).getByRole('button', { name: 'Undo run changes' }));
    const result = await screen.findByRole('dialog', { name: 'Run changes undone' });
    expect(within(result).getAllByRole('listitem').map((item) => item.textContent)).toContain(
      'Exclusion filters: 2 removed',
    );
  });

  it('asks in a dialog and shows the result there', async () => {
    answers.set('POST /api/agents/runs/run-1/revert-annotations', () => jsonAnswer({
      status: 'partial',
      result: {
        run_id: 'run-1',
        assessments_reverted: 4,
        tags_removed: 2,
        tags_preserved: 1,
        comments_removed: 1,
        bookmarks_removed: 1,
        bookmarks_restored: 1,
        bookmarks_preserved: 0,
        skipped: 1,
      },
    }));
    const onAnnotationsReverted = vi.fn();
    const dialog = openUndoDialog(onAnnotationsReverted);
    await waitFor(() => expect(within(dialog).getByText('Case view: no event changes its lane.')).toBeTruthy());
    expect(requests).toEqual(['GET /api/agents/runs/run-1/revert-preview']);

    fireEvent.click(within(dialog).getByRole('button', { name: 'Undo run changes' }));
    await waitFor(() => expect(onAnnotationsReverted).toHaveBeenCalledTimes(1));

    // A partial undo is reported with the card badge's words.
    const result = screen.getByRole('dialog', { name: 'Undo incomplete' });
    expect(within(result).getAllByRole('listitem').map((item) => item.textContent)).toEqual([
      'Tags: 2 removed, 1 kept (shared or older)',
      'Comments: 1 removed',
      'Bookmarks: 1 removed, 1 restored to an earlier label',
      'AI assessments: 4 withdrawn',
    ]);
    expect(within(result).getByText(
      '1 legacy annotation change could not be matched safely and may need manual review.',
    )).toBeTruthy();
    fireEvent.click(within(result).getByRole('button', { name: 'Done' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());

    expect(requests).toEqual([
      'GET /api/agents/runs/run-1/revert-preview',
      'POST /api/agents/runs/run-1/revert-annotations',
    ]);
    expect(confirm).not.toHaveBeenCalled();
    expect(alertMessages).toEqual([]);
  });

  it('says what the undo withdraws, per kind, and that it is final', async () => {
    answers.set('GET /api/agents/runs/run-1/revert-preview', () => jsonAnswer({
      run_id: 'run-1',
      result: {
        run_id: 'run-1',
        assessments_reverted: 7,
        tags_removed: 2,
        tags_preserved: 1,
        comments_removed: 1,
        bookmarks_removed: 1,
        bookmarks_restored: 1,
        bookmarks_preserved: 0,
        skipped: 0,
      },
      lane_exits: { ai_cleared: 3, actionable: 1 },
    }));
    const dialog = openUndoDialog();

    await waitFor(() => expect(within(dialog).getAllByRole('listitem').map((item) => item.textContent)).toEqual([
      'Tags: 2 removed, 1 kept (shared or older)',
      'Comments: 1 removed',
      'Bookmarks: 1 removed, 1 restored to an earlier label',
      'AI assessments: 7 withdrawn',
    ]));
    expect(within(dialog).getByText('Case view: 3 events leave AI-cleared, 1 event leaves Actionable.')).toBeTruthy();
    expect(within(dialog).getByText('Undoing is final: what it withdraws cannot be restored.')).toBeTruthy();
    expect(requests).toEqual(['GET /api/agents/runs/run-1/revert-preview']);
  });

  it('names a complete undo in the result', async () => {
    answers.set('POST /api/agents/runs/run-1/revert-annotations', () => jsonAnswer({
      status: 'completed',
      result: {
        run_id: 'run-1',
        tags_removed: 3,
        tags_preserved: 0,
        comments_removed: 1,
        bookmarks_removed: 2,
        bookmarks_restored: 0,
        bookmarks_preserved: 0,
        skipped: 0,
      },
    }));
    const dialog = openUndoDialog();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Undo run changes' }));

    const result = await screen.findByRole('dialog', { name: 'Run changes undone' });
    expect(within(result).getByText('Tags: 3 removed')).toBeTruthy();
    expect(within(result).queryByText(/legacy annotation/)).toBeNull();
  });

  it('reports a failed undo in the dialog', async () => {
    answers.set('POST /api/agents/runs/run-1/revert-annotations',
      () => errorAnswer(409, 'Conflict', 'run is still active'));
    const onAnnotationsReverted = vi.fn();
    const dialog = openUndoDialog(onAnnotationsReverted);
    fireEvent.click(within(dialog).getByRole('button', { name: 'Undo run changes' }));

    await waitFor(() => expect(within(dialog).getByRole('alert').textContent)
      .toContain('run is still active'));
    expect(onAnnotationsReverted).not.toHaveBeenCalled();
    expect(alertMessages).toEqual([]);
  });
});

describe('AgentRunCard controls', () => {
  const activeRun: AgentRun = { ...run, status: 'running', completed_at: undefined };

  it('names the pause, stop and details controls of a running run', async () => {
    answers.set('GET /api/agents/runs/run-1/thinking', () => jsonAnswer({ entries: [], count: 0 }));
    answers.set('GET /api/agents/runs/run-1/progress', () => jsonAnswer(progress('running')));
    renderCard({ run: activeRun });

    expect(screen.getByRole('button', { name: 'Pause agent' })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Stop agent' })).toBeTruthy();
    const details = screen.getByRole('button', { name: 'Run details' });
    expect(details.getAttribute('aria-expanded')).toBe('false');
    fireEvent.click(details);
    expect(details.getAttribute('aria-expanded')).toBe('true');
  });

  it('names the resume control of a paused run', async () => {
    answers.set('GET /api/agents/runs/run-1/thinking', () => jsonAnswer({ entries: [], count: 0 }));
    answers.set('GET /api/agents/runs/run-1/progress', () => jsonAnswer(progress('paused')));
    renderCard({ run: activeRun });

    expect(await screen.findByRole('button', { name: 'Resume agent' })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Stop agent' })).toBeTruthy();
  });

  // A stopped run cannot be resumed, so Stop asks first and names what the
  // run has used. Pause, which can be undone, stays one click.
  it('asks before it stops a run, naming its runtime and tokens', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now: new Date('2026-08-05T10:12:30Z') });
    answers.set('GET /api/agents/runs/run-1/thinking', () => jsonAnswer({ entries: [], count: 0 }));
    answers.set('GET /api/agents/runs/run-1/progress', () => jsonAnswer(progress('running')));
    answers.set('POST /api/agents/runs/run-1/stop', () => jsonAnswer({ status: 'ok' }));
    answers.set('POST /api/agents/runs/run-1/pause', () => jsonAnswer({ status: 'ok' }));
    const onStop = vi.fn();
    renderCard({
      run: {
        ...activeRun,
        stats: { events_analyzed: 12, tags_applied: 3, comments_added: 1, bookmarks_set: 0, llm_calls: 9, total_tokens: 48_200 },
      },
      onStop,
    });

    fireEvent.click(screen.getByRole('button', { name: 'Stop agent' }));
    const dialog = screen.getByRole('dialog', { name: 'Stop this agent run?' });
    expect(within(dialog).getByText('Triage')).toBeTruthy();
    expect(within(dialog).getByText('Runtime so far: 12 min 30 s · 48 k tokens · 9 LLM calls')).toBeTruthy();
    expect(within(dialog).getByText(
      'A stopped run cannot be resumed. To continue it later, pause it instead.',
    )).toBeTruthy();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Keep running' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(requests.filter((request) => request.startsWith('POST'))).toEqual([]);

    fireEvent.click(screen.getByRole('button', { name: 'Stop agent' }));
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Stop this agent run?' }))
      .getByRole('button', { name: 'Stop run' }));
    await waitFor(() => expect(onStop).toHaveBeenCalledTimes(1));
    expect(requests.filter((request) => request.startsWith('POST'))).toEqual(['POST /api/agents/runs/run-1/stop']);

    fireEvent.click(screen.getByRole('button', { name: 'Pause agent' }));
    await waitFor(() => expect(requests.filter((request) => request.startsWith('POST')))
      .toEqual(['POST /api/agents/runs/run-1/stop', 'POST /api/agents/runs/run-1/pause']));
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('does not show a paused run that was stopped as paused', async () => {
    answers.set('GET /api/agents/runs/run-1/thinking', () => jsonAnswer({ entries: [], count: 0 }));
    answers.set('GET /api/agents/runs/run-1/progress', () => jsonAnswer(progress('paused')));
    const { rerender } = render(
      <MantineProvider theme={theme} env="test">
        <AgentRunCard run={activeRun} />
      </MantineProvider>,
    );
    expect(await screen.findByRole('button', { name: 'Resume agent' })).toBeTruthy();
    expect(screen.getByText('paused')).toBeTruthy();

    // Stopped elsewhere while paused: the run list now has it cancelled.
    rerender(
      <MantineProvider theme={theme} env="test">
        <AgentRunCard run={{ ...activeRun, status: 'cancelled', completed_at: '2026-08-05T10:20:00Z' }} />
      </MantineProvider>,
    );

    expect(screen.getByText('cancelled')).toBeTruthy();
    expect(screen.queryByText('paused')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Resume agent' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Stop agent' })).toBeNull();
    expect(screen.getByRole('button', { name: 'Delete run' })).toBeTruthy();
  });
});
