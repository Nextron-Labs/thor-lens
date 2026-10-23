import { ActionIcon, Badge, Box, Divider, Group, Popover, ScrollArea, Stack, Text, Tooltip } from '@mantine/core';
import { IconInfoCircle } from '@tabler/icons-react';
import type { CaseMeta } from '../api/types';
import { getHostnameColor } from '../theme';

function formatSourceFormat(value?: string): string {
  switch (value) {
    case 'thor_log': return 'Standard THOR JSON log';
    case 'audit_trail': return 'THOR audit trail';
    case 'mixed': return 'Mixed THOR logs';
    default: return value || 'Unknown';
  }
}

function sourceName(path: string): string {
  return path.split(/[\\/]/).pop() || path;
}

function SummaryRow({ label, value }: { label: string; value: string }) {
  return (
    <Group justify="space-between" gap="lg" wrap="nowrap">
      <Text size="xs" c="dimmed">{label}</Text>
      <Text size="xs" fw={600} ta="right">{value}</Text>
    </Group>
  );
}

export function CaseSummaryPopover({
  meta,
  recordRoleSemanticsAvailable,
}: {
  meta: CaseMeta;
  recordRoleSemanticsAvailable: boolean;
}) {
  const sources = meta.source_files || (meta.source_file ? meta.source_file.split(', ') : []);
  const hosts = meta.hostnames || [];
  const assessments = meta.assessment_source_records;
  const timedAssessments = meta.timed_assessment_records;
  const coverage = recordRoleSemanticsAvailable
    && assessments !== undefined
    && assessments > 0
    && timedAssessments !== undefined
    ? `${timedAssessments.toLocaleString()} / ${assessments.toLocaleString()} (${((timedAssessments / assessments) * 100).toFixed(1)}%)`
    : null;
  const ingestion = meta.ingestion?.network_received ? meta.ingestion : null;
  const ingestionCompletion = ingestion?.source_status ?? ingestion?.completeness;
  const ingestionCoverage = ingestion?.coverage_status ?? ingestion?.coverage;
  const ingestionHealth = ingestion?.ingestion_health ?? ingestion?.health;
  const completionConfirmed = ingestionCompletion === 'reported_complete'
    && ingestionCoverage === 'count_consistent';
  const scans = ingestion?.scans || [];
  const scansReportedComplete = scans.filter((scan) => (
    scan.source_status === 'reported_complete'
    || scan.completion_evidence === 'reported_complete'
    || scan.finish_observed === true
  )).length;

  // The size middleware caps the dropdown at the viewport space next to the
  // trigger. The inner stack scrolls instead of the dropdown so the arrow, which
  // sits outside the dropdown box, is not clipped.
  return (
    <Popover
      width={360}
      position="bottom-start"
      shadow="md"
      withArrow
      middlewares={{ flip: true, shift: true, size: { padding: 8 } }}
    >
      <Popover.Target>
        <Tooltip label="Case summary" withArrow>
          <ActionIcon variant="subtle" color="gray" size="sm" aria-label="Open case summary">
            <IconInfoCircle size={15} />
          </ActionIcon>
        </Tooltip>
      </Popover.Target>
      <Popover.Dropdown style={{ display: 'flex', flexDirection: 'column' }}>
        <Stack gap="xs" style={{ minHeight: 0, overflowY: 'auto' }}>
          <Box>
            <Group justify="space-between" gap="xs" wrap="nowrap">
              <Text size="sm" fw={700} truncate>{meta.case_name}</Text>
              {ingestion ? (
                <Badge
                  size="xs"
                  variant="light"
                  color={completionConfirmed ? 'green' : 'orange'}
                  style={{ flexShrink: 0 }}
                >
                  {completionConfirmed ? 'Completion reported' : 'Completeness not confirmed'}
                </Badge>
              ) : null}
            </Group>
            <Text size="xs" c="dimmed">{formatSourceFormat(meta.source_format)}</Text>
          </Box>
          {ingestion ? (
            <>
              <Divider />
              <SummaryRow
                label="Network source status"
                value={ingestionCompletion === 'reported_complete'
                  ? 'Completion reported'
                  : 'Completion not observed'}
              />
              <SummaryRow
                label="Transfer coverage"
                value={ingestionCoverage === 'count_consistent'
                  ? 'Reported totals match'
                  : ingestionCoverage === 'count_mismatch'
                    ? 'Reported totals do not match'
                    : 'Could not be verified'}
              />
              <SummaryRow
                label="Receiver health"
                value={ingestionHealth === 'healthy'
                  ? 'Healthy'
                  : ingestionHealth === 'degraded'
                    ? 'Needs review'
                    : ingestionHealth === 'failed'
                      ? 'Receiver error'
                      : 'Unavailable'}
              />
              {scans.length > 0 ? (
                <SummaryRow
                  label="Scans reporting completion"
                  value={`${scansReportedComplete.toLocaleString()} / ${scans.length.toLocaleString()}`}
                />
              ) : null}
              {!completionConfirmed ? (
                <Text size="xs" c="orange.3">
                  Missing findings are not negative evidence for this case.
                </Text>
              ) : null}
            </>
          ) : null}
          <Divider />
          {coverage ? <SummaryRow label="Assessment time coverage" value={coverage} /> : null}
          {recordRoleSemanticsAvailable && assessments && meta.detection_bearing_source_records !== undefined ? (
            <SummaryRow
              label="Detection-bearing records"
              value={meta.detection_bearing_source_records.toLocaleString()}
            />
          ) : null}
          <SummaryRow
            label="Timeline points"
            value={(meta.timeline_timed_rows ?? Math.max(0, meta.timeline_rows - (meta.untimed_rows || 0))).toLocaleString()}
          />
          {meta.observation_only_rows !== undefined ? (
            <SummaryRow label="Scan messages" value={meta.observation_only_rows.toLocaleString()} />
          ) : null}
          <Divider />
          {hosts.length > 0 ? (
            <Box>
              <Text size="xs" c="dimmed" mb={4}>Hosts ({hosts.length})</Text>
              {/* Not ScrollArea.Autosize: its flex wrapper grows to the longest name and defeats truncate. */}
              <ScrollArea type="auto" scrollbars="y" offsetScrollbars="present" styles={{ viewport: { maxHeight: 180 } }}>
                <Stack gap={3}>
                  {hosts.map((hostname) => (
                    <Group key={hostname} gap={6} wrap="nowrap">
                      <Box
                        aria-hidden="true"
                        style={{ width: 8, height: 8, borderRadius: 2, background: getHostnameColor(hostname), flexShrink: 0 }}
                      />
                      <Text size="xs" ff="monospace" truncate>{hostname}</Text>
                    </Group>
                  ))}
                </Stack>
              </ScrollArea>
            </Box>
          ) : null}
          <Box>
            <Text size="xs" c="dimmed" mb={4}>Sources ({sources.length})</Text>
            <ScrollArea type="auto" scrollbars="y" offsetScrollbars="present" styles={{ viewport: { maxHeight: 120 } }}>
              <Stack gap={2}>
                {sources.map((source) => (
                  <Text key={source} size="xs" ff="monospace" truncate title={source}>
                    {sourceName(source)}
                  </Text>
                ))}
              </Stack>
            </ScrollArea>
          </Box>
        </Stack>
      </Popover.Dropdown>
    </Popover>
  );
}
