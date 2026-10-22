import { useRef, useEffect, useState, useCallback, useMemo } from 'react';
import { Box, Table, Text, Badge, ScrollArea, Center, Loader, Menu, Button, Checkbox, Group, Select, Tooltip } from '@mantine/core';
import { useLocalStorage } from '@mantine/hooks';
import { IconStarFilled, IconColumns, IconChevronDown, IconLoader, IconMessageCircle } from '@tabler/icons-react';
import type { EventSummary, ExclusionFilter } from '../api/types';
import type { EventSortMode, Filters } from '../hooks/useAppState';
import { getComparisonHostnameColor, getObjectTypeColor } from '../theme';
import { formatEventTime, formatUtcDateTime } from '../utils/eventTime';
import { getThorScoreBand, type ThorScoreBand } from '../utils/thorScore';
import { ActiveFilterSummary } from './ActiveFilterSummary';

const MIN_COLUMN_WIDTH = 50;
const MIN_SCORE_COLUMN_WIDTH = 40;
const MULTI_HOST_SCORE_WIDTH = 44;

// Available columns with default widths - adjusted for better fit
const ALL_COLUMNS = [
  { id: 'score', label: 'Score', defaultVisible: true, defaultWidth: MIN_COLUMN_WIDTH },
  { id: 'level', label: 'Level', defaultVisible: false, defaultWidth: 55 },
  { id: 'time', label: 'Timeline Time (UTC)', defaultVisible: true, defaultWidth: 125 },
  { id: 'observed_at', label: 'Observed (UTC)', defaultVisible: false, defaultWidth: 125 },
  { id: 'hostname', label: 'Host', defaultVisible: false, defaultWidth: 110 },
  { id: 'type', label: 'Type', defaultVisible: true, defaultWidth: 95 },
  { id: 'time_kind', label: 'Time Kind', defaultVisible: true, defaultWidth: 75 },
  { id: 'time_basis', label: 'Time Basis', defaultVisible: false, defaultWidth: 90 },
  { id: 'record_kind', label: 'Role', defaultVisible: false, defaultWidth: 100 },
  { id: 'module', label: 'Module', defaultVisible: false, defaultWidth: 95 },
  { id: 'title', label: 'Title', defaultVisible: true, defaultWidth: 220 },
  { id: 'entity', label: 'Entity', defaultVisible: true, defaultWidth: 450 },
  { id: 'source', label: 'Source', defaultVisible: false, defaultWidth: 150 },
  { id: 'tags', label: 'Tags', defaultVisible: false, defaultWidth: 90 },
] as const;

type ColumnId = typeof ALL_COLUMNS[number]['id'];
const TIME_COLUMN_DESCRIPTIONS: Partial<Record<ColumnId, string>> = {
  time: 'Incident or artifact time used for timeline placement. Observed only means THOR recorded when it assessed the element, but no timeline time is available.',
  observed_at: 'When THOR observed or assessed the element. This scan time does not determine incident timeline placement.',
  time_kind: 'The kind of timeline timestamp. UNTIMED means no suitable timeline time; a THOR observation time may still be available.',
};
type RecommendedColumnGroup =
  | 'multi-host'
  | 'semantic-time'
  | 'observation'
  | 'standard-log'
  | 'multi-host-compact';

const MULTI_HOST_DEFAULT_HIDDEN_COLUMNS = new Set<ColumnId>([
  'observed_at',
  'time_kind',
  'record_kind',
]);

// Default column widths
const DEFAULT_COLUMN_WIDTHS: Record<ColumnId, number> = Object.fromEntries(
  ALL_COLUMNS.map(c => [c.id, c.defaultWidth])
) as Record<ColumnId, number>;

function defaultVisibleColumnIds(multiHost: boolean): ColumnId[] {
  return ALL_COLUMNS
    .filter((column) => (
      (column.defaultVisible && !(multiHost && MULTI_HOST_DEFAULT_HIDDEN_COLUMNS.has(column.id)))
      || (multiHost && column.id === 'hostname')
    ))
    .map((column) => column.id);
}

function legacyRecommendedColumnIds(groups: Set<RecommendedColumnGroup>): Set<ColumnId> {
  const columns = new Set<ColumnId>(
    ALL_COLUMNS.filter((column) => column.defaultVisible).map((column) => column.id),
  );
  if (groups.has('multi-host')) columns.add('hostname');
  if (groups.has('semantic-time')) columns.add('time_basis');
  if (groups.has('observation')) {
    columns.add('observed_at');
    columns.add('record_kind');
  }
  if (groups.has('standard-log')) {
    columns.add('level');
    columns.add('module');
  }
  return columns;
}

function sameColumns(left: Set<ColumnId>, right: Set<ColumnId>): boolean {
  return left.size === right.size && Array.from(left).every((column) => right.has(column));
}

function minimumColumnWidth(columnId: ColumnId): number {
  return columnId === 'score' ? MIN_SCORE_COLUMN_WIDTH : MIN_COLUMN_WIDTH;
}

const SCORE_BAND_COLORS = {
  unscored: 'var(--mantine-color-dark-4)',
  info: 'var(--mantine-color-forensicGreen-4)',
  notice: 'var(--mantine-color-forensicBlue-4)',
  warning: 'var(--mantine-color-forensicYellow-5)',
  alert: 'var(--mantine-color-red-6)',
} satisfies Record<ThorScoreBand, string>;

function getScoreColor(score: number): string {
  return SCORE_BAND_COLORS[getThorScoreBand(score)];
}

// Get color for THOR severity level
function getLevelColor(level: string): string {
  switch (level) {
    case 'Alert': return 'var(--mantine-color-forensicRed-5)';
    case 'Warning': return 'var(--mantine-color-forensicYellow-4)';
    case 'Notice': return 'var(--mantine-color-forensicBlue-4)';
    case 'Info': return 'var(--mantine-color-dark-3)';
    default: return 'var(--mantine-color-dark-4)';
  }
}

function formatTimeBasis(value?: string): string {
  switch (value) {
    case 'occurrence': return 'Occurred';
    case 'artifact': return 'Artifact';
    case 'scheduled': return 'Scheduled';
    case 'none': return 'No timeline time';
    default: return value || '-';
  }
}

function formatRecordKind(value?: string): string {
  switch (value) {
    case 'assessment': return 'Assessment';
    case 'message': return 'Scan activity';
    case 'diagnostic': return 'Import diagnostic';
    default: return value || '-';
  }
}

function formatSource(event: EventSummary): string {
  if (!event.source_file) return '-';
  const fileName = event.source_file.split(/[\\/]/).pop() || event.source_file;
  return event.source_line ? `${fileName}:${event.source_line}` : fileName;
}

interface EventTableProps {
  events: EventSummary[];
  selectedEventId: string | null;
  loading: boolean;
  loadingMore: boolean;
  hasMore: boolean;
  filters: Filters;
  sortMode: EventSortMode;
  exclusionFilters: ExclusionFilter[];
  onSelectEvent: (event: EventSummary) => void;
  onLoadMore: () => void;
  onSortModeChange: (mode: EventSortMode) => void;
  caseStorageKey: string | null;
  multiHost: boolean;
  comparedHostnames: string[];
  hostnameAvailable: boolean;
  semanticTimeAvailable: boolean;
  recordRoleSemanticsAvailable: boolean;
  observationTimeAvailable: boolean;
  observationFocused: boolean;
  standardLog: boolean;
  onOpenContextMenu?: (event: EventSummary, position: { x: number; y: number }) => void;
}

export function EventTable({
  events,
  selectedEventId,
  loading,
  loadingMore,
  hasMore,
  filters,
  sortMode,
  exclusionFilters,
  onSelectEvent,
  onLoadMore,
  onSortModeChange,
  caseStorageKey,
  multiHost,
  comparedHostnames,
  hostnameAvailable,
  semanticTimeAvailable,
  recordRoleSemanticsAvailable,
  observationTimeAvailable,
  observationFocused,
  standardLog,
  onOpenContextMenu,
}: EventTableProps) {
  const selectedRef = useRef<HTMLTableRowElement>(null);
  const viewportRef = useRef<HTMLDivElement>(null);
  const storageScope = encodeURIComponent(caseStorageKey || 'loading');
  const [visibleColumnIds, setVisibleColumnIds] = useLocalStorage<ColumnId[]>({
    key: `thor-lens:table-columns:v3:${storageScope}`,
    defaultValue: defaultVisibleColumnIds(multiHost),
    getInitialValueInEffect: false,
  });
  const availableColumns = useMemo(() => new Set<ColumnId>(
    ALL_COLUMNS
      .filter((column) => {
        switch (column.id) {
          case 'hostname': return hostnameAvailable;
          case 'observed_at': return observationTimeAvailable;
          case 'time_basis': return semanticTimeAvailable;
          case 'record_kind': return recordRoleSemanticsAvailable;
          case 'module': return standardLog;
          default: return true;
        }
      })
      .map((column) => column.id),
  ), [
    hostnameAvailable,
    observationTimeAvailable,
    recordRoleSemanticsAvailable,
    semanticTimeAvailable,
    standardLog,
  ]);
  const visibleColumns = useMemo(() => {
    const next = new Set(
      visibleColumnIds.filter((column) => availableColumns.has(column)),
    );
    if (next.size === 0) {
      const fallback = defaultVisibleColumnIds(multiHost)
        .find((column) => availableColumns.has(column));
      if (fallback) next.add(fallback);
    }
    return next;
  }, [availableColumns, multiHost, visibleColumnIds]);
  const flexibleColumnId = useMemo<ColumnId | null>(() => {
    const preferredColumns: ColumnId[] = ['entity', 'title', 'source'];
    const preferred = preferredColumns.find((column) => visibleColumns.has(column));
    if (preferred) return preferred;
    const renderedColumns = ALL_COLUMNS.filter((column) => visibleColumns.has(column.id));
    return renderedColumns.length > 0 ? renderedColumns[renderedColumns.length - 1].id : null;
  }, [visibleColumns]);
  const [columnWidths, setColumnWidths] = useLocalStorage<Record<ColumnId, number>>({
    key: `thor-lens:table-column-widths:v3:${storageScope}`,
    defaultValue: multiHost
      ? { ...DEFAULT_COLUMN_WIDTHS, score: MULTI_HOST_SCORE_WIDTH }
      : DEFAULT_COLUMN_WIDTHS,
    getInitialValueInEffect: false,
  });
  const [initializedColumnGroups, setInitializedColumnGroups] = useLocalStorage<
    RecommendedColumnGroup[]
  >({
    key: `thor-lens:table-recommended-columns:v2:${storageScope}`,
    defaultValue: [],
    getInitialValueInEffect: false,
  });
  const [resizingColumn, setResizingColumn] = useState<ColumnId | null>(null);

  // The case name is only known after the first render, and useLocalStorage
  // keeps serving the previous key's values for one render after its key
  // changes. Wait until the hooks have caught up before migrating, or the
  // stale state would re-add recommended columns the analyst already hid.
  const [settledScope, setSettledScope] = useState(storageScope);
  useEffect(() => {
    setSettledScope(storageScope);
  }, [storageScope]);

  useEffect(() => {
    if (!caseStorageKey || settledScope !== storageScope) return;

    const initializedGroups = new Set(
      Array.isArray(initializedColumnGroups) ? initializedColumnGroups : [],
    );
    const pendingGroups: RecommendedColumnGroup[] = [];
    const recommendedColumns = new Set<ColumnId>();
    const applyCompactMultiHost = multiHost && !initializedGroups.has('multi-host-compact');

    if (multiHost && !initializedGroups.has('multi-host')) {
      pendingGroups.push('multi-host');
      recommendedColumns.add('hostname');
    }
    if (semanticTimeAvailable && !initializedGroups.has('semantic-time')) {
      pendingGroups.push('semantic-time');
      recommendedColumns.add('time_basis');
    }
    if (
      !multiHost
      && observationFocused
      && (observationTimeAvailable || recordRoleSemanticsAvailable)
      && !initializedGroups.has('observation')
    ) {
      pendingGroups.push('observation');
      if (observationTimeAvailable) recommendedColumns.add('observed_at');
      if (recordRoleSemanticsAvailable) recommendedColumns.add('record_kind');
    }
    if (standardLog && !initializedGroups.has('standard-log')) {
      pendingGroups.push('standard-log');
      recommendedColumns.add('level');
      recommendedColumns.add('module');
    }
    if (applyCompactMultiHost) {
      pendingGroups.push('multi-host-compact');
    }
    if (pendingGroups.length === 0) return;

    const effectiveLegacyGroups = new Set(initializedGroups);
    pendingGroups.forEach((group) => effectiveLegacyGroups.add(group));
    const expectedLegacyColumns = legacyRecommendedColumnIds(effectiveLegacyGroups);

    setVisibleColumnIds((current) => {
      const next = new Set(current);
      recommendedColumns.forEach((column) => next.add(column));
      // v2 stored only the final column list, not whether it was customized.
      // Migrate the old automatic layout only when it still matches that
      // generated set exactly; any deviation is treated as an analyst choice.
      if (applyCompactMultiHost && sameColumns(next, expectedLegacyColumns)) {
        MULTI_HOST_DEFAULT_HIDDEN_COLUMNS.forEach((column) => next.delete(column));
      }
      return Array.from(next);
    });
    if (applyCompactMultiHost) {
      setColumnWidths((current) => current.score === DEFAULT_COLUMN_WIDTHS.score
        ? { ...current, score: MULTI_HOST_SCORE_WIDTH }
        : current);
    }
    setInitializedColumnGroups((current) => {
      const nextGroups = new Set(Array.isArray(current) ? current : []);
      pendingGroups.forEach((group) => nextGroups.add(group));
      return Array.from(nextGroups);
    });
  }, [
    caseStorageKey,
    initializedColumnGroups,
    multiHost,
    observationTimeAvailable,
    observationFocused,
    recordRoleSemanticsAvailable,
    semanticTimeAvailable,
    settledScope,
    standardLog,
    storageScope,
    setColumnWidths,
    setInitializedColumnGroups,
    setVisibleColumnIds,
  ]);

  // Handle column resize
  const handleResizeStart = useCallback((columnId: ColumnId, e: React.MouseEvent) => {
    e.preventDefault();
    e.stopPropagation();
    const startX = e.clientX;
    const startWidth = columnWidths[columnId];

    const handleMouseMove = (moveEvent: MouseEvent) => {
      const delta = moveEvent.clientX - startX;
      const newWidth = Math.max(minimumColumnWidth(columnId), startWidth + delta);
      setColumnWidths(prev => ({ ...prev, [columnId]: newWidth }));
    };

    const handleMouseUp = () => {
      setResizingColumn(null);
      document.removeEventListener('mousemove', handleMouseMove);
      document.removeEventListener('mouseup', handleMouseUp);
    };

    setResizingColumn(columnId);
    document.addEventListener('mousemove', handleMouseMove);
    document.addEventListener('mouseup', handleMouseUp);
  }, [columnWidths, setColumnWidths]);

  const selectedEventIndex = selectedEventId
    ? events.findIndex(event => event.event_id === selectedEventId)
    : -1;

  // Keep keyboard focus and application selection on the same row. Only move
  // focus when the user was already navigating inside the table so live data
  // refreshes never steal focus from the detail pane or filters.
  useEffect(() => {
    const selectedRow = selectedRef.current;
    if (!selectedEventId || !selectedRow) return;
    const tableHasFocus = Boolean(
      document.activeElement && viewportRef.current?.contains(document.activeElement),
    );
    if (tableHasFocus) {
      selectedRow.focus({ preventScroll: true });
      selectedRow.scrollIntoView({ block: 'nearest' });
      return;
    }
    selectedRow.scrollIntoView({ behavior: 'smooth', block: 'center' });
  }, [selectedEventId]);

  // Infinite scroll: load more when near bottom
  const handleScroll = useCallback(() => {
    const viewport = viewportRef.current;
    if (!viewport || loadingMore || !hasMore) return;
    
    const { scrollTop, scrollHeight, clientHeight } = viewport;
    // Load more when within 200px of bottom
    if (scrollHeight - scrollTop - clientHeight < 200) {
      onLoadMore();
    }
  }, [loadingMore, hasMore, onLoadMore]);

  // Attach scroll listener
  useEffect(() => {
    const viewport = viewportRef.current;
    if (!viewport) return;
    
    viewport.addEventListener('scroll', handleScroll);
    return () => viewport.removeEventListener('scroll', handleScroll);
  }, [handleScroll]);

  const toggleColumn = (columnId: ColumnId) => {
    if (!availableColumns.has(columnId)) return;
    setVisibleColumnIds(prev => {
      const next = new Set(prev);
      if (next.has(columnId)) {
        const visibleSupportedCount = Array.from(next)
          .filter((column) => availableColumns.has(column)).length;
        if (visibleSupportedCount === 1) return prev;
        next.delete(columnId);
      } else {
        next.add(columnId);
      }
      return Array.from(next);
    });
  };

  const adjustColumnWidth = (columnId: ColumnId, delta: number) => {
    setColumnWidths((previous) => ({
      ...previous,
      [columnId]: Math.max(minimumColumnWidth(columnId), previous[columnId] + delta),
    }));
  };

  if (loading && events.length === 0) {
    return (
      <Center h="100%" style={{ background: 'var(--mantine-color-dark-8)' }}>
        <Loader size="sm" color="forensicBlue" />
      </Center>
    );
  }

  if (events.length === 0) {
    return (
      <Box style={{ flex: 1, background: 'var(--mantine-color-dark-8)', display: 'flex', flexDirection: 'column' }}>
        <TableHeader
          visibleColumns={visibleColumns}
          availableColumns={availableColumns}
          sortMode={sortMode}
          observationSortAvailable={observationTimeAvailable}
          updating={false}
          onToggleColumn={toggleColumn}
          onSortModeChange={onSortModeChange}
        />
        <Center style={{ flex: 1, padding: 'var(--mantine-spacing-lg)' }}>
          <Box style={{ textAlign: 'center' }}>
            <Text size="sm" fw={600} mb="md">
              No evidence found.
            </Text>
            <ActiveFilterSummary filters={filters} exclusionFilters={exclusionFilters} />
          </Box>
        </Center>
      </Box>
    );
  }

  return (
    <Box style={{ flex: 1, background: 'var(--mantine-color-dark-8)', display: 'flex', flexDirection: 'column', minHeight: 0 }}>
      <TableHeader
        visibleColumns={visibleColumns}
        availableColumns={availableColumns}
        sortMode={sortMode}
        observationSortAvailable={observationTimeAvailable}
        updating={loading}
        onToggleColumn={toggleColumn}
        onSortModeChange={onSortModeChange}
      />
      <ScrollArea viewportRef={viewportRef} style={{ flex: 1 }} scrollbarSize={8}>
        <Table
          highlightOnHover
          verticalSpacing={4}
          horizontalSpacing="sm"
          layout="fixed"
          styles={{
            table: {
              fontSize: 12,
              tableLayout: 'fixed',
              // Use min-width based on visible column widths to prevent elastic behavior
              minWidth: Array.from(visibleColumns).reduce((sum, colId) => sum + columnWidths[colId], 0),
            },
            thead: {
              position: 'sticky',
              top: 0,
              background: 'var(--mantine-color-dark-7)',
              zIndex: 1,
            },
            th: {
              fontSize: 11,
              fontWeight: 600,
              textTransform: 'uppercase',
              color: 'var(--mantine-color-dark-2)',
              borderBottom: '1px solid var(--mantine-color-dark-5)',
            },
            td: {
              borderBottom: '1px solid var(--mantine-color-dark-5)',
              overflow: 'hidden',
              textOverflow: 'ellipsis',
              whiteSpace: 'nowrap',
            },
            tr: {
              cursor: 'pointer',
            },
          }}
        >
          <Table.Thead>
            <Table.Tr>
              {ALL_COLUMNS.filter(col => visibleColumns.has(col.id)).map(col => (
                <Table.Th 
                  key={col.id}
                  title={TIME_COLUMN_DESCRIPTIONS[col.id]}
                  style={{ 
                    width: col.id === flexibleColumnId ? undefined : columnWidths[col.id],
                    paddingInline: col.id === 'score' ? 4 : undefined,
                    position: 'relative',
                    userSelect: resizingColumn ? 'none' : undefined,
                  }}
                >
                  {col.label}
                  <Box
                    onMouseDown={(e) => handleResizeStart(col.id, e)}
                    role="separator"
                    aria-label={`Resize ${col.label} column`}
                    aria-orientation="vertical"
                    aria-valuemin={minimumColumnWidth(col.id)}
                    aria-valuenow={columnWidths[col.id]}
                    tabIndex={0}
                    onKeyDown={(event) => {
                      if (event.key === 'ArrowLeft') {
                        event.preventDefault();
                        adjustColumnWidth(col.id, -10);
                      }
                      if (event.key === 'ArrowRight') {
                        event.preventDefault();
                        adjustColumnWidth(col.id, 10);
                      }
                    }}
                    style={{
                      position: 'absolute',
                      right: 0,
                      top: 0,
                      bottom: 0,
                      width: 6,
                      cursor: 'col-resize',
                      background: resizingColumn === col.id ? 'var(--mantine-color-forensicBlue-5)' : 'transparent',
                    }}
                    onMouseEnter={(e) => {
                      if (!resizingColumn) {
                        e.currentTarget.style.background = 'var(--mantine-color-dark-4)';
                      }
                    }}
                    onMouseLeave={(e) => {
                      if (!resizingColumn) {
                        e.currentTarget.style.background = 'transparent';
                      }
                    }}
                  />
                </Table.Th>
              ))}
            </Table.Tr>
          </Table.Thead>
          <Table.Tbody>
            {events.map((event) => {
              const isSelected = event.event_id === selectedEventId;
              const receiving = event.scan_state === 'receiving';
              return (
                <Table.Tr
                  key={event.event_id}
                  ref={isSelected ? selectedRef : undefined}
                  onClick={(clickEvent) => {
                    clickEvent.currentTarget.focus({ preventScroll: true });
                    onSelectEvent(event);
                  }}
                  onKeyDown={(keyboardEvent) => {
                    if (keyboardEvent.key === 'Enter' || keyboardEvent.key === ' ') {
                      keyboardEvent.preventDefault();
                      onSelectEvent(event);
                    }
                  }}
                  tabIndex={isSelected || (selectedEventIndex === -1 && event === events[0]) ? 0 : -1}
                  aria-selected={isSelected}
                  onContextMenu={(e) => {
                    if (!onOpenContextMenu) return;
                    e.preventDefault();
                    onOpenContextMenu(event, { x: e.clientX, y: e.clientY });
                  }}
                  style={{
                    background: isSelected ? 'var(--mantine-color-dark-6)' : undefined,
                    borderLeft: isSelected
                      ? '2px solid var(--mantine-color-forensicBlue-5)'
                      : receiving ? '2px solid var(--mantine-color-cyan-6)' : undefined,
                    contentVisibility: 'auto',
                    containIntrinsicSize: '33px',
                  }}
                >
                  {visibleColumns.has('score') && (
                    <Table.Td style={{ width: columnWidths.score, paddingInline: 4 }}>
                      {event.score > 0 ? (
                        <Badge
                          size="xs"
                          variant="filled"
                          style={{
                            backgroundColor: getScoreColor(event.score),
                            color: '#000',
                            fontWeight: 600,
                            minWidth: 30,
                            textAlign: 'center',
                          }}
                        >
                          {Math.round(event.score)}
                        </Badge>
                      ) : (
                        <Text size="xs" c="dimmed" style={{ fontSize: 11 }}>-</Text>
                      )}
                    </Table.Td>
                  )}
                  {visibleColumns.has('level') && (
                    <Table.Td style={{ width: flexibleColumnId === 'level' ? undefined : columnWidths.level }}>
                      {event.level ? (
                        <Text size="xs" style={{ fontSize: 11, color: getLevelColor(event.level) }}>
                          {event.level}
                        </Text>
                      ) : (
                        <Text size="xs" c="dimmed" style={{ fontSize: 11 }}>-</Text>
                      )}
                    </Table.Td>
                  )}
                  {visibleColumns.has('time') && (
                    <Table.Td style={{ width: flexibleColumnId === 'time' ? undefined : columnWidths.time }}>
                      <Text size="xs" c="dimmed" ff="monospace" style={{ fontSize: 11 }}>
                        {formatEventTime(event, true)}
                      </Text>
                    </Table.Td>
                  )}
                  {visibleColumns.has('observed_at') && (
                    <Table.Td style={{ width: flexibleColumnId === 'observed_at' ? undefined : columnWidths.observed_at }}>
                      <Text size="xs" c="dimmed" ff="monospace" style={{ fontSize: 11 }}>
                        {event.observed_at ? formatUtcDateTime(event.observed_at).replace(' UTC', '') : '-'}
                      </Text>
                    </Table.Td>
                  )}
                  {visibleColumns.has('hostname') && (
                    <Table.Td style={{ width: flexibleColumnId === 'hostname' ? undefined : columnWidths.hostname }}>
                      <Group gap={5} wrap="nowrap" style={{ minWidth: 0 }}>
                        {event.hostname ? (
                          <Box
                            aria-hidden="true"
                            style={{ width: 7, height: 7, borderRadius: 2, background: getComparisonHostnameColor(event.hostname, comparedHostnames), flexShrink: 0 }}
                          />
                        ) : null}
                        <Text size="xs" c="dimmed" ff="monospace" style={{ fontSize: 11, overflow: 'hidden', textOverflow: 'ellipsis' }}>
                          {event.hostname || '-'}
                        </Text>
                      </Group>
                    </Table.Td>
                  )}
                  {visibleColumns.has('type') && (
                    <Table.Td style={{ width: flexibleColumnId === 'type' ? undefined : columnWidths.type }}>
                      <Badge
                        size="xs"
                        variant="filled"
                        style={{
                          backgroundColor: getObjectTypeColor(event.object_type),
                          color: '#000',
                          fontWeight: 600,
                        }}
                      >
                        {event.object_type}
                      </Badge>
                    </Table.Td>
                  )}
                  {visibleColumns.has('time_kind') && (
                    <Table.Td style={{ width: flexibleColumnId === 'time_kind' ? undefined : columnWidths.time_kind }}>
                      <Text size="xs" c="dimmed" style={{ fontSize: 11 }}>
                        {event.time_kind || '-'}
                      </Text>
                    </Table.Td>
                  )}
                  {visibleColumns.has('time_basis') && (
                    <Table.Td style={{ width: flexibleColumnId === 'time_basis' ? undefined : columnWidths.time_basis }}>
                      <Text
                        size="xs"
                        c={event.time_basis === 'none' ? 'dimmed' : undefined}
                        style={{ fontSize: 11 }}
                        title={event.time_basis || undefined}
                      >
                        {formatTimeBasis(event.time_basis)}
                      </Text>
                    </Table.Td>
                  )}
                  {visibleColumns.has('record_kind') && (
                    <Table.Td style={{ width: flexibleColumnId === 'record_kind' ? undefined : columnWidths.record_kind }}>
                      <Text size="xs" c="dimmed" style={{ fontSize: 11 }}>
                        {formatRecordKind(event.record_kind)}
                      </Text>
                    </Table.Td>
                  )}
                  {visibleColumns.has('module') && (
                    <Table.Td style={{ width: flexibleColumnId === 'module' ? undefined : columnWidths.module }} title={event.module}>
                      <Text size="xs" c="dimmed" style={{ fontSize: 11, overflow: 'hidden', textOverflow: 'ellipsis' }}>
                        {event.module || '-'}
                      </Text>
                    </Table.Td>
                  )}
                  {visibleColumns.has('title') && (
                    <Table.Td style={{ width: flexibleColumnId === 'title' ? undefined : columnWidths.title }}>
                      <Box style={{ display: 'flex', alignItems: 'center', gap: 4, overflow: 'hidden' }}>
                        {event.bookmarked && (
                          <IconStarFilled size={12} style={{ flexShrink: 0, color: 'var(--mantine-color-forensicYellow-4)' }} />
                        )}
                        {(event.comment_count || 0) > 0 && (
                          <Badge
                            size="xs"
                            variant="light"
                            color="forensicBlue"
                            leftSection={<IconMessageCircle size={10} />}
                            style={{ flexShrink: 0, textTransform: 'none' }}
                          >
                            {event.comment_count}
                          </Badge>
                        )}
                        {receiving ? (
                          <Tooltip
                            label="This event is available now, but its source scan is still receiving data. Additional findings may appear."
                            withArrow
                          >
                            <Badge
                              size="xs"
                              variant="light"
                              color="cyan"
                              tt="uppercase"
                              style={{ flexShrink: 0, fontSize: 9 }}
                            >
                              Live
                            </Badge>
                          </Tooltip>
                        ) : null}
                        <Text size="xs" style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>
                          {event.title}
                        </Text>
                      </Box>
                    </Table.Td>
                  )}
                  {visibleColumns.has('entity') && (
                    <Table.Td style={{ width: flexibleColumnId === 'entity' ? undefined : columnWidths.entity }} title={event.entity}>
                      <Text size="xs" c="dimmed" style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>
                        {event.entity}
                      </Text>
                    </Table.Td>
                  )}
                  {visibleColumns.has('source') && (
                    <Table.Td style={{ width: flexibleColumnId === 'source' ? undefined : columnWidths.source }} title={formatSource(event)}>
                      <Text size="xs" c="dimmed" ff="monospace" style={{ fontSize: 11, overflow: 'hidden', textOverflow: 'ellipsis' }}>
                        {formatSource(event)}
                      </Text>
                    </Table.Td>
                  )}
                  {visibleColumns.has('tags') && (
                    <Table.Td style={{ width: flexibleColumnId === 'tags' ? undefined : columnWidths.tags }}>
                      {event.tags && event.tags.length > 0 && (
                        <Group gap={2}>
                          {event.tags.slice(0, 2).map(tag => (
                            <Badge key={tag} size="xs" variant="light" color="forensicGreen">
                              {tag}
                            </Badge>
                          ))}
                          {event.tags.length > 2 && (
                            <Text size="xs" c="dimmed">+{event.tags.length - 2}</Text>
                          )}
                        </Group>
                      )}
                    </Table.Td>
                  )}
                </Table.Tr>
              );
            })}
          </Table.Tbody>
        </Table>
        {/* Loading more indicator */}
        {loadingMore && (
          <Center py="sm">
            <Group gap="xs">
              <IconLoader size={14} className="spin" style={{ animation: 'spin 1s linear infinite' }} />
              <Text size="xs" c="dimmed">Loading more evidence…</Text>
            </Group>
          </Center>
        )}
      </ScrollArea>
    </Box>
  );
}

// Table header with column selector
function TableHeader({ 
  visibleColumns, 
  availableColumns,
  sortMode,
  observationSortAvailable,
  updating,
  onToggleColumn,
  onSortModeChange,
}: { 
  visibleColumns: Set<ColumnId>; 
  availableColumns: Set<ColumnId>;
  sortMode: EventSortMode;
  observationSortAvailable: boolean;
  updating: boolean;
  onToggleColumn: (id: ColumnId) => void;
  onSortModeChange: (mode: EventSortMode) => void;
}) {
  return (
    <Box px="sm" py={4} style={{ background: 'var(--mantine-color-dark-7)', borderBottom: '1px solid var(--mantine-color-dark-5)' }}>
      <Group justify="space-between" gap="xs" wrap="nowrap">
        <Group gap="xs" wrap="nowrap">
          <Text size="xs" c="dimmed">Sort</Text>
          <Select
            aria-label="Sort evidence"
            value={sortMode}
            onChange={(value) => onSortModeChange((value || 'time-desc') as EventSortMode)}
            allowDeselect={false}
            size="xs"
            w={190}
            data={[
              { value: 'time-asc', label: 'Time · oldest first' },
              { value: 'time-desc', label: 'Time · newest first' },
              ...(observationSortAvailable ? [
                { value: 'observed-asc', label: 'Observed · oldest first' },
                { value: 'observed-desc', label: 'Observed · newest first' },
              ] : []),
              { value: 'score-desc', label: 'Score · highest first' },
              { value: 'score-asc', label: 'Score · lowest scored first' },
            ]}
          />
          {updating ? (
            <Group gap={5} wrap="nowrap">
              <Loader size={12} color="forensicBlue" />
              <Text size="xs" c="dimmed">Updating…</Text>
            </Group>
          ) : null}
        </Group>
        <Menu shadow="md" width={180} position="bottom-end">
          <Menu.Target>
            <Button 
              variant="subtle" 
              size="xs" 
              color="gray"
              leftSection={<IconColumns size={14} />}
              rightSection={<IconChevronDown size={12} />}
            >
              Columns
            </Button>
          </Menu.Target>
          <Menu.Dropdown>
            <Menu.Label>Visible columns</Menu.Label>
            {ALL_COLUMNS.filter((column) => availableColumns.has(column.id)).map(col => (
              <Menu.Item
                key={col.id}
                onClick={() => onToggleColumn(col.id)}
                closeMenuOnClick={false}
              >
                {/* Display only: the item's onClick is the single toggle. */}
                <Checkbox
                  checked={visibleColumns.has(col.id)}
                  readOnly
                  tabIndex={-1}
                  style={{ pointerEvents: 'none' }}
                  label={col.label}
                  size="xs"
                />
              </Menu.Item>
            ))}
          </Menu.Dropdown>
        </Menu>
      </Group>
    </Box>
  );
}
