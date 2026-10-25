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
import { CaseSummaryPopover } from './CaseSummaryPopover';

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
  onShowAssessments: () => void;
  onShowDetections: () => void;
  onShowUntimed: () => void;
  onShowScanActivity: () => void;
  recordRoleSemanticsAvailable: boolean;
  onOpenFilters: () => void;
}

// A one-click view of the scope bar. It is hidden without rows and filled
// in its colour while the filters show its view.
interface ScopeShortcut {
  key: string;
  rows: number;
  label: string;
  tooltip: string;
  active: boolean;
  activeColor: string;
  onClick: () => void;
}

// The rows the untimed shortcut opens: with record roles App filters the
// untimed assessments, otherwise every untimed row. An assessment record
// without a timeline time is exactly one untimed row. fully_untimed_rows
// also counts unparsed records, other diagnostics and messages without an
// observation time.
function untimedShortcutRows(meta: CaseMeta | null, recordRoleSemanticsAvailable: boolean): number {
  if (!recordRoleSemanticsAvailable) {
    return meta?.fully_untimed_rows
      ?? Math.max(0, (meta?.untimed_rows || 0) - (meta?.observation_only_rows || 0));
  }
  const assessmentRecords = meta?.assessment_source_records;
  const timedAssessmentRecords = meta?.timed_assessment_records;
  if (assessmentRecords === undefined || timedAssessmentRecords === undefined) return 0;
  return Math.max(0, assessmentRecords - timedAssessmentRecords);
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
  onShowAssessments,
  onShowDetections,
  onShowUntimed,
  onShowScanActivity,
  recordRoleSemanticsAvailable,
  onOpenFilters,
}: EvidenceScopeBarProps) {
  const activeFilters = getActiveFilters(filters, exclusionFilters);
  const resettableFilters = activeFilters.filter((filter) => filter.key !== 'exclusions');
  const visibleFilters = activeFilters.slice(0, compact ? 1 : 3);
  const hiddenFilterCount = activeFilters.length - visibleFilters.length;
  const sourceRecords = meta?.source_records ?? meta?.input_lines ?? 0;
  const timelinePoints = meta?.timeline_timed_rows
    ?? Math.max(0, (meta?.timeline_rows || 0) - (meta?.untimed_rows || 0));
  const scanActivityRows = meta?.observation_only_rows || 0;
  const untimedAssessmentRows = untimedShortcutRows(meta, recordRoleSemanticsAvailable);
  const assessmentRecords = meta?.assessment_source_records;
  const timedAssessmentRecords = meta?.timed_assessment_records;
  const detectionBearingRecords = meta?.detection_bearing_source_records || 0;
  const coverageAvailable = recordRoleSemanticsAvailable
    && assessmentRecords !== undefined
    && assessmentRecords > 0
    && timedAssessmentRecords !== undefined;
  const showingAssessments = filters.selectedRecordKinds.length === 1
    && filters.selectedRecordKinds[0] === 'assessment'
    && !filters.detectionBearing
    && filters.selectedTimeKinds.length === 0;
  const showingDetections = filters.detectionBearing;
  const showingUntimedAssessments = filters.timeKindMode === 'include'
    && filters.selectedTimeKinds.includes('UNTIMED')
    && (
      !recordRoleSemanticsAvailable
      || filters.selectedRecordKinds.includes('assessment')
    );
  const showingScanActivity = filters.selectedRecordKinds.includes('message');
  const shortcuts: ScopeShortcut[] = [
    {
      key: 'assessments',
      rows: recordRoleSemanticsAvailable ? assessmentRecords ?? 0 : 0,
      label: compact ? 'Assessments' : `${(assessmentRecords ?? 0).toLocaleString()} assessments`,
      tooltip: 'Show all THOR assessment evidence',
      active: showingAssessments,
      activeColor: 'forensicBlue',
      onClick: onShowAssessments,
    },
    {
      key: 'detections',
      rows: recordRoleSemanticsAvailable ? detectionBearingRecords : 0,
      label: `${detectionBearingRecords.toLocaleString()} ${compact ? 'detections' : 'detection-bearing'}`,
      tooltip: 'Show assessment records that contain one or more THOR detection reasons',
      active: showingDetections,
      activeColor: 'forensicYellow',
      onClick: onShowDetections,
    },
    {
      key: 'untimed',
      rows: untimedAssessmentRows,
      label: `${untimedAssessmentRows.toLocaleString()} ${compact ? 'no timeline' : 'no timeline time'}`,
      tooltip: recordRoleSemanticsAvailable
        ? 'Show assessments without an incident or artifact timestamp suitable for timeline placement. THOR observation times may still be available.'
        : 'Show evidence without a usable timeline timestamp. THOR observation times may still be available.',
      active: showingUntimedAssessments,
      activeColor: 'forensicBlue',
      onClick: onShowUntimed,
    },
    {
      key: 'scan-activity',
      rows: scanActivityRows,
      label: `${scanActivityRows.toLocaleString()} ${compact ? 'scan' : 'scan messages'}`,
      tooltip: 'Show THOR scan messages separately from incident-timeline evidence',
      active: showingScanActivity,
      activeColor: 'forensicBlue',
      onClick: onShowScanActivity,
    },
  ];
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
        <Group gap="xs" wrap="wrap" style={{ minWidth: 0, rowGap: 2 }}>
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

          {meta ? (
            <CaseSummaryPopover
              meta={meta}
              recordRoleSemanticsAvailable={recordRoleSemanticsAvailable}
            />
          ) : null}

          {sourceRecords > 0 ? (
            <Tooltip
              label={coverageAvailable
                ? `${timedAssessmentRecords.toLocaleString()} of ${assessmentRecords.toLocaleString()} assessments have at least one timestamp suitable for timeline placement. The case contains ${timelinePoints.toLocaleString()} expanded timeline points from ${sourceRecords.toLocaleString()} source records.`
                : `${sourceRecords.toLocaleString()} imported source records produced ${timelinePoints.toLocaleString()} timestamped timeline points. Records with several relevant timestamps produce several points.`}
              withArrow
            >
              <Badge size="sm" variant="outline" color="gray" tt="none" style={{ whiteSpace: 'nowrap' }}>
                {coverageAvailable
                  ? compact
                    ? `${timedAssessmentRecords.toLocaleString()}/${assessmentRecords.toLocaleString()} timed`
                    : `${timedAssessmentRecords.toLocaleString()} / ${assessmentRecords.toLocaleString()} assessments timed (${assessmentRecords > 0 ? ((timedAssessmentRecords / assessmentRecords) * 100).toFixed(1) : '0.0'}%)`
                  : compact
                    ? `${sourceRecords.toLocaleString()} → ${timelinePoints.toLocaleString()}`
                    : `${sourceRecords.toLocaleString()} records → ${timelinePoints.toLocaleString()} timeline points`}
              </Badge>
            </Tooltip>
          ) : null}

          {shortcuts.filter((shortcut) => shortcut.rows > 0).map((shortcut) => (
            <Tooltip key={shortcut.key} label={shortcut.tooltip} withArrow>
              <Button
                size="compact-xs"
                variant={shortcut.active ? 'filled' : 'subtle'}
                color={shortcut.active ? shortcut.activeColor : 'gray'}
                onClick={shortcut.onClick}
              >
                {shortcut.label}
              </Button>
            </Tooltip>
          ))}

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
