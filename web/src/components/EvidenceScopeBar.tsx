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
  IconEyeOff,
  IconFilterOff,
  IconInfoCircle,
  IconX,
} from '@tabler/icons-react';
import type { CaseMeta, ExclusionFilter } from '../api/types';
import type { Filters } from '../hooks/useAppState';
import type { ExclusionHiddenRows } from '../hooks/useExclusionHiddenRows';
import { formatRows, highestHiddenScore } from '../utils/exclusionMatches';
import { getActiveFilters } from '../utils/filterSummary';
import { CaseSummaryPopover } from './CaseSummaryPopover';

interface EvidenceScopeBarProps {
  meta: CaseMeta | null;
  totalEvents: number | null;
  shownEvents: number;
  // How many table results have no timeline time, when that is known.
  untimedRowsInView: number | null;
  loading: boolean;
  filters: Filters;
  exclusionFilters: ExclusionFilter[];
  // The rows the saved exclusions hide together, while some are saved.
  exclusionHiddenRows?: ExclusionHiddenRows | null;
  // Shows the saved exclusions in the filters panel.
  onShowExclusions?: () => void;
  hiddenEventsCount: number;
  compact: boolean;
  onClearAll: () => void;
  // A chip's remove control clears its one filter. The range chip's clears
  // the selected range instead, as Clear Selection does.
  onRemoveFilter: (key: string) => void;
  onClearRange: () => void;
  onShowAssessments: () => void;
  onShowDetections: () => void;
  onShowUntimed: () => void;
  onShowScanActivity: () => void;
  recordRoleSemanticsAvailable: boolean;
  onOpenFilters: () => void;
}

// The active-filter chips are as tall as their remove control, a touch target.
const CHIP_HEIGHT = 24;
// The bar's buttons are compact but 24 px tall, a touch target's minimum
// (WCAG 2.5.8), like its chips.
const SCOPE_BUTTON_STYLE = { '--button-height': `${CHIP_HEIGHT}px` };

// A one-click view of the scope bar. It is hidden without rows and filled
// in its colour while the filters show its view.
interface ScopeShortcut {
  key: string;
  rows: number;
  label: string;
  // What it shows. The rows it stands for follow, in the case summary too.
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
    return meta?.fully_untimed_rows ?? 0;
  }
  const assessmentRecords = meta?.assessment_source_records;
  const timedAssessmentRecords = meta?.timed_assessment_records;
  if (assessmentRecords === undefined || timedAssessmentRecords === undefined) return 0;
  return Math.max(0, assessmentRecords - timedAssessmentRecords);
}

// While exclusions are saved, how many rows they hide in every view; it
// opens them in the filters panel.
function ExclusionHiddenRowsButton({
  hiddenRows: { matches, counting, error },
  compact,
  onClick,
}: {
  hiddenRows: ExclusionHiddenRows;
  compact: boolean;
  onClick?: () => void;
}) {
  let label = 'Exclusions active';
  let tooltip = `The rows the saved exclusions hide could not be counted${error ? ` (${error})` : ''}.`;
  if (matches) {
    const hidden = formatRows(matches.hidden_events);
    label = compact ? `${hidden} hidden` : `${hidden} hidden by exclusions`;
    tooltip = `Saved exclusions hide ${matches.hidden_events.toLocaleString()} of ${formatRows(matches.total_events)}`
      + `${highestHiddenScore(matches)} in every view.`;
  } else if (counting) {
    label = 'Counting hidden rows…';
    tooltip = 'Counting the rows the saved exclusions hide.';
  }
  return (
    <Tooltip label={`${tooltip} Show the exclusions in the filters.`} withArrow multiline maw={320}>
      <Button
        size="compact-xs"
        variant="light"
        color="forensicYellow"
        leftSection={counting ? <Loader size={10} color="forensicYellow" /> : <IconEyeOff size={12} />}
        onClick={onClick}
        style={SCOPE_BUTTON_STYLE}
      >
        {label}
      </Button>
    </Tooltip>
  );
}

export function EvidenceScopeBar({
  meta,
  totalEvents,
  shownEvents,
  untimedRowsInView,
  loading,
  filters,
  exclusionFilters,
  exclusionHiddenRows,
  onShowExclusions,
  hiddenEventsCount,
  compact,
  onClearAll,
  onRemoveFilter,
  onClearRange,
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
  const scanActivityRows = meta?.observation_only_rows || 0;
  const untimedAssessmentRows = untimedShortcutRows(meta, recordRoleSemanticsAvailable);
  const assessmentRecords = meta?.assessment_source_records;
  const detectionBearingRecords = meta?.detection_bearing_source_records || 0;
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
      label: 'Assessments',
      tooltip: `Show all THOR assessment evidence: ${(assessmentRecords ?? 0).toLocaleString()} source records`,
      active: showingAssessments,
      activeColor: 'forensicBlue',
      onClick: onShowAssessments,
    },
    {
      key: 'detections',
      rows: recordRoleSemanticsAvailable ? detectionBearingRecords : 0,
      label: compact ? 'Detections' : 'Detection-bearing',
      tooltip: `Show assessment records that contain one or more THOR detection reasons: ${detectionBearingRecords.toLocaleString()} source records`,
      active: showingDetections,
      activeColor: 'forensicYellow',
      onClick: onShowDetections,
    },
    {
      key: 'untimed',
      rows: untimedAssessmentRows,
      label: compact ? 'No timeline' : 'No timeline time',
      tooltip: recordRoleSemanticsAvailable
        ? `Show assessments without an incident or artifact timestamp suitable for timeline placement: ${untimedAssessmentRows.toLocaleString()} rows. THOR observation times may still be available.`
        : `Show evidence without a usable timeline timestamp: ${untimedAssessmentRows.toLocaleString()} rows. THOR observation times may still be available.`,
      active: showingUntimedAssessments,
      activeColor: 'forensicBlue',
      onClick: onShowUntimed,
    },
    {
      key: 'scan-activity',
      rows: scanActivityRows,
      label: compact ? 'Scan' : 'Scan messages',
      tooltip: `Show THOR scan messages separately from incident-timeline evidence: ${scanActivityRows.toLocaleString()} rows`,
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
      {/* On a narrow screen the chips move to a row of their own when the
          counts leave them too little room, and a chip is as wide as that
          row allows. */}
      <Group justify="space-between" gap="xs" wrap={compact ? 'wrap' : 'nowrap'} style={{ rowGap: 4 }}>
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
              totalEvents={totalEvents}
              untimedRowsInView={untimedRowsInView}
              recordRoleSemanticsAvailable={recordRoleSemanticsAvailable}
            />
          ) : null}

          {shortcuts.filter((shortcut) => shortcut.rows > 0).map((shortcut) => (
            <Tooltip key={shortcut.key} label={shortcut.tooltip} withArrow>
              <Button
                size="compact-xs"
                variant={shortcut.active ? 'filled' : 'subtle'}
                color={shortcut.active ? shortcut.activeColor : 'gray'}
                onClick={shortcut.onClick}
                style={SCOPE_BUTTON_STYLE}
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

          {exclusionHiddenRows ? (
            <ExclusionHiddenRowsButton
              hiddenRows={exclusionHiddenRows}
              compact={compact}
              onClick={onShowExclusions}
            />
          ) : null}
        </Group>

        <Group
          gap={4}
          wrap="nowrap"
          justify="flex-end"
          style={compact ? { flex: '1 1 auto', minWidth: 0 } : { flexShrink: 0 }}
        >
          {visibleFilters.map((filter) => {
            const text = `${filter.label}: ${filter.value}`;
            // Saved exclusions are removed one at a time in the filters
            // panel, and Reset table filters leaves them too.
            const removable = filter.key !== 'exclusions';
            const badge = (
              <Badge
                key={filter.key}
                size="sm"
                variant="light"
                color={filter.color}
                tt="none"
                // The remove control comes on top of the text's room.
                maw={compact ? undefined : (filter.key === 'time-range' ? 260 : 190) + (removable ? CHIP_HEIGHT : 0)}
                pr={removable ? 0 : undefined}
                rightSection={removable ? (
                  <ActionIcon
                    size={CHIP_HEIGHT}
                    radius="xl"
                    variant="subtle"
                    color={filter.color}
                    aria-label={`Remove filter: ${text}`}
                    onClick={() => (filter.key === 'time-range' ? onClearRange() : onRemoveFilter(filter.key))}
                  >
                    <IconX size={12} />
                  </ActionIcon>
                ) : null}
                style={{
                  overflow: 'hidden',
                  textOverflow: 'ellipsis',
                  '--badge-height': `${CHIP_HEIGHT}px`,
                }}
              >
                {text}
              </Badge>
            );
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
                style={{ flexShrink: 0, '--badge-height': `${CHIP_HEIGHT}px` }}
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
