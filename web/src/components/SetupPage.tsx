import {
  Accordion,
  ActionIcon,
  Alert,
  Badge,
  Box,
  Button,
  Collapse,
  Container,
  Divider,
  Group,
  Loader,
  Modal,
  Paper,
  Progress,
  ScrollArea,
  SimpleGrid,
  Stack,
  Table,
  Text,
  TextInput,
  ThemeIcon,
  Title,
  Tooltip,
  UnstyledButton,
} from '@mantine/core';
import {
  IconAlertCircle,
  IconAlertTriangle,
  IconArrowRight,
  IconBriefcase,
  IconCheck,
  IconChevronDown,
  IconClock,
  IconDatabase,
  IconFile,
  IconFileImport,
  IconFolderOpen,
  IconRefresh,
  IconTrash,
  IconUpload,
} from '@tabler/icons-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import * as api from '../api/client';
import type {
  CaseSummary,
  ImportDiagnostic,
  ImportDiagnosticsResponse,
  ImportJob,
  ImportResult,
  ImportStatus,
} from '../api/types';
import { APP_VERSION } from '../version';
import thorLensLogo from '../assets/thor-lens-logo.png';
import thorLensLogoRetina from '../assets/thor-lens-logo@2x.png';

const CASE_FILE_EXTENSION = /\.(?:jsonl|json|log)$/i;
const COMPRESSED_EXTENSION = /\.gz$/i;
const ACTIVE_IMPORT_STATUSES = new Set<ImportStatus>(['queued', 'importing', 'activating']);
const NUMBER_FORMAT = new Intl.NumberFormat();
const DIAGNOSTIC_PREVIEW_LIMIT = 100;

interface SetupPageProps {
  initialImport?: ImportJob;
  onReady: (caseName: string) => void;
}

interface SummaryMetricProps {
  label: string;
  value: number | string;
  color?: string;
}

interface CaseRemovalNotice {
  kind: 'success' | 'warning';
  message: string;
}

function readableError(error: unknown): string {
  return error instanceof Error ? error.message : 'An unexpected error occurred.';
}

function deriveCaseName(fileName: string): string {
  const withoutCompression = fileName.replace(COMPRESSED_EXTENSION, '');
  const withoutLogExtension = withoutCompression.replace(CASE_FILE_EXTENSION, '');
  return withoutLogExtension.trim() || 'new-case';
}

function formatNumber(value: number | undefined): string {
  return value === undefined ? '—' : NUMBER_FORMAT.format(value);
}

function formatBytes(value: number): string {
  if (!Number.isFinite(value) || value <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  const exponent = Math.min(Math.floor(Math.log(value) / Math.log(1024)), units.length - 1);
  const scaled = value / (1024 ** exponent);
  return `${scaled >= 10 || exponent === 0 ? scaled.toFixed(0) : scaled.toFixed(1)} ${units[exponent]}`;
}

function formatDuration(milliseconds: number | undefined): string {
  if (milliseconds === undefined) return '—';
  if (milliseconds < 1000) return `${milliseconds} ms`;
  if (milliseconds < 60_000) return `${(milliseconds / 1000).toFixed(1)} s`;
  const minutes = Math.floor(milliseconds / 60_000);
  const seconds = Math.round((milliseconds % 60_000) / 1000);
  return `${minutes}m ${seconds}s`;
}

function formatImportTime(value: string | undefined): string | null {
  if (!value) return null;
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return new Intl.DateTimeFormat(undefined, {
    dateStyle: 'medium',
    timeStyle: 'short',
  }).format(date);
}

function displayPhase(job: ImportJob): string {
  if (job.phase.trim()) {
    return job.phase.replace(/_/g, ' ');
  }
  switch (job.status) {
    case 'queued':
      return 'Waiting to start';
    case 'importing':
      return 'Importing records';
    case 'activating':
      return 'Preparing the Timeline';
    case 'completed':
      return 'Import completed';
    case 'failed':
      return 'Import failed';
  }
}

function importProgress(job: ImportJob): number {
  if (job.status === 'activating' || job.status === 'completed') return 100;
  if (job.total_bytes <= 0) return 0;
  return Math.max(0, Math.min(100, (job.processed_bytes / job.total_bytes) * 100));
}

function SummaryMetric({ label, value, color = 'forensicBlue' }: SummaryMetricProps) {
  return (
    <Paper p="md" bg="dark.7" withBorder>
      <Text size="xs" c="dimmed" mb={4}>{label}</Text>
      <Text size="xl" fw={700} c={color} ff="monospace">
        {typeof value === 'number' ? formatNumber(value) : value}
      </Text>
    </Paper>
  );
}

function DiagnosticEntry({ diagnostic, index }: { diagnostic: ImportDiagnostic; index: number }) {
  const location = diagnostic.line > 0
    ? `${diagnostic.source_file || 'source file'} · line ${formatNumber(diagnostic.line)}`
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

function ImportSummary({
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
          <SummaryMetric label="Source records" value={result?.input_lines ?? job.input_lines} />
          <SummaryMetric label="Imported normally" value={result?.imported_normally ?? '—'} color="forensicGreen.3" />
          <SummaryMetric label="Imported with warnings" value={result?.imported_with_warnings ?? '—'} color="orange.4" />
          <SummaryMetric label="Unparsed but preserved" value={result?.unparsed ?? '—'} color="orange.3" />
          <SummaryMetric label="Records lost" value={result?.lost ?? '—'} color={(result?.lost ?? 0) > 0 ? 'red.4' : 'forensicGreen.3'} />
          <SummaryMetric label="Timeline events" value={result?.timeline_rows ?? job.timeline_rows} />
          <SummaryMetric label="Without timestamp" value={result?.untimed_rows ?? '—'} color="gray.4" />
          <SummaryMetric label="Duration" value={formatDuration(result?.duration_ms)} color="gray.3" />
        </SimpleGrid>

        {result?.file_results?.length ? (
          <Box>
            <Text fw={600} mb="xs">Imported files</Text>
            <ScrollArea type="auto">
              <Table miw={650} striped>
                <Table.Thead>
                  <Table.Tr>
                    <Table.Th>File</Table.Th>
                    <Table.Th>Format</Table.Th>
                    <Table.Th ta="right">Records</Table.Th>
                    <Table.Th ta="right">Events</Table.Th>
                    <Table.Th ta="right">Untimed</Table.Th>
                    <Table.Th ta="right">Unparsed</Table.Th>
                  </Table.Tr>
                </Table.Thead>
                <Table.Tbody>
                  {result.file_results.map((fileResult) => (
                    <Table.Tr key={`${fileResult.file_name}-${fileResult.format}`}>
                      <Table.Td>{fileResult.file_name}</Table.Td>
                      <Table.Td><Badge variant="outline" color="gray">{fileResult.format}</Badge></Table.Td>
                      <Table.Td ta="right">{formatNumber(fileResult.input_lines)}</Table.Td>
                      <Table.Td ta="right">{formatNumber(fileResult.timeline_rows)}</Table.Td>
                      <Table.Td ta="right">{formatNumber(fileResult.untimed_rows)}</Table.Td>
                      <Table.Td ta="right">{formatNumber(fileResult.unparsed)}</Table.Td>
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
                {formatNumber(diagnostics?.total ?? result?.diagnostics ?? job.diagnostics)}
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
                    Showing the first {formatNumber(diagnostics.items.length)} of {formatNumber(diagnostics.total)} diagnostics.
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

export function SetupPage({ initialImport, onReady }: SetupPageProps) {
  const pageRef = useRef<HTMLDivElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const [file, setFile] = useState<File | null>(null);
  const [caseName, setCaseName] = useState('');
  const [logTimezone, setLogTimezone] = useState('Local');
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [dragActive, setDragActive] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [uploadProgress, setUploadProgress] = useState({ loaded: 0, total: 0 });
  const [job, setJob] = useState<ImportJob | null>(initialImport || null);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [pollError, setPollError] = useState<string | null>(null);
  const [diagnostics, setDiagnostics] = useState<ImportDiagnosticsResponse | null>(null);
  const [diagnosticsError, setDiagnosticsError] = useState<string | null>(null);
  const [diagnosticsLoading, setDiagnosticsLoading] = useState(false);
  const [cases, setCases] = useState<CaseSummary[]>([]);
  const [casesLoading, setCasesLoading] = useState(true);
  const [casesError, setCasesError] = useState<string | null>(null);
  const [activatingCase, setActivatingCase] = useState<string | null>(null);
  const [caseToRemove, setCaseToRemove] = useState<CaseSummary | null>(null);
  const [removingCase, setRemovingCase] = useState(false);
  const [removeCaseError, setRemoveCaseError] = useState<string | null>(null);
  const [caseRemovalNotice, setCaseRemovalNotice] = useState<CaseRemovalNotice | null>(null);
  const caseRemovalNoticeRef = useRef<HTMLDivElement>(null);
  const currentJobId = job?.id;
  const currentJobStatus = job?.status;
  const currentDiagnosticCount = job?.diagnostics;
  const contentMode = uploading ? 'uploading' : currentJobStatus || 'setup';

  useEffect(() => {
    pageRef.current?.scrollTo({ top: 0 });
  }, [contentMode]);

  const loadCases = useCallback(async (signal?: AbortSignal) => {
    setCasesLoading(true);
    setCasesError(null);
    try {
      const availableCases = await api.getCases(signal);
      setCases(availableCases);
    } catch (error: unknown) {
      if (error instanceof DOMException && error.name === 'AbortError') return;
      setCasesError(readableError(error));
    } finally {
      if (!signal?.aborted) setCasesLoading(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void loadCases(controller.signal);
    return () => controller.abort();
  }, [loadCases]);

  useEffect(() => {
    if (!currentJobId || !currentJobStatus || !ACTIVE_IMPORT_STATUSES.has(currentJobStatus)) return;

    const controller = new AbortController();
    let requestInFlight = false;

    const refreshJob = async () => {
      if (requestInFlight) return;
      requestInFlight = true;
      try {
        const nextJob = await api.getImportJob(currentJobId, controller.signal);
        setJob(nextJob);
        setPollError(null);
      } catch (error: unknown) {
        if (!(error instanceof DOMException && error.name === 'AbortError')) {
          setPollError(readableError(error));
        }
      } finally {
        requestInFlight = false;
      }
    };

    void refreshJob();
    const interval = window.setInterval(() => void refreshJob(), 750);
    return () => {
      controller.abort();
      window.clearInterval(interval);
    };
  }, [currentJobId, currentJobStatus]);

  useEffect(() => {
    if (!currentJobId || currentJobStatus !== 'completed' || !currentDiagnosticCount) return;

    const controller = new AbortController();
    setDiagnosticsLoading(true);
    setDiagnosticsError(null);
    void api.getImportDiagnostics(currentJobId, DIAGNOSTIC_PREVIEW_LIMIT, controller.signal)
      .then(setDiagnostics)
      .catch((error: unknown) => {
        if (error instanceof DOMException && error.name === 'AbortError') return;
        setDiagnosticsError(readableError(error));
      })
      .finally(() => {
        if (!controller.signal.aborted) setDiagnosticsLoading(false);
      });

    return () => controller.abort();
  }, [currentDiagnosticCount, currentJobId, currentJobStatus]);

  const selectFile = useCallback((nextFile: File | null) => {
    if (!nextFile) return;
    setFile(nextFile);
    setCaseName(deriveCaseName(nextFile.name));
    setSubmitError(null);
  }, []);

  const startImport = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const trimmedCaseName = caseName.trim();
    if (!file) {
      setSubmitError('Choose a THOR audit trail or log file first.');
      return;
    }
    if (!trimmedCaseName) {
      setSubmitError('Enter a name for the case.');
      return;
    }

    setSubmitError(null);
    setPollError(null);
    setDiagnostics(null);
    setDiagnosticsError(null);
    setUploadProgress({ loaded: 0, total: file.size });
    setUploading(true);
    try {
      const importJob = await api.createImport({
        file,
        caseName: trimmedCaseName,
        logTimezone: logTimezone.trim() || 'Local',
        onProgress: (loaded, total) => setUploadProgress({ loaded, total }),
      });
      setJob(importJob);
      setUploadProgress({ loaded: file.size, total: file.size });
    } catch (error: unknown) {
      setSubmitError(readableError(error));
    } finally {
      setUploading(false);
    }
  };

  const activateExistingCase = async (existingCase: CaseSummary) => {
    setActivatingCase(existingCase.name);
    setCasesError(null);
    try {
      const appState = await api.activateCase(existingCase.name);
      if (appState.mode !== 'ready') {
        throw new Error('The server did not activate the selected case.');
      }
      onReady(appState.active_case?.name || existingCase.name);
    } catch (error: unknown) {
      setCasesError(readableError(error));
    } finally {
      setActivatingCase(null);
    }
  };

  const requestCaseRemoval = (existingCase: CaseSummary) => {
    setCaseToRemove(existingCase);
    setRemoveCaseError(null);
    setCaseRemovalNotice(null);
  };

  const closeRemoveCaseModal = () => {
    if (removingCase) return;
    setCaseToRemove(null);
    setRemoveCaseError(null);
  };

  const confirmCaseRemoval = async () => {
    if (!caseToRemove || removingCase) return;

    const caseNameToRemove = caseToRemove.name;
    if (!caseToRemove.removal_token) {
      setCaseToRemove(null);
      setRemoveCaseError(null);
      setCaseRemovalNotice({
        kind: 'warning',
        message: 'The case list was out of date. Nothing was removed. Review the updated case and confirm again.',
      });
      void loadCases();
      return;
    }

    setRemovingCase(true);
    setRemoveCaseError(null);
    try {
      await api.removeCase(caseNameToRemove, caseToRemove.removal_token);
      setCases((availableCases) => (
        availableCases.filter((existingCase) => existingCase.name !== caseNameToRemove)
      ));
      setCaseToRemove(null);
      setCaseRemovalNotice({
        kind: 'success',
        message: `Case “${caseNameToRemove}” was permanently removed.`,
      });
    } catch (error: unknown) {
      const message = readableError(error);
      const requiresManualRecovery = message.includes('could not be restored automatically');
      const requiresFreshConfirmation = message.includes('refresh the case list')
        || message.includes('case changed while removal');
      if (requiresManualRecovery) {
        setCaseToRemove(null);
        setRemoveCaseError(null);
        setCaseRemovalNotice({
          kind: 'warning',
          message: `Case “${caseNameToRemove}” changed during removal and could not be restored to the case list. Its original files may remain hidden in the cases folder and require manual cleanup. Review the refreshed list before taking further action.`,
        });
        void loadCases();
      } else if (requiresFreshConfirmation) {
        setCaseToRemove(null);
        setRemoveCaseError(null);
        setCaseRemovalNotice({
          kind: 'warning',
          message: `Case “${caseNameToRemove}” changed after the list was loaded. Nothing was removed. Review the updated case and confirm again.`,
        });
        void loadCases();
      } else if (message.includes('removed from the case list')) {
        setCases((availableCases) => (
          availableCases.filter((existingCase) => existingCase.name !== caseNameToRemove)
        ));
        setCaseToRemove(null);
        setRemoveCaseError(null);
        setCaseRemovalNotice({
          kind: 'warning',
          message: `Case “${caseNameToRemove}” was removed from the list, but some files could not be deleted. Manual cleanup of the cases folder may be required.`,
        });
        void loadCases();
      } else {
        setRemoveCaseError(message);
      }
    } finally {
      setRemovingCase(false);
    }
  };

  useEffect(() => {
    if (caseRemovalNotice) {
      caseRemovalNoticeRef.current?.focus();
    }
  }, [caseRemovalNotice]);

  const resetFailedImport = () => {
    setJob(null);
    setPollError(null);
    setDiagnostics(null);
    setDiagnosticsError(null);
    void loadCases();
  };

  const activeJob = job && ACTIVE_IMPORT_STATUSES.has(job.status) ? job : null;
  const uploadPercent = uploadProgress.total > 0
    ? Math.max(0, Math.min(100, (uploadProgress.loaded / uploadProgress.total) * 100))
    : 0;

  let pageContent: React.ReactNode;

  if (job?.status === 'completed') {
    pageContent = (
      <ImportSummary
        job={job}
        diagnostics={diagnostics}
        diagnosticsError={diagnosticsError}
        diagnosticsLoading={diagnosticsLoading}
        onOpenTimeline={() => onReady(job.case_name)}
      />
    );
  } else if (job?.status === 'failed') {
    pageContent = (
      <Paper p={{ base: 'md', sm: 'xl' }} withBorder shadow="md">
        <Stack gap="lg">
          <Group gap="md" wrap="nowrap" align="flex-start">
            <ThemeIcon size={46} radius="xl" color="red" variant="light">
              <IconAlertCircle size={24} />
            </ThemeIcon>
            <Box>
              <Title order={2} size="h3">Import failed</Title>
              <Text c="dimmed" mt={3}>
                No incomplete case was activated. You can correct the problem and try again.
              </Text>
            </Box>
          </Group>
          <Alert color="red" icon={<IconAlertCircle size={17} />} role="alert">
            {job.error || 'The import stopped before it could be completed.'}
          </Alert>
          <Group justify="flex-end">
            <Button
              variant="light"
              leftSection={<IconRefresh size={15} />}
              onClick={resetFailedImport}
            >
              Back to import
            </Button>
          </Group>
        </Stack>
      </Paper>
    );
  } else if (uploading || activeJob) {
    const progress = uploading ? uploadPercent : importProgress(activeJob!);
    const phase = uploading ? 'Uploading audit trail' : displayPhase(activeJob!);
    const processedBytes = uploading ? uploadProgress.loaded : activeJob!.processed_bytes;
    const totalBytes = uploading ? uploadProgress.total : activeJob!.total_bytes;

    pageContent = (
      <Paper p={{ base: 'md', sm: 'xl' }} withBorder shadow="md">
        <Stack gap="xl" aria-live="polite">
          <Group gap="md" wrap="nowrap">
            <ThemeIcon size={48} radius="xl" color="forensicBlue" variant="light">
              <IconFileImport size={25} />
            </ThemeIcon>
            <Box>
              <Title order={2} size="h3">Importing {activeJob?.file_name || file?.name}</Title>
              <Text c="dimmed" mt={3}>Creating case {activeJob?.case_name || caseName}</Text>
            </Box>
          </Group>

          <Box>
            <Group justify="space-between" mb={7}>
              <Text size="sm" fw={600} tt="capitalize">{phase}</Text>
              <Text size="xs" c="dimmed" ff="monospace">
                {formatBytes(processedBytes)} / {formatBytes(totalBytes)}
              </Text>
            </Group>
            <Progress
              value={progress}
              size="lg"
              striped
              animated
              aria-label={`${phase}: ${Math.round(progress)} percent`}
            />
          </Box>

          <SimpleGrid cols={{ base: 1, sm: 3 }} spacing="sm">
            <SummaryMetric label="Records read" value={activeJob?.input_lines ?? 0} />
            <SummaryMetric label="Timeline events" value={activeJob?.timeline_rows ?? 0} />
            <SummaryMetric label="Diagnostics" value={activeJob?.diagnostics ?? 0} color="orange.3" />
          </SimpleGrid>

          <Text size="xs" c="dimmed">
            Keep this window open while TorLens processes the file. Large or compressed logs can take a while.
          </Text>

          {pollError ? (
            <Alert color="orange" icon={<IconAlertTriangle size={16} />}>
              Progress could not be refreshed: {pollError}. TorLens will keep trying.
            </Alert>
          ) : null}
        </Stack>
      </Paper>
    );
  } else {
    pageContent = (
      <SimpleGrid cols={{ base: 1, md: 2 }} spacing="lg" verticalSpacing="lg">
        <Paper component="section" p={{ base: 'md', sm: 'xl' }} withBorder shadow="md">
          <form onSubmit={(event) => void startImport(event)}>
            <Stack gap="lg">
              <Box>
                <Group gap="sm" mb={5}>
                  <ThemeIcon variant="light" color="forensicBlue" size="lg">
                    <IconFileImport size={18} />
                  </ThemeIcon>
                  <Title order={2} size="h3">Import an audit trail</Title>
                </Group>
                <Text size="sm" c="dimmed">
                  Select a THOR JSONL, JSON or log file. Gzip-compressed files are supported.
                </Text>
              </Box>

              <input
                ref={fileInputRef}
                type="file"
                accept=".jsonl,.json,.log,.gz,application/json,application/x-ndjson,application/gzip"
                onChange={(event) => selectFile(event.currentTarget.files?.[0] || null)}
                style={{ display: 'none' }}
                aria-hidden="true"
                tabIndex={-1}
              />
              <UnstyledButton
                type="button"
                className="setup-dropzone"
                data-active={dragActive || undefined}
                onClick={() => fileInputRef.current?.click()}
                onDragEnter={(event) => {
                  event.preventDefault();
                  setDragActive(true);
                }}
                onDragOver={(event) => {
                  event.preventDefault();
                  event.dataTransfer.dropEffect = 'copy';
                }}
                onDragLeave={() => setDragActive(false)}
                onDrop={(event) => {
                  event.preventDefault();
                  setDragActive(false);
                  selectFile(event.dataTransfer.files[0] || null);
                }}
                aria-describedby="audit-file-help"
              >
                <Stack align="center" gap="xs">
                  <ThemeIcon size={48} radius="xl" variant="light" color={file ? 'forensicGreen' : 'forensicBlue'}>
                    {file ? <IconFile size={24} /> : <IconUpload size={24} />}
                  </ThemeIcon>
                  <Text fw={600}>{file ? file.name : 'Choose a file or drop it here'}</Text>
                  <Text id="audit-file-help" size="xs" c="dimmed">
                    {file ? formatBytes(file.size) : 'JSONL, JSON, LOG or GZ'}
                  </Text>
                </Stack>
              </UnstyledButton>

              <TextInput
                label="Case name"
                description="TorLens creates a case folder with this name."
                value={caseName}
                onChange={(event) => setCaseName(event.currentTarget.value)}
                placeholder="investigation-name"
                required
                autoComplete="off"
                leftSection={<IconBriefcase size={15} />}
              />

              <Box>
                <Button
                  type="button"
                  variant="subtle"
                  color="gray"
                  px={0}
                  rightSection={(
                    <IconChevronDown
                      size={14}
                      style={{ transform: advancedOpen ? 'rotate(180deg)' : undefined }}
                    />
                  )}
                  onClick={() => setAdvancedOpen((open) => !open)}
                  aria-expanded={advancedOpen}
                  aria-controls="advanced-import-settings"
                >
                  Advanced settings
                </Button>
                <Collapse in={advancedOpen}>
                  <Box id="advanced-import-settings" pt="xs">
                    <TextInput
                      label="Log timezone"
                      description="Used only for timestamps without an explicit offset. Enter Local, UTC or an IANA timezone such as Europe/Berlin."
                      value={logTimezone}
                      onChange={(event) => setLogTimezone(event.currentTarget.value)}
                      required
                      leftSection={<IconClock size={15} />}
                    />
                  </Box>
                </Collapse>
              </Box>

              {submitError ? (
                <Alert color="red" icon={<IconAlertCircle size={16} />} role="alert">
                  {submitError}
                </Alert>
              ) : null}

              <Button
                type="submit"
                size="sm"
                disabled={!file || !caseName.trim()}
                leftSection={<IconFileImport size={16} />}
              >
                Import and create case
              </Button>
            </Stack>
          </form>
        </Paper>

        <Paper component="section" p={{ base: 'md', sm: 'xl' }} withBorder shadow="md">
          <Stack gap="lg">
            <Box>
              <Group gap="sm" mb={5}>
                <ThemeIcon variant="light" color="forensicPurple" size="lg">
                  <IconFolderOpen size={18} />
                </ThemeIcon>
                <Title order={2} size="h3">Open an existing case</Title>
              </Group>
              <Text size="sm" c="dimmed">
                Continue with a case already stored in the configured cases folder.
              </Text>
            </Box>

            {caseRemovalNotice ? (
              <Alert
                ref={caseRemovalNoticeRef}
                color={caseRemovalNotice.kind === 'success' ? 'green' : 'yellow'}
                icon={caseRemovalNotice.kind === 'success'
                  ? <IconCheck size={16} />
                  : <IconAlertTriangle size={16} />}
                role="status"
                tabIndex={-1}
              >
                {caseRemovalNotice.message}
              </Alert>
            ) : null}

            {casesLoading ? (
              <Group justify="center" py="xl" role="status">
                <Loader size="sm" />
                <Text size="sm" c="dimmed">Loading cases…</Text>
              </Group>
            ) : casesError ? (
              <Alert color="red" icon={<IconAlertCircle size={16} />} role="alert">
                <Stack gap="sm">
                  <Text size="sm">{casesError}</Text>
                  <Button
                    variant="light"
                    color="red"
                    leftSection={<IconRefresh size={14} />}
                    onClick={() => void loadCases()}
                  >
                    Try again
                  </Button>
                </Stack>
              </Alert>
            ) : cases.length === 0 ? (
              <Box py="xl" ta="center">
                <ThemeIcon size={44} radius="xl" variant="light" color="gray" mb="sm">
                  <IconDatabase size={22} />
                </ThemeIcon>
                <Text fw={600}>No saved cases yet</Text>
                <Text size="sm" c="dimmed" mt={4}>Import a log to create the first one.</Text>
              </Box>
            ) : (
              <ScrollArea.Autosize
                className="setup-case-scroll"
                mah={430}
                type="auto"
                offsetScrollbars
                scrollbars="y"
              >
                <Stack gap="xs" role="list" aria-label="Available cases" style={{ minWidth: 0 }}>
                  {cases.map((existingCase) => {
                    const importTime = formatImportTime(existingCase.import_time);
                    return (
                      <Paper
                        key={existingCase.name}
                        p="sm"
                        bg="dark.7"
                        withBorder
                        role="listitem"
                        style={{ minWidth: 0, overflow: 'hidden' }}
                      >
                        <Group justify="space-between" wrap="nowrap" align="center" style={{ minWidth: 0 }}>
                          <Box style={{ minWidth: 0, flex: 1 }}>
                            <Text fw={600} truncate title={existingCase.name}>{existingCase.name}</Text>
                            <Group gap="xs" mt={4}>
                              {existingCase.timeline_rows !== undefined ? (
                                <Text size="xs" c="dimmed">
                                  {formatNumber(existingCase.timeline_rows)} events
                                </Text>
                              ) : null}
                              {importTime ? <Text size="xs" c="dimmed">· {importTime}</Text> : null}
                            </Group>
                            {existingCase.source_files?.length ? (
                              <Text size="xs" c="dimmed" mt={3} truncate>
                                {existingCase.source_files.join(', ')}
                              </Text>
                            ) : null}
                          </Box>
                          <Group gap="xs" wrap="nowrap" style={{ flexShrink: 0 }}>
                            <Button
                              variant="light"
                              color="forensicPurple"
                              style={{ flexShrink: 0 }}
                              leftSection={<IconFolderOpen size={14} />}
                              loading={activatingCase === existingCase.name}
                              disabled={activatingCase !== null || removingCase}
                              onClick={() => void activateExistingCase(existingCase)}
                              aria-label={`Open case ${existingCase.name}`}
                            >
                              Open
                            </Button>
                            <Tooltip label="Remove case">
                              <ActionIcon
                                variant="light"
                                color="red"
                                size="lg"
                                disabled={activatingCase !== null || removingCase}
                                onClick={() => requestCaseRemoval(existingCase)}
                                aria-label={`Remove case ${existingCase.name}`}
                              >
                                <IconTrash size={16} />
                              </ActionIcon>
                            </Tooltip>
                          </Group>
                        </Group>
                      </Paper>
                    );
                  })}
                </Stack>
              </ScrollArea.Autosize>
            )}
          </Stack>
        </Paper>
      </SimpleGrid>
    );
  }

  return (
    <Box ref={pageRef} className="setup-page">
      <Box className="setup-header" component="header">
        <Container size="lg" h="100%">
          <Group h="100%" justify="space-between">
            <Group gap="xs">
              <img
                src={thorLensLogo}
                srcSet={`${thorLensLogo} 1x, ${thorLensLogoRetina} 2x`}
                width={302}
                height={94}
                alt="THOR Lens"
                style={{ display: 'block', width: 'auto', height: 30 }}
              />
              <Badge variant="outline" size="xs" color="forensicBlue">v{APP_VERSION}</Badge>
            </Group>
            <Badge variant="light" color="gray" leftSection={<IconDatabase size={12} />}>
              Case setup
            </Badge>
          </Group>
        </Container>
      </Box>

      <Container size="lg" py={{ base: 'xl', sm: 48 }}>
        <Stack gap="xl">
          <Box maw={720}>
            <Text tt="uppercase" size="xs" fw={700} c="forensicBlue.3" lts="0.08em">
              Investigation workspace
            </Text>
            <Title order={1} mt={6}>Start with your evidence</Title>
            <Text c="dimmed" size="md" mt="xs">
              Import a THOR audit trail in the browser or reopen a case you have already prepared.
            </Text>
          </Box>
          {pageContent}
        </Stack>
      </Container>

      <Modal
        opened={caseToRemove !== null}
        onClose={closeRemoveCaseModal}
        title="Permanently remove case?"
        centered
        closeOnClickOutside={!removingCase}
        closeOnEscape={!removingCase}
        withCloseButton={!removingCase}
        returnFocus={!caseRemovalNotice}
      >
        <Stack gap="md">
          <Alert color="red" icon={<IconAlertTriangle size={18} />}>
            This action cannot be undone.
          </Alert>

          <Box>
            <Text size="sm">You are about to permanently remove:</Text>
            <Text
              fw={700}
              mt={4}
              style={{ overflowWrap: 'anywhere' }}
            >
              {caseToRemove?.name}
            </Text>
          </Box>

          <Box>
            <Text size="sm" fw={600} mb={6}>The case folder and all case data will be deleted, including:</Text>
            <Box component="ul" pl="lg" style={{ fontSize: 'var(--mantine-font-size-sm)' }}>
              <li>Normalized timeline and event files</li>
              <li>Import metadata and diagnostics</li>
              <li>Tags, comments, bookmarks, selections, and exclusion filters</li>
              <li>Agent run history, traces, logs, and status</li>
            </Box>
          </Box>

          <Text size="sm" c="dimmed">
            The original audit log is not removed when it is stored outside the case folder.
          </Text>

          {removeCaseError ? (
            <Alert color="red" icon={<IconAlertCircle size={16} />} role="alert">
              The case could not be removed: {removeCaseError}
            </Alert>
          ) : null}

          <Group justify="flex-end" mt="xs">
            <Button
              variant="default"
              onClick={closeRemoveCaseModal}
              disabled={removingCase}
            >
              Cancel
            </Button>
            <Button
              color="red"
              leftSection={<IconTrash size={16} />}
              loading={removingCase}
              disabled={!caseToRemove || removingCase}
              onClick={() => void confirmCaseRemoval()}
            >
              Permanently remove case
            </Button>
          </Group>
        </Stack>
      </Modal>
    </Box>
  );
}
