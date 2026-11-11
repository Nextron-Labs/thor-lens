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
    source_records: 1_200,
    parse_errors: 0,
    timeline_rows: 1_500,
    min_ts: '2024-03-01T00:00:00Z',
    max_ts: '2024-03-02T00:00:00Z',
    object_type_counts: {},
    ...overrides,
  };
}

function renderScopeBar(
  meta: CaseMeta,
  {
    compact = false,
    recordRoleSemanticsAvailable = true,
    totalEvents = null as number | null,
    untimedRowsInView = null as number | null,
  } = {},
) {
  const noop = () => {};
  render(
    <MantineProvider theme={theme} env="test">
      <EvidenceScopeBar
        meta={meta}
        totalEvents={totalEvents}
        shownEvents={0}
        untimedRowsInView={untimedRowsInView}
        loading={false}
        filters={DEFAULT_FILTERS}
        exclusionFilters={[]}
        hiddenEventsCount={0}
        compact={compact}
        onClearAll={noop}
        onRemoveFilter={noop}
        onClearRange={noop}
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
  it.each(COVERAGE)('the case summary shows $timed of $total as $percent %', ({ timed, total, percent }) => {
    renderScopeBar(assessmentMeta(timed, total));
    openCaseSummary();
    expect(summaryValue('Assessment time coverage')).toBe(`${count(timed)} / ${count(total)} (${percent}%)`);
  });

  it('leaves the coverage to the case summary, in the compact bar too', () => {
    renderScopeBar(assessmentMeta(9_999, 10_000), { compact: true });
    expect(screen.queryByText(/timed/)).toBeNull();
  });

  it('has no coverage when the case reports no assessments', () => {
    renderScopeBar(caseMeta({ source_records: 1_000, timeline_timed_rows: 1_400 }));
    expect(screen.queryByText(/records →/)).toBeNull();

    openCaseSummary();
    expect(screen.queryByText('Assessment time coverage')).toBeNull();
    expect(summaryValue('Timeline points')).toBe(count(1_400));
  });
});

// One primary count on the bar, and what it and the case's totals are made of
// in the summary. The rows of the Windows case the usability review names.
describe('case summary counts', () => {
  const WINDOWS_META = caseMeta({
    source_records: 764_338,
    timeline_rows: 1_865_482,
    timeline_timed_rows: 1_775_352,
    fully_untimed_rows: 90_130,
    observation_only_rows: 0,
  });

  it('adds up the table results and the rows of the case', () => {
    renderScopeBar(WINDOWS_META, { totalEvents: 1_862_784, untimedRowsInView: 89_238 });
    openCaseSummary();

    expect(screen.getAllByText(/^\d[\d,]* table results$/).map((element) => element.textContent))
      .toEqual([`${count(1_862_784)} table results`]);
    expect({
      results: summaryValue('Table results'),
      onTimeline: summaryValue('On the timeline'),
      withoutTimelineTime: summaryValue('Without timeline time'),
      records: summaryValue('Source records'),
      rows: summaryValue('Rows'),
      points: summaryValue('Timeline points'),
      untimed: summaryValue('No timeline time'),
      scan: summaryValue('Scan messages'),
    }).toEqual({
      results: count(1_862_784),
      onTimeline: count(1_773_546),
      withoutTimelineTime: count(89_238),
      records: count(764_338),
      rows: count(1_865_482),
      points: count(1_775_352),
      untimed: count(90_130),
      scan: '0',
    });
  });

  it.each<[string, number | null]>([
    ['is not known', null],
    // The counts can lag behind the list for a moment.
    ['exceeds the results', 16],
  ])('does not split the results when the untimed count %s', (_, untimedRowsInView) => {
    renderScopeBar(WINDOWS_META, { totalEvents: 15, untimedRowsInView });
    openCaseSummary();

    expect(summaryValue('Table results')).toBe('15');
    expect(screen.queryByText('On the timeline')).toBeNull();
  });

  it('has no view section before the results are counted', () => {
    renderScopeBar(WINDOWS_META);
    openCaseSummary();

    expect(screen.queryByText('Table results')).toBeNull();
    expect(summaryValue('Rows')).toBe(count(1_865_482));
  });

  it('names the two time kinds of the rows without a timeline time', () => {
    renderScopeBar(WINDOWS_META);
    openCaseSummary();

    expect(screen.getByText(/time kind UNTIMED, or INVALID_OUT_OF_RANGE/)).toBeTruthy();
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
