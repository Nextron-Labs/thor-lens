import type { ExclusionFilter } from '../api/types';
import type { Filters } from '../hooks/useAppState';
import { formatUtcDate, formatUtcDateTime } from './eventTime';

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
      value: `“${truncateText(filters.search)}”`,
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
    filters.selectedTimeKinds,
  );
  addValueList('hostnames', 'Hosts', filters.selectedHostnames);

  if (filters.minScore > 0) {
    items.push({
      key: 'min-score',
      label: 'Minimum score',
      value: `${filters.minScore}+`,
      fullValue: `${filters.minScore}+`,
      color: 'forensicYellow',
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
