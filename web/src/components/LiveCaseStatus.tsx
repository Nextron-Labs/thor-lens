import { Badge, Box, Button, Group, Loader, Text, Tooltip } from '@mantine/core';
import { IconActivity, IconAlertTriangle, IconCheck } from '@tabler/icons-react';
import { useEffect, useState } from 'react';
import * as api from '../api/client';
import type { CaseMeta, IngestScanSummary, ScanState } from '../api/types';
import { deriveHostCoverage } from '../utils/hostCoverage';

const NUMBER_FORMAT = new Intl.NumberFormat();

function scanState(scan: IngestScanSummary, lifecycle?: string): ScanState {
  if (scan.state || scan.scan_state) return scan.state ?? scan.scan_state ?? 'unknown';
  if (scan.finish_observed) return 'complete';
  if (lifecycle === 'open') return 'receiving';
  if (lifecycle === 'finalizing' || lifecycle === 'published') return 'partial';
  return 'unknown';
}

function formatRelativeTime(value: string): string {
  const timestamp = new Date(value).getTime();
  if (!Number.isFinite(timestamp)) return value;
  const seconds = Math.max(0, Math.round((Date.now() - timestamp) / 1_000));
  if (seconds < 5) return 'just now';
  if (seconds < 60) return `${seconds}s ago`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes}m ago`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours}h ago`;
  return `${Math.floor(hours / 24)}d ago`;
}

function absoluteTime(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return new Intl.DateTimeFormat(undefined, {
    dateStyle: 'medium',
    timeStyle: 'medium',
  }).format(date);
}

function countScans(scans: IngestScanSummary[], state: ScanState, lifecycle?: string): number {
  return scans.filter((scan) => scanState(scan, lifecycle) === state).length;
}

function readableError(error: unknown): string {
  return error instanceof Error ? error.message : 'The receiver review could not be opened.';
}

export function LiveCaseStatus({
  meta,
  onReviewReceiver,
}: {
  meta: CaseMeta | null;
  onReviewReceiver: () => Promise<void>;
}) {
  const ingestion = meta?.ingestion?.network_received ? meta.ingestion : null;
  const lifecycle = ingestion?.lifecycle;
  const networkReceived = Boolean(ingestion);
  const sessionId = ingestion?.session_id;
  const caseName = meta?.case_name;
  const [reviewPending, setReviewPending] = useState(false);
  const [reviewError, setReviewError] = useState<string | null>(null);
  const [activeConnections, setActiveConnections] = useState<number | undefined>(undefined);

  useEffect(() => {
    if (!networkReceived || lifecycle !== 'open') {
      setActiveConnections(undefined);
      return undefined;
    }

    let stopped = false;
    let timer: number | null = null;
    let controller: AbortController | null = null;
    const schedule = (delay: number) => {
      if (stopped || document.hidden) return;
      timer = window.setTimeout(() => void poll(), delay);
    };
    const poll = async () => {
      if (stopped || document.hidden) return;
      controller = new AbortController();
      try {
        const response = await api.getNetworkIngest(controller.signal);
        if (stopped) return;
        const snapshot = response.session ?? response.snapshot;
        const sameSession = !sessionId
          || !snapshot?.session_id
          || sessionId === snapshot.session_id;
        const sameCase = !caseName
          || !snapshot?.case_name
          || caseName.trim().toLowerCase() === snapshot.case_name.trim().toLowerCase();
        setActiveConnections(
          snapshot && sameSession && sameCase ? snapshot.active_connections : undefined,
        );
        schedule(2_000);
      } catch (error) {
        if (stopped || (error instanceof DOMException && error.name === 'AbortError')) return;
        setActiveConnections(undefined);
        schedule(5_000);
      }
    };
    const handleVisibilityChange = () => {
      if (document.hidden) {
        if (timer !== null) window.clearTimeout(timer);
        controller?.abort();
        return;
      }
      schedule(0);
    };

    document.addEventListener('visibilitychange', handleVisibilityChange);
    schedule(0);
    return () => {
      stopped = true;
      if (timer !== null) window.clearTimeout(timer);
      controller?.abort();
      document.removeEventListener('visibilitychange', handleVisibilityChange);
    };
  }, [caseName, lifecycle, networkReceived, sessionId]);

  if (!ingestion) return null;

  const scans = ingestion.scans ?? [];
  const effectiveLifecycle = lifecycle ?? 'published';
  const completeScans = countScans(scans, 'complete', effectiveLifecycle);
  const receivingScans = countScans(scans, 'receiving', effectiveLifecycle);
  const partialScans = countScans(scans, 'partial', effectiveLifecycle);
  const unknownScans = countScans(scans, 'unknown', effectiveLifecycle);
  const hostCoverage = deriveHostCoverage(scans, meta?.hostnames ?? [], {
    identifiedScans: ingestion.identified_scans,
    unidentifiedRecords: ingestion.unidentified_records,
  });
  const hostCount = new Set([
    ...(meta?.hostnames ?? []),
    ...scans.map((scan) => scan.hostname ?? ''),
  ].map((hostname) => hostname.trim()).filter(Boolean)).size;
  const materializedRecords = ingestion.materialized_records
    ?? meta?.source_records
    ?? meta?.input_lines
    ?? 0;
  const live = lifecycle === 'open' || lifecycle === 'finalizing';
  const completion = ingestion.source_status ?? ingestion.completeness;
  const coverage = ingestion.coverage_status ?? ingestion.coverage;
  const aggregateSealedPartial = (
    ingestion.allow_partial === true
    || ingestion.finalization?.allow_partial === true
    || partialScans > 0
    || unknownScans > 0
    || completion !== 'reported_complete'
    || coverage !== 'count_consistent'
  );
  const sealedPartial = !live && (
    hostCoverage.state === 'partial'
    || (hostCoverage.state === 'unknown' && aggregateSealedPartial)
  );
  const sealedCompleteWithRetainedAttempts = !live
    && hostCoverage.state === 'complete'
    && hostCoverage.retainedIncompleteAttemptCount > 0;
  const activeConnectionSafe = activeConnections === 0;
  const hasQueryableData = materializedRecords > 0 || (meta?.timeline_rows ?? 0) > 0;
  const canFinalize = lifecycle === 'open'
    && activeConnectionSafe
    && hasQueryableData
    && !reviewPending;

  const openReceiverReview = async () => {
    if (!canFinalize) return;
    setReviewPending(true);
    setReviewError(null);
    try {
      await onReviewReceiver();
    } catch (error) {
      setReviewError(readableError(error));
    } finally {
      setReviewPending(false);
    }
  };

  const finalizeDisabledReason = activeConnections === undefined
    ? 'Connection status is unavailable. Return to case setup to finalize safely.'
    : activeConnections > 0
      ? `Wait for ${activeConnections} active ${activeConnections === 1 ? 'connection' : 'connections'} to close before finalizing.`
      : !hasQueryableData
        ? 'Wait until at least one event is available for analysis.'
        : 'Open the receiver review to inspect scan attempts before sealing.';

  if (!live && !sealedPartial && !sealedCompleteWithRetainedAttempts) return null;

  if (sealedCompleteWithRetainedAttempts) {
    const retainedAttempts = hostCoverage.retainedIncompleteAttemptCount;
    return (
      <Box
        component="section"
        px="md"
        py={7}
        style={{
          background: 'color-mix(in srgb, var(--mantine-color-green-9) 20%, var(--mantine-color-dark-8))',
          borderBottom: '1px solid color-mix(in srgb, var(--mantine-color-green-7) 42%, var(--mantine-color-dark-5))',
        }}
        aria-label="Complete host coverage with retained scan attempts"
      >
        <Group gap="sm" wrap="wrap">
          <IconCheck size={16} color="var(--mantine-color-green-4)" style={{ flexShrink: 0 }} />
          <Badge size="sm" variant="light" color="green" tt="none">Host coverage complete</Badge>
          <Text size="xs" c="dimmed">
            {hostCoverage.coveredHostCount}/{hostCoverage.observedHostCount} observed hosts have a completed scan
          </Text>
          <Tooltip
            label={retainedAttempts === 1
              ? 'The affected host also has at least one completed scan.'
              : 'Every affected host also has at least one completed scan.'}
            withArrow
          >
            <Badge size="sm" variant="light" color="orange" tt="none">
              {retainedAttempts} incomplete {retainedAttempts === 1 ? 'attempt' : 'attempts'} retained
            </Badge>
          </Tooltip>
        </Group>
      </Box>
    );
  }

  if (sealedPartial) {
    const hostCoverageKnown = hostCoverage.state === 'partial';
    const retainedAttempts = hostCoverage.retainedIncompleteAttemptCount;
    return (
      <Box
        component="section"
        px="md"
        py={7}
        style={{
          background: 'color-mix(in srgb, var(--mantine-color-orange-9) 24%, var(--mantine-color-dark-8))',
          borderBottom: '1px solid color-mix(in srgb, var(--mantine-color-orange-7) 48%, var(--mantine-color-dark-5))',
        }}
        aria-label="Partial case coverage"
      >
        <Group gap="sm" wrap="wrap">
          <IconAlertTriangle size={16} color="var(--mantine-color-orange-4)" style={{ flexShrink: 0 }} />
          <Badge size="sm" variant="light" color="orange" tt="none">
            {hostCoverageKnown ? 'Partial host coverage' : 'Partial scan coverage'}
          </Badge>
          {hostCoverageKnown ? (
            <Text size="xs" c="dimmed">
              {hostCoverage.coveredHostCount}/{hostCoverage.observedHostCount} observed hosts have a completed scan
            </Text>
          ) : scans.length > 0 ? (
            <Text size="xs" c="dimmed">
              {completeScans} complete · {partialScans + unknownScans} not confirmed complete
            </Text>
          ) : null}
          {hostCoverageKnown && retainedAttempts > 0 ? (
            <Text size="xs" c="dimmed">
              {retainedAttempts} incomplete {retainedAttempts === 1 ? 'attempt' : 'attempts'} retained
            </Text>
          ) : null}
          <Text size="xs" c="orange.2" fw={600}>
            Missing findings are not negative evidence.
          </Text>
        </Group>
      </Box>
    );
  }

  return (
    <>
      <Box
        component="section"
        px="md"
        py={7}
        style={{
          background: 'color-mix(in srgb, var(--mantine-color-cyan-9) 28%, var(--mantine-color-dark-8))',
          borderBottom: '1px solid color-mix(in srgb, var(--mantine-color-cyan-7) 50%, var(--mantine-color-dark-5))',
        }}
        aria-label="Live case status"
      >
        <Group justify="space-between" gap="sm" wrap="nowrap">
          <Group gap="sm" wrap="nowrap" style={{ minWidth: 0 }}>
            {lifecycle === 'finalizing' ? (
              <Loader size={14} color="cyan" />
            ) : (
              <IconActivity size={16} color="var(--mantine-color-cyan-4)" style={{ flexShrink: 0 }} />
            )}
            <Group gap={6} wrap="wrap" style={{ minWidth: 0 }}>
              <Badge size="sm" variant="light" color="cyan" tt="none">
                {lifecycle === 'finalizing' ? 'Finalizing' : receivingScans > 0 ? 'Receiving' : 'Live case'}
              </Badge>
              {hostCount > 0 ? <Text size="xs">{hostCount} {hostCount === 1 ? 'host' : 'hosts'}</Text> : null}
              {scans.length > 0 ? (
                <Text size="xs" c="dimmed">
                  {completeScans} complete · {receivingScans} receiving
                  {partialScans > 0 ? ` · ${partialScans} partial` : ''}
                  {unknownScans > 0 ? ` · ${unknownScans} unknown` : ''}
                </Text>
              ) : null}
              {ingestion.last_received_at ? (
                <Tooltip label={absoluteTime(ingestion.last_received_at)} withArrow>
                  <Text size="xs" c="dimmed">
                    Last record received {formatRelativeTime(ingestion.last_received_at)}
                  </Text>
                </Tooltip>
              ) : null}
              {materializedRecords > 0 ? (
                <Text size="xs" c="dimmed">
                  {NUMBER_FORMAT.format(materializedRecords)} records available
                </Text>
              ) : null}
              <Text size="xs" c="cyan.2" fw={600}>
                Additional findings may appear.
              </Text>
            </Group>
          </Group>

          {lifecycle === 'open' ? (
            <Tooltip label={finalizeDisabledReason} disabled={canFinalize} withArrow>
              <span>
                <Button
                  size="compact-xs"
                  variant="light"
                  color="cyan"
                  disabled={!canFinalize}
                  loading={reviewPending}
                  onClick={() => void openReceiverReview()}
                >
                  Review and seal
                </Button>
              </span>
            </Tooltip>
          ) : null}
        </Group>
        {reviewError ? (
          <Text size="xs" c="red.4" mt={5} role="alert">{reviewError}</Text>
        ) : null}
      </Box>
    </>
  );
}
