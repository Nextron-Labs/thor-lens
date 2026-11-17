import { memo, useRef, useEffect, useLayoutEffect, useState, useCallback, useMemo } from 'react';
import { Box, Table, Text, Badge, ScrollArea, Center, Loader, Menu, Button, Checkbox, Group, Select, Tooltip } from '@mantine/core';
import { useLocalStorage } from '@mantine/hooks';
import { IconStarFilled, IconColumns, IconChevronDown, IconLoader, IconMessageCircle } from '@tabler/icons-react';
import type { EventSummary, ExclusionFilter } from '../api/types';
import type { EventSortMode, Filters } from '../hooks/useAppState';
import { getComparisonHostnameColor, getObjectTypeColor } from '../theme';
import { formatEventTime, formatUtcDateTime, parseAsUtc } from '../utils/eventTime';
import { hostnameTailStarts } from '../utils/hostnameLabel';
import { getThorLevelBand, getThorScoreColor, scoreBandColor } from '../utils/thorScore';
import { ActiveFilterSummary } from './ActiveFilterSummary';
import './EventTable.css';

const MIN_COLUMN_WIDTH = 50;
const MIN_SCORE_COLUMN_WIDTH = 40;
const MULTI_HOST_SCORE_WIDTH = 44;
// The default widths of earlier versions that this one widened. A stored
// width equal to one of them is that default, not a choice.
const EARLIER_DEFAULT_WIDTHS: Readonly<Record<string, number>> = { time: 125, observed_at: 125, time_kind: 75 };

const SMALL_ELLIPSIS_STYLE: React.CSSProperties = { fontSize: 11, overflow: 'hidden', textOverflow: 'ellipsis' };
const LIVE_EXPLANATION = 'This event is available now, but its source scan is still receiving data. Additional findings may appear.';

// A stored UTC time in full, with its fraction of a second.
function isoTime(value: string): string {
  const date = parseAsUtc(value);
  return Number.isNaN(date.getTime()) ? value : date.toISOString();
}

// What a cell shows besides its event.
interface ColumnContext {
  comparedHostnames: string[];
  // Where each host name's distinguishing tail begins (hostnameTailStarts).
  hostnameTails: ReadonlyMap<string, number>;
  // The row has keyboard focus: it shows in full what its cells cut short
  // or name only on hover.
  expanded: boolean;
}

interface ColumnDescriptor<Id extends string = string> {
  id: Id;
  label: string;
  defaultVisible: boolean;
  defaultWidth: number;
  // The header tooltip.
  description?: string;
  // The cell tooltip.
  cellTitle?: (event: EventSummary) => string | undefined;
  // The cell as Command/Ctrl+C on its row copies it: its value, without the
  // badges beside it, and every tag.
  text: (event: EventSummary) => string;
  render: (event: EventSummary, context: ColumnContext) => React.ReactNode;
}

// Available columns with default widths - adjusted for better fit. The header
// and every row show them in this order.
const COLUMN_DESCRIPTORS = [
  {
    id: 'score',
    label: 'Score',
    defaultVisible: true,
    defaultWidth: MIN_COLUMN_WIDTH,
    text: (event) => event.score > 0 ? String(Math.round(event.score)) : '-',
    render: (event) => event.score > 0 ? (
      <Badge
        size="xs"
        variant="filled"
        style={{
          backgroundColor: getThorScoreColor(event.score, 'css'),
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
    ),
  },
  {
    id: 'level',
    label: 'Level',
    defaultVisible: false,
    defaultWidth: 55,
    text: (event) => event.level || '-',
    render: (event) => event.level ? (
      <Text size="xs" style={{ fontSize: 11, color: getLevelColor(event.level) }}>
        {event.level}
      </Text>
    ) : (
      <Text size="xs" c="dimmed" style={{ fontSize: 11 }}>-</Text>
    ),
  },
  {
    id: 'time',
    label: 'Timeline Time (UTC)',
    defaultVisible: true,
    // 19 characters of 11 px monospace and the cell's padding.
    defaultWidth: 160,
    description: 'Incident or artifact time used for timeline placement. Observed only means THOR recorded when it assessed the element, but no timeline time is available.',
    cellTitle: (event) => formatEventTime(event),
    text: (event) => formatEventTime(event, true),
    render: (event) => (
      <Text size="xs" c="dimmed" ff="monospace" style={SMALL_ELLIPSIS_STYLE}>
        {formatEventTime(event, true)}
      </Text>
    ),
  },
  {
    id: 'observed_at',
    label: 'Observed (UTC)',
    defaultVisible: false,
    defaultWidth: 160,
    description: 'When THOR observed or assessed the element. This scan time does not determine incident timeline placement.',
    cellTitle: (event) => event.observed_at ? isoTime(event.observed_at) : undefined,
    text: (event) => event.observed_at ? formatUtcDateTime(event.observed_at).replace(' UTC', '') : '-',
    render: (event) => (
      <Text size="xs" c="dimmed" ff="monospace" style={SMALL_ELLIPSIS_STYLE}>
        {event.observed_at ? formatUtcDateTime(event.observed_at).replace(' UTC', '') : '-'}
      </Text>
    ),
  },
  {
    id: 'hostname',
    label: 'Host',
    defaultVisible: false,
    defaultWidth: 110,
    cellTitle: (event) => event.hostname || undefined,
    text: (event) => event.hostname || '-',
    render: (event, { comparedHostnames, hostnameTails, expanded }) => (
      <Group gap={5} wrap="nowrap" style={{ minWidth: 0 }}>
        {event.hostname ? (
          <Box
            aria-hidden="true"
            style={{ width: 7, height: 7, borderRadius: 2, background: getComparisonHostnameColor(event.hostname, comparedHostnames), flexShrink: 0 }}
          />
        ) : null}
        <HostnameText
          hostname={event.hostname || '-'}
          tailStart={hostnameTails.get(event.hostname || '') ?? 0}
          expanded={expanded}
        />
      </Group>
    ),
  },
  {
    id: 'type',
    label: 'Type',
    defaultVisible: true,
    defaultWidth: 95,
    cellTitle: (event) => event.object_type,
    text: (event) => event.object_type,
    // A type wider than its column ends in an ellipsis, or wraps in a row
    // with keyboard focus.
    render: (event, { expanded }) => (
      <Badge
        size="xs"
        variant="filled"
        style={{
          backgroundColor: getObjectTypeColor(event.object_type),
          color: '#000',
          fontWeight: 600,
          maxWidth: '100%',
          height: expanded ? 'auto' : undefined,
        }}
        styles={expanded ? { label: { whiteSpace: 'normal' } } : undefined}
      >
        {event.object_type}
      </Badge>
    ),
  },
  {
    id: 'time_kind',
    label: 'Time Kind',
    defaultVisible: true,
    defaultWidth: 100,
    description: 'The kind of timeline timestamp. UNTIMED means no suitable timeline time; a THOR observation time may still be available.',
    cellTitle: (event) => event.time_kind || undefined,
    text: (event) => event.time_kind || '-',
    render: (event) => (
      <Text size="xs" c="dimmed" style={SMALL_ELLIPSIS_STYLE}>
        {event.time_kind || '-'}
      </Text>
    ),
  },
  {
    id: 'time_basis',
    label: 'Time Basis',
    defaultVisible: false,
    defaultWidth: 90,
    text: (event) => formatTimeBasis(event.time_basis),
    render: (event) => (
      <Text
        size="xs"
        c={event.time_basis === 'none' ? 'dimmed' : undefined}
        style={{ fontSize: 11 }}
        title={event.time_basis || undefined}
      >
        {formatTimeBasis(event.time_basis)}
      </Text>
    ),
  },
  {
    id: 'record_kind',
    label: 'Role',
    defaultVisible: false,
    defaultWidth: 100,
    text: (event) => formatRecordKind(event.record_kind),
    render: (event) => (
      <Text size="xs" c="dimmed" style={{ fontSize: 11 }}>
        {formatRecordKind(event.record_kind)}
      </Text>
    ),
  },
  {
    id: 'module',
    label: 'Module',
    defaultVisible: false,
    defaultWidth: 95,
    cellTitle: (event) => event.module,
    text: (event) => event.module || '-',
    render: (event) => (
      <Text size="xs" c="dimmed" style={{ fontSize: 11, overflow: 'hidden', textOverflow: 'ellipsis' }}>
        {event.module || '-'}
      </Text>
    ),
  },
  {
    id: 'title',
    label: 'Title',
    defaultVisible: true,
    defaultWidth: 220,
    text: (event) => event.title,
    render: (event, { expanded }) => (
      <Box style={{ display: 'flex', alignItems: 'center', gap: 4, overflow: 'hidden', flexWrap: expanded ? 'wrap' : undefined }}>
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
        {event.scan_state === 'receiving' ? (
          <Tooltip label={LIVE_EXPLANATION} withArrow>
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
        {expanded && event.scan_state === 'receiving' ? (
          <Text size="xs" c="dimmed">{LIVE_EXPLANATION}</Text>
        ) : null}
      </Box>
    ),
  },
  {
    id: 'entity',
    label: 'Entity',
    defaultVisible: true,
    defaultWidth: 450,
    cellTitle: (event) => event.entity,
    text: (event) => event.entity,
    render: (event) => (
      <Text size="xs" c="dimmed" style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>
        {event.entity}
      </Text>
    ),
  },
  {
    id: 'source',
    label: 'Source',
    defaultVisible: false,
    defaultWidth: 150,
    cellTitle: formatSource,
    text: formatSource,
    render: (event) => (
      <Text size="xs" c="dimmed" ff="monospace" style={{ fontSize: 11, overflow: 'hidden', textOverflow: 'ellipsis' }}>
        {formatSource(event)}
      </Text>
    ),
  },
  {
    id: 'tags',
    label: 'Tags',
    defaultVisible: false,
    defaultWidth: 90,
    text: (event) => (event.tags || []).join(', '),
    render: (event, { expanded }) => event.tags && event.tags.length > 0 && (
      <Group gap={2}>
        {(expanded ? event.tags : event.tags.slice(0, 2)).map(tag => (
          <Badge key={tag} size="xs" variant="light" color="forensicGreen">
            {tag}
          </Badge>
        ))}
        {!expanded && event.tags.length > 2 && (
          <Text size="xs" c="dimmed">+{event.tags.length - 2}</Text>
        )}
      </Group>
    ),
  },
] as const satisfies readonly ColumnDescriptor[];

type ColumnId = typeof COLUMN_DESCRIPTORS[number]['id'];
const NO_HOSTNAMES: readonly string[] = [];
const ALL_COLUMNS: readonly ColumnDescriptor<ColumnId>[] = COLUMN_DESCRIPTORS;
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

// A THOR level in the colour of the score band of the same name.
function getLevelColor(level: string): string {
  const band = getThorLevelBand(level);
  return band ? scoreBandColor(band, 'css') : 'var(--mantine-color-dark-4)';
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

const ELLIPSIS_STYLE: React.CSSProperties = { overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' };
// The words a host name shares with other hosts give way long before its
// tail, down to their ellipsis; then the tail loses its end.
const HOSTNAME_HEAD_STYLE: React.CSSProperties = { ...ELLIPSIS_STYLE, flex: '0 1000000 auto', minWidth: '1ch' };
const HOSTNAME_TAIL_STYLE: React.CSSProperties = { ...ELLIPSIS_STYLE, flex: '0 1 auto', minWidth: 0 };

// A host name that too narrow a column shortens in the middle, so that the
// tail that tells the hosts of a case apart stays visible. Expanded, it wraps.
function HostnameText({ hostname, tailStart, expanded }: { hostname: string; tailStart: number; expanded: boolean }) {
  if (expanded) {
    return <Text component="span" size="xs" c="dimmed" ff="monospace" style={{ fontSize: 11 }}>{hostname}</Text>;
  }
  return (
    <Text component="span" size="xs" c="dimmed" ff="monospace" style={{ fontSize: 11, display: 'flex', minWidth: 0 }}>
      {tailStart > 0 ? <span style={HOSTNAME_HEAD_STYLE}>{hostname.slice(0, tailStart)}</span> : null}
      <span style={HOSTNAME_TAIL_STYLE}>{hostname.slice(tailStart)}</span>
    </Text>
  );
}

// Body rows are plain <tr>/<td> elements carrying what Table.Tr/Table.Td would
// render: Mantine's classes, the row data attributes of this table's
// highlightOnHover and (default) withRowBorders, and the shared cell style.
// Table.Tr/Td read the Table context, which is a new object on every render,
// so they would re-render every loaded cell whenever the table renders, and
// the row memo below could not skip anything. Body cells carry no width: with
// the fixed table layout, the header cells set the column widths.
const ROW_CLASS_NAME = `${Table.classes.tr} mantine-Table-tr`;
const CELL_CLASS_NAME = `${Table.classes.td} mantine-Table-td`;
const CELL_STYLE: React.CSSProperties = {
  borderBottom: '1px solid var(--mantine-color-dark-5)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
};
const SCORE_CELL_STYLE: React.CSSProperties = { ...CELL_STYLE, paddingInline: 4 };
// A row with keyboard focus wraps its cells instead of cutting them.
const EXPANDED_CELL_STYLE: React.CSSProperties = { ...CELL_STYLE, whiteSpace: 'normal', overflowWrap: 'anywhere' };
const EXPANDED_SCORE_CELL_STYLE: React.CSSProperties = { ...EXPANDED_CELL_STYLE, paddingInline: 4 };

// Rows the table renders beyond each edge of its viewport, and the step in
// which the rendered rows move: scrolling re-renders the table every few
// rows, not on every pixel.
const OVERSCAN_ROWS = 20;
const WINDOW_STEP_ROWS = 10;
// The rows rendered while the viewport's height is not known yet.
const INITIAL_WINDOW_ROWS = 60;
// A row's height until one is measured.
const DEFAULT_ROW_HEIGHT = 29;

interface RowWindow {
  start: number;
  end: number;
}

// Stands in for the rows outside the window: they keep the table's height,
// and assistive technology finds no row in their place.
function SpacerRow({ rows, rowHeight, columns }: { rows: number; rowHeight: number; columns: number }) {
  return (
    <tr aria-hidden="true" data-rows={rows} style={{ height: rows * rowHeight }}>
      <td colSpan={columns} style={{ padding: 0, border: 0 }} />
    </tr>
  );
}

// The stored column widths, from this version or an earlier one: a width
// that is missing, not a usable number or an earlier default is the default.
function resolveColumnWidths(stored: unknown, defaults: Record<ColumnId, number>): Record<ColumnId, number> {
  const values = stored && typeof stored === 'object' ? stored as Partial<Record<ColumnId, unknown>> : {};
  return Object.fromEntries(ALL_COLUMNS.map(({ id }) => {
    const value = values[id];
    const usable = typeof value === 'number' && Number.isFinite(value)
      && value >= minimumColumnWidth(id) && value !== EARLIER_DEFAULT_WIDTHS[id];
    return [id, usable ? value : defaults[id]];
  })) as Record<ColumnId, number>;
}

// The visible cells of a row, separated by tabs. A row shows tabs and line
// breaks as spaces, and the copy stays one line of cells.
function rowText(event: EventSummary, visibleColumns: Set<ColumnId>): string {
  return ALL_COLUMNS
    .filter((column) => visibleColumns.has(column.id))
    .map((column) => column.text(event).replace(/[\t\r\n]+/g, ' '))
    .join('\t');
}

// Command/Ctrl+C on a row copies the row, unless text is selected: the
// browser copies that.
function isRowCopyKey(keyboardEvent: React.KeyboardEvent): boolean {
  if (!(keyboardEvent.ctrlKey || keyboardEvent.metaKey) || keyboardEvent.altKey || keyboardEvent.shiftKey) {
    return false;
  }
  if (keyboardEvent.key.toLowerCase() !== 'c') return false;
  const selection = window.getSelection();
  return !selection || selection.isCollapsed || !selection.toString();
}

// The context-menu key and Shift+F10 open a row's event menu.
function isMenuKey(keyboardEvent: React.KeyboardEvent): boolean {
  if (keyboardEvent.ctrlKey || keyboardEvent.metaKey || keyboardEvent.altKey) return false;
  return keyboardEvent.key === 'ContextMenu' || (keyboardEvent.key === 'F10' && keyboardEvent.shiftKey);
}

type RowCopyStatus = 'copied' | 'failed' | null;

interface EventRowProps {
  event: EventSummary;
  selected: boolean;
  tabbable: boolean;
  rowRef?: React.Ref<HTMLTableRowElement>;
  visibleColumns: Set<ColumnId>;
  comparedHostnames: string[];
  hostnameTails: ReadonlyMap<string, number>;
  onSelectEvent: (event: EventSummary) => void;
  onCopyRow: (text: string) => void;
  onFocusChange: (eventId: string, focused: boolean) => void;
  onOpenContextMenu?: (event: EventSummary, position: { x: number; y: number }) => void;
}

// Memoized so that selecting an event, resizing a column or any parent state
// change re-renders only the rows whose own props changed. A row that gets
// keyboard focus, from Tab or from j and k, expands: what its cells cut short
// or name only on hover is shown in full. A click keeps it on one line.
const EventRow = memo(function EventRow({
  event,
  selected,
  tabbable,
  rowRef,
  visibleColumns,
  comparedHostnames,
  hostnameTails,
  onSelectEvent,
  onCopyRow,
  onFocusChange,
  onOpenContextMenu,
}: EventRowProps) {
  const receiving = event.scan_state === 'receiving';
  const [expanded, setExpanded] = useState(false);
  // A pointer pressed on the row: the focus that follows is not the keyboard's.
  const pointerDownRef = useRef(false);
  const context = { comparedHostnames, hostnameTails, expanded };
  return (
    <tr
      ref={rowRef}
      className={ROW_CLASS_NAME}
      data-with-row-border
      data-hover
      onMouseDown={() => {
        pointerDownRef.current = true;
      }}
      onFocus={(focusEvent) => {
        if (focusEvent.target !== focusEvent.currentTarget) return;
        setExpanded(!pointerDownRef.current);
        pointerDownRef.current = false;
        onFocusChange(event.event_id, true);
      }}
      onBlur={(blurEvent) => {
        if (blurEvent.target !== blurEvent.currentTarget) return;
        setExpanded(false);
        onFocusChange(event.event_id, false);
      }}
      onClick={(clickEvent) => {
        clickEvent.currentTarget.focus({ preventScroll: true });
        pointerDownRef.current = false;
        onSelectEvent(event);
      }}
      onKeyDown={(keyboardEvent) => {
        if (keyboardEvent.key === 'Enter' || keyboardEvent.key === ' ') {
          keyboardEvent.preventDefault();
          onSelectEvent(event);
        } else if (isRowCopyKey(keyboardEvent)) {
          keyboardEvent.preventDefault();
          onCopyRow(rowText(event, visibleColumns));
        } else if (isMenuKey(keyboardEvent) && onOpenContextMenu) {
          // Not every browser opens a menu for these keys (macOS has no
          // context-menu key): open the event menu below the row. The menu
          // closes on a key pressed outside it, which this one would be if
          // it reached the document.
          keyboardEvent.preventDefault();
          keyboardEvent.stopPropagation();
          const rect = keyboardEvent.currentTarget.getBoundingClientRect();
          onOpenContextMenu(event, { x: rect.left + 16, y: rect.bottom });
        }
      }}
      tabIndex={tabbable ? 0 : -1}
      // aria-selected is for the rows of a grid, and the arrow keys move
      // between events here, not between cells as in a grid.
      aria-current={selected ? 'true' : undefined}
      onContextMenu={(e) => {
        if (!onOpenContextMenu) return;
        e.preventDefault();
        onOpenContextMenu(event, { x: e.clientX, y: e.clientY });
      }}
      style={{
        cursor: 'pointer',
        background: selected ? 'var(--mantine-color-dark-6)' : undefined,
        borderLeft: selected
          ? '2px solid var(--mantine-color-forensicBlue-5)'
          : receiving ? '2px solid var(--mantine-color-cyan-6)' : undefined,
      }}
    >
      {ALL_COLUMNS.map((column) => visibleColumns.has(column.id) && (
        <td
          key={column.id}
          className={CELL_CLASS_NAME}
          style={column.id === 'score'
            ? expanded ? EXPANDED_SCORE_CELL_STYLE : SCORE_CELL_STYLE
            : expanded ? EXPANDED_CELL_STYLE : CELL_STYLE}
          title={column.cellTitle?.(event)}
        >
          {column.render(event, context)}
        </td>
      ))}
    </tr>
  );
});

interface EventTableProps {
  events: EventSummary[];
  selectedEventId: string | null;
  loading: boolean;
  loadingMore: boolean;
  hasMore: boolean;
  // The server anchored the list further down: rows come before the first one.
  hasEarlier?: boolean;
  loadingEarlier?: boolean;
  // Each new value asks for the selected row once the list is in (App's pivots).
  revealRequest?: number;
  filters: Filters;
  sortMode: EventSortMode;
  exclusionFilters: ExclusionFilter[];
  onSelectEvent: (event: EventSummary) => void;
  onLoadMore: () => void;
  onLoadEarlier?: () => void;
  onSortModeChange: (mode: EventSortMode) => void;
  caseStorageKey: string | null;
  multiHost: boolean;
  comparedHostnames: string[];
  // The case's host names, which the Host column tells apart.
  hostnames?: readonly string[];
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
  hasEarlier = false,
  loadingEarlier = false,
  revealRequest = 0,
  filters,
  sortMode,
  exclusionFilters,
  onSelectEvent,
  onLoadMore,
  onLoadEarlier,
  onSortModeChange,
  caseStorageKey,
  multiHost,
  comparedHostnames,
  hostnames = NO_HOSTNAMES,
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
  const hostnameTails = useMemo(() => hostnameTailStarts(hostnames), [hostnames]);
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
  const defaultColumnWidths = useMemo(() => multiHost
    ? { ...DEFAULT_COLUMN_WIDTHS, score: MULTI_HOST_SCORE_WIDTH }
    : DEFAULT_COLUMN_WIDTHS, [multiHost]);
  const [storedColumnWidths, setColumnWidths] = useLocalStorage<Record<ColumnId, number>>({
    key: `thor-lens:table-column-widths:v3:${storageScope}`,
    defaultValue: defaultColumnWidths,
    getInitialValueInEffect: false,
  });
  const columnWidths = useMemo(
    () => resolveColumnWidths(storedColumnWidths, defaultColumnWidths),
    [defaultColumnWidths, storedColumnWidths],
  );
  const [rowHeight, setRowHeight] = useState(DEFAULT_ROW_HEIGHT);
  const [rowWindow, setRowWindow] = useState<RowWindow>({ start: 0, end: INITIAL_WINDOW_ROWS });
  // The row with the keyboard focus stays rendered until the focus leaves
  // it: the selection moves the focus from it to the next row.
  const [focusedEventId, setFocusedEventId] = useState<string | null>(null);
  const changeRowFocus = useCallback((eventId: string, focused: boolean) => {
    setFocusedEventId((current) => (focused ? eventId : current === eventId ? null : current));
  }, []);
  const [initializedColumnGroups, setInitializedColumnGroups] = useLocalStorage<
    RecommendedColumnGroup[]
  >({
    key: `thor-lens:table-recommended-columns:v2:${storageScope}`,
    defaultValue: [],
    getInitialValueInEffect: false,
  });
  const [resizingColumn, setResizingColumn] = useState<ColumnId | null>(null);
  const [rowCopyStatus, setRowCopyStatus] = useState<RowCopyStatus>(null);
  const rowCopyTimerRef = useRef<number | null>(null);

  useEffect(() => () => {
    if (rowCopyTimerRef.current !== null) window.clearTimeout(rowCopyTimerRef.current);
  }, []);

  // Stable, so the memoized rows do not re-render. navigator.clipboard is
  // undefined outside a secure context (plain HTTP on a non-loopback host);
  // reading writeText from it then throws inside the try block.
  const copyRow = useCallback(async (text: string) => {
    let copied = true;
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      copied = false;
    }
    if (rowCopyTimerRef.current !== null) window.clearTimeout(rowCopyTimerRef.current);
    setRowCopyStatus(copied ? 'copied' : 'failed');
    rowCopyTimerRef.current = window.setTimeout(() => setRowCopyStatus(null), copied ? 1_800 : 5_000);
  }, []);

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
  const hasEvents = events.length > 0;

  const handledRevealRef = useRef(revealRequest);

  // Keep keyboard focus and application selection on the same row. Only move
  // focus when the user was already navigating inside the table so live data
  // refreshes never steal focus from the detail pane or filters.
  useEffect(() => {
    const selectedRow = selectedRef.current;
    if (!selectedEventId || !selectedRow) return;
    // A pivot's list is on its way: it brings the row into view itself.
    if (revealRequest !== handledRevealRef.current) return;
    const tableHasFocus = Boolean(
      document.activeElement && viewportRef.current?.contains(document.activeElement),
    );
    if (tableHasFocus) {
      selectedRow.focus({ preventScroll: true });
      selectedRow.scrollIntoView({ block: 'nearest' });
      return;
    }
    selectedRow.scrollIntoView({ behavior: 'smooth', block: 'center' });
  }, [selectedEventId, revealRequest]);

  // A pivot replaces the list under the scroll position. The query of its list
  // starts in the effects of the commit that brings the request, so the commit
  // after that has the load running, when there is one to wait for. The selected
  // row can be on a later page: then the list starts at its top.
  const [settledRevealRequest, setSettledRevealRequest] = useState(revealRequest);
  useEffect(() => setSettledRevealRequest(revealRequest), [revealRequest]);
  useEffect(() => {
    if (loading || settledRevealRequest === handledRevealRef.current) return;
    handledRevealRef.current = settledRevealRequest;
    if (selectedRef.current) {
      selectedRef.current.scrollIntoView({ block: 'center' });
    } else if (viewportRef.current) {
      viewportRef.current.scrollTop = 0;
    }
  }, [loading, settledRevealRequest]);

  // Rows put in front of the list, or dropped from its front when it keeps
  // too many, leave the shown rows where they are. The viewport has no
  // browser scroll anchoring, so this is the only adjustment.
  const previousEventsRef = useRef(events);
  useLayoutEffect(() => {
    const previous = previousEventsRef.current;
    previousEventsRef.current = events;
    const viewport = viewportRef.current;
    if (!viewport || previous.length === 0 || events.length === 0) return;
    // The list goes on as it did after the rows in front: not a new list
    // that holds the previous first row elsewhere.
    const continues = (longer: EventSummary[], shorter: EventSummary[], offset: number) => (
      shorter.length < 2 || longer[offset + 1]?.event_id === shorter[1].event_id
    );
    const added = events.findIndex((event) => event.event_id === previous[0].event_id);
    if (added > 0 && continues(events, previous, added)) {
      viewport.scrollTop += added * rowHeight;
      return;
    }
    const dropped = added < 0 ? previous.findIndex((event) => event.event_id === events[0].event_id) : 0;
    if (dropped > 0 && continues(previous, events, dropped)) viewport.scrollTop -= dropped * rowHeight;
  }, [events, rowHeight]);

  // The rows near the viewport, in steps of WINDOW_STEP_ROWS. A hidden
  // Timeline (another view shown) keeps its window.
  const updateRowWindow = useCallback(() => {
    const viewport = viewportRef.current;
    if (!viewport || viewport.clientHeight === 0) return;
    const headerHeight = viewport.querySelector('thead')?.offsetHeight ?? 0;
    const first = Math.floor(Math.max(0, viewport.scrollTop - headerHeight) / rowHeight);
    const last = Math.ceil((viewport.scrollTop + viewport.clientHeight) / rowHeight);
    const start = Math.max(0, Math.floor((first - OVERSCAN_ROWS) / WINDOW_STEP_ROWS) * WINDOW_STEP_ROWS);
    const end = Math.ceil((last + OVERSCAN_ROWS) / WINDOW_STEP_ROWS) * WINDOW_STEP_ROWS;
    setRowWindow((current) => (current.start === start && current.end === end ? current : { start, end }));
  }, [rowHeight]);

  useLayoutEffect(updateRowWindow, [events.length, updateRowWindow]);

  useEffect(() => {
    const viewport = viewportRef.current;
    if (!viewport) return;
    const observer = new ResizeObserver(updateRowWindow);
    observer.observe(viewport);
    return () => observer.disconnect();
  }, [updateRowWindow]);

  // Rows are one line high, and a row that wraps is higher: measure the
  // lowest of the first rendered rows.
  useLayoutEffect(() => {
    const rows = viewportRef.current?.querySelectorAll<HTMLElement>('tbody > tr:not([aria-hidden])') ?? [];
    const heights = [...rows].slice(0, 3).map((row) => row.getBoundingClientRect().height).filter((height) => height > 0);
    if (heights.length === 0) return;
    const measured = Math.min(...heights);
    if (Math.abs(measured - rowHeight) > 0.5) setRowHeight(measured);
  }, [hasEvents, rowHeight, visibleColumns]);

  // Infinite scroll: load more when near either end
  const handleScroll = useCallback(() => {
    const viewport = viewportRef.current;
    if (!viewport) return;
    updateRowWindow();

    const { scrollTop, scrollHeight, clientHeight } = viewport;
    if (hasEarlier && !loadingEarlier && scrollTop < 200) {
      onLoadEarlier?.();
      return;
    }
    // Load more when within 200px of bottom
    if (hasMore && !loadingMore && scrollHeight - scrollTop - clientHeight < 200) {
      onLoadMore();
    }
  }, [hasEarlier, loadingEarlier, onLoadEarlier, loadingMore, hasMore, onLoadMore, updateRowWindow]);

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
      [columnId]: Math.max(
        minimumColumnWidth(columnId),
        resolveColumnWidths(previous, defaultColumnWidths)[columnId] + delta,
      ),
    }));
  };

  const renderedColumns = ALL_COLUMNS.filter((column) => visibleColumns.has(column.id));
  // The rows of the window, and the selected and the focused row wherever
  // they are: they keep the keyboard focus when the window moves away.
  const windowStart = Math.min(rowWindow.start, events.length);
  const windowEnd = Math.min(rowWindow.end, events.length);
  const focusedEventIndex = focusedEventId
    ? events.findIndex((event) => event.event_id === focusedEventId)
    : -1;
  const renderedRanges: Array<[number, number]> = [...new Set([selectedEventIndex, focusedEventIndex])]
    .filter((index) => index >= 0 && (index < windowStart || index >= windowEnd))
    .map((index): [number, number] => [index, index + 1]);
  if (windowEnd > windowStart) renderedRanges.push([windowStart, windowEnd]);
  renderedRanges.sort((left, right) => left[0] - right[0]);
  const renderedEnd = renderedRanges.length > 0 ? renderedRanges[renderedRanges.length - 1][1] : 0;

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
        updating={loading || loadingEarlier}
        rowCopyStatus={rowCopyStatus}
        onToggleColumn={toggleColumn}
        onSortModeChange={onSortModeChange}
      />
      <ScrollArea
        viewportRef={viewportRef}
        viewportProps={{ style: { overflowAnchor: 'none' } }}
        style={{ flex: 1 }}
        scrollbarSize={8}
      >
        <Table
          aria-label="Evidence"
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
              // Only the body rows can be clicked: the columns do not sort.
              cursor: 'default',
            },
            // Body rows and cells are styled by EventRow.
          }}
        >
          <Table.Thead>
            <Table.Tr>
              {renderedColumns.map((col, columnIndex) => (
                <Table.Th 
                  key={col.id}
                  title={col.description}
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
                    className="event-table-resize-handle"
                    data-resizing={resizingColumn === col.id || undefined}
                    data-last={columnIndex === renderedColumns.length - 1 || undefined}
                    // A 24 px target centred on the column's edge, above the
                    // next header; the last one ends at the table's edge.
                    style={{
                      position: 'absolute',
                      right: columnIndex === renderedColumns.length - 1 ? 0 : -12,
                      top: 0,
                      bottom: 0,
                      width: 24,
                      minHeight: 24,
                      zIndex: 1,
                      cursor: 'col-resize',
                    }}
                  />
                </Table.Th>
              ))}
            </Table.Tr>
          </Table.Thead>
          <Table.Tbody>
            {renderedRanges.flatMap(([start, end], rangeIndex) => {
              const previousEnd = rangeIndex === 0 ? 0 : renderedRanges[rangeIndex - 1][1];
              const rows: React.ReactNode[] = start > previousEnd
                ? [<SpacerRow key={`spacer-${rangeIndex}`} rows={start - previousEnd} rowHeight={rowHeight} columns={renderedColumns.length} />]
                : [];
              for (let index = start; index < end; index += 1) {
                const event = events[index];
                const isSelected = index === selectedEventIndex;
                rows.push(
                  <EventRow
                    key={event.event_id}
                    event={event}
                    selected={isSelected}
                    tabbable={isSelected || (selectedEventIndex === -1 && index === renderedRanges[0][0])}
                    rowRef={isSelected ? selectedRef : undefined}
                    visibleColumns={visibleColumns}
                    comparedHostnames={comparedHostnames}
                    hostnameTails={hostnameTails}
                    onSelectEvent={onSelectEvent}
                    onCopyRow={copyRow}
                    onFocusChange={changeRowFocus}
                    onOpenContextMenu={onOpenContextMenu}
                  />,
                );
              }
              return rows;
            })}
            {renderedEnd < events.length ? (
              <SpacerRow key="spacer-end" rows={events.length - renderedEnd} rowHeight={rowHeight} columns={renderedColumns.length} />
            ) : null}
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
  rowCopyStatus = null,
  onToggleColumn,
  onSortModeChange,
}: { 
  visibleColumns: Set<ColumnId>; 
  availableColumns: Set<ColumnId>;
  sortMode: EventSortMode;
  observationSortAvailable: boolean;
  updating: boolean;
  rowCopyStatus?: RowCopyStatus;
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
          {rowCopyStatus === 'copied' ? (
            <Text size="xs" c="forensicGreen.4" role="status">Row copied</Text>
          ) : null}
          {rowCopyStatus === 'failed' ? (
            <Text size="xs" c="red.4" role="alert">
              The row could not be copied. Select its text and copy it manually.
            </Text>
          ) : null}
        </Group>
        <Menu shadow="md" width={260} position="bottom-end">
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
                {/* Display only: the item's onClick is the single toggle. The
                    description is the header's tooltip, for the keyboard. */}
                <Checkbox
                  checked={visibleColumns.has(col.id)}
                  readOnly
                  tabIndex={-1}
                  style={{ pointerEvents: 'none' }}
                  label={col.label}
                  description={col.description}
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
