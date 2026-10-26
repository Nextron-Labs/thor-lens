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
} from 'react';
import type { IngestScanSummary } from '../api/types';
import { getHostnameColor } from '../theme';
import { formatAbsoluteTime, formatCount } from '../utils/format';
import {
  scanIsComplete,
  scanRowKey,
  scanStatus,
  stableScanOrder,
} from '../utils/ingestScan';
import { scanRemovalBlockReason, scanStartBasis } from '../utils/ingestView';

// The Receiver panel's table of received scans: one row per THOR scan, each
// with its removal action.


const EMPTY_SCAN_LIST_HEIGHT = 220;
const MAX_SCAN_LIST_HEIGHT = 496;
const SCAN_TABLE_HEADER_HEIGHT = 56;
const ESTIMATED_SCAN_ROW_HEIGHT = 88;
// Constructing an Intl formatter costs far more than formatting with one, and
// the scans table formats several timestamps per row on every render.
const DATE_FORMAT = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' });
const TIME_FORMAT = new Intl.DateTimeFormat(undefined, { timeStyle: 'medium' });

export function ScanTime({ value }: { value?: string }) {
  if (!value) return <Text size="xs" c="dimmed">—</Text>;
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return <Text size="xs" ff="monospace">{value}</Text>;
  }
  const dateLabel = DATE_FORMAT.format(date);
  const timeLabel = TIME_FORMAT.format(date);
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

const ScanRow = memo(function ScanRow({
  scan,
  removalDisabledReason,
  onRequestRemoval,
}: {
  scan: IngestScanSummary;
  removalDisabledReason?: string;
  onRequestRemoval: (scan: IngestScanSummary) => void;
}) {
  const hostname = scan.hostname?.trim() || 'Unknown host';
  const status = scanStatus(scan);
  const removalBlockReason = removalDisabledReason || scanRemovalBlockReason(scan);
  const startTime = scan.startup_observed_at || scan.first_received_at;
  const records = scan.records;
  return (
    <Table.Tr>
      <Table.Td>
        <Group gap={7} wrap="nowrap" style={{ minWidth: 0 }}>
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
          </Box>
        </Group>
      </Table.Td>
      <Table.Td>
        <ScanTime value={startTime} />
        <Text size="xs" c="dimmed" mt={2}>{scanStartBasis(scan)}</Text>
      </Table.Td>
      <Table.Td><ScanTime value={scan.first_received_at} /></Table.Td>
      <Table.Td><ScanTime value={scan.last_received_at} /></Table.Td>
      <Table.Td ta="right">
        <Text size="xs" ff="monospace" fw={700}>{formatCount(records)}</Text>
      </Table.Td>
      <Table.Td>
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
      <Table.Td>
        <Box ta="center">
          <Tooltip
            label={removalBlockReason || (scanIsComplete(scan)
              ? 'Remove this completed scan and all of its received evidence'
              : 'Remove this incomplete scan and all of its received evidence')}
          >
            <span>
              <ActionIcon
                size="sm"
                variant="subtle"
                color="red"
                disabled={Boolean(removalBlockReason)}
                onClick={() => onRequestRemoval(scan)}
                aria-label={`Remove scan ${scan.scan_id || 'with unknown ID'} from ${hostname}`}
              >
                <IconTrash size={14} />
              </ActionIcon>
            </span>
          </Tooltip>
        </Box>
      </Table.Td>
    </Table.Tr>
  );
});

// Mantine hands every Table.Tr and Table.Td a new context value whenever the
// Table renders, which re-renders all rows. Memoize the whole table so that a
// poll in which no scan changed renders no row.
const ScanRowsTable = memo(function ScanRowsTable({
  scans,
  removalDisabledReason,
  onRequestRemoval,
}: {
  scans: IngestScanSummary[];
  removalDisabledReason?: string;
  onRequestRemoval: (scan: IngestScanSummary) => void;
}) {
  return (
    <Table
      stickyHeader
      striped
      highlightOnHover
      verticalSpacing="xs"
      horizontalSpacing="sm"
      miw={820}
    >
      <Table.Thead>
        <Table.Tr>
          <Table.Th w={155}>Source host / scan ID</Table.Th>
          <Table.Th w={135}>Scan started</Table.Th>
          <Table.Th w={115}>First received</Table.Th>
          <Table.Th w={115}>Last received</Table.Th>
          <Table.Th w={70} ta="right">Records</Table.Th>
          <Table.Th w={165}>Status</Table.Th>
          <Table.Th w={64} ta="center">Action</Table.Th>
        </Table.Tr>
      </Table.Thead>
      <Table.Tbody>
        {scans.map((scan, index) => (
          <ScanRow
            key={scanRowKey(scan, index)}
            scan={scan}
            removalDisabledReason={removalDisabledReason}
            onRequestRemoval={onRequestRemoval}
          />
        ))}
      </Table.Tbody>
    </Table>
  );
});

export function ReceivedScansTable({
  scans,
  onRequestRemoval,
  removalDisabledReason,
}: {
  scans: IngestScanSummary[];
  onRequestRemoval: (scan: IngestScanSummary) => void;
  removalDisabledReason?: string;
}) {
  const orderedScans = useMemo(() => [...scans].sort(stableScanOrder), [scans]);
  const headingId = useId();
  const viewportRef = useRef<HTMLDivElement>(null);
  const scrollPositionRef = useRef({ x: 0, y: 0 });
  const onRequestRemovalRef = useRef(onRequestRemoval);
  const requestRemoval = useCallback(
    (scan: IngestScanSummary) => onRequestRemovalRef.current(scan),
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

  return (
    <Paper component="section" bg="dark.8" withBorder style={{ overflow: 'hidden' }} aria-labelledby={headingId}>
      <Box px="sm" py="xs">
        <Group justify="space-between" gap="sm" wrap="wrap">
          <Box>
            <Text id={headingId} size="sm" fw={700}>Received scans</Text>
            <Text size="xs" c="dimmed">
              Each row is one THOR scan. A host can contribute more than one scan.
            </Text>
          </Box>
          <Badge color="gray" variant="light">
            {formatCount(scans.length)} {scans.length === 1 ? 'scan' : 'scans'}
          </Badge>
        </Group>
      </Box>
      <ScrollArea
        h={scanListHeight}
        type="auto"
        offsetScrollbars
        viewportRef={viewportRef}
        onScrollPositionChange={(position) => { scrollPositionRef.current = position; }}
        aria-label="Received THOR scans"
      >
        {orderedScans.length > 0 ? (
          <ScanRowsTable
            scans={orderedScans}
            removalDisabledReason={removalDisabledReason}
            onRequestRemoval={requestRemoval}
          />
        ) : (
          <Box h={scanListHeight} px="sm" py="xl" ta="center">
            <Text size="sm" fw={600}>No identified scan yet</Text>
            <Text size="xs" c="dimmed" mt={4}>
              Scan rows appear as soon as THOR Lens can identify a hostname and scan ID.
            </Text>
          </Box>
        )}
      </ScrollArea>
    </Paper>
  );
}
