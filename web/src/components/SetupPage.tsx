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
  Tabs,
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
  IconFolderOff,
  IconFolderOpen,
  IconNetwork,
  IconRefresh,
  IconRobot,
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
  MCPInfo,
  NetworkIngestResponse,
} from '../api/types';
import { formatBytes, formatCount } from '../utils/format';
import { deriveHostCoverage } from '../utils/hostCoverage';
import { scanState } from '../utils/ingestScan';
import { APP_VERSION } from '../version';
import thorLensLogo from '../assets/thor-lens-logo.png';
import thorLensLogoRetina from '../assets/thor-lens-logo@2x.png';
import { NetworkIngestPanel } from './NetworkIngestPanel';
import { ConnectAIPanel } from './ConnectAIPanel';
import { CaseSystemDetails } from './CaseSystemDetails';

const CASE_FILE_EXTENSION = /\.(?:jsonl|json|log)$/i;
const COMPRESSED_EXTENSION = /\.(?:gz|zst|zstd)$/i;
const ACTIVE_IMPORT_STATUSES = new Set<ImportStatus>(['queued', 'importing', 'activating']);
const DIAGNOSTIC_PREVIEW_LIMIT = 100;
const MAX_IMPORT_FILES = 256;
const SETUP_APP_STATE_POLL_INTERVAL_MS = 5_000;
export type SetupTab = 'import' | 'cases' | 'receiver' | 'mcp';

interface SetupPageProps {
  initialImport?: ImportJob;
  initialIngestion?: NetworkIngestResponse;
  initialMCP?: MCPInfo;
  initialActiveCase?: CaseSummary;
  initialTab?: SetupTab;
  onReady: (caseName: string, initialView?: 'timeline' | 'operations') => void;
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

interface ServiceCaseCloseTarget {
  name: string;
  activationID: string;
}

interface DuplicateSourceGroup {
  logicalName: string;
  fileNames: string[];
}

function readableError(error: unknown): string {
  return error instanceof Error ? error.message : 'An unexpected error occurred.';
}

function isActiveCaseConflict(error: unknown): boolean {
  return /case is (?:already|currently) active/i.test(readableError(error));
}

// The server refuses a taken or invalid case name and an unknown timezone
// before any file is transferred; these messages belong to their fields.
const CASE_NAME_REJECTION = /^(?:case name|a case with this name|this case name)\b/i;
const LOG_TIMEZONE_REJECTION = /^invalid log timezone\b/i;

// Import refusals are written for the user; drop the client's "API error:"
// prefix and present them as a sentence.
function importRejectionMessage(error: unknown): string {
  const message = readableError(error).replace(/^API error:\s*/, '');
  const sentence = message.charAt(0).toUpperCase() + message.slice(1);
  return /[.!?]$/.test(sentence) ? sentence : `${sentence}.`;
}

function deriveCaseName(fileName: string): string {
  const withoutCompression = fileName.replace(COMPRESSED_EXTENSION, '');
  const withoutLogExtension = withoutCompression.replace(CASE_FILE_EXTENSION, '');
  return withoutLogExtension.trim() || 'new-case';
}

function duplicateLogicalSources(files: File[]): DuplicateSourceGroup[] {
  const sourceGroups = new Map<string, DuplicateSourceGroup>();
  files.forEach((file) => {
    const logicalName = file.name.replace(COMPRESSED_EXTENSION, '');
    const key = logicalName.toLowerCase();
    const group = sourceGroups.get(key);
    if (group) {
      group.fileNames.push(file.name);
    } else {
      sourceGroups.set(key, { logicalName, fileNames: [file.name] });
    }
  });
  return Array.from(sourceGroups.values()).filter((group) => group.fileNames.length > 1);
}

function displaySourceFileName(value: string): string {
  const components = value.split(/[\\/]/);
  return components[components.length - 1] || value;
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
  const observationOnlyRows = result?.observation_only_rows ?? job.observation_only_rows ?? 0;
  const fullyUntimedRows = result?.fully_untimed_rows
    ?? job.fully_untimed_rows
    ?? Math.max(0, (result?.untimed_rows ?? 0) - observationOnlyRows);
  const timelinePoints = result?.timeline_timed_rows
    ?? job.timeline_timed_rows
    ?? Math.max(0, (result?.timeline_rows ?? job.timeline_rows) - (result?.untimed_rows ?? 0));
  const assessmentRecords = result?.assessment_source_records ?? job.assessment_source_records;
  const timedAssessmentRecords = result?.timed_assessment_records ?? job.timed_assessment_records;
  const detectionBearingRecords = result?.detection_bearing_source_records
    ?? job.detection_bearing_source_records;
  const assessmentCoverage = assessmentRecords !== undefined && assessmentRecords > 0 && timedAssessmentRecords !== undefined
    ? `${formatCount(timedAssessmentRecords)} / ${formatCount(assessmentRecords)} (${assessmentRecords > 0 ? ((timedAssessmentRecords / assessmentRecords) * 100).toFixed(1) : '0.0'}%)`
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
          <SummaryMetric label="Source records" value={result?.source_records ?? job.source_records ?? result?.input_lines ?? job.input_lines} />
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
                      <Table.Td ta="right">{formatCount(fileResult.source_records ?? fileResult.input_lines)}</Table.Td>
                      <Table.Td ta="right">{fileResult.assessment_source_records ? formatCount(fileResult.assessment_source_records) : '—'}</Table.Td>
                      <Table.Td ta="right">{fileResult.assessment_source_records ? formatCount(fileResult.timed_assessment_records) : '—'}</Table.Td>
                      <Table.Td ta="right">{fileResult.assessment_source_records ? formatCount(fileResult.detection_bearing_source_records) : '—'}</Table.Td>
                      <Table.Td ta="right">{formatCount(fileResult.timeline_timed_rows ?? Math.max(0, fileResult.timeline_rows - fileResult.untimed_rows))}</Table.Td>
                      <Table.Td ta="right">{formatCount(fileResult.fully_untimed_rows ?? Math.max(0, fileResult.untimed_rows - (fileResult.observation_only_rows ?? 0)))}</Table.Td>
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

export function SetupPage({
  initialImport,
  initialIngestion,
  initialMCP,
  initialActiveCase,
  initialTab = 'import',
  onReady,
}: SetupPageProps) {
  const pageRef = useRef<HTMLDivElement>(null);
  const readyTransitionReportedRef = useRef(false);
  const jobStatusRef = useRef(initialImport?.status);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const caseNameInputRef = useRef<HTMLInputElement>(null);
  const [activeTab, setActiveTab] = useState<SetupTab>(initialTab);
  const [files, setFiles] = useState<File[]>([]);
  const [caseName, setCaseName] = useState('');
  const [caseNameEdited, setCaseNameEdited] = useState(false);
  const [logTimezone, setLogTimezone] = useState('Local');
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [dragActive, setDragActive] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [uploadProgress, setUploadProgress] = useState({ loaded: 0, total: 0 });
  const [job, setJob] = useState<ImportJob | null>(initialImport || null);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [caseNameError, setCaseNameError] = useState<string | null>(null);
  const [logTimezoneError, setLogTimezoneError] = useState<string | null>(null);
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
  const [activeServiceCase, setActiveServiceCase] = useState<CaseSummary | null>(
    initialActiveCase ?? null,
  );
  const [ingestionInfo, setIngestionInfo] = useState<NetworkIngestResponse | undefined>(initialIngestion);
  const [mcpInfo, setMCPInfo] = useState<MCPInfo | undefined>(initialMCP);
  const [launcherStateError, setLauncherStateError] = useState<string | null>(null);
  const [checkingImportAvailability, setCheckingImportAvailability] = useState(false);
  const [closeActiveCaseConfirmationOpen, setCloseActiveCaseConfirmationOpen] = useState(false);
  const [closeActiveCaseTarget, setCloseActiveCaseTarget] = useState<ServiceCaseCloseTarget | null>(null);
  const [closingActiveCase, setClosingActiveCase] = useState(false);
  const [closeActiveCaseError, setCloseActiveCaseError] = useState<string | null>(null);
  const [refreshingCloseImpact, setRefreshingCloseImpact] = useState(false);
  const [closeImpactRefreshError, setCloseImpactRefreshError] = useState<string | null>(null);
  const caseRemovalNoticeRef = useRef<HTMLDivElement>(null);
  const currentJobId = job?.id;
  const currentJobStatus = job?.status;
  const currentDiagnosticCount = job?.diagnostics;
  const contentMode = uploading ? 'uploading' : currentJobStatus || 'setup';
  const selectedBytes = files.reduce((total, file) => total + file.size, 0);
  const receiverBoundCaseName = (
    ingestionInfo?.session?.case_name
    ?? ingestionInfo?.snapshot?.case_name
    ?? ingestionInfo?.case_name
    ?? ''
  ).trim().toLowerCase();
  const duplicateSourceGroups = duplicateLogicalSources(files);
  const emptyFiles = files.filter((file) => file.size === 0);
  const tooManyFiles = files.length > MAX_IMPORT_FILES;
  const importBlocked = activeServiceCase !== null;

  const reportReady = useCallback((
    activeCaseName: string,
    initialView: 'timeline' | 'operations' = 'timeline',
  ) => {
    if (readyTransitionReportedRef.current) return;
    readyTransitionReportedRef.current = true;
    onReady(activeCaseName, initialView);
  }, [onReady]);

  useEffect(() => {
    jobStatusRef.current = currentJobStatus;
  }, [currentJobStatus]);

  useEffect(() => {
    pageRef.current?.scrollTo({ top: 0 });
  }, [contentMode]);

  const refreshLauncherState = useCallback(async (signal?: AbortSignal) => {
    const appState = await api.getAppState(signal);
    api.bindCaseAPIToAppState(appState);
    const nextActiveCase = appState.mode === 'ready'
      ? appState.active_case ?? null
      : null;
    setActiveServiceCase(nextActiveCase);
    setIngestionInfo(appState.ingestion);
    setMCPInfo(appState.mcp);
    setLauncherStateError(null);
    return appState;
  }, []);

  useEffect(() => {
    let stopped = false;
    let requestInFlight = false;
    let controller: AbortController | null = null;

    const refresh = async () => {
      if (stopped || requestInFlight || document.hidden) return;
      requestInFlight = true;
      controller = new AbortController();
      try {
        const appState = await refreshLauncherState(controller.signal);
        const activeCaseName = appState.active_case?.name;
        if (appState.mode === 'ready' && activeCaseName) {
          // A finished import activates its case, so mode is already "ready"
          // while its summary is on screen. Do not navigate away from an import
          // this page owns; "Open Timeline" and "Back to import" are its exits.
          if (jobStatusRef.current) return;
          reportReady(
            activeCaseName,
            appState.mcp?.binding_mode === 'receiver' ? 'operations' : 'timeline',
          );
        } else {
          readyTransitionReportedRef.current = false;
        }
      } catch (error: unknown) {
        if (!stopped && !(error instanceof DOMException && error.name === 'AbortError')) {
          setLauncherStateError(readableError(error));
        }
      } finally {
        requestInFlight = false;
        controller = null;
      }
    };

    const handleFocus = () => void refresh();
    const handleVisibilityChange = () => {
      if (!document.hidden) void refresh();
    };

    void refresh();
    const interval = window.setInterval(() => void refresh(), SETUP_APP_STATE_POLL_INTERVAL_MS);
    window.addEventListener('focus', handleFocus);
    document.addEventListener('visibilitychange', handleVisibilityChange);
    return () => {
      stopped = true;
      controller?.abort();
      window.clearInterval(interval);
      window.removeEventListener('focus', handleFocus);
      document.removeEventListener('visibilitychange', handleVisibilityChange);
    };
  }, [refreshLauncherState, reportReady]);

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

  const addFiles = useCallback((nextFiles: FileList | File[]) => {
    if (activeServiceCase) return;
    const addedFiles = Array.from(nextFiles);
    if (addedFiles.length === 0) return;
    if (files.length === 0 && !caseNameEdited) {
      setCaseName(deriveCaseName(addedFiles[0].name));
      setCaseNameError(null);
    }
    setFiles((selectedFiles) => [...selectedFiles, ...addedFiles]);
    setSubmitError(null);
  }, [activeServiceCase, caseNameEdited, files.length]);

  const removeFile = (indexToRemove: number) => {
    if (importBlocked) return;
    setFiles((selectedFiles) => (
      selectedFiles.filter((_, index) => index !== indexToRemove)
    ));
    setSubmitError(null);
  };

  const clearFiles = () => {
    if (importBlocked) return;
    setFiles([]);
    if (fileInputRef.current) fileInputRef.current.value = '';
    setSubmitError(null);
  };

  const startImport = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const trimmedCaseName = caseName.trim();
    if (files.length === 0) {
      setSubmitError('Choose at least one THOR log file first.');
      return;
    }
    if (emptyFiles.length > 0) {
      setSubmitError('Remove empty files before starting the import.');
      return;
    }
    if (duplicateSourceGroups.length > 0) {
      setSubmitError('Remove duplicate logical sources before starting the import.');
      return;
    }
    if (tooManyFiles) {
      setSubmitError(`Select no more than ${MAX_IMPORT_FILES} files for one browser import.`);
      return;
    }
    if (!trimmedCaseName) {
      setSubmitError('Enter a name for the case.');
      return;
    }

    setCheckingImportAvailability(true);
    try {
      const appState = await refreshLauncherState();
      if (appState.mode === 'ready') {
        setSubmitError(null);
        return;
      }
    } catch (error: unknown) {
      setLauncherStateError(readableError(error));
      setSubmitError('THOR Lens could not verify that imports are available. No file was uploaded. Refresh the service state and try again.');
      return;
    } finally {
      setCheckingImportAvailability(false);
    }

    setSubmitError(null);
    setCaseNameError(null);
    setLogTimezoneError(null);
    setPollError(null);
    setDiagnostics(null);
    setDiagnosticsError(null);
    const importFiles = [...files];
    const importBytes = importFiles.reduce((total, file) => total + file.size, 0);
    setUploadProgress({ loaded: 0, total: importBytes });
    setUploading(true);
    try {
      const importJob = await api.createImport({
        files: importFiles,
        caseName: trimmedCaseName,
        logTimezone: logTimezone.trim() || 'Local',
        onProgress: (loaded, total) => setUploadProgress({ loaded, total }),
      });
      setJob(importJob);
      setUploadProgress({ loaded: importBytes, total: importBytes });
    } catch (error: unknown) {
      if (isActiveCaseConflict(error)) {
        try {
          const appState = await refreshLauncherState();
          if (appState.mode !== 'ready') {
            setSubmitError('Another case became active before the import was admitted. No import was started. Review the service state and submit again when no case is open.');
          } else {
            setSubmitError(null);
          }
        } catch (refreshError: unknown) {
          setLauncherStateError(readableError(refreshError));
          setSubmitError('Another case became active before the import was admitted. No import was started. Refresh the service state and try again.');
        }
      } else {
        const message = importRejectionMessage(error);
        if (CASE_NAME_REJECTION.test(message)) {
          setCaseNameError(message);
        } else if (LOG_TIMEZONE_REJECTION.test(message)) {
          setLogTimezoneError(message);
          setAdvancedOpen(true);
        } else {
          setSubmitError(message);
        }
      }
    } finally {
      setUploading(false);
    }
  };

  // A refused name is fixed in its field: return the focus there once the
  // form is back.
  useEffect(() => {
    if (caseNameError && !uploading) caseNameInputRef.current?.focus();
  }, [caseNameError, uploading]);

  const activateCaseByName = useCallback(async (existingCaseName: string) => {
    setActivatingCase(existingCaseName);
    try {
      const currentState = await refreshLauncherState();
      if (currentState.mode === 'ready') {
        const activeCaseName = currentState.active_case?.name;
        if (activeCaseName === existingCaseName) {
          reportReady(activeCaseName);
          return;
        }
        throw new Error(`Case “${activeCaseName || 'another case'}” is the active service case. Return to its analysis or deactivate it before activating another case.`);
      }
      const appState = await api.activateCase(existingCaseName);
      if (appState.mode !== 'ready') {
        throw new Error('The server did not activate the selected case.');
      }
      reportReady(appState.active_case?.name || existingCaseName);
    } catch (error: unknown) {
      if (isActiveCaseConflict(error)) {
        const appState = await refreshLauncherState();
        if (appState.mode === 'ready') {
          const activeCaseName = appState.active_case?.name;
          if (activeCaseName === existingCaseName) {
            reportReady(activeCaseName);
            return;
          }
          throw new Error(`Case “${activeCaseName || 'another case'}” became the active service case. Return to its analysis or deactivate it before activating another case.`);
        }
        throw new Error('Another case was active when this request started. Review the service state and try again.');
      }
      throw error;
    } finally {
      setActivatingCase(null);
    }
  }, [refreshLauncherState, reportReady]);

  const activateExistingCase = async (existingCase: CaseSummary) => {
    setCasesError(null);
    try {
      await activateCaseByName(existingCase.name);
    } catch (error: unknown) {
      setCasesError(readableError(error));
    }
  };

  const requestCloseActiveCase = () => {
    if (!activeServiceCase || closingActiveCase) return;
    setCloseActiveCaseTarget({
      name: activeServiceCase.name,
      activationID: mcpInfo?.case_activation_id?.trim() || '',
    });
    setCloseActiveCaseError(null);
    setCloseImpactRefreshError(null);
    setCloseActiveCaseConfirmationOpen(true);
    setRefreshingCloseImpact(true);
    void refreshLauncherState()
      .catch((error: unknown) => {
        setCloseImpactRefreshError(readableError(error));
      })
      .finally(() => setRefreshingCloseImpact(false));
  };

  const closeActiveCase = async () => {
    if (!closeActiveCaseTarget || closingActiveCase) return;
    setClosingActiveCase(true);
    setCloseActiveCaseError(null);
    try {
      const caseActivationID = closeActiveCaseTarget.activationID;
      if (!caseActivationID) {
        throw new Error('The current service-case identity is unavailable. Refresh the service state and confirm again.');
      }
      const appState = await api.closeCase(caseActivationID);
      if (appState.mode !== 'setup') {
        throw new Error('THOR Lens did not release the active case.');
      }
      setActiveServiceCase(null);
      setIngestionInfo(appState.ingestion);
      setMCPInfo(appState.mcp);
      setCloseActiveCaseConfirmationOpen(false);
      setCloseActiveCaseTarget(null);
      setSubmitError(null);
    } catch (error: unknown) {
      setCloseActiveCaseError(readableError(error));
    } finally {
      setClosingActiveCase(false);
    }
  };

  useEffect(() => {
    if (!activeServiceCase && !closingActiveCase) {
      setCloseActiveCaseConfirmationOpen(false);
      setCloseActiveCaseTarget(null);
      setCloseActiveCaseError(null);
    }
  }, [activeServiceCase, closingActiveCase]);

  const refreshCasesAfterIngest = useCallback(() => {
    void loadCases();
  }, [loadCases]);

  const requestCaseRemoval = (existingCase: CaseSummary) => {
    if (importBlocked) return;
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
    if (!caseToRemove || removingCase || importBlocked) return;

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
  let casesContent: React.ReactNode = null;

  if (job?.status === 'completed') {
    pageContent = (
      <ImportSummary
        job={job}
        diagnostics={diagnostics}
        diagnosticsError={diagnosticsError}
        diagnosticsLoading={diagnosticsLoading}
        onOpenTimeline={() => reportReady(job.case_name)}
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
    const phase = uploading ? 'Uploading evidence' : displayPhase(activeJob!);
    const processedBytes = uploading ? uploadProgress.loaded : activeJob!.processed_bytes;
    const totalBytes = uploading ? uploadProgress.total : activeJob!.total_bytes;
    const currentFile = activeJob?.current_file
      ? displaySourceFileName(activeJob.current_file)
      : activeJob?.file_count && activeJob.file_count > 1
        ? null
        : activeJob?.file_names?.[0] || activeJob?.file_name;
    const fileCount = activeJob?.file_count
      || activeJob?.file_names?.length
      || (activeJob?.file_name ? 1 : files.length);
    const currentFileIndex = activeJob?.current_file_index ?? activeJob?.file_index;
    const activeFileCount = activeJob?.file_count;
    const currentFilePosition = currentFileIndex
      && activeFileCount
      && currentFileIndex <= activeFileCount
      ? `File ${currentFileIndex} of ${activeFileCount}`
      : null;
    const progressTitle = uploading
      ? files.length === 1
        ? `Uploading ${files[0].name}`
        : `Uploading ${files.length} files`
      : currentFile
        ? `Importing ${currentFile}`
        : `Importing ${fileCount || 'THOR'} ${fileCount === 1 ? 'file' : 'files'}`;

    pageContent = (
      <Paper p={{ base: 'md', sm: 'xl' }} withBorder shadow="md">
        <Stack gap="xl" aria-live="polite">
          <Group gap="md" wrap="nowrap">
            <ThemeIcon size={48} radius="xl" color="forensicBlue" variant="light">
              <IconFileImport size={25} />
            </ThemeIcon>
            <Box>
              <Title order={2} size="h3">{progressTitle}</Title>
              <Text c="dimmed" mt={3}>
                {currentFilePosition ? `${currentFilePosition} · ` : ''}
                Creating case {activeJob?.case_name || caseName}
              </Text>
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

          <SimpleGrid cols={{ base: 1, sm: 3, lg: 5 }} spacing="sm">
            <SummaryMetric label="Records read" value={activeJob?.input_lines ?? 0} />
            <SummaryMetric
              label="Assessments with timeline time"
              value={activeJob?.assessment_source_records
                ? `${formatCount(activeJob.timed_assessment_records)} / ${formatCount(activeJob.assessment_source_records)}`
                : '—'}
            />
            <SummaryMetric
              label="Detection-bearing assessments"
              value={activeJob?.assessment_source_records
                ? activeJob.detection_bearing_source_records ?? 0
                : '—'}
              color="forensicYellow.3"
            />
            <SummaryMetric
              label="Timeline points generated"
              value={activeJob?.timeline_timed_rows ?? activeJob?.timeline_rows ?? 0}
            />
            <SummaryMetric label="Diagnostics" value={activeJob?.diagnostics ?? 0} color="orange.3" />
          </SimpleGrid>

          <Text size="xs" c="dimmed">
            Keep this window open while THOR Lens processes the selected {fileCount === 1 ? 'file' : 'files'} as one case.
            {' '}Large or compressed logs can take a while.
          </Text>

          {pollError ? (
            <Alert color="orange" icon={<IconAlertTriangle size={16} />}>
              Progress could not be refreshed: {pollError}. THOR Lens will keep trying.
            </Alert>
          ) : null}
        </Stack>
      </Paper>
    );
  } else {
    pageContent = (
      <Paper component="section" p={{ base: 'md', sm: 'xl' }} withBorder shadow="md">
          <form onSubmit={(event) => void startImport(event)}>
            <Stack gap="lg">
              <Box>
                <Group gap="sm" mb={5}>
                  <ThemeIcon variant="light" color="forensicBlue" size="lg">
                    <IconFileImport size={18} />
                  </ThemeIcon>
                  <Title order={2} size="h3">Import THOR evidence</Title>
                </Group>
                <Text size="sm" c="dimmed">
                  Choose a THOR Audit Trail or standard THOR log. Optionally add more files
                  to compare hosts in one case.
                </Text>
              </Box>

              {activeServiceCase ? (
                <Alert color="orange" icon={<IconFolderOff size={16} />} role="status">
                  Import is paused while case{' '}
                  <Text component="span" inherit fw={700}>{activeServiceCase.name}</Text>{' '}
                  is the active service case. Use the controls above to return to its analysis or
                  deactivate it for the entire service.
                </Alert>
              ) : null}

              <input
                ref={fileInputRef}
                type="file"
                multiple
                disabled={importBlocked}
                accept=".jsonl,.json,.log,.gz,.zst,.zstd,application/json,application/x-ndjson,application/gzip,application/zstd"
                onChange={(event) => {
                  if (event.currentTarget.files) addFiles(event.currentTarget.files);
                  event.currentTarget.value = '';
                }}
                style={{ display: 'none' }}
                aria-hidden="true"
                tabIndex={-1}
              />
              <UnstyledButton
                type="button"
                className="setup-dropzone"
                disabled={importBlocked}
                data-active={dragActive || undefined}
                onClick={() => {
                  if (!importBlocked) fileInputRef.current?.click();
                }}
                onDragEnter={(event) => {
                  event.preventDefault();
                  if (importBlocked) return;
                  setDragActive(true);
                }}
                onDragOver={(event) => {
                  event.preventDefault();
                  event.dataTransfer.dropEffect = importBlocked ? 'none' : 'copy';
                }}
                onDragLeave={(event) => {
                  const nextTarget = event.relatedTarget;
                  if (!(nextTarget instanceof Node) || !event.currentTarget.contains(nextTarget)) {
                    setDragActive(false);
                  }
                }}
                onDrop={(event) => {
                  event.preventDefault();
                  setDragActive(false);
                  if (importBlocked) return;
                  addFiles(event.dataTransfer.files);
                }}
                aria-describedby="audit-file-help"
              >
                <Stack align="center" gap="xs">
                  <ThemeIcon size={48} radius="xl" variant="light" color={files.length ? 'forensicGreen' : 'forensicBlue'}>
                    {files.length ? <IconFile size={24} /> : <IconUpload size={24} />}
                  </ThemeIcon>
                  <Text fw={600}>{files.length ? 'Add more files or drop them here' : 'Choose a log or drop it here'}</Text>
                  <Text id="audit-file-help" size="xs" c="dimmed">
                    JSONL, JSON or LOG, including GZ and Zstandard (.zst/.zstd) · add more files to compare hosts in one case
                  </Text>
                </Stack>
              </UnstyledButton>

              {files.length ? (
                <Paper p="sm" bg="dark.8" withBorder>
                  <Group justify="space-between" align="flex-start" mb="sm">
                    <Box>
                      <Text size="sm" fw={600}>
                        {files.length} {files.length === 1 ? 'file' : 'files'} selected
                      </Text>
                      <Text size="xs" c="dimmed">
                        {formatBytes(selectedBytes)} total
                        {files.length === 1
                          ? ' · imported into this case'
                          : ' · imported together into this case'}
                      </Text>
                    </Box>
                    <Button
                      type="button"
                      variant="subtle"
                      color="gray"
                      size="compact-xs"
                      onClick={clearFiles}
                      disabled={importBlocked}
                    >
                      Clear all
                    </Button>
                  </Group>
                  <ScrollArea.Autosize mah={220} type="auto" offsetScrollbars scrollbars="y">
                    <Stack gap={6} role="list" aria-label="Files selected for this case">
                      {files.map((selectedFile, index) => (
                        <Paper
                          key={`${selectedFile.name}-${selectedFile.size}-${selectedFile.lastModified}-${index}`}
                          p="xs"
                          bg="dark.7"
                          withBorder
                          role="listitem"
                        >
                          <Group justify="space-between" wrap="nowrap" gap="sm">
                            <Group wrap="nowrap" gap="xs" style={{ minWidth: 0 }}>
                              <IconFile size={16} style={{ flexShrink: 0 }} />
                              <Box style={{ minWidth: 0 }}>
                                <Text size="sm" truncate title={selectedFile.name}>{selectedFile.name}</Text>
                                <Text size="xs" c="dimmed">{formatBytes(selectedFile.size)}</Text>
                              </Box>
                            </Group>
                            <ActionIcon
                              type="button"
                              variant="subtle"
                              color="red"
                              onClick={() => removeFile(index)}
                              disabled={importBlocked}
                              aria-label={`Remove ${selectedFile.name}`}
                            >
                              <IconTrash size={15} />
                            </ActionIcon>
                          </Group>
                        </Paper>
                      ))}
                    </Stack>
                  </ScrollArea.Autosize>
                </Paper>
              ) : null}

              {duplicateSourceGroups.length ? (
                <Alert color="orange" icon={<IconAlertTriangle size={16} />} role="alert">
                  <Text size="sm" fw={600}>Remove duplicate source files before importing.</Text>
                  <Text size="xs" mt={3}>
                    A plain log and its compressed copies (.gz, .zst or .zstd) count as the same source; importing more than one would duplicate evidence.
                  </Text>
                  <Box component="ul" pl="lg" mt="xs" style={{ fontSize: 'var(--mantine-font-size-xs)' }}>
                    {duplicateSourceGroups.map((group) => (
                      <li key={group.logicalName.toLowerCase()}>
                        <Text component="span" size="xs" fw={600}>{group.logicalName}</Text>
                        {`: ${group.fileNames.join(', ')}`}
                      </li>
                    ))}
                  </Box>
                </Alert>
              ) : null}

              {tooManyFiles ? (
                <Alert color="orange" icon={<IconAlertTriangle size={16} />} role="alert">
                  A browser import can contain at most {MAX_IMPORT_FILES} files. Remove{' '}
                  {files.length - MAX_IMPORT_FILES} before importing this case.
                </Alert>
              ) : null}

              {emptyFiles.length ? (
                <Alert color="orange" icon={<IconAlertTriangle size={16} />} role="alert">
                  Empty files cannot be imported. Remove: {emptyFiles.map((file) => file.name).join(', ')}.
                </Alert>
              ) : null}

              <TextInput
                label="Case name"
                description={files.length > 1
                  ? 'THOR Lens combines the selected files in one case folder with this name.'
                  : 'THOR Lens creates a case folder with this name.'}
                ref={caseNameInputRef}
                value={caseName}
                onChange={(event) => {
                  setCaseName(event.currentTarget.value);
                  setCaseNameEdited(true);
                  setCaseNameError(null);
                }}
                error={caseNameError}
                placeholder="investigation-name"
                required
                disabled={importBlocked}
                autoComplete="off"
                leftSection={<IconBriefcase size={15} />}
              />

              <Box>
                <Button
                  type="button"
                  variant="subtle"
                  color="gray"
                  disabled={importBlocked}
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
                      onChange={(event) => {
                        setLogTimezone(event.currentTarget.value);
                        setLogTimezoneError(null);
                      }}
                      error={logTimezoneError}
                      required
                      disabled={importBlocked}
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
                loading={checkingImportAvailability}
                disabled={importBlocked
                  || checkingImportAvailability
                  || files.length === 0
                  || duplicateSourceGroups.length > 0
                  || emptyFiles.length > 0
                  || tooManyFiles
                  || !caseName.trim()}
                leftSection={<IconFileImport size={16} />}
              >
                Import and create case
              </Button>
            </Stack>
          </form>
      </Paper>
    );
    casesContent = (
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
                <Text size="sm" c="dimmed" mt={4}>
                  Import a log to create the first case. You can add more files when needed.
                </Text>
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
                    const networkIngestion = existingCase.ingestion?.network_received
                      ? existingCase.ingestion
                      : null;
                    const networkCompletionConfirmed = (
                      networkIngestion?.source_status ?? networkIngestion?.completeness
                    ) === 'reported_complete' && (
                      networkIngestion?.coverage_status ?? networkIngestion?.coverage
                    ) === 'count_consistent';
                    const ingestionLifecycle = networkIngestion?.lifecycle;
                    const hostCoverage = deriveHostCoverage(networkIngestion?.scans ?? [], [], {
                      identifiedScans: networkIngestion?.identified_scans,
                      unidentifiedRecords: networkIngestion?.unidentified_records,
                    });
                    const receivingScanCount = (networkIngestion?.scans ?? []).filter(
                      (scan) => scanState(scan, ingestionLifecycle) === 'receiving',
                    ).length;
                    const completeScanCount = (networkIngestion?.scans ?? []).filter(
                      (scan) => scanState(scan, ingestionLifecycle) === 'complete',
                    ).length;
                    const assessmentCoverage = existingCase.assessment_source_records
                      ? `${formatCount(existingCase.timed_assessment_records)} / ${formatCount(existingCase.assessment_source_records)} assessments timed (${(((existingCase.timed_assessment_records || 0) / existingCase.assessment_source_records) * 100).toFixed(1)}%)`
                      : null;
                    const receiverBound = receiverBoundCaseName !== ''
                      && existingCase.name.trim().toLowerCase() === receiverBoundCaseName;
                    const caseOrigin = networkIngestion
                      ? {
                          label: 'Network receiver',
                          color: 'cyan',
                          icon: <IconNetwork size={11} />,
                          description: 'Created from THOR records received through the network receiver.',
                        }
                      : {
                          label: 'File import',
                          color: 'forensicPurple',
                          icon: <IconFileImport size={11} />,
                          description: 'Created from one or more log files imported into THOR Lens.',
                        };
                    const networkCaseStatus = ingestionLifecycle === 'open'
                      ? { label: 'Open for receiving', color: 'cyan' }
                      : ingestionLifecycle === 'finalizing'
                        ? { label: 'Sealing', color: 'blue' }
                        : hostCoverage.state === 'complete'
                          ? { label: 'Sealed · host coverage complete', color: 'green' }
                          : hostCoverage.state === 'partial'
                            ? { label: 'Sealed · partial host coverage', color: 'orange' }
                            : networkCompletionConfirmed
                              ? { label: 'Sealed · complete', color: 'green' }
                              : { label: 'Sealed · partial', color: 'orange' };
                    const retainedAttemptCount = hostCoverage.retainedIncompleteAttemptCount;
                    const showRetainedAttemptStatus = Boolean(networkIngestion)
                      && ingestionLifecycle !== 'open'
                      && ingestionLifecycle !== 'finalizing'
                      && hostCoverage.state !== 'unknown'
                      && retainedAttemptCount > 0;
                    return (
                      <Paper
                        key={existingCase.name}
                        p="sm"
                        bg="dark.7"
                        withBorder
                        role="listitem"
                        style={{
                          minWidth: 0,
                          overflow: 'hidden',
                          borderLeft: `3px solid var(--mantine-color-${caseOrigin.color}-6)`,
                        }}
                      >
                        <Group justify="space-between" wrap="nowrap" align="center" style={{ minWidth: 0 }}>
                          <Box style={{ minWidth: 0, flex: 1 }}>
                            <Group gap={6} wrap="wrap">
                              <Tooltip label={caseOrigin.description} withArrow>
                                <Badge
                                  size="xs"
                                  variant="outline"
                                  color={caseOrigin.color}
                                  leftSection={caseOrigin.icon}
                                >
                                  {caseOrigin.label}
                                </Badge>
                              </Tooltip>
                              {networkIngestion ? (
                                <Tooltip
                                  label={hostCoverage.state !== 'unknown'
                                    ? `${hostCoverage.coveredHostCount}/${hostCoverage.observedHostCount} observed hosts have a completed scan.`
                                    : undefined}
                                  disabled={hostCoverage.state === 'unknown'}
                                  withArrow
                                >
                                  <Badge size="xs" variant="light" color={networkCaseStatus.color}>
                                    {networkCaseStatus.label}
                                  </Badge>
                                </Tooltip>
                              ) : null}
                              {showRetainedAttemptStatus ? (
                                <Tooltip
                                  label={retainedAttemptCount === 1
                                    ? 'The affected host also has at least one completed scan.'
                                    : 'Every affected host also has at least one completed scan.'}
                                  withArrow
                                >
                                  <Badge size="xs" variant="light" color="orange">
                                    {retainedAttemptCount} incomplete {retainedAttemptCount === 1 ? 'attempt' : 'attempts'} retained
                                  </Badge>
                                </Tooltip>
                              ) : null}
                            </Group>
                            <Text fw={600} mt={5} truncate title={existingCase.name}>
                              {existingCase.name}
                            </Text>
                            <Group gap="xs" mt={4}>
                              {assessmentCoverage ? (
                                <Text size="xs" c="dimmed">{assessmentCoverage}</Text>
                              ) : existingCase.timeline_timed_rows !== undefined ? (
                                <Text size="xs" c="dimmed">
                                  {formatCount(existingCase.source_records ?? existingCase.input_lines ?? 0)} records
                                  {' → '}
                                  {formatCount(existingCase.timeline_timed_rows)} timeline points
                                </Text>
                              ) : existingCase.timeline_rows !== undefined ? (
                                <Text size="xs" c="dimmed">
                                  {formatCount(existingCase.timeline_rows)} evidence rows
                                </Text>
                              ) : null}
                              {existingCase.detection_bearing_source_records !== undefined ? (
                                <Text size="xs" c="dimmed">
                                  · {formatCount(existingCase.detection_bearing_source_records)} detection-bearing
                                </Text>
                              ) : null}
                              {(ingestionLifecycle === 'open' || ingestionLifecycle === 'finalizing')
                                && (receivingScanCount > 0 || completeScanCount > 0) ? (
                                  <Text size="xs" c="cyan.3">
                                    · {completeScanCount} complete · {receivingScanCount} receiving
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
                              disabled={importBlocked || activatingCase !== null || removingCase}
                              onClick={() => void activateExistingCase(existingCase)}
                              aria-label={`Open case ${existingCase.name}`}
                            >
                              Open
                            </Button>
                            <Tooltip
                              label={receiverBound
                                ? 'This case belongs to the configured network receiver and cannot be removed while the receiver is bound to it.'
                                : 'Remove case'}
                            >
                              <ActionIcon
                                variant="light"
                                color="red"
                                size={30}
                                disabled={importBlocked || activatingCase !== null || removingCase || receiverBound}
                                onClick={() => requestCaseRemoval(existingCase)}
                                aria-label={receiverBound
                                  ? `Case ${existingCase.name} is bound to the network receiver and cannot be removed`
                                  : `Remove case ${existingCase.name}`}
                              >
                                <IconTrash size={16} />
                              </ActionIcon>
                            </Tooltip>
                          </Group>
                        </Group>
                        <CaseSystemDetails
                          key={`${existingCase.name}:${existingCase.import_time ?? ''}`}
                          caseName={existingCase.name}
                          hostnames={existingCase.hostnames}
                        />
                      </Paper>
                    );
                  })}
                </Stack>
              </ScrollArea.Autosize>
            )}
          </Stack>
      </Paper>
    );
  }

  const receiverSnapshot = ingestionInfo?.session ?? ingestionInfo?.snapshot;
  const receiverLifecycle = receiverSnapshot?.transport_state ?? receiverSnapshot?.lifecycle;
  const receiverConnections = receiverSnapshot?.active_connections ?? 0;
  const receiverTabStatus = !ingestionInfo
    ? { label: 'Checking', color: 'gray' }
    : !ingestionInfo.enabled
      ? { label: 'Off', color: 'gray' }
      : receiverLifecycle === 'published'
        ? { label: 'Sealed', color: 'green' }
        : receiverLifecycle === 'finalizing'
          ? { label: 'Sealing', color: 'blue' }
          : receiverConnections > 0
            ? { label: `${receiverConnections} receiving`, color: 'blue' }
            : ingestionInfo.accepting === false
              ? { label: 'Not accepting', color: 'orange' }
              : { label: 'Ready', color: 'green' };
  const mcpActiveCase = mcpInfo?.active_case?.trim() || activeServiceCase?.name || '';
  const closeTargetStillCurrent = Boolean(
    closeActiveCaseTarget
      && activeServiceCase?.name === closeActiveCaseTarget.name
      && mcpInfo?.case_activation_id === closeActiveCaseTarget.activationID,
  );
  const mcpTabStatus = !mcpInfo
    ? { label: 'Status unknown', color: 'gray' }
    : mcpInfo.enabled === false
      ? { label: 'Disabled', color: 'gray' }
      : mcpInfo.status_reason === 'activation_failed'
        ? { label: 'Activation failed', color: 'red' }
        : mcpInfo.status_reason === 'deactivated'
          ? { label: 'Deactivated', color: 'orange' }
          : mcpInfo.available
            ? { label: 'Ready', color: 'green' }
            : mcpActiveCase
              ? { label: 'Check', color: 'orange' }
              : mcpInfo.status_reason === 'waiting_for_first_batch'
                ? { label: 'Waiting for data', color: 'blue' }
                : { label: 'Waiting for service case', color: 'gray' };

  return (
    <Box ref={pageRef} className="setup-page">
      <Box className="setup-header" component="header">
        <Container size="xl" h="100%">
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
            <Badge
              variant="light"
              color={activeServiceCase ? 'forensicBlue' : 'gray'}
              leftSection={<IconDatabase size={12} />}
            >
              {activeServiceCase ? 'Service operations' : 'Workspace'}
            </Badge>
          </Group>
        </Container>
      </Box>

      <Container size="xl" py={{ base: 'xl', sm: 48 }}>
        <Stack gap="xl">
          <Box maw={720}>
            <Text tt="uppercase" size="xs" fw={700} c="forensicBlue.3" lts="0.08em">
              {activeServiceCase ? 'Service operations' : 'Investigation workspace'}
            </Text>
            <Title order={1} mt={6}>
              {activeServiceCase ? 'Monitor this THOR Lens service' : 'Start or continue an investigation'}
            </Title>
            <Text c="dimmed" size="md" mt="xs">
              {activeServiceCase
                ? 'Monitor receiver operations and AI access without deactivating the service case.'
                : 'Import THOR logs, reopen a saved case, or receive scans over the network. Connect an AI assistant after activating a service case.'}
            </Text>
          </Box>
          {contentMode === 'setup' && activeServiceCase ? (
            <Alert
              color="forensicBlue"
              variant="light"
              icon={<IconFolderOpen size={18} />}
              title="Active service case"
              role="status"
            >
              <Stack gap="sm">
                <Text size="sm">
                  Case <Text component="span" inherit fw={700}>{activeServiceCase.name}</Text>{' '}
                  remains available to the analysis APIs, MCP, and AI workers while you review
                  these operations. Imports and other case changes are paused.
                </Text>
                {files.length > 0 ? (
                  <Text size="xs" c="dimmed">
                    Your {files.length} selected {files.length === 1 ? 'file is' : 'files are'} still here.
                    Deactivating the service case will not start the import automatically.
                  </Text>
                ) : null}
                <Group gap="xs">
                  <Button
                    variant="light"
                    color="forensicPurple"
                    leftSection={<IconFolderOpen size={15} />}
                    onClick={() => reportReady(
                      activeServiceCase.name,
                      mcpInfo?.binding_mode === 'receiver' ? 'operations' : 'timeline',
                    )}
                  >
                    Return to active analysis
                  </Button>
                  <Button
                    variant="light"
                    color="red"
                    leftSection={<IconFolderOff size={15} />}
                    onClick={requestCloseActiveCase}
                    disabled={closingActiveCase}
                  >
                    Deactivate service case…
                  </Button>
                </Group>
              </Stack>
            </Alert>
          ) : null}
          {contentMode === 'setup' && launcherStateError ? (
            <Alert color="gray" icon={<IconAlertTriangle size={16} />} role="status">
              <Group justify="space-between" align="center" gap="sm" wrap="wrap">
                <Text size="sm">
                  The active service-case status could not be refreshed. Controls reflect the last known state.
                  {' '}{launcherStateError}
                </Text>
                <Button
                  size="compact-xs"
                  variant="light"
                  color="gray"
                  leftSection={<IconRefresh size={13} />}
                  onClick={() => void refreshLauncherState().catch((error: unknown) => {
                    setLauncherStateError(readableError(error));
                  })}
                >
                  Refresh status
                </Button>
              </Group>
            </Alert>
          ) : null}
          <Tabs
            className="setup-task-tabs"
            value={activeTab}
            onChange={(value) => {
              if (value) setActiveTab(value as SetupTab);
            }}
            keepMounted
          >
            <ScrollArea type="auto" scrollbarSize={6} offsetScrollbars>
              <Tabs.List
                className="setup-task-tabs-list"
                aria-label="Investigation workspace tasks"
                grow
              >
                <Tabs.Tab value="import" leftSection={<IconFileImport size={16} />}>
                  <Group gap={7} wrap="nowrap">
                    <Text component="span" inherit>Import logs</Text>
                    {files.length > 0 ? (
                      <Badge size="xs" variant="light" color="forensicBlue">{files.length}</Badge>
                    ) : null}
                  </Group>
                </Tabs.Tab>
                <Tabs.Tab
                  value="cases"
                  leftSection={<IconFolderOpen size={16} />}
                  disabled={contentMode !== 'setup'}
                >
                  <Group gap={7} wrap="nowrap">
                    <Text component="span" inherit>Open case</Text>
                    <Badge size="xs" variant="light" color="forensicPurple">
                      {casesLoading ? '…' : formatCount(cases.length)}
                    </Badge>
                  </Group>
                </Tabs.Tab>
                <Tabs.Tab value="receiver" leftSection={<IconNetwork size={16} />}>
                  <Group gap={7} wrap="nowrap">
                    <Text component="span" inherit>Network receiver</Text>
                    <Badge size="xs" variant="light" color={receiverTabStatus.color}>
                      {receiverTabStatus.label}
                    </Badge>
                  </Group>
                </Tabs.Tab>
                <Tabs.Tab value="mcp" leftSection={<IconRobot size={16} />}>
                  <Group gap={7} wrap="nowrap">
                    <Text component="span" inherit>Connect AI</Text>
                    <Badge size="xs" variant="light" color={mcpTabStatus.color}>
                      {mcpTabStatus.label}
                    </Badge>
                  </Group>
                </Tabs.Tab>
              </Tabs.List>
            </ScrollArea>

            <Tabs.Panel value="import" pt="lg">
              {pageContent}
            </Tabs.Panel>
            <Tabs.Panel value="cases" pt="lg">
              {casesContent}
            </Tabs.Panel>
            <Tabs.Panel value="receiver" pt="lg">
              <NetworkIngestPanel
                active={activeTab === 'receiver'}
                initialState={ingestionInfo}
                activeServiceCaseName={activeServiceCase?.name}
                mcpInfo={mcpInfo}
                onCasesChanged={refreshCasesAfterIngest}
                onOpenCase={activateCaseByName}
              />
            </Tabs.Panel>
            <Tabs.Panel value="mcp" pt="lg">
              <ConnectAIPanel info={mcpInfo} activeCaseName={activeServiceCase?.name} />
            </Tabs.Panel>
          </Tabs>
        </Stack>
      </Container>

      <Modal
        opened={closeActiveCaseConfirmationOpen}
        onClose={() => {
          if (!closingActiveCase) {
            setCloseActiveCaseConfirmationOpen(false);
            setCloseActiveCaseTarget(null);
          }
        }}
        title="Deactivate the active service case?"
        centered
        closeOnClickOutside={!closingActiveCase}
        closeOnEscape={!closingActiveCase}
        withCloseButton={!closingActiveCase}
      >
        <Stack gap="md">
          <Alert color="red" variant="light" icon={<IconAlertTriangle size={18} />}>
            This changes the shared THOR Lens service, not just this Operations page.
          </Alert>

          <Box>
            <Text size="sm" c="dimmed">Active service case</Text>
            <Text fw={700} mt={4} style={{ overflowWrap: 'anywhere' }}>
              {closeActiveCaseTarget?.name}
            </Text>
          </Box>

          <Text size="sm">
            MCP will become unavailable for this case, current MCP requests will be interrupted,
            and running AI workers for this case will be stopped. Other browser tabs will also
            leave the active analysis.
          </Text>
          <Text size="sm" c="dimmed">
            Case data, AI assessments, tags, comments, bookmarks, and other annotations are
            preserved. A configured network receiver continues collecting into its fixed
            destination case. No import will start automatically.
          </Text>

          {!closeTargetStillCurrent ? (
            <Alert color="orange" variant="light" icon={<IconAlertTriangle size={16} />} role="alert">
              The active service case changed after this confirmation opened. Close this dialog,
              review the current service state, and confirm again.
            </Alert>
          ) : null}

          {closeTargetStillCurrent && mcpInfo && (mcpInfo.active_requests !== undefined
            || mcpInfo.active_agent_runs !== undefined) ? (
              <Group gap="xs" wrap="wrap" aria-label="Active work that may be interrupted">
                <Badge color={(mcpInfo.active_requests ?? 0) > 0 ? 'red' : 'gray'} variant="light">
                  {formatCount(mcpInfo.active_requests ?? 0)} active MCP{' '}
                  {(mcpInfo.active_requests ?? 0) === 1 ? 'request' : 'requests'}
                </Badge>
                <Badge color={(mcpInfo.active_agent_runs ?? 0) > 0 ? 'red' : 'gray'} variant="light">
                  {formatCount(mcpInfo.active_agent_runs ?? 0)} running AI{' '}
                  {(mcpInfo.active_agent_runs ?? 0) === 1 ? 'worker' : 'workers'}
                </Badge>
              </Group>
            ) : null}

          {refreshingCloseImpact ? (
            <Group gap="xs" role="status" aria-live="polite">
              <Loader size={14} />
              <Text size="xs" c="dimmed">Refreshing active MCP requests and AI workers…</Text>
            </Group>
          ) : null}
          {closeImpactRefreshError ? (
            <Alert color="orange" variant="light" role="status">
              Current activity counts could not be refreshed. The service impact described above
              still applies. {closeImpactRefreshError}
            </Alert>
          ) : null}

          {closeActiveCaseError ? (
            <Alert color="red" icon={<IconAlertCircle size={16} />} role="alert">
              The active case could not be closed: {closeActiveCaseError}
            </Alert>
          ) : null}

          <Group justify="flex-end">
            <Button
              variant="default"
              onClick={() => {
                setCloseActiveCaseConfirmationOpen(false);
                setCloseActiveCaseTarget(null);
              }}
              disabled={closingActiveCase}
            >
              Keep service case active
            </Button>
            <Button
              color="red"
              leftSection={<IconFolderOff size={16} />}
              loading={closingActiveCase}
              disabled={!closeTargetStillCurrent || !closeActiveCaseTarget?.activationID || closingActiveCase}
              onClick={() => void closeActiveCase()}
            >
              Deactivate service case
            </Button>
          </Group>
        </Stack>
      </Modal>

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
            The original source log is not removed when it is stored outside the case folder.
          </Text>

          {removeCaseError ? (
            <Alert color="red" icon={<IconAlertCircle size={16} />} role="alert">
              The case could not be removed: {removeCaseError}
            </Alert>
          ) : null}

          {importBlocked ? (
            <Alert color="orange" icon={<IconFolderOpen size={16} />} role="status">
              Case removal is paused because {activeServiceCase?.name || 'another case'} is active.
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
              disabled={!caseToRemove || removingCase || importBlocked}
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
