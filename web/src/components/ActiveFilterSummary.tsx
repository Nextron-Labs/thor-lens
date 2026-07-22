import { Badge, Group, Stack, Text } from '@mantine/core';
import type { ExclusionFilter } from '../api/types';
import type { Filters } from '../hooks/useAppState';

interface ActiveFilterSummaryProps {
  filters: Filters;
  exclusionFilters: ExclusionFilter[];
}

interface ActiveFilterItem {
  key: string;
  label: string;
  value: string;
  fullValue: string;
  color: string;
}

const MAX_VISIBLE_VALUES = 3;
const MAX_VISIBLE_TEXT_LENGTH = 56;

function formatDateTime(value: string): string {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString();
}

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

function getActiveFilters(
  filters: Filters,
  exclusionFilters: ExclusionFilter[]
): ActiveFilterItem[] {
  const items: ActiveFilterItem[] = [];

  if (filters.from || filters.to) {
    let fullValue = '';
    if (filters.from && filters.to) {
      fullValue = `${formatDateTime(filters.from)} – ${formatDateTime(filters.to)}`;
    } else if (filters.from) {
      fullValue = `from ${formatDateTime(filters.from)}`;
    } else if (filters.to) {
      fullValue = `until ${formatDateTime(filters.to)}`;
    }
    items.push({
      key: 'time-range',
      label: 'Time range',
      value: truncateText(fullValue),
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
    color = 'forensicBlue'
  ) => {
    if (values.length === 0) return;
    const summary = summarizeValues(values);
    items.push({ key, label, value: summary.visible, fullValue: summary.full, color });
  };

  addValueList(
    'object-types',
    filters.objectTypeMode === 'exclude' ? 'Object types excluded' : 'Object types',
    filters.selectedTypes
  );
  addValueList(
    'time-kinds',
    filters.timeKindMode === 'exclude' ? 'Time kinds excluded' : 'Time kinds',
    filters.selectedTimeKinds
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
    'forensicGreen'
  );
  addValueList(
    'bookmarked-by',
    'Bookmarked by',
    filters.bookmarkedBy.map(annotationOriginLabel),
    'forensicGreen'
  );
  addValueList(
    'tagged-by',
    'Tagged by',
    filters.taggedBy.map(annotationOriginLabel),
    'forensicGreen'
  );
  addValueList(
    'commented-by',
    'Commented by',
    filters.commentedBy.map(annotationOriginLabel),
    'forensicGreen'
  );
  addValueList(
    'exclusions',
    'Excluded patterns',
    exclusionFilters.map((filter) => filter.pattern),
    'forensicYellow'
  );

  return items;
}

export function ActiveFilterSummary({ filters, exclusionFilters }: ActiveFilterSummaryProps) {
  const activeFilters = getActiveFilters(filters, exclusionFilters);

  if (activeFilters.length === 0) {
    return (
      <Text size="sm" c="dimmed">
        There are no events to display.
      </Text>
    );
  }

  return (
    <Stack gap="sm" align="center" maw={720}>
      <Text size="xs" c="dimmed" tt="uppercase" fw={600}>
        Active filters
      </Text>
      <Group gap="xs" justify="center">
        {activeFilters.map((filter) => (
          <Badge
            key={filter.key}
            size="md"
            radius="sm"
            variant="light"
            color={filter.color}
            tt="none"
            title={`${filter.label}: ${filter.fullValue}`}
          >
            {filter.label}: {filter.value}
          </Badge>
        ))}
      </Group>
      <Text size="xs" c="dimmed">
        Try adjusting one or more of these filters.
      </Text>
    </Stack>
  );
}
