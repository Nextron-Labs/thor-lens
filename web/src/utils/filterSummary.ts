import type { ExclusionFilter } from '../api/types';
import type { Filters } from '../hooks/useAppState';
import { formatUtcDate, formatUtcDateTime } from './eventTime';
import { formatMinScore, getThorScoreBand, scoreBandColor } from './thorScore';
import { timeKindLabel } from './timeKind';

export interface ActiveFilterItem {
  key: string;
  label: string;
  value: string;
  fullValue: string;
  color: string;
}

const MAX_VISIBLE_VALUES = 3;
const MAX_VISIBLE_TEXT_LENGTH = 56;

function truncateText(value: string): string {
  if (value.length <= MAX_VISIBLE_TEXT_LENGTH) return value;
  return `${value.slice(0, MAX_VISIBLE_TEXT_LENGTH - 1)}…`;
}

// A search text as the active filters show it.
export function quotedSearch(search: string): string {
  return `“${truncateText(search)}”`;
}

function summarizeValues(values: string[]): { visible: string; full: string } {
  const full = values.join(', ');
  const visibleValues = values.slice(0, MAX_VISIBLE_VALUES).join(', ');
  const remaining = values.length - MAX_VISIBLE_VALUES;
  const visible = remaining > 0 ? `${visibleValues} +${remaining} more` : visibleValues;
  return { visible: truncateText(visible), full };
}

function annotationOriginLabel(origin: string): string {
  return origin === 'agent' ? 'AI' : 'Human';
}

function timeBasisLabel(value: string): string {
  return {
    occurrence: 'Occurred activity',
    artifact: 'Artifact timestamp',
    scheduled: 'Scheduled activity',
    none: 'No timeline time',
  }[value] || value;
}

function recordKindLabel(value: string): string {
  return {
    assessment: 'Assessment evidence',
    message: 'Scan activity',
    diagnostic: 'Import diagnostic',
  }[value] || value;
}

function scanStateLabel(value: string): string {
  return {
    receiving: 'Receiving',
    complete: 'Complete',
    partial: 'Partial',
    unknown: 'Unknown',
  }[value] || value;
}

export function getActiveFilters(
  filters: Filters,
  exclusionFilters: ExclusionFilter[],
): ActiveFilterItem[] {
  const items: ActiveFilterItem[] = [];

  if (filters.from || filters.to) {
    let fullValue = '';
    let value = '';
    if (filters.from && filters.to) {
      fullValue = `${formatUtcDateTime(filters.from, false)} – ${formatUtcDateTime(filters.to, false)}`;
      value = `${formatUtcDate(filters.from)} → ${formatUtcDate(filters.to)} UTC`;
    } else if (filters.from) {
      fullValue = `from ${formatUtcDateTime(filters.from, false)}`;
      value = `from ${formatUtcDate(filters.from)} UTC`;
    } else if (filters.to) {
      fullValue = `until ${formatUtcDateTime(filters.to, false)}`;
      value = `through ${formatUtcDate(filters.to)} UTC`;
    }
    items.push({
      key: 'time-range',
      label: 'Range',
      value,
      fullValue,
      color: 'forensicBlue',
    });
  }

  if (filters.search) {
    items.push({
      key: 'search',
      label: 'Search',
      value: quotedSearch(filters.search),
      fullValue: filters.search,
      color: 'forensicBlue',
    });
  }

  const addValueList = (
    key: string,
    label: string,
    values: string[],
    color = 'forensicBlue',
  ) => {
    if (values.length === 0) return;
    const summary = summarizeValues(values);
    items.push({ key, label, value: summary.visible, fullValue: summary.full, color });
  };

  addValueList(
    'object-types',
    filters.objectTypeMode === 'exclude' ? 'Object types excluded' : 'Object types',
    filters.selectedTypes,
  );
  addValueList(
    'time-kinds',
    filters.timeKindMode === 'exclude' ? 'Time kinds excluded' : 'Time kinds',
    [...new Set(filters.selectedTimeKinds.map(timeKindLabel))],
  );
  addValueList(
    'time-bases',
    filters.timeBasisMode === 'exclude' ? 'Time bases excluded' : 'Time bases',
    filters.selectedTimeBases.map(timeBasisLabel),
  );
  addValueList('record-kinds', 'Record role', filters.selectedRecordKinds.map(recordKindLabel));
  if (filters.detectionBearing) {
    items.push({
      key: 'detection-bearing',
      label: 'Evidence',
      value: 'Detection-bearing assessments',
      fullValue: 'Assessment records with one or more THOR detection reasons',
      color: 'forensicYellow',
    });
  }
  addValueList('hostnames', 'Hosts', filters.selectedHostnames);
  addValueList(
    'scan-states',
    'Source scan status',
    filters.selectedScanStates.map(scanStateLabel),
  );

  if (filters.minScore > 0) {
    items.push({
      key: 'min-score',
      label: 'Minimum score',
      value: formatMinScore(filters.minScore),
      fullValue: formatMinScore(filters.minScore),
      // The colour of the lowest band the minimum keeps.
      color: scoreBandColor(getThorScoreBand(filters.minScore), 'token'),
    });
  }

  addValueList(
    'tags',
    `Tags (${filters.tagLogic.toUpperCase()})`,
    filters.selectedTags,
    'forensicGreen',
  );
  addValueList(
    'bookmarked-by',
    'Bookmarked by',
    filters.bookmarkedBy.map(annotationOriginLabel),
    'forensicGreen',
  );
  addValueList(
    'tagged-by',
    'Tagged by',
    filters.taggedBy.map(annotationOriginLabel),
    'forensicGreen',
  );
  addValueList(
    'commented-by',
    'Commented by',
    filters.commentedBy.map(annotationOriginLabel),
    'forensicGreen',
  );
  addValueList(
    'exclusions',
    'Excluded patterns',
    exclusionFilters.map((filter) => filter.pattern),
    'forensicYellow',
  );

  return items;
}

const MAX_NAMED_CLEARED_FILTERS = 3;

// The filters of before that after no longer has, for a pivot's notice. A
// filter after replaces (a date range, a search) shows in what the notice
// says the pivot shows instead. Saved exclusions stay through a pivot.
export function clearedFiltersSummary(before: Filters, after: Filters): string {
  const kept = new Set(getActiveFilters(after, []).map((filter) => filter.key));
  const cleared = getActiveFilters(before, []).filter((filter) => !kept.has(filter.key));
  const named = cleared
    .slice(0, MAX_NAMED_CLEARED_FILTERS)
    .map((filter) => `${filter.label}: ${filter.value}`)
    .join(' · ');
  const others = cleared.length - MAX_NAMED_CLEARED_FILTERS;
  return others > 0 ? `${named} +${others} more` : named;
}
