import { useCallback, useEffect, useState, useSyncExternalStore } from 'react';
import { Alert, Box, Button, Center, Loader, Stack, Text } from '@mantine/core';
import { IconAlertCircle, IconRefresh } from '@tabler/icons-react';
import App, { type ViewMode } from './App';
import { SetupPage, type SetupTab } from './components/SetupPage';
import type { CaseRemovalNotice } from './components/CaseList';
import { activateCase, bindCaseAPIToAppState, closeCase, getAppState, onAccessRequired } from './api/client';
import type { ServerAppState } from './api/types';
import { createDetailsMemories, DetailsMemoryContext } from './hooks/useAnnotationDrafts';
import { useUnloadGuard } from './hooks/useUnloadGuard';
import { resolveOperatingMode } from './utils/operatingMode';
import { OperatingModeContext, TokenAccessContext } from './utils/operatingModeContext';
import { readableError } from './utils/setupImport';
import { parseUrlState, type UrlState } from './utils/urlState';

type BootstrapState =
  | { status: 'loading'; message?: string }
  | { status: 'error'; title: string; message: string }
  | { status: 'setup'; appState: ServerAppState }
  | {
      status: 'ready';
      caseKey: string;
      appState: ServerAppState;
      initialView: Extract<ViewMode, 'timeline' | 'operations'>;
      initialUrlState?: UrlState;
      notice?: string;
    };

// How RootApp shows a service state: the view a case opens on, the start
// page's tab, whether the page just loaded, and a notice that says why.
interface ShowOptions {
  view?: Extract<ViewMode, 'timeline' | 'operations'>;
  setupTab?: SetupTab;
  pageLoad?: boolean;
  notice?: string;
}

interface BootstrapError {
  title: string;
  message: string;
}

function bootstrapError(error: unknown): BootstrapError {
  const message = error instanceof Error
    ? error.message
    : 'THOR Lens could not determine the server state.';

  if (message.includes('404') && message.includes('API endpoint not found')) {
    return {
      title: 'THOR Lens needs to be restarted',
      message: 'An older THOR Lens server is still running. Stop that process, start the newly built THOR Lens binary again, and then try again.',
    };
  }

  return { title: 'THOR Lens is not available', message };
}

export default function RootApp() {
  const [bootstrap, setBootstrap] = useState<BootstrapState>({ status: 'loading' });
  const [reloadVersion, setReloadVersion] = useState(0);
  const [setupInitialTab, setSetupInitialTab] = useState<SetupTab>('import');
  const [setupCaseNotice, setSetupCaseNotice] = useState<CaseRemovalNotice | undefined>();
  // Unsent comment and tag text, and the details' tabs, of each case this tab
  // opened (useAnnotationDrafts.ts). A reload with unsent text asks first.
  const [detailsMemories] = useState(createDetailsMemories);
  useUnloadGuard(useSyncExternalStore(detailsMemories.subscribe, detailsMemories.pending));

  // The addresses of cases that are not open, by case name: a link the page
  // loaded with, or the address of a case another tab closed. Each opens when
  // its case is opened in this tab. A link never opens a case by itself,
  // since that closes the open case for every tab, MCP and the AI workers.
  const [pendingAddresses] = useState(() => new Map<string, UrlState>());

  // The address's view, shown event, lane and filters open with the case it
  // names, or with any case when it names none.
  const showAppState = useCallback((
    appState: ServerAppState,
    { view: requestedView = 'timeline', setupTab: requestedSetupTab, pageLoad = false, notice }: ShowOptions = {},
  ) => {
    bindCaseAPIToAppState(appState);
    setSetupCaseNotice(undefined);
    const activeCaseName = appState.active_case?.name;
    const address = (activeCaseName && pendingAddresses.get(activeCaseName))
      || parseUrlState(window.location.search);
    if (activeCaseName) pendingAddresses.delete(activeCaseName);
    if (pageLoad && address.caseName && address.caseName !== activeCaseName) {
      pendingAddresses.set(address.caseName, address);
    }
    if (appState.mode === 'ready' && activeCaseName) {
      const addressFits = !address.caseName || address.caseName === activeCaseName;
      // A service greets with its start page, like a workstation, and names
      // the open case there. An address that names a case, a view or a
      // filter is a reload or a link, and opens what it names.
      if (
        pageLoad && !notice && window.location.search === ''
        && resolveOperatingMode(appState.operating_mode, appState.mcp) === 'service'
      ) {
        setSetupInitialTab(
          requestedSetupTab
          ?? (appState.mcp?.binding_mode === 'receiver' ? 'receiver' : 'cases'),
        );
        setBootstrap({ status: 'setup', appState });
        return;
      }
      setBootstrap({
        status: 'ready',
        caseKey: activeCaseName,
        appState,
        initialView: appState.mcp?.binding_mode === 'receiver' ? 'operations' : requestedView,
        initialUrlState: addressFits ? address : undefined,
        notice: notice ?? (pageLoad && !addressFits
          ? `This link is for case “${address.caseName}”, but case “${activeCaseName}” is open. The link's `
            + `view, filters and event are shown once case “${address.caseName}” is opened in this tab: `
            + `Switch case… in the case menu, which closes case “${activeCaseName}” for every tab.`
          : undefined),
      });
      return;
    }

    if (notice || (pageLoad && address.caseName)) {
      setSetupInitialTab('cases');
      setSetupCaseNotice({
        kind: 'warning',
        message: notice
          ?? `This link is for case “${address.caseName}”, which is not open. Open it here to see the linked view.`,
      });
      setBootstrap({ status: 'setup', appState });
      return;
    }
    setSetupInitialTab(
      requestedSetupTab
      ?? (appState.mcp?.binding_mode === 'receiver' ? 'receiver' : 'cases'),
    );
    setBootstrap({ status: 'setup', appState });
  }, [pendingAddresses]);

  // The close dialog said that unsent text is discarded.
  const handleCloseCase = useCallback(async (
    caseActivationID: string,
    closingCaseName: string,
    targetTab: SetupTab = 'cases',
  ) => {
    const appState = await closeCase(caseActivationID);
    if (appState.mode !== 'setup') {
      throw new Error('THOR Lens did not return to the start page.');
    }
    detailsMemories.discard(closingCaseName);
    // A reload of the start page does not offer the closed case's link.
    window.history.replaceState(null, '', window.location.pathname);
    setSetupCaseNotice(undefined);
    setSetupInitialTab(targetTab);
    setBootstrap({ status: 'setup', appState });
  }, [detailsMemories]);

  // Switch case: close the current case with its activation ID, then open the
  // other one through the setup page's route. A close that fails leaves the
  // case open and rejects, so the dialog shows why. Once the case is closed,
  // a failed open lands on the case list with the reason, as a failed open on
  // the setup page does.
  const handleSwitchCase = useCallback(async (
    caseActivationID: string,
    closingCaseName: string,
    targetCaseName: string,
  ) => {
    const closedState = await closeCase(caseActivationID);
    if (closedState.mode !== 'setup') {
      throw new Error('THOR Lens did not close the case.');
    }
    // The switch dialog said that unsent text is discarded.
    detailsMemories.discard(closingCaseName);
    setBootstrap({ status: 'loading', message: `Opening case “${targetCaseName}”…` });
    try {
      const openedState = await activateCase(targetCaseName);
      if (openedState.mode !== 'ready') {
        throw new Error('The server did not open the selected case.');
      }
      showAppState(openedState);
    } catch (error: unknown) {
      let appState = closedState;
      try {
        appState = await getAppState();
      } catch {
        // The close's answer is the last known state.
      }
      // Another tab may have opened it meanwhile.
      if (appState.mode === 'ready' && appState.active_case?.name === targetCaseName) {
        showAppState(appState);
        return;
      }
      bindCaseAPIToAppState(appState);
      setSetupCaseNotice({
        kind: 'warning',
        message: `Case “${closingCaseName}” was closed, but case “${targetCaseName}” could not be opened: ${readableError(error)}`,
      });
      setSetupInitialTab('cases');
      setBootstrap({ status: 'setup', appState });
    }
  }, [detailsMemories, showAppState]);

  // Another tab or client closed this tab's case, or opened another one. The
  // tab says so where it lands. The closed case's unsent text stays in this
  // tab, since nothing asked before it went, and so does its address: opening
  // the case here again shows what the tab showed.
  const handleServiceCaseChanged = useCallback((appState: ServerAppState, closedCaseName: string) => {
    const openCaseName = appState.mode === 'ready' ? appState.active_case?.name : undefined;
    const address = parseUrlState(window.location.search);
    if (address.caseName === closedCaseName) pendingAddresses.set(closedCaseName, address);
    const unsentEvents = detailsMemories.of(closedCaseName).drafts.count();
    const kept = unsentEvents > 0
      ? ` Unsent comment or tag text on ${unsentEvents.toLocaleString()} ${unsentEvents === 1 ? 'event' : 'events'} `
        + `of case “${closedCaseName}” is kept in this tab until that case is opened here again.`
      : '';
    let notice = `Case “${closedCaseName}” was closed in another tab or window.${kept}`;
    if (openCaseName === closedCaseName) {
      notice = `Case “${closedCaseName}” was closed and opened again in another tab or window, so this tab loaded it again.`;
    } else if (openCaseName) {
      notice = `Case “${closedCaseName}” was closed in another tab or window, and case “${openCaseName}” is open now.${kept}`;
    }
    showAppState(appState, { notice });
  }, [detailsMemories, pendingAddresses, showAppState]);

  const handleOpenAnalysis = useCallback(async (
    caseName: string,
    initialView: Extract<ViewMode, 'timeline' | 'operations'> = 'timeline',
  ) => {
    try {
      const appState = await getAppState();
      if (appState.mode !== 'ready' || appState.active_case?.name !== caseName) {
        showAppState(appState, { view: initialView, setupTab: 'cases' });
        return;
      }
      showAppState(appState, { view: initialView });
    } catch (error: unknown) {
      setBootstrap({ status: 'error', ...bootstrapError(error) });
    }
  }, [showAppState]);

  useEffect(() => {
    const controller = new AbortController();
    setBootstrap({ status: 'loading' });

    void getAppState(controller.signal)
      .then((appState) => {
        // A service opens on its receiver, a workstation on the importer.
        const receiverFirst = appState.mcp?.binding_mode === 'receiver'
          || (resolveOperatingMode(appState.operating_mode, appState.mcp) === 'service' && appState.ingestion?.enabled === true);
        showAppState(appState, {
          setupTab: receiverFirst ? 'receiver' : 'import',
          pageLoad: true,
        });
      })
      .catch((error: unknown) => {
        if (error instanceof DOMException && error.name === 'AbortError') return;
        setBootstrap({ status: 'error', ...bootstrapError(error) });
      });

    return () => controller.abort();
  }, [reloadVersion, showAppState]);

  // The service asks for its access token again: show its sign-in page.
  useEffect(() => onAccessRequired(() => window.location.reload()), []);

  if (bootstrap.status === 'ready') {
    const caseName = bootstrap.appState.active_case?.name || bootstrap.caseKey;
    return (
      <OperatingModeContext.Provider value={resolveOperatingMode(bootstrap.appState.operating_mode, bootstrap.appState.mcp)}>
        <TokenAccessContext.Provider value={bootstrap.appState.mcp?.authentication === 'token'}>
          <DetailsMemoryContext.Provider value={detailsMemories.of(caseName)}>
            <App
              key={`${bootstrap.caseKey}:${bootstrap.appState.mcp?.case_activation_id || 'unbound'}`}
              activeCaseName={caseName}
              caseActivationID={bootstrap.appState.mcp?.case_activation_id || ''}
              initialView={bootstrap.initialView}
              initialUrlState={bootstrap.initialUrlState}
              notice={bootstrap.notice}
              onCloseCase={(caseActivationID) => handleCloseCase(caseActivationID, caseName, 'cases')}
              onSwitchCase={(caseActivationID, targetCaseName) => handleSwitchCase(
                caseActivationID,
                caseName,
                targetCaseName,
              )}
              onServiceCaseChanged={(appState) => handleServiceCaseChanged(appState, caseName)}
            />
          </DetailsMemoryContext.Provider>
        </TokenAccessContext.Provider>
      </OperatingModeContext.Provider>
    );
  }

  if (bootstrap.status === 'setup') {
    return (
      <OperatingModeContext.Provider value={resolveOperatingMode(bootstrap.appState.operating_mode, bootstrap.appState.mcp)}>
        <TokenAccessContext.Provider value={bootstrap.appState.mcp?.authentication === 'token'}>
          <SetupPage
            initialImport={bootstrap.appState.active_import}
            initialIngestion={bootstrap.appState.ingestion}
            initialMCP={bootstrap.appState.mcp}
            initialActiveCase={bootstrap.appState.active_case}
            initialTab={setupInitialTab}
            initialCaseNotice={setupCaseNotice}
            casesElsewhere={bootstrap.appState.cases_elsewhere}
            onReady={handleOpenAnalysis}
          />
        </TokenAccessContext.Provider>
      </OperatingModeContext.Provider>
    );
  }

  return (
    <Box>
      <Center mih="100vh" p="xl">
        {bootstrap.status === 'loading' ? (
          <Stack align="center" gap="sm" role="status" aria-live="polite">
            <Loader color="forensicBlue" />
            <Text c="dimmed">{bootstrap.message ?? 'Connecting to THOR Lens…'}</Text>
          </Stack>
        ) : (
          <Alert
            maw={560}
            color="red"
            title={bootstrap.title}
            icon={<IconAlertCircle size={18} />}
            role="alert"
          >
            <Stack gap="md">
              <Text size="sm">{bootstrap.message}</Text>
              <Button
                variant="light"
                color="red"
                leftSection={<IconRefresh size={15} />}
                onClick={() => setReloadVersion((version) => version + 1)}
              >
                Try again
              </Button>
            </Stack>
          </Alert>
        )}
      </Center>
    </Box>
  );
}
