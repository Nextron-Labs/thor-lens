import {
  Accordion,
  Alert,
  Badge,
  Box,
  Button,
  Divider,
  Group,
  Loader,
  Paper,
  ScrollArea,
  SimpleGrid,
  Stack,
  Table,
  Text,
  ThemeIcon,
  Title,
} from '@mantine/core';
import { IconAlertTriangle, IconArrowRight, IconCheck } from '@tabler/icons-react';
import type {
  ImportDiagnostic,
  ImportDiagnosticsResponse,
  ImportJob,
  ImportResult,
} from '../api/types';
import { timedAssessmentPercent, timelinePointCount } from '../utils/caseCoverage';
import { formatCount } from '../utils/format';
import { formatDuration } from '../utils/setupImport';

interface SummaryMetricProps {
  label: string;
  value: number | string;
  color?: string;
}

export function SummaryMetric({ label, value, color = 'forensicBlue' }: SummaryMetricProps) {
  return (
    <Paper p="md" bg="dark.7" withBorder>
      <Text size="xs" c="dimmed" mb={4}>{label}</Text>
      <Text size="xl" fw={700} c={color} ff="monospace">
        {typeof value === 'number' ? formatCount(value) : value}
      </Text>
    </Paper>
  );
}

function DiagnosticEntry({ diagnostic, index }: { diagnostic: ImportDiagnostic; index: number }) {
  const location = diagnostic.line > 0
    ? `${diagnostic.source_file || 'source file'} · line ${formatCount(diagnostic.line)}`
    : diagnostic.source_file || 'Source record';

  return (
    <Accordion.Item value={`${diagnostic.line}-${diagnostic.kind}-${index}`}>
      <Accordion.Control>
        <Group justify="space-between" wrap="nowrap" gap="sm">
          <Box style={{ minWidth: 0 }}>
            <Text size="sm" fw={600} truncate>{location}</Text>
            <Text size="xs" c="dimmed" lineClamp={1}>{diagnostic.error}</Text>
          </Box>
          <Group gap={6} wrap="nowrap">
            <Badge size="xs" variant="light" color="orange">
              {diagnostic.kind.replace(/_/g, ' ')}
            </Badge>
            <Badge size="xs" variant="outline" color={diagnostic.preserved ? 'green' : 'red'}>
              {diagnostic.preserved ? 'Preserved' : 'Not preserved'}
            </Badge>
          </Group>
        </Group>
      </Accordion.Control>
      <Accordion.Panel>
        <Stack gap="xs">
          <Text size="sm">{diagnostic.error}</Text>
          {diagnostic.raw_line ? (
            <>
              <Box
                component="pre"
                aria-label={`Raw input for line ${diagnostic.line}`}
                p="sm"
                bg="dark.9"
                style={{
                  border: '1px solid var(--mantine-color-dark-5)',
                  borderRadius: 'var(--mantine-radius-xs)',
                  fontFamily: 'var(--mantine-font-family-monospace)',
                  fontSize: 11,
                  lineHeight: 1.5,
                  overflowX: 'auto',
                  whiteSpace: 'pre-wrap',
                  overflowWrap: 'anywhere',
                }}
              >
                {diagnostic.raw_line}
              </Box>
              {diagnostic.raw_truncated ? (
                <Text size="xs" c="dimmed">Raw input shortened for this preview.</Text>
              ) : null}
            </>
          ) : null}
        </Stack>
      </Accordion.Panel>
    </Accordion.Item>
  );
}

export function ImportSummary({
  job,
  diagnostics,
  diagnosticsError,
  diagnosticsLoading,
  onOpenTimeline,
}: {
  job: ImportJob;
  diagnostics: ImportDiagnosticsResponse | null;
  diagnosticsError: string | null;
  diagnosticsLoading: boolean;
  onOpenTimeline: () => void;
}) {
  const result: ImportResult | undefined = job.result;
  const needsReview = (result?.diagnostics ?? job.diagnostics) > 0
    || (result?.unparsed ?? 0) > 0
    || (result?.lost ?? 0) > 0;
  const observationOnlyRows = result?.observation_only_rows ?? job.observation_only_rows ?? 0;
  const fullyUntimedRows = result?.fully_untimed_rows ?? job.fully_untimed_rows ?? 0;
  const timelinePoints = timelinePointCount({
    timeline_timed_rows: result?.timeline_timed_rows ?? job.timeline_timed_rows,
  });
  const assessmentRecords = result?.assessment_source_records ?? job.assessment_source_records;
  const timedAssessmentRecords = result?.timed_assessment_records ?? job.timed_assessment_records;
  const detectionBearingRecords = result?.detection_bearing_source_records
    ?? job.detection_bearing_source_records;
  const assessmentCoverage = assessmentRecords !== undefined && assessmentRecords > 0 && timedAssessmentRecords !== undefined
    ? `${formatCount(timedAssessmentRecords)} / ${formatCount(assessmentRecords)} (${timedAssessmentPercent(timedAssessmentRecords, assessmentRecords)}%)`
    : '—';

  return (
    <Paper p={{ base: 'md', sm: 'xl' }} withBorder shadow="md">
      <Stack gap="lg">
        <Group justify="space-between" align="flex-start">
          <Group gap="md" wrap="nowrap">
            <ThemeIcon
              size={48}
              radius="xl"
              color={needsReview ? 'orange' : 'forensicGreen'}
              variant="light"
            >
              {needsReview ? <IconAlertTriangle size={25} /> : <IconCheck size={26} />}
            </ThemeIcon>
            <Box>
              <Title order={2} size="h3">
                {needsReview ? 'Import completed with warnings' : 'Import completed'}
              </Title>
              <Text c="dimmed" mt={3}>
                Case <Text component="span" c="dark.0" fw={600}>{job.case_name}</Text> is ready.
              </Text>
            </Box>
          </Group>
          <Badge color={needsReview ? 'orange' : 'green'} variant="light" size="lg">
            {needsReview ? 'Review suggested' : 'Ready'}
          </Badge>
        </Group>

        <SimpleGrid cols={{ base: 2, sm: 3, md: 4 }} spacing="sm">
          <SummaryMetric label="Source records" value={result?.source_records ?? job.source_records ?? 0} />
          <SummaryMetric label="Imported normally" value={result?.imported_normally ?? '—'} color="forensicGreen.3" />
          <SummaryMetric label="Imported with warnings" value={result?.imported_with_warnings ?? '—'} color="orange.4" />
          <SummaryMetric label="Unparsed but preserved" value={result?.unparsed ?? '—'} color="orange.3" />
          <SummaryMetric label="Records lost" value={result?.lost ?? '—'} color={(result?.lost ?? 0) > 0 ? 'red.4' : 'forensicGreen.3'} />
          <SummaryMetric label="Timeline time coverage" value={assessmentCoverage} color="forensicBlue.3" />
          <SummaryMetric label="Detection-bearing assessments" value={assessmentRecords ? detectionBearingRecords ?? 0 : '—'} color="forensicYellow.3" />
          <SummaryMetric label="Timeline points" value={timelinePoints} />
          <SummaryMetric label="No timeline time" value={fullyUntimedRows} color="gray.4" />
          <SummaryMetric label="Scan activity" value={observationOnlyRows} color="gray.4" />
          <SummaryMetric label="Expanded evidence rows" value={result?.timeline_rows ?? job.timeline_rows} />
          <SummaryMetric label="Duration" value={formatDuration(result?.duration_ms)} color="gray.3" />
        </SimpleGrid>

        {result?.file_results?.length ? (
          <Box>
            <Text fw={600} mb="xs">Imported files</Text>
            <ScrollArea type="auto">
              <Table miw={1180} striped>
                <Table.Thead>
                  <Table.Tr>
                    <Table.Th>File</Table.Th>
                    <Table.Th>Format</Table.Th>
                    <Table.Th ta="right">Source records</Table.Th>
                    <Table.Th ta="right">Assessments</Table.Th>
                    <Table.Th ta="right">Timed assessments</Table.Th>
                    <Table.Th ta="right">Detection-bearing</Table.Th>
                    <Table.Th ta="right">Timeline points</Table.Th>
                    <Table.Th ta="right">No timeline time</Table.Th>
                    <Table.Th ta="right">Scan activity</Table.Th>
                    <Table.Th ta="right">Expanded rows</Table.Th>
                    <Table.Th ta="right">Unparsed</Table.Th>
                  </Table.Tr>
                </Table.Thead>
                <Table.Tbody>
                  {result.file_results.map((fileResult, index) => (
                    <Table.Tr key={`${fileResult.file_name}-${fileResult.format}-${index}`}>
                      <Table.Td>{fileResult.file_name}</Table.Td>
                      <Table.Td><Badge variant="outline" color="gray">{fileResult.format}</Badge></Table.Td>
                      <Table.Td ta="right">{formatCount(fileResult.source_records)}</Table.Td>
                      <Table.Td ta="right">{fileResult.assessment_source_records ? formatCount(fileResult.assessment_source_records) : '—'}</Table.Td>
                      <Table.Td ta="right">{fileResult.assessment_source_records ? formatCount(fileResult.timed_assessment_records) : '—'}</Table.Td>
                      <Table.Td ta="right">{fileResult.assessment_source_records ? formatCount(fileResult.detection_bearing_source_records) : '—'}</Table.Td>
                      <Table.Td ta="right">{formatCount(timelinePointCount(fileResult))}</Table.Td>
                      <Table.Td ta="right">{formatCount(fileResult.fully_untimed_rows)}</Table.Td>
                      <Table.Td ta="right">{formatCount(fileResult.observation_only_rows ?? 0)}</Table.Td>
                      <Table.Td ta="right">{formatCount(fileResult.timeline_rows)}</Table.Td>
                      <Table.Td ta="right">{formatCount(fileResult.unparsed)}</Table.Td>
                    </Table.Tr>
                  ))}
                </Table.Tbody>
              </Table>
            </ScrollArea>
          </Box>
        ) : null}

        {(result?.diagnostics ?? job.diagnostics) > 0 ? (
          <Box>
            <Group justify="space-between" mb="xs">
              <Box>
                <Text fw={600}>Records that need attention</Text>
                <Text size="xs" c="dimmed">
                  These records were imported with a warning or preserved in raw form where possible.
                </Text>
              </Box>
              <Badge color="orange" variant="light">
                {formatCount(diagnostics?.total ?? result?.diagnostics ?? job.diagnostics)}
              </Badge>
            </Group>

            {diagnosticsLoading ? (
              <Group gap="xs" py="md" role="status">
                <Loader size="xs" />
                <Text size="sm" c="dimmed">Loading diagnostic preview…</Text>
              </Group>
            ) : diagnosticsError ? (
              <Alert color="orange" icon={<IconAlertTriangle size={16} />}>
                {diagnosticsError}
              </Alert>
            ) : diagnostics?.items.length ? (
              <>
                <Accordion variant="separated">
                  {diagnostics.items.map((diagnostic, index) => (
                    <DiagnosticEntry
                      key={`${diagnostic.source_file}-${diagnostic.line}-${index}`}
                      diagnostic={diagnostic}
                      index={index}
                    />
                  ))}
                </Accordion>
                {diagnostics.total > diagnostics.items.length ? (
                  <Text size="xs" c="dimmed" mt="xs">
                    Showing the first {formatCount(diagnostics.items.length)} of {formatCount(diagnostics.total)} diagnostics.
                  </Text>
                ) : null}
              </>
            ) : (
              <Text size="sm" c="dimmed">No diagnostic details are available.</Text>
            )}
          </Box>
        ) : null}

        <Divider />
        <Group justify="flex-end">
          <Button
            size="sm"
            rightSection={<IconArrowRight size={16} />}
            onClick={onOpenTimeline}
          >
            Open Timeline
          </Button>
        </Group>
      </Stack>
    </Paper>
  );
}
