import { useCallback, useEffect, useRef, useState } from 'react';
import * as api from '../api/client';
import type {
  CaseSummary,
  ImportStatus,
  MCPInfo,
  NetworkIngestResponse,
  ServerAppState,
} from '../api/types';
import { readableError } from '../utils/setupImport';

const SETUP_APP_STATE_POLL_INTERVAL_MS = 5_000;

interface LauncherStateOptions {
  initialActiveCase?: CaseSummary;
  initialIngestion?: NetworkIngestResponse;
  initialMCP?: MCPInfo;
  // The status of the import the setup page shows, if any.
  importStatus?: ImportStatus;
  onReady: (caseName: string, initialView?: 'timeline' | 'operations') => void;
}

/**
 * The service state behind the setup page: the active service case, the
 * receiver and the MCP status. It is read from /api/app-state every five
 * seconds, on focus and when the page becomes visible. A case that becomes
 * active is reported through onReady once, unless the page shows an import.
 * The case that was open when the page was shown (initialActiveCase) is not
 * one that became active: a service shows its start page beside it, and the
 * page stays until the analyst opens the case.
 */
export function useLauncherState({
  initialActiveCase,
  initialIngestion,
  initialMCP,
  importStatus,
  onReady,
}: LauncherStateOptions) {
  const readyTransitionReportedRef = useRef(false);
  const shownBesideCaseRef = useRef(initialActiveCase?.name ?? null);
  const jobStatusRef = useRef(importStatus);
  const [activeServiceCase, setActiveServiceCase] = useState<CaseSummary | null>(
    initialActiveCase ?? null,
  );
  const [ingestionInfo, setIngestionInfo] = useState<NetworkIngestResponse | undefined>(initialIngestion);
  const [mcpInfo, setMCPInfo] = useState<MCPInfo | undefined>(initialMCP);
  const [launcherStateError, setLauncherStateError] = useState<string | null>(null);

  const reportReady = useCallback((
    activeCaseName: string,
    initialView: 'timeline' | 'operations' = 'timeline',
  ) => {
    if (readyTransitionReportedRef.current) return;
    readyTransitionReportedRef.current = true;
    onReady(activeCaseName, initialView);
  }, [onReady]);

  useEffect(() => {
    jobStatusRef.current = importStatus;
  }, [importStatus]);

  // Shows a service state the page received, without reading it again.
  const applyAppState = useCallback((appState: ServerAppState) => {
    const nextActiveCase = appState.mode === 'ready'
      ? appState.active_case ?? null
      : null;
    setActiveServiceCase(nextActiveCase);
    setIngestionInfo(appState.ingestion);
    setMCPInfo(appState.mcp);
  }, []);

  const refreshLauncherState = useCallback(async (signal?: AbortSignal) => {
    const appState = await api.getAppState(signal);
    api.bindCaseAPIToAppState(appState);
    applyAppState(appState);
    setLauncherStateError(null);
    return appState;
  }, [applyAppState]);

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
          if (activeCaseName === shownBesideCaseRef.current) return;
          reportReady(
            activeCaseName,
            appState.mcp?.binding_mode === 'receiver' ? 'operations' : 'timeline',
          );
        } else {
          readyTransitionReportedRef.current = false;
          // Once that case is closed, the next one to open is a new one.
          shownBesideCaseRef.current = null;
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

  return {
    activeServiceCase,
    ingestionInfo,
    mcpInfo,
    launcherStateError,
    setLauncherStateError,
    applyAppState,
    refreshLauncherState,
    reportReady,
  };
}
