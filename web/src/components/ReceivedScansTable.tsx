import {
  ActionIcon,
  Badge,
  Box,
  Button,
  Group,
  ScrollArea,
  Table,
  Text,
  Tooltip,
  VisuallyHidden,
} from '@mantine/core';
import { IconChevronRight, IconDownload, IconTrash } from '@tabler/icons-react';
import {
  Fragment,
  memo,
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { receivedLogArchiveURL, receivedLogURL } from '../api/client';
import type { IngestScanSummary, IngestSourceSummary, ReceivedLogsResponse } from '../api/types';
import { getHostnameColor } from '../theme';
import { formatUtcDate, formatUtcTime, parseAsUtc } from '../utils/eventTime';
import { formatAbsoluteTime, formatBytes, formatCount, formatRelativeTime } from '../utils/format';
import {
  formatModuleProgress,
  formatScanRuntime,
  recentScanOrder,
  scanCompletion,
  scanCurrentModule,
  scanIdentityKey,
  scanIsConnected,
  scanRuntime,
  scanKindDescription,
  scanKindLabel,
  scanModuleProgress,
  scanHealth,
  scanIsComplete,
  scanRowKey,
  scanStatus,
  stableScanOrder,
} from '../utils/ingestScan';
import { scanRemovalBlockReason, scanStartBasis } from '../utils/ingestView';
import { shallowEqual } from '../utils/shallowEqual';
import { ScanInitDetails } from './ScanInitDetails';

// The table of received scans, one row per THOR scan, that the Receiver
// panel and the Operations view share. Each picks its columns, row order and
// layout.

/**
 * A column of the table. `lastReceived` shows the date and time of the last
 * record, `lastReceivedAgo` how long ago it arrived, above its time of day. `status` is one badge
 * with the latest error below it; `completionHealth` shows completion and
 * health as two badges. `runtime` follows THOR's own start and completion
 * records, `module` is the module that runs and how many of the scan's
 * modules are done, `size` the size of the scan's log on disk and `download`
 * the link to that log. `expand` opens, below the row, what the scan said
 * about its system and its start.
 */
export type ScanColumnKind =
  | 'expand'
  | 'hostAndScanId'
  | 'host'
  | 'scanId'
  | 'scanStarted'
  | 'runtime'
  | 'module'
  | 'firstReceived'
  | 'lastReceived'
  | 'lastReceivedAgo'
  | 'records'
  | 'size'
  | 'status'
  | 'completionHealth'
  | 'download'
  | 'removal';

export interface ScanColumn {
  kind: ScanColumnKind;
  width?: number;
}

const COLUMN_HEADERS: Record<ScanColumnKind, string> = {
  expand: '',
  hostAndScanId: 'Source host / scan ID',
  host: 'Host',
  scanId: 'Scan ID',
  scanStarted: 'Scan started',
  runtime: 'Runtime',
  module: 'Module',
  firstReceived: 'First received',
  lastReceived: 'Last received',
  lastReceivedAgo: 'Last received',
  records: 'Records',
  size: 'Size',
  status: 'Status',
  completionHealth: 'Completion / health',
  download: 'Log',
  removal: 'Action',
};

const COLUMN_ALIGN: Partial<Record<ScanColumnKind, 'right' | 'center'>> = {
  expand: 'center',
  records: 'right',
  size: 'right',
  download: 'center',
  removal: 'center',
};

/**
 * Where the table sits: 'card' inside the Receiver's case card, compact and
 * in a list of fixed height; 'section' as a section of its own page, as tall
 * as its rows up to a limit.
 */
export type ScansTableLayout = 'card' | 'section';

const LAYOUTS = {
  card: { px: 'sm', py: 'xs', titleSize: 'sm', verticalSpacing: 'xs', horizontalSpacing: 'sm' },
  section: { px: 'md', py: 'sm', titleSize: undefined, verticalSpacing: 'sm', horizontalSpacing: 'md' },
} as const;

const EMPTY_SCAN_LIST_HEIGHT = 220;
const MAX_SCAN_LIST_HEIGHT = 496;
const SCAN_TABLE_HEADER_HEIGHT = 56;
const ESTIMATED_SCAN_ROW_HEIGHT = 88;
const MAX_SECTION_LIST_HEIGHT = 440;
// The room a list gains while the details of a scan are open, and its limit.
const OPEN_DETAILS_HEIGHT = 420;
const MAX_OPEN_LIST_HEIGHT = 920;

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
  // The size of the scan's log, and where its download is.
  sizeBytes?: number;
  downloadHref?: string;
  // Whether the scan's startup details can be shown, and whether they are.
  expandable: boolean;
  expanded: boolean;
  onToggleDetails: () => void;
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
    case 'expand': {
      const name = `scan ${scan.scan_id || 'with unknown ID'} from ${hostname}`;
      return (
        <Table.Td key={kind} px={4}>
          <Box ta="center">
            <Tooltip
              label={row.expandable
                ? 'System and scan details: operating system, memory, addresses, account, command line'
                : 'The details can be shown once the receiver has stored the first records of the scan'}
            >
              <span>
                <ActionIcon
                  size="sm"
                  variant="subtle"
                  color="gray"
                  disabled={!row.expandable}
                  aria-expanded={row.expanded}
                  aria-label={`System and scan details of ${name}`}
                  onClick={row.onToggleDetails}
                >
                  <IconChevronRight size={14} style={{ transform: row.expanded ? 'rotate(90deg)' : undefined }} />
                </ActionIcon>
              </span>
            </Tooltip>
          </Box>
        </Table.Td>
      );
    }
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
          {scan.startup_observed_at || scan.first_received_at
            ? <Text size="xs" c="dimmed" mt={2}>{scanStartBasis(scan)}</Text>
            : null}
        </Table.Td>
      );
    case 'runtime': {
      const runtime = scanRuntime(scan);
      return (
        <Table.Td key={kind}>
          {runtime ? (
            <>
              <Text size="xs" ff="monospace" style={{ whiteSpace: 'nowrap' }}>
                {formatScanRuntime(runtime.milliseconds)}
              </Text>
              {runtime.running ? (
                <Text size="xs" c="dimmed" mt={2} style={{ whiteSpace: 'nowrap' }}>
                  {scanIsConnected(scan) ? 'so far' : 'to last record'}
                </Text>
              ) : null}
            </>
          ) : <Text size="xs" c="dimmed">—</Text>}
        </Table.Td>
      );
    }
    case 'module': {
      const module = scanCurrentModule(scan);
      const progress = scanModuleProgress(scan);
      return (
        <Table.Td key={kind}>
          {module ? (
            <Text
              size="xs"
              ff="monospace"
              truncate
              title={progress?.running.includes(module) ? `${module} runs now` : `Module of the last record received: ${module}`}
            >
              {module}
            </Text>
          ) : null}
          {progress ? (
            <Text
              size="xs"
              c="dimmed"
              mt={module ? 2 : 0}
              style={{ whiteSpace: 'nowrap' }}
              title="Modules that finished, of the modules THOR said it runs. It says how many are done, not how long the others take."
            >
              {formatModuleProgress(progress)} modules
            </Text>
          ) : null}
          {!module && !progress ? <Text size="xs" c="dimmed">—</Text> : null}
        </Table.Td>
      );
    }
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
                {Number.isNaN(parseAsUtc(scan.last_received_at).getTime()) ? null : (
                  <>
                    <br />
                    <Text component="span" inherit c="dimmed">{formatUtcTime(scan.last_received_at)}</Text>
                  </>
                )}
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
    case 'size':
      return (
        <Table.Td key={kind} ta="right">
          <Text size="xs" ff="monospace" style={{ whiteSpace: 'nowrap' }}>{formatBytes(row.sizeBytes)}</Text>
        </Table.Td>
      );
    case 'download': {
      const name = `scan ${scan.scan_id || 'with unknown ID'} from ${hostname}`;
      return (
        <Table.Td key={kind}>
          <Box ta="center">
            <Tooltip
              label={row.downloadHref
                ? 'Download this scan\u2019s THOR log as received (JSON Lines)'
                : 'The log can be downloaded once the receiver has stored its first records'}
            >
              <span>
                {row.downloadHref ? (
                  <ActionIcon
                    component="a"
                    href={row.downloadHref}
                    download
                    size="sm"
                    variant="subtle"
                    color="gray"
                    aria-label={`Download the THOR log of ${name}`}
                  >
                    <IconDownload size={14} />
                  </ActionIcon>
                ) : (
                  <ActionIcon size="sm" variant="subtle" color="gray" disabled aria-label={`Download the THOR log of ${name}`}>
                    <IconDownload size={14} />
                  </ActionIcon>
                )}
              </span>
            </Tooltip>
          </Box>
        </Table.Td>
      );
    }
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
  rowKey,
  columns,
  lastReceivedAgo,
  sizeBytes,
  downloadHref,
  caseName,
  fileName,
  expanded,
  onToggleDetails,
  removalDisabledReason,
  onRequestRemoval,
}: {
  scan: IngestScanSummary;
  rowKey: string;
  columns: readonly ScanColumn[];
  lastReceivedAgo?: string;
  sizeBytes?: number;
  downloadHref?: string;
  // The case and the file of the scan's log, which hold its startup details.
  caseName?: string;
  fileName?: string;
  expanded: boolean;
  onToggleDetails: (rowKey: string) => void;
  removalDisabledReason?: string;
  onRequestRemoval: (scan: IngestScanSummary) => void;
}) {
  const expandable = Boolean(caseName && fileName);
  const row: ScanRowContext = {
    hostname: scan.hostname?.trim() || 'Unknown host',
    lastReceivedAgo,
    sizeBytes,
    downloadHref,
    expandable,
    expanded: expandable && expanded,
    onToggleDetails: () => onToggleDetails(rowKey),
    removalDisabledReason,
    onRequestRemoval,
  };
  return (
    <Fragment>
      <Table.Tr>{columns.map(({ kind }) => scanCell(kind, scan, row))}</Table.Tr>
      {row.expanded && caseName && fileName ? (
        <Table.Tr data-scan-details="">
          <Table.Td
            colSpan={columns.length}
            style={{ background: 'var(--mantine-color-dark-8)', borderLeft: '2px solid var(--mantine-color-dark-4)' }}
          >
            <Box
              py={6}
              px="xs"
              role="region"
              aria-label={`System and scan details of scan ${scan.scan_id || 'with unknown ID'} from ${row.hostname}`}
            >
              <ScanInitDetails caseName={caseName} fileName={fileName} />
            </Box>
          </Table.Td>
        </Table.Tr>
      ) : null}
    </Fragment>
  );
});

interface ScanRowsTableProps {
  scans: IngestScanSummary[];
  columns: readonly ScanColumn[];
  layout: ScansTableLayout;
  minWidth: number;
  // One label per scan for a `lastReceivedAgo` column.
  lastReceivedAgo?: string[];
  // One size and one download address per scan, for `size` and `download`.
  sizes?: Array<number | undefined>;
  downloads?: Array<string | undefined>;
  // The case and one log file per scan, for the startup details of a row,
  // and the keys of the rows whose details are open.
  caseName?: string;
  fileNames?: Array<string | undefined>;
  expandedKeys: ReadonlySet<string>;
  onToggleDetails: (rowKey: string) => void;
  removalDisabledReason?: string;
  onRequestRemoval: (scan: IngestScanSummary) => void;
}

function sameValues<T>(left: T[] | undefined, right: T[] | undefined): boolean {
  if (left === right) return true;
  return left !== undefined
    && right !== undefined
    && left.length === right.length
    && left.every((value, index) => value === right[index]);
}

function sameRowsTableProps(previous: ScanRowsTableProps, next: ScanRowsTableProps): boolean {
  const {
    lastReceivedAgo: previousLabels, sizes: previousSizes, downloads: previousDownloads, fileNames: previousFiles,
    ...previousRest
  } = previous;
  const {
    lastReceivedAgo: nextLabels, sizes: nextSizes, downloads: nextDownloads, fileNames: nextFiles,
    ...nextRest
  } = next;
  return shallowEqual(previousRest, nextRest)
    && sameValues(previousLabels, nextLabels)
    && sameValues(previousSizes, nextSizes)
    && sameValues(previousDownloads, nextDownloads)
    && sameValues(previousFiles, nextFiles);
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
  sizes,
  downloads,
  caseName,
  fileNames,
  expandedKeys,
  onToggleDetails,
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
            <Table.Th key={kind} w={width} ta={COLUMN_ALIGN[kind]} px={kind === 'expand' ? 4 : undefined}>
              {kind === 'expand' ? <VisuallyHidden>Details</VisuallyHidden> : COLUMN_HEADERS[kind]}
            </Table.Th>
          ))}
        </Table.Tr>
      </Table.Thead>
      <Table.Tbody>
        {scans.map((scan, index) => {
          const rowKey = scanRowKey(scan, index);
          return (
            <ScanRow
              key={rowKey}
              scan={scan}
              rowKey={rowKey}
              columns={columns}
              lastReceivedAgo={lastReceivedAgo?.[index]}
              sizeBytes={sizes?.[index]}
              downloadHref={downloads?.[index]}
              caseName={caseName}
              fileName={fileNames?.[index]}
              expanded={expandedKeys.has(rowKey)}
              onToggleDetails={onToggleDetails}
              removalDisabledReason={removalDisabledReason}
              onRequestRemoval={onRequestRemoval}
            />
          );
        })}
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
  // The sources of the scans, which carry the size of each scan's log, and
  // the logs the case was received as, for the downloads. Without `logs`
  // the table offers no download.
  sources?: IngestSourceSummary[];
  logs?: ReceivedLogsResponse | null;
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
  sources,
  logs,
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
  // A scan, its source and its log name the same host and scan ID.
  const sizes = useMemo(() => {
    if (!columns.some(({ kind }) => kind === 'size')) return undefined;
    const bytes = new Map<string, number>();
    for (const log of logs?.logs ?? []) bytes.set(scanIdentityKey(log.hostname, log.scan_id), log.bytes);
    // The receiver's status is newer than the list of logs.
    for (const source of sources ?? []) {
      if (source.bytes !== undefined) bytes.set(scanIdentityKey(source.hostname, source.scan_id), source.bytes);
    }
    return orderedScans.map((scan) => bytes.get(scanIdentityKey(scan.hostname, scan.scan_id)));
  }, [columns, logs, sources, orderedScans]);
  // The file of each scan's log: its download and its startup details.
  const fileNames = useMemo(() => {
    if (!logs || !columns.some(({ kind }) => kind === 'download' || kind === 'expand')) return undefined;
    const names = new Map<string, string>();
    for (const log of logs.logs) {
      if (log.scan_ref) names.set(scanIdentityKey(log.hostname, log.scan_id), log.file_name);
    }
    return orderedScans.map((scan) => names.get(scanIdentityKey(scan.hostname, scan.scan_id)));
  }, [columns, logs, orderedScans]);
  const downloads = useMemo(() => {
    if (!logs || !fileNames || !columns.some(({ kind }) => kind === 'download')) return undefined;
    return fileNames.map((fileName) => (fileName ? receivedLogURL(logs.case_name, fileName) : undefined));
  }, [columns, logs, fileNames]);
  const [expandedKeys, setExpandedKeys] = useState<ReadonlySet<string>>(() => new Set());
  const toggleDetails = useCallback((rowKey: string) => {
    setExpandedKeys((current) => {
      const next = new Set(current);
      if (!next.delete(rowKey)) next.add(rowKey);
      return next;
    });
  }, []);
  // Open details need room: the list then grows with them.
  const detailsOpen = orderedScans.some((scan, index) => expandedKeys.has(scanRowKey(scan, index)));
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
      sizes={sizes}
      downloads={downloads}
      caseName={logs?.case_name}
      fileNames={fileNames}
      expandedKeys={expandedKeys}
      onToggleDetails={toggleDetails}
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
    <Box component="section" aria-labelledby={headingId}>
      <Group justify="space-between" gap="sm" pb={style.py} wrap="wrap">
        <Box>
          <Text id={headingId} size={style.titleSize} fw={600}>{title}</Text>
          <Text size="xs" c="dimmed">{description}</Text>
        </Box>
        <Group gap="sm" wrap="wrap">
          {logs && logs.logs.length > 0 ? (
            <Tooltip
              label={`A ZIP archive with one JSON Lines file per scan, each record as THOR sent it (${formatBytes(logs.bytes)} before compression)`}
              multiline
              maw={320}
              withArrow
            >
              <Button
                component="a"
                href={receivedLogArchiveURL(logs.case_name)}
                download
                size="xs"
                variant="default"
                leftSection={<IconDownload size={14} />}
              >
                Download all logs
              </Button>
            </Tooltip>
          ) : null}
          <Badge color="gray" variant="light">
            {formatCount(scans.length)} {scans.length === 1 ? 'scan' : 'scans'}
          </Badge>
        </Group>
      </Group>
      {layout === 'card' ? (
        <ScrollArea
          h={detailsOpen ? Math.min(scanListHeight + OPEN_DETAILS_HEIGHT, MAX_OPEN_LIST_HEIGHT) : scanListHeight}
          {...scrollProps}
        >
          {rows ?? emptyNote}
        </ScrollArea>
      ) : rows ? (
        <ScrollArea.Autosize mah={detailsOpen ? MAX_OPEN_LIST_HEIGHT : MAX_SECTION_LIST_HEIGHT} {...scrollProps}>
          {rows}
        </ScrollArea.Autosize>
      ) : emptyNote}
      {logs && logs.logs.length > 0 ? (
        <Text size="xs" c="dimmed" mt="xs">
          THOR Lens keeps each scan as it was received, one JSON Lines file per scan, in{' '}
          <Text component="code" inherit>{logs.location}</Text> below its cases directory.{' '}
          <Text component="code" inherit>thorlens export-logs --case {logs.case_name} --out &lt;folder&gt;</Text>{' '}
          copies them to a folder.
        </Text>
      ) : null}
    </Box>
  );
}
