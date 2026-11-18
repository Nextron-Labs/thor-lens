// @vitest-environment jsdom
import type { ComponentProps } from 'react';
import { MantineProvider, rem } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import type { CaseMeta } from '../api/types';
import { DEFAULT_FILTERS, type Filters } from '../hooks/useAppState';
import { theme } from '../theme';
import { getActiveFilters } from '../utils/filterSummary';
import { EvidenceScopeBar } from './EvidenceScopeBar';

// Ten assessment records (six of them timed, three with detections) and five
// scan messages with an observation time. The four untimed assessments are
// the only rows without any time.
const META: CaseMeta = {
  case_name: 'case1',
  source_file: 'audit.jsonl',
  import_time: '2026-01-01T00:00:00Z',
  tool_version: '11.0.0',
  input_lines: 15,
  parse_errors: 0,
  timeline_rows: 15,
  source_records: 15,
  timeline_timed_rows: 6,
  untimed_rows: 9,
  observation_only_rows: 5,
  fully_untimed_rows: 4,
  assessment_source_records: 10,
  timed_assessment_records: 6,
  detection_bearing_source_records: 3,
  min_ts: '2024-01-01T00:00:00Z',
  max_ts: '2024-02-01T00:00:00Z',
  object_type_counts: { file: 10, message: 5 },
  record_kind_counts: { assessment: 10, message: 5 },
};

beforeAll(() => {
  // Mantine needs browser APIs that jsdom does not implement.
  window.matchMedia = (query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  });
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function renderBar(props: Partial<ComponentProps<typeof EvidenceScopeBar>> = {}) {
  const handlers = {
    onShowAssessments: vi.fn(),
    onShowDetections: vi.fn(),
    onShowUntimed: vi.fn(),
    onShowScanActivity: vi.fn(),
    onRemoveFilter: vi.fn(),
    onClearRange: vi.fn(),
  };
  render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <EvidenceScopeBar
        meta={META}
        totalEvents={15}
        shownEvents={15}
        untimedRowsInView={null}
        loading={false}
        filters={DEFAULT_FILTERS}
        exclusionFilters={[]}
        hiddenEventsCount={0}
        compact={false}
        onClearAll={() => {}}
        recordRoleSemanticsAvailable
        onOpenFilters={() => {}}
        {...handlers}
        {...props}
      />
    </MantineProvider>,
  );
  return handlers;
}

// The labelled buttons of the bar (its icon buttons have no text). The
// shortcut of the current view is filled in its own colour.
function shortcuts(): string[] {
  return screen.getAllByRole('button')
    .filter((button) => button.textContent)
    .map((button) => {
      const label = button.textContent || '';
      if (button.getAttribute('data-variant') !== 'filled') return label;
      const color = button.getAttribute('style')?.match(/--button-bg: var\(--mantine-color-(\w+)-filled\)/)?.[1];
      return `${label} (active, ${color})`;
    });
}

async function tooltipOf(name: string): Promise<string> {
  fireEvent.mouseEnter(screen.getByRole('button', { name }));
  const tooltip = await screen.findByRole('tooltip');
  const text = tooltip.textContent || '';
  fireEvent.mouseLeave(screen.getByRole('button', { name }));
  await waitFor(() => expect(screen.queryByRole('tooltip')).toBeNull());
  return text;
}

describe('EvidenceScopeBar shortcuts', () => {
  it.each<[string, boolean, string[]]>([
    ['the full labels', false, ['Assessments', 'Detection-bearing', 'No timeline time', 'Scan messages']],
    ['the compact labels', true, ['Assessments', 'Detections', 'No timeline', 'Scan']],
  ])('show %s', (_, compact, expected) => {
    renderBar({ compact });
    expect(shortcuts()).toEqual(expected);
  });

  it.each<[string, Partial<Filters>, string[]]>([
    ['no shortcut view', {}, ['Assessments', 'Detection-bearing', 'No timeline time', 'Scan messages']],
    [
      'the assessments',
      { selectedRecordKinds: ['assessment'] },
      ['Assessments (active, forensicBlue)', 'Detection-bearing', 'No timeline time', 'Scan messages'],
    ],
    [
      'the detection-bearing assessments',
      { selectedRecordKinds: ['assessment'], detectionBearing: true },
      ['Assessments', 'Detection-bearing (active, forensicYellow)', 'No timeline time', 'Scan messages'],
    ],
    [
      'the untimed assessments',
      { selectedRecordKinds: ['assessment'], selectedTimeKinds: ['UNTIMED'], timeKindMode: 'include' },
      ['Assessments', 'Detection-bearing', 'No timeline time (active, forensicBlue)', 'Scan messages'],
    ],
    [
      'excluded untimed rows',
      { selectedRecordKinds: ['assessment'], selectedTimeKinds: ['UNTIMED'], timeKindMode: 'exclude' },
      ['Assessments', 'Detection-bearing', 'No timeline time', 'Scan messages'],
    ],
    [
      'the scan messages',
      { selectedRecordKinds: ['message'] },
      ['Assessments', 'Detection-bearing', 'No timeline time', 'Scan messages (active, forensicBlue)'],
    ],
  ])('mark %s', (_, filters, expected) => {
    renderBar({ filters: { ...DEFAULT_FILTERS, ...filters } });
    expect(shortcuts()).toEqual(expected);
  });

  it('explain what each shortcut shows and how many rows it stands for', async () => {
    renderBar();

    expect({
      assessments: await tooltipOf('Assessments'),
      detections: await tooltipOf('Detection-bearing'),
      untimed: await tooltipOf('No timeline time'),
      scan: await tooltipOf('Scan messages'),
    }).toEqual({
      assessments: 'Show all THOR assessment evidence: 10 source records',
      detections: 'Show assessment records that contain one or more THOR detection reasons: 3 source records',
      untimed: 'Show assessments without an incident or artifact timestamp suitable for timeline placement: 4 rows. THOR observation times may still be available.',
      scan: 'Show THOR scan messages separately from incident-timeline evidence: 5 rows',
    });
  });

  it('open their views', () => {
    const handlers = renderBar();

    fireEvent.click(screen.getByRole('button', { name: 'Assessments' }));
    fireEvent.click(screen.getByRole('button', { name: 'Detection-bearing' }));
    fireEvent.click(screen.getByRole('button', { name: 'No timeline time' }));
    fireEvent.click(screen.getByRole('button', { name: 'Scan messages' }));

    expect({
      assessments: handlers.onShowAssessments.mock.calls.length,
      detections: handlers.onShowDetections.mock.calls.length,
      untimed: handlers.onShowUntimed.mock.calls.length,
      scan: handlers.onShowScanActivity.mock.calls.length,
    }).toEqual({ assessments: 1, detections: 1, untimed: 1, scan: 1 });
  });

  it('hide a shortcut without rows', () => {
    renderBar({
      meta: {
        ...META,
        detection_bearing_source_records: 0,
        observation_only_rows: 0,
        untimed_rows: 4,
      },
    });
    expect(shortcuts()).toEqual(['Assessments', 'No timeline time']);
  });

  // With record roles the untimed shortcut opens the untimed assessments.
  // Unparsed records and other diagnostics have no timeline time either, but
  // they are not assessments.
  it.each<[string, Partial<CaseMeta>, string | null]>([
    [
      'an audit trail with unparsed records',
      {
        input_lines: 17,
        source_records: 17,
        timeline_rows: 17,
        untimed_rows: 11,
        fully_untimed_rows: 6,
        fallback_lines: 2,
        import_diagnostics: 2,
        record_kind_counts: { assessment: 10, diagnostic: 2, message: 5 },
      },
      '4 rows',
    ],
    [
      // Legacy records have no record role: the diagnostic role of the
      // unparsed record is the only one. App passes no record roles for
      // such a case (see utils/facets.ts); with them it has no assessment.
      'a legacy audit trail with an unparsed record',
      {
        input_lines: 4,
        source_records: 4,
        timeline_rows: 4,
        timeline_timed_rows: 1,
        untimed_rows: 3,
        observation_only_rows: 0,
        fully_untimed_rows: 3,
        assessment_source_records: 0,
        timed_assessment_records: 0,
        detection_bearing_source_records: 0,
        fallback_lines: 1,
        import_diagnostics: 1,
        record_kind_counts: { diagnostic: 1 },
      },
      null,
    ],
  ])('count only the untimed assessments of %s', async (_, meta, expected) => {
    renderBar({ meta: { ...META, ...meta } });
    if (expected === null) {
      expect(shortcuts()).toEqual([]);
    } else {
      expect(await tooltipOf('No timeline time')).toContain(expected);
    }
  });

  // Without record roles, the untimed shortcut shows every untimed row and
  // the assessment shortcuts are hidden.
  it('offer the untimed evidence of a case without record roles', async () => {
    renderBar({
      recordRoleSemanticsAvailable: false,
      meta: {
        ...META,
        record_kind_counts: null,
        assessment_source_records: 0,
        timed_assessment_records: 0,
        detection_bearing_source_records: 0,
        observation_only_rows: 0,
        untimed_rows: 4,
      },
      filters: { ...DEFAULT_FILTERS, selectedTimeKinds: ['UNTIMED'], timeKindMode: 'include' },
    });

    expect(shortcuts()).toEqual(['No timeline time (active, forensicBlue)']);
    expect(await tooltipOf('No timeline time'))
      .toBe('Show evidence without a usable timeline timestamp: 4 rows. THOR observation times may still be available.');
  });
});

// WCAG 2.5.8 asks for 24 px. jsdom lays nothing out, so the size is the one
// each control declares.
describe('EvidenceScopeBar targets', () => {
  it('gives the shortcuts, the hidden-rows button and the case summary 24 px targets', () => {
    renderBar({ exclusionHiddenRows: { counting: true } });
    for (const name of ['Assessments', 'Detection-bearing', 'No timeline time', 'Scan messages', 'Counting hidden rows…']) {
      expect(screen.getByRole('button', { name }).style.getPropertyValue('--button-height'), name).toBe('24px');
    }
    expect(screen.getByRole('button', { name: 'Open case summary' }).style.getPropertyValue('--ai-size')).toBe(rem(24));
  });
});

describe('EvidenceScopeBar filter chips', () => {
  const removeControls = () => screen.queryAllByRole('button', { name: /^Remove filter: / })
    .map((button) => button.getAttribute('aria-label'));

  // One filter of each chip. The chip names it as getActiveFilters does.
  it.each<[string, Partial<Filters>]>([
    ['time-range', { from: '2026-08-03T10:00:00', to: '2026-08-03T10:59:59.999999999' }],
    ['search', { search: 'payload' }],
    ['object-types', { selectedTypes: ['file'] }],
    ['time-kinds', { selectedTimeKinds: ['MODIFIED'] }],
    ['time-bases', { selectedTimeBases: ['occurrence'] }],
    ['record-kinds', { selectedRecordKinds: ['message'] }],
    ['detection-bearing', { detectionBearing: true }],
    ['hostnames', { selectedHostnames: ['host1'] }],
    ['scan-states', { selectedScanStates: ['partial'] }],
    ['min-score', { minScore: 60 }],
    ['tags', { selectedTags: ['cobalt-strike'] }],
    ['bookmarked-by', { bookmarkedBy: ['human'] }],
    ['tagged-by', { taggedBy: ['agent'] }],
    ['commented-by', { commentedBy: ['human'] }],
  ])('%s has a remove control named after its chip', (key, overrides) => {
    const filters = { ...DEFAULT_FILTERS, ...overrides };
    const [chip] = getActiveFilters(filters, []);
    const handlers = renderBar({ filters });
    expect(chip.key).toBe(key);

    fireEvent.click(screen.getByRole('button', { name: `Remove filter: ${chip.label}: ${chip.value}` }));

    // The range is the brush selection's, which App clears with its history.
    expect({
      removed: handlers.onRemoveFilter.mock.calls,
      rangeCleared: handlers.onClearRange.mock.calls.length,
    }).toEqual(key === 'time-range'
      ? { removed: [], rangeCleared: 1 }
      : { removed: [[key]], rangeCleared: 0 });
  });

  it('has no remove control on the saved exclusions', () => {
    renderBar({
      filters: { ...DEFAULT_FILTERS, minScore: 60 },
      exclusionFilters: [{ id: 1, pattern: 'C:\\Temp', filter_type: 'path', created_at: '2026-01-01T00:00:00Z' }],
    });

    expect(screen.getByText('Excluded patterns: C:\\Temp')).toBeTruthy();
    expect(removeControls()).toEqual(['Remove filter: Minimum score: 60+ (Warning)']);
  });

  it('offers the remove controls of the chips it shows', () => {
    renderBar({
      compact: true,
      filters: { ...DEFAULT_FILTERS, search: 'payload', minScore: 60, taggedBy: ['agent'] },
    });

    expect(removeControls()).toEqual(['Remove filter: Search: “payload”']);
    expect(screen.getByText('+2')).toBeTruthy();
  });
});
