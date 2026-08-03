import {
  ActionIcon,
  Badge,
  Box,
  Button,
  Group,
  Loader,
  Text,
  Tooltip,
} from '@mantine/core';
import {
  IconAdjustmentsHorizontal,
  IconFilterOff,
  IconInfoCircle,
} from '@tabler/icons-react';
import type { CaseMeta, ExclusionFilter } from '../api/types';
import type { Filters } from '../hooks/useAppState';
import { getActiveFilters } from '../utils/filterSummary';

interface EvidenceScopeBarProps {
  meta: CaseMeta | null;
  totalEvents: number | null;
  shownEvents: number;
  loading: boolean;
  filters: Filters;
  exclusionFilters: ExclusionFilter[];
  hiddenEventsCount: number;
  compact: boolean;
  onClearAll: () => void;
  onShowUntimed: () => void;
  onOpenFilters: () => void;
}

export function EvidenceScopeBar({
  meta,
  totalEvents,
  shownEvents,
  loading,
  filters,
  exclusionFilters,
  hiddenEventsCount,
  compact,
  onClearAll,
  onShowUntimed,
  onOpenFilters,
}: EvidenceScopeBarProps) {
  const activeFilters = getActiveFilters(filters, exclusionFilters);
  const resettableFilters = activeFilters.filter((filter) => filter.key !== 'exclusions');
  const visibleFilters = activeFilters.slice(0, compact ? 1 : 3);
  const hiddenFilterCount = activeFilters.length - visibleFilters.length;
  return (
    <Box
      px="sm"
      py={6}
      style={{
        background: 'var(--mantine-color-dark-8)',
        borderBottom: '1px solid var(--mantine-color-dark-5)',
      }}
    >
      <Group justify="space-between" gap="xs" wrap="nowrap">
        <Group gap="xs" wrap="nowrap" style={{ minWidth: 0, overflow: 'hidden' }}>
          {compact ? (
            <ActionIcon
              variant="light"
              color="forensicBlue"
              onClick={onOpenFilters}
              aria-label="Open filters"
            >
              <IconAdjustmentsHorizontal size={16} />
            </ActionIcon>
          ) : null}

          <Group gap={5} wrap="nowrap">
            {loading ? <Loader size={12} color="forensicBlue" /> : null}
            <Text size="sm" fw={650} style={{ whiteSpace: 'nowrap' }}>
              {totalEvents === null
                ? `${shownEvents.toLocaleString()} rows shown`
                : `${totalEvents.toLocaleString()} table ${totalEvents === 1 ? 'result' : 'results'}`}
            </Text>
          </Group>

          {(meta?.untimed_rows || 0) > 0 ? (
            <Tooltip label="Show only untimed evidence" withArrow>
              <Button
                size="compact-xs"
                variant={filters.selectedTimeKinds.includes('UNTIMED') ? 'filled' : 'subtle'}
                color={filters.selectedTimeKinds.includes('UNTIMED') ? 'forensicBlue' : 'gray'}
                onClick={onShowUntimed}
              >
                {(meta?.untimed_rows || 0).toLocaleString()} untimed
              </Button>
            </Tooltip>
          ) : null}

          {hiddenEventsCount > 0 ? (
            <Badge size="sm" variant="light" color="forensicYellow" tt="none">
              {hiddenEventsCount.toLocaleString()} outside scope
            </Badge>
          ) : null}
        </Group>

        <Group gap={4} wrap="nowrap" style={{ flexShrink: 0 }}>
          {visibleFilters.map((filter) => {
            const badge = (
              <Badge
                key={filter.key}
                size="sm"
                variant="light"
                color={filter.color}
                tt="none"
                maw={compact ? 160 : filter.key === 'time-range' ? 260 : 190}
                style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}
              >
                {filter.label}: {filter.value}
              </Badge>
            );
            if (filter.key === 'time-range') return badge;
            return (
              <Tooltip
                key={filter.key}
                label={`${filter.label}: ${filter.fullValue}`}
                withArrow
              >
                {badge}
              </Tooltip>
            );
          })}
          {hiddenFilterCount > 0 ? (
            <Tooltip label={`${hiddenFilterCount} more active filters`} withArrow>
              <Badge
                size="sm"
                variant="light"
                color="gray"
                leftSection={<IconInfoCircle size={11} />}
              >
                +{hiddenFilterCount}
              </Badge>
            </Tooltip>
          ) : null}
          {resettableFilters.length > 0 ? (
            <Tooltip label="Reset table filters" withArrow>
              <ActionIcon
                variant="subtle"
                color="gray"
                onClick={onClearAll}
                aria-label="Reset table filters"
              >
                <IconFilterOff size={15} />
              </ActionIcon>
            </Tooltip>
          ) : null}
        </Group>
      </Group>
    </Box>
  );
}
