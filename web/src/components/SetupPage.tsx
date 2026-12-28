import {
  Box,
  Button,
  Group,
  Stack,
  Tabs,
  Text,
  VisuallyHidden,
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
  CasesElsewhere,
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
import { OPERATING_MODES, modeFacts } from '../utils/operatingMode';
import { receiverAccess, receiverPresentation } from '../utils/ingestView';
import { mcpConnection } from '../utils/mcpEndpoint';
import { useOperatingMode } from '../utils/operatingModeContext';
import {
  ACTIVE_IMPORT_STATUSES,
  isActiveCaseConflict,
  readableError,
} from '../utils/setupImport';
import { ImportForm } from './ImportForm';
import { ImportFailedView, ImportLostView, ImportProgressView, ImportStatusAnnouncer } from './ImportProgressViews';
import { ImportSummary } from './ImportSummary';
import { NetworkIngestPanel } from './NetworkIngestPanel';
import { DeactivateServiceCaseModal, type ServiceCaseCloseTarget } from './DeactivateServiceCaseModal';
import { RemoveCaseModal } from './RemoveCaseModal';
import { ConnectAIPanel } from './ConnectAIPanel';
import { CaseList, type CaseRemovalNotice } from './CaseList';
import { CasesElsewhereNotice } from './CasesElsewhereNotice';
import { ModeBadge } from './ModeBadge';
import { SignOutButton } from './SignOutButton';
import { RoleAlert } from './RoleAlert';
import { Disclosure } from './Disclosure';
import { StateDot, StatusBar, ToolbarBrand, type StatusBarItem } from './WindowFrame';
import { useGuidedTour } from '../tour/GuidedTour';
import { tourAnchor } from '../tour/tours';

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
  casesElsewhere?: CasesElsewhere[];
  onReady: (caseName: string, initialView?: 'timeline' | 'operations') => void;
}

export function SetupPage({
  initialImport,
  initialIngestion,
  initialMCP,
  initialActiveCase,
  initialTab = 'import',
  initialCaseNotice,
  casesElsewhere,
  onReady,
}: SetupPageProps) {
  const pageRef = useRef<HTMLElement>(null);
  const tour = useGuidedTour('start');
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
  // The tasks of the page are the rows of the sidebar. A row names its task
  // and, where the task has a state, shows the state's colour behind the
  // name; the status bar spells the state out.
  const task = (
    value: SetupTab,
    icon: React.ReactNode,
    label: string,
    trail: React.ReactNode,
    disabled = false,
  ) => (
    <Tabs.Tab
      key={value}
      value={value}
      disabled={disabled}
      {...(value === 'receiver' ? tourAnchor('start-receiver') : undefined)}
      leftSection={<span className="lens-source-icon">{icon}</span>}
    >
      <span className="lens-source-label">
        <span>{label}</span>
        {trail ? <span className="lens-source-trail">{trail}</span> : null}
      </span>
    </Tabs.Tab>
  );
  const tabs: Record<SetupTab, React.ReactNode> = {
    import: task('import', <IconFileImport size={15} />, 'Import logs', files.length > 0 ? files.length : null),
    cases: task(
      'cases',
      <IconFolderOpen size={15} />,
      'Open case',
      casesPending ? '…' : formatCount(cases.length),
      contentMode !== 'setup',
    ),
    receiver: task(
      'receiver',
      <IconNetwork size={15} />,
      'Network receiver',
      <><VisuallyHidden>{receiverTabStatus.label}</VisuallyHidden><StateDot color={receiverTabStatus.color} /></>,
    ),
    mcp: task(
      'mcp',
      <IconRobot size={15} />,
      'Connect AI',
      <><VisuallyHidden>{mcpTabStatus.label}</VisuallyHidden><StateDot color={mcpTabStatus.color} /></>,
    ),
  };
  const pageTitle = activeServiceCase
    ? 'Monitor this THOR Lens service'
    : mode === 'service'
      ? 'Collect THOR scans and serve them to AI clients'
      : 'Start or continue an investigation';

  // The status bar says where to connect and what is open, whichever task
  // is shown.
  const receiverAddress = ingestionInfo?.enabled && receiverLifecycle !== 'published'
    ? receiverAccess(ingestionInfo).address
    : undefined;
  const statusItems: StatusBarItem[] = [];
  if (ingestionInfo?.enabled) {
    const receiver = receiverPresentation(ingestionInfo, receiverSnapshot);
    statusItems.push({
      key: 'receiver',
      color: receiver.color,
      text: `Receiver: ${receiver.label}`,
      detail: receiverAddress,
    });
  }
  statusItems.push({
    key: 'mcp',
    color: mcpTabStatus.color,
    text: `MCP: ${mcpTabStatus.label}`,
    detail: mcpInfo?.enabled !== false ? mcpConnection(mcpInfo).endpoint : undefined,
  });
  statusItems.push({
    key: 'case',
    text: activeServiceCase ? `Open case: ${activeServiceCase.name}` : 'No case open',
  });

  return (
    <Box className="lens-window">
      <header className="lens-toolbar">
        <ToolbarBrand />
        <Group gap="sm" wrap="nowrap">
          <ModeBadge mode={mode} />
          <SignOutButton size={26} />
        </Group>
      </header>

      <Tabs
        id="setup-tasks"
        className="lens-body"
        classNames={{ list: 'lens-source-list', tab: 'lens-source-item' }}
        styles={{ tab: { fontWeight: 'inherit' } }}
        orientation="vertical"
        unstyled
        value={shownTab}
        onChange={(value) => {
          if (value) setActiveTab(value as SetupTab);
        }}
        keepMounted
      >
        <nav className="lens-sidebar" aria-label="Tasks">
          <Tabs.List aria-label="Investigation workspace tasks" {...tourAnchor('start-tasks')}>
            {tabOrder.map((tab) => tabs[tab])}
          </Tabs.List>

          {/* The mode and what it means here; what a mode is opens on
              request. */}
          <section className="lens-sidebar-foot" aria-label={`${modeInfo.label} mode`} {...tourAnchor('start-mode')}>
            <div className="lens-sidebar-heading" style={{ padding: 0 }}>{modeInfo.label} mode</div>
            <dl className="lens-facts">
              {modeFacts(mode, mcpInfo, ingestionInfo).map((fact) => (
                <div key={fact.label}>
                  <dt>{fact.label}</dt>
                  <dd>{fact.value}</dd>
                </div>
              ))}
            </dl>
            <Disclosure label="About this mode">
              <Text size="xs" c="dimmed">
                <Text component="span" inherit fw={600} c="var(--mantine-color-text)">
                  {mode === 'service'
                    ? 'This THOR Lens runs as a service.'
                    : 'This THOR Lens runs on a workstation.'}
                </Text>{' '}
                {mode === 'service'
                  ? 'It was started for other systems, which send it THOR scans or reach its web interface and MCP, as the container image starts it. A workstation is the same program started with thorlens serve alone.'
                  : 'It was started for the analyst on this system, to work on imported THOR logs. To receive scans over the network or to serve other systems, start THOR Lens as a service: the container image, or thorlens serve with --ingest-listen or --bind-address.'}
              </Text>
            </Disclosure>
          </section>
        </nav>

        <main ref={pageRef} className="lens-content">
          <div className="lens-pane">
            {/* The window names its tasks in the sidebar; the page's heading
                is for a screen reader, as the heading of a case's view is. */}
            <VisuallyHidden component="h1">{pageTitle}</VisuallyHidden>
            <Stack gap="lg">
              {contentMode === 'setup' && !activeServiceCase && !casesPending && !casesError && cases.length === 0 && casesElsewhere?.length ? (
                <CasesElsewhereNotice folders={casesElsewhere} />
              ) : null}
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
                        leftSection={<IconFolderOpen size={15} />}
                        onClick={() => reportReady(
                          activeServiceCase.name,
                          mcpInfo?.binding_mode === 'receiver' ? 'operations' : 'timeline',
                        )}
                      >
                        Return to active analysis
                      </Button>
                      <Button
                        variant="default"
                        c="red.4"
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
                      variant="default"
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

              <Tabs.Panel value="import">
                {pageContent}
                <ImportStatusAnnouncer state={importState} />
              </Tabs.Panel>
              <Tabs.Panel value="cases">
                {casesContent}
              </Tabs.Panel>
              {tabOrder.includes('receiver') ? (
                <Tabs.Panel value="receiver">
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
              <Tabs.Panel value="mcp">
                <ConnectAIPanel info={mcpInfo} activeCaseName={activeServiceCase?.name} />
              </Tabs.Panel>
            </Stack>
          </div>
        </main>
      </Tabs>

      <StatusBar items={statusItems} onShowTour={tour.start} />
      {tour.element}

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
