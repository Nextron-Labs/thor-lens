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
  Element.prototype.scrollTo = () => {};
  Element.prototype.scrollIntoView = () => {};
});

const PHASES = [
  { phase: 'planning', kind: 'plan' },
  { phase: 'querying', kind: 'retrieval' },
  { phase: 'analyzing', kind: 'analysis' },
  { phase: 'deciding', kind: 'decision' },
];

// The reasoning of entry 7: far longer than a card shows.
const LONG_DETAILS = Array.from({ length: 400 }, (_, index) => `reason${index}`).join(' ');

interface FakeEntry {
  sequence: number;
  timestamp: string;
  phase: string;
  kind: string;
  summary: string;
  details: string;
}

// 130 stored entries; entry n has sequence n.
const traceEntries: FakeEntry[] = Array.from({ length: 130 }, (_, index) => ({
  sequence: index + 1,
  timestamp: new Date(Date.UTC(2026, 7, 5, 10, 0, index)).toISOString(),
  ...PHASES[index % PHASES.length],
  summary: `Entry ${index + 1}`,
  details: index === 6 ? LONG_DETAILS : '',
}));

// The fake server answers at most this many entries a page, fewer than a
// client asks for, as the server may.
const SERVER_PAGE_CAP = 60;

// Answers GET /thinking as the server does from the stored trace.
function tracePage(search: URLSearchParams) {
  const limit = Math.min(Number(search.get('limit') || 50), SERVER_PAGE_CAP);
  const phases = search.getAll('phase').flatMap((value) => value.split(',')).filter(Boolean);
  const text = (search.get('q') ?? '').toLowerCase();
  const matching = traceEntries.filter((entry) => (phases.length === 0 || phases.includes(entry.phase))
    && (text === '' || `${entry.summary} ${entry.details}`.toLowerCase().includes(text)));
  const after = search.get('after');
  const before = search.get('before');
  let page: FakeEntry[];
  if (after !== null) {
    page = matching
      .filter((entry) => entry.sequence > Number(after) && (before === null || entry.sequence < Number(before)))
      .slice(0, limit);
  } else {
    const earlier = matching.filter((entry) => before === null || entry.sequence < Number(before));
    page = earlier.slice(Math.max(0, earlier.length - limit));
  }
  const first = page[0]?.sequence;
  const last = page[page.length - 1]?.sequence;
  return {
    entries: page,
    count: page.length,
    total: matching.length,
    more_before: page.length > 0
      ? matching.some((entry) => entry.sequence < first)
      : after !== null && matching.some((entry) => entry.sequence <= Number(after)),
    more_after: page.length > 0
      ? matching.some((entry) => entry.sequence > last)
      : before !== null && matching.some((entry) => entry.sequence >= Number(before)),
    trimmed_entries: 12,
  };
}

let traceQueries: URLSearchParams[];
let savedBlobs: Array<{ blob: Blob; name: string }>;

function lastTraceQuery(): URLSearchParams {
  return traceQueries[traceQueries.length - 1] ?? new URLSearchParams();
}

beforeEach(() => {
  traceQueries = [];
  savedBlobs = [];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), window.location.href);
    if (url.pathname === '/api/agents/runs/run-trace/thinking') {
      traceQueries.push(url.searchParams);
      return new Response(JSON.stringify(tracePage(url.searchParams)), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    return new Promise<Response>(() => {});
  }));
  // jsdom has no object URLs: the test keeps each blob a download saves.
  let lastBlob: Blob | null = null;
  URL.createObjectURL = vi.fn((blob: Blob) => {
    lastBlob = blob;
    return 'blob:trace';
  });
  URL.revokeObjectURL = vi.fn();
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function click(this: HTMLAnchorElement) {
    if (lastBlob) savedBlobs.push({ blob: lastBlob, name: this.download });
  });
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  Reflect.deleteProperty(URL, 'createObjectURL');
  Reflect.deleteProperty(URL, 'revokeObjectURL');
});

const finishedRun: AgentRun & { trace_entries_trimmed: number } = {
  run_id: 'run-trace',
  scenario_name: 'Long investigation',
  scenario_path: 'long.yaml',
  status: 'partial',
  started_at: '2026-08-05T10:00:00Z',
  completed_at: '2026-08-05T12:00:00Z',
  dry_run: true,
  trace_entries_trimmed: 12,
};

async function openFullTrace() {
  render(
    <MantineProvider theme={theme} env="test">
      <AgentRunCard run={finishedRun} />
    </MantineProvider>,
  );
  fireEvent.click(screen.getByRole('button', { name: /Investigation Trace/ }));
  fireEvent.click(await screen.findByRole('button', { name: 'Open full trace' }));
  const drawer = await screen.findByRole('dialog', { name: /Investigation trace/ });
  await within(drawer).findByText('Entry 130');
  return within(drawer);
}

function shownSequences(drawer: ReturnType<typeof within>): number[] {
  return drawer.queryAllByText(/^Entry \d+$/).map((element: HTMLElement) => Number(element.textContent?.slice(6)));
}

describe('AgentRunTrace drawer', () => {
  it('opens on the newest entries and pages back to the first', { timeout: 15_000 }, async () => {
    const drawer = await openFullTrace();
    expect(drawer.getByText(/Retention removed 12 older entries/)).toBeTruthy();
    expect(drawer.getByText(/130 entries/)).toBeTruthy();
    expect(drawer.queryByText('Entry 1')).toBeNull();

    for (let pages = 0; pages < 5 && !drawer.queryByText('Entry 1'); pages += 1) {
      const oldest = Math.min(...shownSequences(drawer));
      fireEvent.click(drawer.getByRole('button', { name: 'Earlier entries' }));
      await waitFor(() => expect(Math.min(...shownSequences(drawer))).toBeLessThan(oldest));
    }
    expect(drawer.getByText('Entry 1')).toBeTruthy();
    expect(drawer.getByRole<HTMLButtonElement>('button', { name: 'Earlier entries' }).disabled).toBe(true);

    fireEvent.click(drawer.getByRole('button', { name: 'Latest entries' }));
    await drawer.findByText('Entry 130');
    expect(drawer.getByRole<HTMLButtonElement>('button', { name: 'Later entries' }).disabled).toBe(true);
  });

  it('shows the full text of a long entry, without clamping', { timeout: 15_000 }, async () => {
    const drawer = await openFullTrace();
    fireEvent.click(drawer.getByRole('button', { name: 'First entries' }));
    expect(await drawer.findByText(LONG_DETAILS)).toBeTruthy();
    const dialog = screen.getByRole('dialog', { name: /Investigation trace/ });
    expect(dialog.querySelector('[data-line-clamp]')).toBeNull();
  });

  it('filters the trace by phase and by text', { timeout: 15_000 }, async () => {
    const drawer = await openFullTrace();
    fireEvent.change(drawer.getByRole('combobox', { name: 'Phase' }), { target: { value: 'deciding' } });
    await waitFor(() => expect(lastTraceQuery().get('phase')).toBe('deciding'));
    await waitFor(() => expect(shownSequences(drawer).every((sequence) => sequence % 4 === 0)).toBe(true));
    expect(drawer.getByText(/32 entries/)).toBeTruthy();

    fireEvent.change(drawer.getByRole('textbox', { name: 'Search the trace' }), { target: { value: 'entry 12' } });
    fireEvent.submit(drawer.getByRole('textbox', { name: 'Search the trace' }));
    await waitFor(() => expect(lastTraceQuery().get('q')).toBe('entry 12'));
    await waitFor(() => expect(shownSequences(drawer)).toEqual([12, 120, 124, 128]));
  });

  it('exports the whole trace as JSON and as text', { timeout: 15_000 }, async () => {
    const drawer = await openFullTrace();
    // A filter narrows what the drawer shows, not the export.
    fireEvent.change(drawer.getByRole('combobox', { name: 'Phase' }), { target: { value: 'deciding' } });
    await waitFor(() => expect(lastTraceQuery().get('phase')).toBe('deciding'));

    fireEvent.click(drawer.getByRole('button', { name: 'Export JSON' }));
    await waitFor(() => expect(savedBlobs).toHaveLength(1));
    expect(savedBlobs[0].name).toBe('run-trace-trace.json');
    const exported = JSON.parse(await savedBlobs[0].blob.text());
    expect(exported.run_id).toBe('run-trace');
    expect(exported.trimmed_entries).toBe(12);
    expect(exported.entries).toHaveLength(130);
    expect(exported.entries.map((entry: FakeEntry) => entry.sequence))
      .toEqual(traceEntries.map((entry) => entry.sequence));
    expect(exported.entries[6].details).toBe(LONG_DETAILS);

    fireEvent.click(drawer.getByRole('button', { name: 'Export text' }));
    await waitFor(() => expect(savedBlobs).toHaveLength(2));
    expect(savedBlobs[1].name).toBe('run-trace-trace.txt');
    const text = await savedBlobs[1].blob.text();
    expect(text).toContain('#1 ');
    expect(text).toContain('Entry 130');
    expect(text).toContain(LONG_DETAILS);
  });
});
