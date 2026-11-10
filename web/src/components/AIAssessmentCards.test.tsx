// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, render } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it } from 'vitest';
import type { AIAssessment } from '../api/types';
import { theme } from '../theme';
import { AIAssessmentCards } from './AIAssessmentCards';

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
});

afterEach(cleanup);

function assessment(
  runId: string,
  verdict: AIAssessment['verdict'],
  confidence: number,
): AIAssessment {
  return {
    event_id: 'event-1',
    run_id: runId,
    scenario_id: 'triage',
    verdict,
    confidence,
    summary: `${verdict} at ${confidence}`,
    assessed_at: '2024-03-05T09:00:00Z',
  };
}

// Each card's verdict, confidence rank and confidence range, in order.
function cards(assessments: AIAssessment[]) {
  render(
    <MantineProvider theme={theme} env="test">
      <AIAssessmentCards assessments={assessments} currentEventId="event-1" onSelectEvent={() => {}} />
    </MantineProvider>,
  );
  return [...document.querySelectorAll<HTMLElement>('.ai-assessment-card')].map((card) => {
    const text = card.textContent ?? '';
    return [
      card.dataset.verdict,
      text.match(/(Tied highest|Highest|Lower) confidence/)?.[0],
      text.match(/[\d–]+% confidence/)?.[0],
    ];
  });
}

describe('AIAssessmentCards confidence', () => {
  it('groups assessments at 70 % confidence and ranks the groups by their highest confidence', () => {
    expect(cards([
      assessment('run-1', 'benign', 0.3),
      assessment('run-2', 'malicious', 0.85),
      assessment('run-3', 'suspicious', 0.7),
      assessment('run-4', 'malicious', 0.9),
      assessment('run-5', 'malicious', 0.69),
    ])).toEqual([
      ['malicious', 'Highest confidence', '85–90% confidence'],
      ['suspicious', 'Lower confidence', '70% confidence'],
      ['malicious', 'Lower confidence', '69% confidence'],
      ['benign', 'Lower confidence', '30% confidence'],
    ]);
  });

  // A rank compares the conclusions of different workers: one worker, or
  // workers that agree, leave nothing to rank.
  it.each([
    ['one worker', [assessment('run-1', 'malicious', 0.9)], [
      ['malicious', undefined, '90% confidence'],
    ]],
    ['one worker on two timeline points of a record', [
      assessment('run-1', 'malicious', 0.9),
      { ...assessment('run-1', 'suspicious', 0.6), event_id: 'event-2' },
    ], [
      ['malicious', undefined, '90% confidence'],
      ['suspicious', undefined, '60% confidence'],
    ]],
    ['two workers that agree', [
      assessment('run-1', 'malicious', 0.9),
      assessment('run-2', 'malicious', 0.8),
    ], [
      ['malicious', undefined, '80–90% confidence'],
    ]],
    ['two workers that disagree', [
      assessment('run-1', 'malicious', 0.9),
      assessment('run-2', 'benign', 0.8),
    ], [
      ['malicious', 'Highest confidence', '90% confidence'],
      ['benign', 'Lower confidence', '80% confidence'],
    ]],
  ] as const)('ranks the conclusions of %s only when there is something to rank', (_, assessments, expected) => {
    expect(cards([...assessments])).toEqual(expected);
  });

  it('shows the bounds of the confidence scale and a tie at the top', () => {
    expect(cards([
      assessment('run-1', 'benign', 1),
      assessment('run-2', 'malicious', 1),
      assessment('run-3', 'unknown', 0),
    ])).toEqual([
      ['malicious', 'Tied highest confidence', '100% confidence'],
      ['benign', 'Tied highest confidence', '100% confidence'],
      ['unknown', 'Lower confidence', '0% confidence'],
    ]);
  });
});
