// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AgentRun, AgentRunOutcome } from '../api/types';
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

// The partial run of the review: it stopped at the LLM call limit.
const run: AgentRun = {
  run_id: 'run-1787908396008974000',
  scenario_name: 'Top score neighborhood triage',
  scenario_path: 'built-in/top-score-neighborhood.yaml',
  status: 'partial',
  started_at: '2026-08-28T11:13:16Z',
  completed_at: '2026-08-28T14:05:28Z',
  error_message: 'Investigation stopped at configured limit: limit reached: max LLM calls (1080)',
  dry_run: false,
  limits: { max_runtime_seconds: 64800, max_llm_calls: 1080, max_actions: 4500, max_steps: 1440, max_depth: 4 },
  stats: {
    events_analyzed: 176,
    tags_applied: 403,
    comments_added: 114,
    bookmarks_set: 24,
    llm_calls: 1080,
    http_requests: 1102,
    input_tokens: 3_300_000,
    output_tokens: 146_910,
    total_tokens: 3_446_910,
    mcp_calls: 3911,
    todos_processed: 209,
    todos_skipped: 117,
    todos_failed: 362,
    steps_taken: 1057,
    max_depth_reached: 4,
  },
};

const outcome: AgentRunOutcome = {
  run_id: run.run_id,
  verdicts: { malicious: 87, suspicious: 69, benign: 16, unknown: 0 },
  annotated_events: 160,
  case_events: 172,
  decisions: { open: 169, confirmed: 2, dismissed: 1 },
  top: [
    { event_id: 'e1', title: 'Meterpreter or Cobalt Strike Getsystem Service Installation', score: 100, verdict: 'malicious', confirmed: true },
    { event_id: 'e2', title: 'Netsh Disable Firewall For All Profiles', score: 85, verdict: 'malicious' },
    { event_id: 'e3', title: 'Suspicious Service Path', score: 70, verdict: 'suspicious' },
  ],
};

beforeEach(() => {
  // The card loads nothing for a finished run until a panel is opened.
  vi.stubGlobal('fetch', vi.fn(async () => new Response('{}', { status: 404 })));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function renderCard(props: Partial<React.ComponentProps<typeof AgentRunCard>> = {}) {
  render(
    <MantineProvider theme={theme} env="test">
      <AgentRunCard run={run} outcome={outcome} {...props} />
    </MantineProvider>,
  );
}

function outcomeSection() {
  return screen.getByRole('region', { name: /^Outcome/ });
}

describe('AgentRunCard outcome', () => {
  it('leads with the verdicts, the review state and the top items', () => {
    renderCard({ onViewInCase: vi.fn() });
    const section = outcomeSection();
    // A partial run says its outcome is incomplete.
    expect(within(section).getByText('Outcome (incomplete)')).toBeTruthy();
    expect(within(section).getByText('87 malicious · 69 suspicious · 16 benign')).toBeTruthy();
    expect(within(section).getByText('Review: 169 open · 2 confirmed · 1 dismissed')).toBeTruthy();
    const items = within(section).getAllByRole('listitem').map((item) => item.textContent);
    expect(items).toEqual([
      'malicious100Meterpreter or Cobalt Strike Getsystem Service InstallationConfirmed',
      'malicious85Netsh Disable Firewall For All Profiles',
      'suspicious70Suspicious Service Path',
    ]);
    // The outcome comes before the counters.
    const counters = screen.getByRole('group', { name: 'Run budget' });
    expect(section.compareDocumentPosition(counters) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it('shows the counters an analyst needs, LLM calls once, and the rest behind the details', () => {
    renderCard();
    const counters = screen.getByRole('group', { name: 'Run budget' });
    expect(within(counters).getAllByText(/^(Runtime|LLM calls|Tokens|Actions)$/).map((label) => label.textContent))
      .toEqual(['Runtime', 'LLM calls', 'Tokens', 'Actions']);
    expect(within(counters).getByText('1,080 / 1,080')).toBeTruthy();
    expect(within(counters).getByText('3.4 M')).toBeTruthy();
    expect(within(counters).getByText('541 / 4,500')).toBeTruthy();
    expect(screen.getAllByText(/^LLM calls$/i)).toHaveLength(1);
    expect(screen.queryByText('MCP calls')).toBeNull();

    const details = screen.getByRole('button', { name: 'Run details' });
    fireEvent.click(details);
    expect(details.getAttribute('aria-expanded')).toBe('true');
    const telemetry = screen.getByRole('group', { name: 'Run telemetry' });
    for (const label of ['Steps', 'Depth', 'Events analyzed', 'Tags', 'Comments', 'Bookmarks', 'HTTP requests', 'MCP calls', 'Input tokens', 'Output tokens', 'Todos']) {
      expect(within(telemetry).getByText(label)).toBeTruthy();
    }
    expect(within(telemetry).getByText('3,911')).toBeTruthy();
    expect(screen.getAllByText(/^LLM calls$/i)).toHaveLength(1);
  });

  it('opens the run in the Case view', () => {
    const onViewInCase = vi.fn();
    renderCard({ onViewInCase });
    fireEvent.click(screen.getByRole('button', { name: 'View in Case' }));
    expect(onViewInCase).toHaveBeenCalledWith(run);
  });

  // WCAG 2.5.8 asks for 24 px. jsdom lays nothing out, so the height is the
  // one the button declares.
  it('gives View in Case a 24 px target', () => {
    renderCard({ onViewInCase: vi.fn() });
    expect(screen.getByRole('button', { name: 'View in Case' }).style.getPropertyValue('--button-height')).toBe('24px');
  });

  it('describes a run that only tagged events', () => {
    renderCard({
      run: { ...run, status: 'completed', error_message: undefined },
      outcome: {
        ...outcome,
        verdicts: { malicious: 0, suspicious: 0, benign: 0, unknown: 0 },
        annotated_events: 40,
        case_events: 40,
        decisions: { open: 40, confirmed: 0, dismissed: 0 },
        top: [{ event_id: 'e4', title: 'Run key', score: 75 }],
      },
      onViewInCase: vi.fn(),
    });
    const section = outcomeSection();
    expect(within(section).getByText('Outcome')).toBeTruthy();
    expect(within(section).getByText('No AI verdicts · 40 events annotated')).toBeTruthy();
    expect(within(section).getAllByRole('listitem').map((item) => item.textContent)).toEqual(['annotated75Run key']);
  });

  it('says what a running, an empty, an undone and a dry run left', () => {
    const empty: AgentRunOutcome = {
      ...outcome,
      verdicts: { malicious: 0, suspicious: 0, benign: 0, unknown: 0 },
      annotated_events: 0,
      case_events: 0,
      decisions: { open: 0, confirmed: 0, dismissed: 0 },
      top: [],
    };
    const cases: Array<[Partial<React.ComponentProps<typeof AgentRunCard>>, string, string]> = [
      [{ run: { ...run, status: 'running', completed_at: undefined }, outcome }, 'Outcome so far', '87 malicious · 69 suspicious · 16 benign'],
      [{ run: { ...run, status: 'cancelled' }, outcome }, 'Outcome before the stop', '87 malicious · 69 suspicious · 16 benign'],
      [{ run: { ...run, status: 'completed', error_message: undefined }, outcome: empty }, 'Outcome',
        'No findings: the run left no assessments or annotations in the case.'],
      [{ run: { ...run, annotation_revert_status: 'completed' }, outcome: empty }, 'Outcome (incomplete)',
        'Changes undone: nothing of this run remains in the case.'],
      [{ run: { ...run, status: 'completed', dry_run: true, error_message: undefined }, outcome: empty }, 'Outcome',
        'Dry run: nothing was added to the case.'],
    ];
    for (const [props, heading, line] of cases) {
      renderCard({ ...props, onViewInCase: vi.fn() });
      const section = outcomeSection();
      expect(within(section).getByText(heading)).toBeTruthy();
      expect(within(section).getByText(line)).toBeTruthy();
      // Nothing to open in the Case view.
      expect(screen.queryByRole('button', { name: 'View in Case' }) === null)
        .toBe(props.outcome === empty);
      cleanup();
    }
  });
});
