import {
  ActionIcon,
  Badge,
  Box,
  Group,
  Paper,
  ScrollArea,
  Table,
  Text,
  Tooltip,
} from '@mantine/core';
import { IconTrash } from '@tabler/icons-react';
import {
  memo,
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  type ReactNode,
} from 'react';
import type { IngestScanSummary } from '../api/types';
import { getHostnameColor } from '../theme';
import { formatUtcDate, formatUtcTime, parseAsUtc } from '../utils/eventTime';
import { formatAbsoluteTime, formatCount, formatRelativeTime } from '../utils/format';
import {
  recentScanOrder,
  scanCompletion,
  scanKindDescription,
  scanKindLabel,
  scanHealth,
  scanIsComplete,
  scanRowKey,
  scanStatus,
  stableScanOrder,
} from '../utils/ingestScan';
import { scanRemovalBlockReason, scanStartBasis } from '../utils/ingestView';
import { shallowEqual } from '../utils/shallowEqual';

// The table of received scans, one row per THOR scan, that the Receiver
// panel and the Operations view share. Each picks its columns, row order and
// layout.

/**
 * A column of the table. `lastReceived` shows the date and time of the last
 * record, `lastReceivedAgo` how long ago it arrived. `status` is one badge
 * with the latest error below it; `completionHealth` shows completion and
 * health as two badges.
 */
export type ScanColumnKind =
  | 'hostAndScanId'
  | 'host'
  | 'scanId'
  | 'scanStarted'
  | 'firstReceived'
  | 'lastReceived'
  | 'lastReceivedAgo'
  | 'records'
  | 'status'
  | 'completionHealth'
  | 'removal';

export interface ScanColumn {
  kind: ScanColumnKind;
  width?: number;
}

const COLUMN_HEADERS: Record<ScanColumnKind, string> = {
  hostAndScanId: 'Source host / scan ID',
  host: 'Host',
  scanId: 'Scan ID',
  scanStarted: 'Scan started',
  firstReceived: 'First received',
  lastReceived: 'Last received',
  lastReceivedAgo: 'Last received',
  records: 'Records',
  status: 'Status',
  completionHealth: 'Completion / health',
  removal: 'Action',
};

const COLUMN_ALIGN: Partial<Record<ScanColumnKind, 'right' | 'center'>> = {
  records: 'right',
  removal: 'center',
};

/**
 * Where the table sits: 'card' inside the Receiver's case card, compact and
 * in a list of fixed height; 'section' as a section of its own page, as tall
 * as its rows up to a limit.
 */
export type ScansTableLayout = 'card' | 'section';

const LAYOUTS = {
  card: { bg: 'dark.8', px: 'sm', py: 'xs', titleSize: 'sm', verticalSpacing: 'xs', horizontalSpacing: 'sm' },
  section: { bg: 'dark.7', px: 'md', py: 'sm', titleSize: undefined, verticalSpacing: 'sm', horizontalSpacing: 'md' },
} as const;

const EMPTY_SCAN_LIST_HEIGHT = 220;
const MAX_SCAN_LIST_HEIGHT = 496;
const SCAN_TABLE_HEADER_HEIGHT = 56;
const ESTIMATED_SCAN_ROW_HEIGHT = 88;
const MAX_SECTION_LIST_HEIGHT = 440;

// A scan time in UTC: the date above the time of day.
export function ScanTime({ value }: { value?: string }) {
  if (!value) return <Text size="xs" c="dimmed">—</Text>;
  if (Number.isNaN(parseAsUtc(value).getTime())) {
    return <Text size="xs" ff="monospace">{value}</Text>;
  }
  const dateLabel = formatUtcDate(value);
  const timeLabel = formatUtcTime(value);
  return (
    <Text
      component="time"
      dateTime={value}
      title={formatAbsoluteTime(value)}
      size="xs"
      ff="monospace"
    >
      <Text component="span" inherit style={{ whiteSpace: 'nowrap' }}>{dateLabel}</Text>
      <br />
      <Text component="span" inherit c="dimmed" style={{ whiteSpace: 'nowrap' }}>{timeLabel}</Text>
    </Text>
  );
}

function HostSwatch({ hostname }: { hostname: string }) {
  return (
    <Box
      aria-hidden="true"
      style={{
        width: 8,
        height: 8,
        borderRadius: 2,
        background: getHostnameColor(hostname),
        flexShrink: 0,
      }}
    />
  );
}

// The network address that sent the scan, as the receiver recorded it, with a
// warning when its records came from more than one address, and the frames
// the receiver rejected on its connections. A file import records none.
export function ScanSender({ scan }: { scan: IngestScanSummary }) {
  const rejected = scan.rejected_frames ?? 0;
  const rejectedLine = rejected > 0 ? (
    <Text size="xs" c="orange.4" truncate title="It does not count toward clean population statistics; remove the scan to clear this.">
      {formatCount(rejected)} rejected {rejected === 1 ? 'frame' : 'frames'} on its connection
    </Text>
  ) : null;
  if (!scan.first_peer) return rejectedLine;
  if (!scan.several_peers) {
    return (
      <>
        <Text size="xs" c="dimmed" ff="monospace" truncate title={`Sent from ${scan.first_peer}`}>
          from {scan.first_peer}
        </Text>
        {rejectedLine}
      </>
    );
  }
  const detail = `Records of this scan came from more than one address: first ${scan.first_peer}, last ${scan.last_peer || 'unknown'}. It does not count toward clean population statistics.`;
  return (
    <>
      <Tooltip label={detail} multiline maw={360} withArrow>
        <Text size="xs" c="orange.4" ff="monospace" truncate aria-label={detail}>
          from {scan.first_peer} and others
        </Text>
      </Tooltip>
      {rejectedLine}
    </>
  );
}

interface ScanRowContext {
  hostname: string;
  lastReceivedAgo?: string;
  removalDisabledReason?: string;
  onRequestRemoval: (scan: IngestScanSummary) => void;
}

// Marks a row that is no scan of a host: what a Thunderstorm service sent.
function ScanKindBadge({ scan }: { scan: IngestScanSummary }) {
  const label = scanKindLabel(scan);
  if (!label) return null;
  return (
    <Tooltip label={scanKindDescription(scan)} multiline maw={380} withArrow>
      <Badge size="xs" variant="outline" color="grape" mt={2} tabIndex={0}>{label}</Badge>
    </Tooltip>
  );
}

function scanCell(kind: ScanColumnKind, scan: IngestScanSummary, row: ScanRowContext): ReactNode {
  const { hostname } = row;
  switch (kind) {
    case 'hostAndScanId':
      return (
        <Table.Td key={kind}>
          <Group gap={7} wrap="nowrap" style={{ minWidth: 0 }}>
            <HostSwatch hostname={hostname} />
            <Box style={{ minWidth: 0 }}>
              <Text size="xs" fw={700} ff="monospace" truncate title={hostname}>
                {hostname}
              </Text>
              <Text
                size="xs"
                c="dimmed"
                ff="monospace"
                truncate
                title={scan.scan_id || 'Scan ID not identified'}
              >
                {scan.scan_id || 'Scan ID not identified'}
              </Text>
              <ScanKindBadge scan={scan} />
              <ScanSender scan={scan} />
            </Box>
          </Group>
        </Table.Td>
      );
    case 'host':
      return (
        <Table.Td key={kind}>
          <Group gap={7} wrap="nowrap">
            <HostSwatch hostname={hostname} />
            <Box style={{ minWidth: 0 }}>
              <Text size="xs" fw={700} ff="monospace" truncate title={hostname}>{hostname}</Text>
              <ScanKindBadge scan={scan} />
            </Box>
          </Group>
        </Table.Td>
      );
    case 'scanId':
      return (
        <Table.Td key={kind}>
          <Text size="xs" ff="monospace" truncate title={scan.scan_id || 'Not identified'}>
            {scan.scan_id || 'Not identified'}
          </Text>
        </Table.Td>
      );
    case 'scanStarted':
      return (
        <Table.Td key={kind}>
          <ScanTime value={scan.startup_observed_at || scan.first_received_at} />
          <Text size="xs" c="dimmed" mt={2}>{scanStartBasis(scan)}</Text>
        </Table.Td>
      );
    case 'firstReceived':
      return <Table.Td key={kind}><ScanTime value={scan.first_received_at} /></Table.Td>;
    case 'lastReceived':
      return <Table.Td key={kind}><ScanTime value={scan.last_received_at} /></Table.Td>;
    case 'lastReceivedAgo':
      return (
        <Table.Td key={kind}>
          {scan.last_received_at ? (
            <Tooltip label={formatAbsoluteTime(scan.last_received_at)} withArrow>
              <Text
                component="time"
                dateTime={scan.last_received_at}
                size="xs"
                ff="monospace"
                style={{ whiteSpace: 'nowrap' }}
              >
                {row.lastReceivedAgo}
              </Text>
            </Tooltip>
          ) : <Text size="xs" c="dimmed">—</Text>}
        </Table.Td>
      );
    case 'records':
      return (
        <Table.Td key={kind} ta="right">
          <Text size="xs" ff="monospace" fw={700}>{formatCount(scan.records)}</Text>
        </Table.Td>
      );
    case 'status': {
      const status = scanStatus(scan);
      return (
        <Table.Td key={kind}>
          <Badge color={status.color} variant="light" size="sm">{status.label}</Badge>
          {scan.last_error_message ? (
            <Tooltip
              label={scan.last_error_at
                ? `${scan.last_error_message} · ${formatAbsoluteTime(scan.last_error_at)}`
                : scan.last_error_message}
              multiline
              maw={420}
              withArrow
            >
              <Text size="xs" c="red.3" mt={3} truncate>
                {scan.last_error_message}
              </Text>
            </Tooltip>
          ) : null}
        </Table.Td>
      );
    }
    case 'completionHealth': {
      const completion = scanCompletion(scan);
      const health = scanHealth(scan);
      const healthDetail = scan.last_error_message;
      return (
        <Table.Td key={kind}>
          <Group gap={5} wrap="wrap">
            <Badge size="xs" variant="light" color={completion.color}>{completion.label}</Badge>
            <Tooltip
              label={healthDetail || health.label}
              disabled={!healthDetail}
              multiline
              maw={380}
              withArrow
            >
              <Badge
                size="xs"
                variant="outline"
                color={health.color}
                aria-label={healthDetail ? `${health.label}: ${healthDetail}` : health.label}
              >
                {health.label}
              </Badge>
            </Tooltip>
          </Group>
        </Table.Td>
      );
    }
    case 'removal': {
      const removalBlockReason = row.removalDisabledReason || scanRemovalBlockReason(scan);
      return (
        <Table.Td key={kind}>
          <Box ta="center">
            <Tooltip
              label={removalBlockReason || (scanIsComplete(scan)
                ? 'Delete this completed scan and all of its received evidence'
                : 'Delete this incomplete scan and all of its received evidence')}
            >
              <span>
                <ActionIcon
                  size="sm"
                  variant="subtle"
                  color="red"
                  disabled={Boolean(removalBlockReason)}
                  onClick={() => row.onRequestRemoval(scan)}
                  aria-label={`Delete scan ${scan.scan_id || 'with unknown ID'} from ${hostname}`}
                >
                  <IconTrash size={14} />
                </ActionIcon>
              </span>
            </Tooltip>
          </Box>
        </Table.Td>
      );
    }
  }
}

const ScanRow = memo(function ScanRow({
  scan,
  columns,
  lastReceivedAgo,
  removalDisabledReason,
  onRequestRemoval,
}: {
  scan: IngestScanSummary;
  columns: readonly ScanColumn[];
  lastReceivedAgo?: string;
  removalDisabledReason?: string;
  onRequestRemoval: (scan: IngestScanSummary) => void;
}) {
  const row: ScanRowContext = {
    hostname: scan.hostname?.trim() || 'Unknown host',
    lastReceivedAgo,
    removalDisabledReason,
    onRequestRemoval,
  };
  return <Table.Tr>{columns.map(({ kind }) => scanCell(kind, scan, row))}</Table.Tr>;
});

interface ScanRowsTableProps {
  scans: IngestScanSummary[];
  columns: readonly ScanColumn[];
  layout: ScansTableLayout;
  minWidth: number;
  // One label per scan for a `lastReceivedAgo` column.
  lastReceivedAgo?: string[];
  removalDisabledReason?: string;
  onRequestRemoval: (scan: IngestScanSummary) => void;
}

function sameLabels(left: string[] | undefined, right: string[] | undefined): boolean {
  if (left === right) return true;
  return left !== undefined
    && right !== undefined
    && left.length === right.length
    && left.every((label, index) => label === right[index]);
}

function sameRowsTableProps(previous: ScanRowsTableProps, next: ScanRowsTableProps): boolean {
  const { lastReceivedAgo: previousLabels, ...previousRest } = previous;
  const { lastReceivedAgo: nextLabels, ...nextRest } = next;
  return shallowEqual(previousRest, nextRest) && sameLabels(previousLabels, nextLabels);
}

// Mantine hands every Table.Tr and Table.Td a new context value whenever the
// Table renders, which re-renders all rows. Render the table only when a scan
// or a displayed relative time changed, so that a poll in which no scan
// changed renders no row.
const ScanRowsTable = memo(function ScanRowsTable({
  scans,
  columns,
  layout,
  minWidth,
  lastReceivedAgo,
  removalDisabledReason,
  onRequestRemoval,
}: ScanRowsTableProps) {
  const { verticalSpacing, horizontalSpacing } = LAYOUTS[layout];
  return (
    <Table
      stickyHeader
      striped
      highlightOnHover
      verticalSpacing={verticalSpacing}
      horizontalSpacing={horizontalSpacing}
      miw={minWidth}
    >
      <Table.Thead>
        <Table.Tr>
          {columns.map(({ kind, width }) => (
            <Table.Th key={kind} w={width} ta={COLUMN_ALIGN[kind]}>{COLUMN_HEADERS[kind]}</Table.Th>
          ))}
        </Table.Tr>
      </Table.Thead>
      <Table.Tbody>
        {scans.map((scan, index) => (
          <ScanRow
            key={scanRowKey(scan, index)}
            scan={scan}
            columns={columns}
            lastReceivedAgo={lastReceivedAgo?.[index]}
            removalDisabledReason={removalDisabledReason}
            onRequestRemoval={onRequestRemoval}
          />
        ))}
      </Table.Tbody>
    </Table>
  );
}, sameRowsTableProps);

export interface ReceivedScansTableProps {
  scans: IngestScanSummary[];
  // A constant of the caller, so that rows can skip rendering.
  columns: readonly ScanColumn[];
  // 'stable' lists the oldest scan first, so rows keep their place while a
  // session grows; 'recent' lists connected scans first, then the most
  // recently received.
  order: 'stable' | 'recent';
  layout: ScansTableLayout;
  title: string;
  description: string;
  scrollLabel: string;
  minWidth: number;
  onRequestRemoval?: (scan: IngestScanSummary) => void;
  removalDisabledReason?: string;
}

export function ReceivedScansTable({
  scans,
  columns,
  order,
  layout,
  title,
  description,
  scrollLabel,
  minWidth,
  onRequestRemoval,
  removalDisabledReason,
}: ReceivedScansTableProps) {
  const style = LAYOUTS[layout];
  const orderedScans = useMemo(
    () => [...scans].sort(order === 'recent' ? recentScanOrder : stableScanOrder),
    [scans, order],
  );
  // Relative times move with the clock rather than with the data, so they are
  // recomputed on every render and passed down as plain strings.
  const lastReceivedAgo = columns.some(({ kind }) => kind === 'lastReceivedAgo')
    ? orderedScans.map((scan) => formatRelativeTime(scan.last_received_at, { short: true }))
    : undefined;
  const headingId = useId();
  const viewportRef = useRef<HTMLDivElement>(null);
  const scrollPositionRef = useRef({ x: 0, y: 0 });
  const onRequestRemovalRef = useRef(onRequestRemoval);
  const requestRemoval = useCallback(
    (scan: IngestScanSummary) => onRequestRemovalRef.current?.(scan),
    [],
  );
  const scanListHeight = orderedScans.length === 0
    ? EMPTY_SCAN_LIST_HEIGHT
    : Math.min(
        MAX_SCAN_LIST_HEIGHT,
        SCAN_TABLE_HEADER_HEIGHT + (orderedScans.length * ESTIMATED_SCAN_ROW_HEIGHT),
      );

  useEffect(() => {
    onRequestRemovalRef.current = onRequestRemoval;
  }, [onRequestRemoval]);

  useLayoutEffect(() => {
    const viewport = viewportRef.current;
    if (!viewport) return;
    const maxLeft = Math.max(0, viewport.scrollWidth - viewport.clientWidth);
    const maxTop = Math.max(0, viewport.scrollHeight - viewport.clientHeight);
    viewport.scrollLeft = Math.min(scrollPositionRef.current.x, maxLeft);
    viewport.scrollTop = Math.min(scrollPositionRef.current.y, maxTop);
  }, [orderedScans]);

  const rows = orderedScans.length > 0 ? (
    <ScanRowsTable
      scans={orderedScans}
      columns={columns}
      layout={layout}
      minWidth={minWidth}
      lastReceivedAgo={lastReceivedAgo}
      removalDisabledReason={removalDisabledReason}
      onRequestRemoval={requestRemoval}
    />
  ) : null;
  // In a card the note fills the list's fixed height; in a section it takes
  // the list's place below a divider.
  const emptyNote = (
    <Box
      h={layout === 'card' ? scanListHeight : undefined}
      px={style.px}
      py="xl"
      ta="center"
      style={layout === 'section' ? { borderTop: '1px solid var(--mantine-color-dark-5)' } : undefined}
    >
      <Text size="sm" fw={600}>No identified scan yet</Text>
      <Text size="xs" c="dimmed" mt={4}>
        Scan rows appear as soon as THOR Lens can identify a hostname and scan ID.
      </Text>
    </Box>
  );
  const scrollProps = {
    type: 'auto',
    offsetScrollbars: true,
    viewportRef,
    onScrollPositionChange: (position: { x: number; y: number }) => { scrollPositionRef.current = position; },
    'aria-label': scrollLabel,
  } as const;

  return (
    <Paper component="section" bg={style.bg} withBorder style={{ overflow: 'hidden' }} aria-labelledby={headingId}>
      <Group justify="space-between" gap="sm" px={style.px} py={style.py} wrap="wrap">
        <Box>
          <Text id={headingId} size={style.titleSize} fw={700}>{title}</Text>
          <Text size="xs" c="dimmed">{description}</Text>
        </Box>
        <Badge color="gray" variant="light">
          {formatCount(scans.length)} {scans.length === 1 ? 'scan' : 'scans'}
        </Badge>
      </Group>
      {layout === 'card' ? (
        <ScrollArea h={scanListHeight} {...scrollProps}>{rows ?? emptyNote}</ScrollArea>
      ) : rows ? (
        <ScrollArea.Autosize mah={MAX_SECTION_LIST_HEIGHT} {...scrollProps}>{rows}</ScrollArea.Autosize>
      ) : emptyNote}
    </Paper>
  );
}
