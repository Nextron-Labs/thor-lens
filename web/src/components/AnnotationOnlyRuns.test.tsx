// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { useState } from 'react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { theme } from '../theme';
import { AnnotationOnlyRuns } from './AnnotationOnlyRuns';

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

const counts = {
  run_id: 'cli-run-1',
  assessments_reverted: 0,
  tags_removed: 3,
  tags_preserved: 0,
  comments_removed: 1,
  bookmarks_removed: 0,
  bookmarks_restored: 0,
  bookmarks_preserved: 0,
  skipped: 0,
};

let runs: unknown[];
let requests: string[];

function jsonAnswer(body: unknown): Response {
  return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
}

beforeEach(() => {
  requests = [];
  runs = [{ run_id: 'cli-run-1', scenario_id: 'triage', tags: 3, comments: 1, bookmarks: 0, assessments: 0 }];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    const request = `${(init.method ?? 'GET').toUpperCase()} ${String(input)}`;
    requests.push(request);
    switch (request) {
      case 'GET /api/agents/annotation-runs':
        return jsonAnswer({ runs });
      case 'GET /api/agents/runs/cli-run-1/revert-preview':
        return jsonAnswer({ run_id: 'cli-run-1', result: counts, lane_exits: {} });
      case 'POST /api/agents/runs/cli-run-1/revert-annotations':
        runs = [];
        return jsonAnswer({ status: 'completed', result: counts });
      default:
        return new Response(JSON.stringify({ error: `no test route for ${request}` }), { status: 404 });
    }
  }));
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

// Like the Agents page, which loads its runs again after an undo and so
// changes the list's reload key while the result is shown.
function Page({ onAnnotationsReverted }: { onAnnotationsReverted: () => void }) {
  const [reloadKey, setReloadKey] = useState(0);
  return (
    <AnnotationOnlyRuns
      reloadKey={reloadKey}
      onAnnotationsReverted={() => {
        onAnnotationsReverted();
        setReloadKey((key) => key + 1);
      }}
    />
  );
}

describe('AnnotationOnlyRuns', () => {
  it('lists runs without a run record and undoes one', async () => {
    const onAnnotationsReverted = vi.fn();
    render(
      <MantineProvider theme={theme} env="test">
        <Page onAnnotationsReverted={onAnnotationsReverted} />
      </MantineProvider>,
    );

    expect(await screen.findByText('cli-run-1')).toBeTruthy();
    expect(screen.getByText(/Scenario triage · 3 tags · 1 comments · 0 bookmarks/)).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Undo run changes: cli-run-1' }));

    const dialog = screen.getByRole('dialog', { name: 'Undo this run’s changes to the case?' });
    await waitFor(() => expect(within(dialog).getByText('Tags: 3 removed')).toBeTruthy());
    fireEvent.click(within(dialog).getByRole('button', { name: 'Undo run changes' }));

    const result = await screen.findByRole('dialog', { name: 'Run changes undone' });
    expect(within(result).getByText('Comments: 1 removed')).toBeTruthy();
    expect(onAnnotationsReverted).toHaveBeenCalledTimes(1);
    // The list has loaded again without the run; the result stays until Done.
    await waitFor(() => expect(requests.filter((request) => request === 'GET /api/agents/annotation-runs')).toHaveLength(2));
    expect(screen.getByRole('dialog', { name: 'Run changes undone' })).toBeTruthy();
    fireEvent.click(within(result).getByRole('button', { name: 'Done' }));
    await waitFor(() => expect(screen.queryByText('Runs found only in annotations')).toBeNull());
  });
});
