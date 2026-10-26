// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it } from 'vitest';
import type { CaseMeta } from '../api/types';
import { DEFAULT_FILTERS } from '../hooks/useAppState';
import { theme } from '../theme';
import { EvidenceScopeBar } from './EvidenceScopeBar';

// The coverage figures of the scope bar and of the case summary it opens.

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

afterEach(cleanup);

function caseMeta(overrides: Partial<CaseMeta> = {}): CaseMeta {
  return {
    case_name: 'host-a',
    source_file: 'host-a.jsonl',
    import_time: '2024-03-01T00:00:00Z',
    tool_version: 'test',
    input_lines: 1_200,
    parse_errors: 0,
    timeline_rows: 1_500,
    min_ts: '2024-03-01T00:00:00Z',
    max_ts: '2024-03-02T00:00:00Z',
    object_type_counts: {},
    ...overrides,
  };
}

function renderScopeBar(meta: CaseMeta, { compact = false, recordRoleSemanticsAvailable = true } = {}) {
  const noop = () => {};
  render(
    <MantineProvider theme={theme} env="test">
      <EvidenceScopeBar
        meta={meta}
        totalEvents={null}
        shownEvents={0}
        loading={false}
        filters={DEFAULT_FILTERS}
        exclusionFilters={[]}
        hiddenEventsCount={0}
        compact={compact}
        onClearAll={noop}
        onShowAssessments={noop}
        onShowDetections={noop}
        onShowUntimed={noop}
        onShowScanActivity={noop}
        recordRoleSemanticsAvailable={recordRoleSemanticsAvailable}
        onOpenFilters={noop}
      />
    </MantineProvider>,
  );
}

function openCaseSummary() {
  fireEvent.click(screen.getByRole('button', { name: 'Open case summary' }));
}

// The value next to a label in the case summary.
function summaryValue(label: string): string | null | undefined {
  return screen.getByText(label).nextElementSibling?.textContent;
}

const count = (value: number) => value.toLocaleString();

// A share below 100 % never reads 100.0 %: the percentage is floored to one
// decimal, so it claims at most the coverage the counts show.
const COVERAGE = [
  { timed: 9_999, total: 10_000, percent: '99.9' },
  { timed: 999_600, total: 1_000_000, percent: '99.9' },
  { timed: 2, total: 3, percent: '66.6' },
  { timed: 1, total: 3, percent: '33.3' },
  { timed: 5, total: 10, percent: '50.0' },
  { timed: 10_000, total: 10_000, percent: '100.0' },
  { timed: 0, total: 10, percent: '0.0' },
];

function assessmentMeta(timed: number, total: number): CaseMeta {
  return caseMeta({
    record_kind_counts: { assessment: total },
    assessment_source_records: total,
    timed_assessment_records: timed,
  });
}

describe('assessment time coverage', () => {
  it.each(COVERAGE)('the scope bar shows $timed of $total as $percent %', ({ timed, total, percent }) => {
    renderScopeBar(assessmentMeta(timed, total));
    expect(screen.getByText(/assessments timed/).textContent)
      .toBe(`${count(timed)} / ${count(total)} assessments timed (${percent}%)`);
  });

  it.each(COVERAGE)('the case summary shows $timed of $total as $percent %', ({ timed, total, percent }) => {
    renderScopeBar(assessmentMeta(timed, total));
    openCaseSummary();
    expect(summaryValue('Assessment time coverage')).toBe(`${count(timed)} / ${count(total)} (${percent}%)`);
  });

  it('shows the counts without a percentage in the compact bar', () => {
    renderScopeBar(caseMeta({
      assessment_source_records: 10_000,
      timed_assessment_records: 9_999,
    }), { compact: true });
    expect(screen.getByText(`${count(9_999)}/${count(10_000)} timed`)).toBeTruthy();
  });

  it('shows records and timeline points when the case reports no assessments', () => {
    renderScopeBar(caseMeta({ source_records: 1_000, timeline_timed_rows: 1_400 }));
    expect(screen.getByText(`${count(1_000)} records → ${count(1_400)} timeline points`)).toBeTruthy();

    openCaseSummary();
    expect(screen.queryByText('Assessment time coverage')).toBeNull();
    expect(summaryValue('Timeline points')).toBe(count(1_400));
  });

  // Metadata from before timeline_timed_rows counts the timed rows as the
  // expanded rows minus the untimed ones.
  it('derives the timeline points of older metadata from the untimed rows', () => {
    renderScopeBar(caseMeta({ timeline_rows: 1_500, untimed_rows: 300 }));
    expect(screen.getByText(`${count(1_200)} records → ${count(1_200)} timeline points`)).toBeTruthy();

    openCaseSummary();
    expect(summaryValue('Timeline points')).toBe(count(1_200));
  });
});

describe('case summary scan completion', () => {
  it('counts the scans whose completion marker was received', () => {
    renderScopeBar(caseMeta({
      ingestion: {
        network_received: true,
        lifecycle: 'open',
        scans: [
          { hostname: 'ws01', finish_observed: true },
          { hostname: 'ws02', finish_observed: false },
          { hostname: 'ws03' },
        ],
      },
    }));
    openCaseSummary();
    expect(summaryValue('Scans reporting completion')).toBe('1 / 3');
  });
});
