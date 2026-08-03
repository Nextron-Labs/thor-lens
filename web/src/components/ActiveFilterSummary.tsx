import { Badge, Group, Stack, Text } from '@mantine/core';
import type { ExclusionFilter } from '../api/types';
import type { Filters } from '../hooks/useAppState';
import { getActiveFilters } from '../utils/filterSummary';

interface ActiveFilterSummaryProps {
  filters: Filters;
  exclusionFilters: ExclusionFilter[];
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
