import {
  Badge,
  Box,
  Button,
  Container,
  Group,
  Paper,
  ScrollArea,
  Stack,
  Tabs,
  Text,
  Title,
} from '@mantine/core';
import {
  IconAlertTriangle,
  IconFileImport,
  IconFolderOff,
  IconFolderOpen,
  IconNetwork,
  IconRefresh,
  IconRobot,
} from '@tabler/icons-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import * as api from '../api/client';
import type {
  CaseSummary,
  ImportJob,
  MCPInfo,
  NetworkIngestResponse,
} from '../api/types';
import { useImportJob } from '../hooks/useImportJob';
import { useUnloadGuard } from '../hooks/useUnloadGuard';
import { useImportSelection } from '../hooks/useImportSelection';
import { useLauncherState } from '../hooks/useLauncherState';
import { formatCount } from '../utils/format';
import { mcpStatus } from '../utils/mcpStatus';
import { OPERATING_MODES, modeAccent, modeFacts } from '../utils/operatingMode';
import { useOperatingMode } from '../utils/operatingModeContext';
import {
  ACTIVE_IMPORT_STATUSES,
  isActiveCaseConflict,
  readableError,
} from '../utils/setupImport';
import { APP_VERSION } from '../version';
import thorLensLogo from '../assets/thor-lens-logo.png';
import thorLensLogoRetina from '../assets/thor-lens-logo@2x.png';
import { ImportForm } from './ImportForm';
import { ImportFailedView, ImportLostView, ImportProgressView, ImportStatusAnnouncer } from './ImportProgressViews';
import { ImportSummary } from './ImportSummary';
import { NetworkIngestPanel } from './NetworkIngestPanel';
import { DeactivateServiceCaseModal, type ServiceCaseCloseTarget } from './DeactivateServiceCaseModal';
import { RemoveCaseModal } from './RemoveCaseModal';
import { ConnectAIPanel } from './ConnectAIPanel';
import { CaseList, type CaseRemovalNotice } from './CaseList';
import { ModeBadge } from './ModeBadge';
import { SignOutButton } from './SignOutButton';
import { RoleAlert } from './RoleAlert';
import { Disclosure } from './Disclosure';
import { StartConnections } from './StartConnections';

export type SetupTab = 'import' | 'cases' | 'receiver' | 'mcp';

interface SetupPageProps {
  initialImport?: ImportJob;
  initialIngestion?: NetworkIngestResponse;
  initialMCP?: MCPInfo;
  initialActiveCase?: CaseSummary;
  initialTab?: SetupTab;
  // Shown above the case list, for example why a case switch did not open
  // the other case.
  initialCaseNotice?: CaseRemovalNotice;
  onReady: (caseName: string, initialView?: 'timeline' | 'operations') => void;
}

export function SetupPage({
  initialImport,
  initialIngestion,
  initialMCP,
  initialActiveCase,
  initialTab = 'import',
  initialCaseNotice,
  onReady,
}: SetupPageProps) {
  const pageRef = useRef<HTMLDivElement>(null);
  const mode = useOperatingMode();
  const modeInfo = OPERATING_MODES[mode];
  const [activeTab, setActiveTab] = useState<SetupTab>(initialTab);
  const [cases, setCases] = useState<CaseSummary[]>([]);
  const [casesLoading, setCasesLoading] = useState(true);
  const [casesError, setCasesError] = useState<string | null>(null);
  const [activatingCase, setActivatingCase] = useState<string | null>(null);
  const [caseToRemove, setCaseToRemove] = useState<CaseSummary | null>(null);
  const [removingCase, setRemovingCase] = useState(false);
  const [removeCaseError, setRemoveCaseError] = useState<string | null>(null);
  const [caseRemovalNotice, setCaseRemovalNotice] = useState<CaseRemovalNotice | null>(initialCaseNotice ?? null);
  const [closeActiveCaseConfirmationOpen, setCloseActiveCaseConfirmationOpen] = useState(false);
  const [closeActiveCaseTarget, setCloseActiveCaseTarget] = useState<ServiceCaseCloseTarget | null>(null);
  const [closingActiveCase, setClosingActiveCase] = useState(false);
  const [closeActiveCaseError, setCloseActiveCaseError] = useState<string | null>(null);
  const [refreshingCloseImpact, setRefreshingCloseImpact] = useState(false);
  const [closeImpactRefreshError, setCloseImpactRefreshError] = useState<string | null>(null);
  const caseRemovalNoticeRef = useRef<HTMLDivElement>(null);
  const casesRequestRef = useRef(0);
  const {
    state: importState,
    job,
    formErrors,
    submit: submitImport,
    uploadCancellable,
    cancelUpload,
    importCancellable,
    cancellingImport,
    cancelImportError,
    cancelImport,
    rejectSubmission,
    clearFormError,
    reset: resetImport,
  } = useImportJob(initialImport);
  const uploading = importState.phase === 'uploading';
  useUnloadGuard(uploading);
  const checkingImportAvailability = importState.phase === 'checking';
  const uploadProgress = importState.phase === 'uploading' ? importState.progress : { loaded: 0, total: 0 };
  const pollError = importState.phase === 'processing' ? importState.pollError : null;
  const {
    activeServiceCase,
    ingestionInfo,
    mcpInfo,
    launcherStateError,
    setLauncherStateError,
    applyAppState,
    refreshLauncherState,
    reportReady,
  } = useLauncherState({
    initialActiveCase,
    initialIngestion,
    initialMCP,
    importStatus: job?.status,
    onReady,
  });
  const importBlocked = activeServiceCase !== null;
  const selection = useImportSelection({ blocked: importBlocked, clearFormError });
  const { files, caseName } = selection;
  const currentJobStatus = job?.status;
  const contentMode = uploading ? 'uploading' : currentJobStatus || 'setup';
  const receiverBoundCaseName = (
    ingestionInfo?.session?.case_name
    ?? ingestionInfo?.case_name
    ?? ''
  ).trim().toLowerCase();

  useEffect(() => {
    pageRef.current?.scrollTo({ top: 0 });
  }, [contentMode]);

  // Receiver data reloads the list about every poll, so loads overlap: only
  // the newest one updates the list, whichever answers last.
  const loadCases = useCallback(async (signal?: AbortSignal) => {
    const request = casesRequestRef.current + 1;
    casesRequestRef.current = request;
    setCasesLoading(true);
    setCasesError(null);
    try {
      const availableCases = await api.getCases(signal);
      if (request === casesRequestRef.current) setCases(availableCases);
    } catch (error: unknown) {
      if (error instanceof DOMException && error.name === 'AbortError') return;
      if (request === casesRequestRef.current) setCasesError(readableError(error));
    } finally {
      if (!signal?.aborted && request === casesRequestRef.current) setCasesLoading(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void loadCases(controller.signal);
    return () => controller.abort();
  }, [loadCases]);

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
        throw new Error(`Case “${activeCaseName || 'another case'}” is already open. Return to its analysis or close it before opening another case.`);
      }
      const appState = await api.activateCase(existingCaseName);
      if (appState.mode !== 'ready') {
        throw new Error('The server did not open the selected case.');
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
          throw new Error(`Case “${activeCaseName || 'another case'}” is now open. Return to its analysis or close it before opening another case.`);
        }
        throw new Error('Another case was open when this request started. Review the service state and try again.');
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

  const cancelCloseActiveCase = () => {
    setCloseActiveCaseConfirmationOpen(false);
    setCloseActiveCaseTarget(null);
  };

  const closeActiveCase = async () => {
    if (!closeActiveCaseTarget || closingActiveCase) return;
    setClosingActiveCase(true);
    setCloseActiveCaseError(null);
    try {
      const caseActivationID = closeActiveCaseTarget.activationID;
      if (!caseActivationID) {
        throw new Error('THOR Lens could not confirm which case is open. Refresh the service state and confirm again.');
      }
      const appState = await api.closeCase(caseActivationID);
      if (appState.mode !== 'setup') {
        throw new Error('THOR Lens did not close the case.');
      }
      applyAppState(appState);
      setCloseActiveCaseConfirmationOpen(false);
      setCloseActiveCaseTarget(null);
      clearFormError('submitError');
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
        message: 'The case list was out of date. Nothing was deleted. Review the updated case and confirm again.',
      });
      void loadCases();
      return;
    }

    setRemovingCase(true);
    setRemoveCaseError(null);
    try {
      const removed = await api.removeCase(caseNameToRemove, caseToRemove.removal_token);
      setCases((availableCases) => (
        availableCases.filter((existingCase) => existingCase.name !== caseNameToRemove)
      ));
      setCaseToRemove(null);
      setCaseRemovalNotice({
        kind: 'success',
        message: removed.removed_receive_session
          ? `Case “${caseNameToRemove}” and the raw records received for it were permanently deleted.`
          : `Case “${caseNameToRemove}” was permanently deleted.`,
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
          message: `Case “${caseNameToRemove}” changed during deletion and could not be restored to the case list. Its original files may remain hidden in the cases folder and require manual cleanup. Review the refreshed list before taking further action.`,
        });
        void loadCases();
      } else if (requiresFreshConfirmation) {
        setCaseToRemove(null);
        setRemoveCaseError(null);
        setCaseRemovalNotice({
          kind: 'warning',
          message: `Case “${caseNameToRemove}” changed after the list was loaded. Nothing was deleted. Review the updated case and confirm again.`,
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
          message: `Case “${caseNameToRemove}” is no longer listed, but some of its files could not be deleted. Manual cleanup of the cases folder may be required.`,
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
    resetImport();
    void loadCases();
  };

  const activeJob = job && ACTIVE_IMPORT_STATUSES.has(job.status) ? job : null;
  // A reload keeps the listed cases on screen, with their focus and open
  // details; only an empty list waits behind the spinner.
  const casesPending = casesLoading && cases.length === 0;

  let pageContent: React.ReactNode;
  let casesContent: React.ReactNode = null;

  if (importState.phase === 'completed') {
    const { job: completedJob, diagnostics: preview } = importState;
    pageContent = (
      <ImportSummary
        job={completedJob}
        diagnostics={preview.status === 'loaded' ? preview.diagnostics : null}
        diagnosticsError={preview.status === 'failed' ? preview.error : null}
        diagnosticsLoading={preview.status === 'loading'}
        onOpenTimeline={() => reportReady(completedJob.case_name)}
      />
    );
  } else if (importState.phase === 'failed') {
    pageContent = <ImportFailedView job={importState.job} onBack={resetFailedImport} />;
  } else if (importState.phase === 'lost') {
    pageContent = <ImportLostView job={importState.job} onBack={resetFailedImport} />;
  } else if (uploading || activeJob) {
    pageContent = (
      <ImportProgressView
        uploading={uploading}
        uploadProgress={uploadProgress}
        activeJob={activeJob}
        files={files}
        caseName={caseName}
        uploadCancellable={uploadCancellable}
        onCancelUpload={cancelUpload}
        importCancellable={importCancellable}
        cancellingImport={cancellingImport}
        cancelImportError={cancelImportError}
        onCancelImport={() => void cancelImport()}
        pollError={pollError}
      />
    );
  } else {
    pageContent = (
      <ImportForm
        selection={selection}
        activeServiceCase={activeServiceCase}
        formErrors={formErrors}
        checkingImportAvailability={checkingImportAvailability}
        rejectSubmission={rejectSubmission}
        onSubmit={(request) => submitImport(request, { refreshLauncherState, setLauncherStateError })}
      />
    );
    casesContent = (
      <CaseList
        cases={cases}
        casesLoading={casesPending}
        casesError={casesError}
        caseRemovalNotice={caseRemovalNotice}
        caseRemovalNoticeRef={caseRemovalNoticeRef}
        onRetry={() => void loadCases()}
        receiverBoundCaseName={receiverBoundCaseName}
        activatingCase={activatingCase}
        removingCase={removingCase}
        importBlocked={importBlocked}
        onOpenCase={activateExistingCase}
        onRemoveCase={requestCaseRemoval}
      />
    );
  }

  const receiverSnapshot = ingestionInfo?.session;
  const receiverLifecycle = receiverSnapshot?.lifecycle;
  const receiverConnections = receiverSnapshot?.active_connections ?? 0;
  const receiverTabStatus = !ingestionInfo
    ? { label: 'Checking', color: 'gray' }
    : !ingestionInfo.enabled
      ? { label: 'Off', color: 'gray' }
      : receiverLifecycle === 'published'
        ? { label: 'Sealed', color: 'green' }
        : receiverLifecycle === 'finalizing'
          ? { label: 'Sealing', color: 'blue' }
          : receiverLifecycle === 'receive_failed'
            ? { label: 'Receiving stopped', color: 'red' }
            : receiverConnections > 0
              ? { label: `${receiverConnections} receiving`, color: 'blue' }
              : ingestionInfo.accepting === false
                ? { label: 'Not accepting', color: 'orange' }
                : { label: 'Ready', color: 'green' };
  const closeTargetStillCurrent = Boolean(
    closeActiveCaseTarget
      && activeServiceCase?.name === closeActiveCaseTarget.name
      && mcpInfo?.case_activation_id === closeActiveCaseTarget.activationID,
  );
  const mcpTabStatus = mcpStatus(mcpInfo, activeServiceCase?.name);
  // Opens a tab from a connection card above the tabs and brings it into view.
  const showTab = (tab: SetupTab) => {
    setActiveTab(tab);
    window.requestAnimationFrame(() => {
      document.getElementById('setup-tasks')?.scrollIntoView({ behavior: 'smooth', block: 'start' });
    });
  };
  // A service leads with what it is for, the receiver and AI access; a
  // workstation with the importer.
  // A workstation works on imported files and has no receiver to show. Only
  // an earlier version of the service reports a receiver on a workstation.
  const tabOrder: SetupTab[] = mode === 'service'
    ? ['receiver', 'mcp', 'cases', 'import']
    : ingestionInfo?.enabled
      ? ['import', 'cases', 'receiver', 'mcp']
      : ['import', 'cases', 'mcp'];
  const shownTab = tabOrder.includes(activeTab) ? activeTab : tabOrder[0];
  const tabs: Record<SetupTab, React.ReactNode> = {
    import: (
      <Tabs.Tab key="import" value="import" leftSection={<IconFileImport size={16} />}>
        <Group gap={7} wrap="nowrap">
          <Text component="span" inherit>Import logs</Text>
          {files.length > 0 ? (
            <Badge size="xs" variant="light" color="forensicBlue">{files.length}</Badge>
          ) : null}
        </Group>
      </Tabs.Tab>
    ),
    cases: (
      <Tabs.Tab
        key="cases"
        value="cases"
        leftSection={<IconFolderOpen size={16} />}
        disabled={contentMode !== 'setup'}
      >
        <Group gap={7} wrap="nowrap">
          <Text component="span" inherit>Open case</Text>
          <Badge size="xs" variant="light" color="forensicPurple">
            {casesPending ? '…' : formatCount(cases.length)}
          </Badge>
        </Group>
      </Tabs.Tab>
    ),
    receiver: (
      <Tabs.Tab key="receiver" value="receiver" leftSection={<IconNetwork size={16} />}>
        <Group gap={7} wrap="nowrap">
          <Text component="span" inherit>Network receiver</Text>
          <Badge size="xs" variant="light" color={receiverTabStatus.color}>
            {receiverTabStatus.label}
          </Badge>
        </Group>
      </Tabs.Tab>
    ),
    mcp: (
      <Tabs.Tab key="mcp" value="mcp" leftSection={<IconRobot size={16} />}>
        <Group gap={7} wrap="nowrap">
          <Text component="span" inherit>Connect AI</Text>
          <Badge size="xs" variant="light" color={mcpTabStatus.color}>
            {mcpTabStatus.label}
          </Badge>
        </Group>
      </Tabs.Tab>
    ),
  };

  return (
    <Box ref={pageRef} className="setup-page">
      {/* The edge carries the mode's color, as the header of a case does. */}
      <Box
        className="setup-header"
        component="header"
        style={{ boxShadow: `inset 0 2px 0 ${modeAccent(mode)}` }}
      >
        <Container size="xl" h="100%">
          {/* The page names itself below; the header carries only the brand. */}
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
              <Badge variant="outline" size="xs" color="gray">v{APP_VERSION}</Badge>
            </Group>
            <Group gap="xs" wrap="nowrap">
              <ModeBadge mode={mode} size="md" />
              <SignOutButton />
            </Group>
          </Group>
        </Container>
      </Box>

      <Container component="main" size="xl" py={{ base: 'xl', sm: 48 }}>
        <Stack gap="xl">
          {/* What the page is for, in one line each: the mode is on the row
              below, the places to connect on the cards under it. */}
          <Box>
            <Title order={1}>
              {activeServiceCase
                ? 'Monitor this THOR Lens service'
                : mode === 'service'
                  ? 'Collect THOR scans and serve them to AI clients'
                  : 'Start or continue an investigation'}
            </Title>
            <Text c="dimmed" size="md" mt="xs">
              {activeServiceCase
                ? 'Monitor receiver operations and AI access without closing the case.'
                : mode === 'service'
                  ? 'Point THOR at the receiver and connect an AI client. Logs can also be imported from files.'
                  : 'Import THOR logs or reopen a saved case. Connect an AI assistant after opening a case.'}
            </Text>
          </Box>
          {/* The mode and what it means here, on one row; what a mode is opens
              on request. */}
          <Paper
            component="section"
            aria-label={`${modeInfo.label} mode`}
            px="md"
            py="xs"
            withBorder
            bg="dark.8"
            style={{ borderLeft: `3px solid ${modeAccent(mode)}` }}
          >
            <Disclosure
              label="About this mode"
              actions={(
                <Group gap="lg" wrap="wrap" align="center" style={{ rowGap: 4 }}>
                  <ModeBadge mode={mode} />
                  {modeFacts(mode, mcpInfo, ingestionInfo).map((fact) => (
                    <Text key={fact.label} size="xs">
                      <Text component="span" inherit c="dimmed">{fact.label}: </Text>
                      <Text component="span" inherit fw={600}>{fact.value}</Text>
                    </Text>
                  ))}
                </Group>
              )}
            >
              <Text size="xs" c="dimmed" maw={760}>
                <Text component="span" inherit fw={700} c="var(--mantine-color-text)">
                  {mode === 'service'
                    ? 'This THOR Lens runs as a service.'
                    : 'This THOR Lens runs on a workstation.'}
                </Text>{' '}
                {mode === 'service'
                  ? 'It was started for other systems, which send it THOR scans or reach its web interface and MCP, as the container image starts it. A workstation is the same program started with thorlens serve alone.'
                  : 'It was started for the analyst on this system, to work on imported THOR logs. To receive scans over the network or to serve other systems, start THOR Lens as a service: the container image, or thorlens serve with --ingest-listen or --bind-address.'}
              </Text>
            </Disclosure>
          </Paper>
          {contentMode === 'setup' && activeServiceCase ? (
            <RoleAlert
              color="forensicBlue"
              variant="light"
              icon={<IconFolderOpen size={18} />}
              title="Current case"
              role="status"
            >
              <Stack gap="sm">
                <Text size="sm">
                  Case <Text component="span" inherit fw={700}>{activeServiceCase.name}</Text>{' '}
                  is open, and MCP and the AI workers keep working on it while you are here.
                  Importing and opening another case wait until it is closed.
                </Text>
                {files.length > 0 ? (
                  <Text size="xs" c="dimmed">
                    Your {files.length} selected {files.length === 1 ? 'file is' : 'files are'} still here.
                    Closing the case will not start the import automatically.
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
                    Close case…
                  </Button>
                </Group>
              </Stack>
            </RoleAlert>
          ) : null}
          {contentMode === 'setup' && launcherStateError ? (
            <RoleAlert color="gray" icon={<IconAlertTriangle size={16} />} role="status">
              <Group justify="space-between" align="center" gap="sm" wrap="wrap">
                <Text size="sm">
                  THOR Lens could not refresh which case is open. Controls reflect the last known state.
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
            </RoleAlert>
          ) : null}
          {mode === 'service' && contentMode === 'setup' ? (
            <StartConnections
              ingestion={ingestionInfo}
              mcpInfo={mcpInfo}
              activeCaseName={activeServiceCase?.name}
              onShowReceiver={() => showTab('receiver')}
              onShowConnectAI={() => showTab('mcp')}
            />
          ) : null}
          <Tabs
            id="setup-tasks"
            className="setup-task-tabs"
            value={shownTab}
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
                {tabOrder.map((tab) => tabs[tab])}
              </Tabs.List>
            </ScrollArea>

            <Tabs.Panel value="import" pt="lg">
              {pageContent}
              <ImportStatusAnnouncer state={importState} />
            </Tabs.Panel>
            <Tabs.Panel value="cases" pt="lg">
              {casesContent}
            </Tabs.Panel>
            {tabOrder.includes('receiver') ? (
              <Tabs.Panel value="receiver" pt="lg">
                <NetworkIngestPanel
                  active={shownTab === 'receiver'}
                  initialState={ingestionInfo}
                  activeServiceCaseName={activeServiceCase?.name}
                  mcpInfo={mcpInfo}
                  onCasesChanged={refreshCasesAfterIngest}
                  onOpenCase={activateCaseByName}
                />
              </Tabs.Panel>
            ) : null}
            <Tabs.Panel value="mcp" pt="lg">
              <ConnectAIPanel info={mcpInfo} activeCaseName={activeServiceCase?.name} />
            </Tabs.Panel>
          </Tabs>
        </Stack>
      </Container>

      <DeactivateServiceCaseModal
        opened={closeActiveCaseConfirmationOpen}
        closeActiveCaseTarget={closeActiveCaseTarget}
        closeTargetStillCurrent={closeTargetStillCurrent}
        mcpInfo={mcpInfo}
        closingActiveCase={closingActiveCase}
        closeActiveCaseError={closeActiveCaseError}
        refreshingCloseImpact={refreshingCloseImpact}
        closeImpactRefreshError={closeImpactRefreshError}
        onCancel={cancelCloseActiveCase}
        onConfirm={() => void closeActiveCase()}
      />

      <RemoveCaseModal
        caseToRemove={caseToRemove}
        removingCase={removingCase}
        removeCaseError={removeCaseError}
        importBlocked={importBlocked}
        activeServiceCase={activeServiceCase}
        returnFocus={!caseRemovalNotice}
        onClose={closeRemoveCaseModal}
        onConfirm={() => void confirmCaseRemoval()}
      />
    </Box>
  );
}
