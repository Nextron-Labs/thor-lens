// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { CaseEvent } from '../api/types';
import { theme } from '../theme';
import { CaseView } from './CaseView';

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

function benignEvent(eventId: string, title: string, score: number, reason?: CaseEvent['case_lane_reason']): CaseEvent {
  return {
    event_id: eventId,
    object_id: `object-${eventId}`,
    ts: '2024-03-01T12:00:00Z',
    ts_precision: 'second',
    object_type: 'file',
    time_kind: 'MODIFIED',
    title,
    entity: `C:\\Temp\\${eventId}.exe`,
    score,
    case_lane: 'needs_review',
    case_lane_reason: reason,
    ai_assessments: [{
      event_id: eventId,
      run_id: 'run-1',
      scenario_id: 'triage',
      verdict: 'benign',
      confidence: 0.9,
      summary: 'Known-good updater.',
      assessed_at: '2024-03-05T09:00:00Z',
    }],
  };
}

const HIGH_SCORE = benignEvent('00000000000000a1', 'Updater at score 77', 77, 'benign_high_score');
const LOW_CONFIDENCE = benignEvent('00000000000000b2', 'Unsure updater', 40);

beforeEach(() => {
  window.localStorage.clear();
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), window.location.origin);
    if (url.pathname !== '/api/case-events') {
      return new Response(JSON.stringify({ error: 'not found' }), { status: 404 });
    }
    const events = url.searchParams.get('lane') === 'needs_review' ? [HIGH_SCORE, LOW_CONFIDENCE] : [];
    return new Response(JSON.stringify({
      events,
      total: events.length,
      has_more: false,
      offset: 0,
      lane_totals: { actionable: 0, needs_review: 2, ai_cleared: 0, dismissed: 0 },
    }), { status: 200, headers: { 'Content-Type': 'application/json' } });
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

async function openNeedsReview(layout: 'list' | 'cards') {
  window.localStorage.setItem('thor-lens:case-view-layout:v1', JSON.stringify(layout));
  render(
    <MantineProvider theme={theme} env="test">
      <CaseView selectedEventId={null} refreshVersion={0} onSelectEvent={() => {}} />
    </MantineProvider>,
  );
  fireEvent.click(await screen.findByRole('radio', { name: /Needs review/ }));
  await screen.findByRole('button', { name: 'Open case event Updater at score 77' });
}

function itemOf(title: string, selector: string): HTMLElement {
  return screen.getByRole('button', { name: `Open case event ${title}` }).closest<HTMLElement>(selector)!;
}

describe('CaseView benign verdicts on high scores', { timeout: 15_000 }, () => {
  it.each([
    ['list', '.case-event-row'],
    ['cards', '.case-event-card'],
  ] as const)('says in the %s why Needs review holds a benign verdict', async (layout, selector) => {
    await openNeedsReview(layout);

    const held = within(itemOf('Updater at score 77', selector));
    expect(held.getByText('Confirm benign')).toBeTruthy();
    expect(held.getByTitle('AI says benign; score 60+ needs your confirmation')).toBeTruthy();
    expect(within(itemOf('Unsure updater', selector)).queryByText('Confirm benign')).toBeNull();
  });
});
