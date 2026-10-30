import { useCallback, useEffect, useRef, useState } from 'react';
import * as api from '../api/client';
import type { NetworkIngestResponse } from '../api/types';
import { shareUnchangedScans } from '../utils/ingestScanSharing';
import { readableError, sessionAnnouncement } from '../utils/ingestView';

const ACTIVE_POLL_INTERVAL_MS = 2_000;
const IDLE_POLL_INTERVAL_MS = 5_000;
const DISABLED_POLL_INTERVAL_MS = 30_000;
const MAX_ERROR_POLL_INTERVAL_MS = 30_000;

function pollInterval(response: NetworkIngestResponse): number {
  if (!response.enabled) return DISABLED_POLL_INTERVAL_MS;
  const snapshot = response.session;
  if (!snapshot) return IDLE_POLL_INTERVAL_MS;
  return (snapshot.active_connections ?? 0) > 0 || snapshot.lifecycle === 'finalizing'
    ? ACTIVE_POLL_INTERVAL_MS
    : IDLE_POLL_INTERVAL_MS;
}

/**
 * The receiver state of GET /api/ingest for the Receiver panel. While active,
 * it polls every 2 s while a sender is connected or the case is being sealed,
 * every 5 s otherwise and every 30 s while receiving is off; after failures it
 * waits 5, 10, 20 and then 30 s. Each poll sends the ETag of the state it
 * shows, so an unchanged state answers 304 without a body. It pauses while
 * the page is hidden, and triggerRefresh polls at once. While inactive it
 * does not poll and follows initialState, which the launcher keeps current,
 * without showing it.
 * It tells onCasesChanged about new receiver data and a sealed case, announces
 * session changes, and moves the focus to terminalStatusRef when sealing ends.
 */
export function useNetworkIngest({
  active,
  initialState,
  onCasesChanged,
  announce,
}: {
  active: boolean;
  initialState?: NetworkIngestResponse;
  onCasesChanged: () => void;
  // Pass a stable function: a new one starts polling over.
  announce: (message: string) => void;
}) {
  const [ingestResponse, setIngestResponse] = useState<NetworkIngestResponse | null>(
    () => initialState ?? null,
  );
  const [lastUpdatedAt, setLastUpdatedAt] = useState<Date | null>(
    () => (initialState ? new Date() : null),
  );
  const [refreshError, setRefreshError] = useState<string | null>(null);
  const [refreshing, setRefreshing] = useState(false);
  const [refreshVersion, setRefreshVersion] = useState(0);
  const responseRef = useRef<NetworkIngestResponse | null>(initialState ?? null);
  // The ETag of the polled state that responseRef shows, if the server sent one.
  const etagRef = useRef<string | null>(null);
  const followedStateRef = useRef(initialState);
  const onCasesChangedRef = useRef(onCasesChanged);
  const previousSessionStateRef = useRef('');
  const previousDataRevisionRef = useRef<number | undefined>(
    initialState?.session?.data_revision,
  );
  const focusTerminalStatusRef = useRef(false);
  const terminalStatusRef = useRef<HTMLDivElement>(null);
  const currentTransportState = ingestResponse?.session?.lifecycle;

  useEffect(() => {
    onCasesChangedRef.current = onCasesChanged;
  }, [onCasesChanged]);

  const applyResponse = useCallback((
    fetchedResponse: NetworkIngestResponse,
    { display = true }: { display?: boolean } = {},
  ) => {
    const nextResponse = shareUnchangedScans(responseRef.current, fetchedResponse);
    const nextSnapshot = nextResponse.session;
    const nextState = nextSnapshot
      ? [
          nextSnapshot.lifecycle ?? 'unknown',
          nextSnapshot.completeness ?? 'unknown',
          nextSnapshot.coverage ?? 'unknown',
          nextSnapshot.health ?? 'unknown',
        ].join('|')
      : '';
    const previousState = previousSessionStateRef.current;

    if (display) {
      responseRef.current = nextResponse;
      setIngestResponse(nextResponse);
      setLastUpdatedAt(new Date());
      setRefreshError(null);
    }

    if (display && nextSnapshot && previousState && nextState !== previousState) {
      announce(sessionAnnouncement(nextSnapshot));
      const previousTransport = previousState.split('|')[0];
      const nextTransport = nextSnapshot.lifecycle;
      if (
        previousTransport !== nextTransport
        && (nextTransport === 'published' || nextTransport === 'finalization_failed')
      ) {
        focusTerminalStatusRef.current = true;
      }
    }
    if (nextSnapshot?.lifecycle === 'published') {
      if (!previousState || previousState.split('|')[0] !== 'published') {
        onCasesChangedRef.current();
      }
    }
    if (
      nextSnapshot
      && (nextSnapshot.materialized_records ?? 0) > 0
      && nextSnapshot.data_revision !== previousDataRevisionRef.current
    ) {
      onCasesChangedRef.current();
    }
    previousDataRevisionRef.current = nextSnapshot?.data_revision;
    previousSessionStateRef.current = nextState;
  }, [announce]);

  // A hidden panel does not poll. The launcher keeps refreshing initialState
  // from /api/app-state, which carries the same receiver state without the
  // scan and source lists: follow it only to keep the case list current. The
  // panel fetches again once it is shown.
  useEffect(() => {
    if (!initialState || initialState === followedStateRef.current) return;
    followedStateRef.current = initialState;
    if (!active) applyResponse(initialState, { display: false });
  }, [active, applyResponse, initialState]);

  useEffect(() => {
    if (
      focusTerminalStatusRef.current
      && (currentTransportState === 'published' || currentTransportState === 'finalization_failed')
    ) {
      focusTerminalStatusRef.current = false;
      terminalStatusRef.current?.focus();
    }
  }, [currentTransportState]);

  useEffect(() => {
    if (!active) return undefined;
    let stopped = false;
    let requestInFlight = false;
    let failureCount = 0;
    let timer: number | null = null;
    let controller: AbortController | null = null;

    const clearTimer = () => {
      if (timer !== null) {
        window.clearTimeout(timer);
        timer = null;
      }
    };

    const schedule = (delay: number) => {
      clearTimer();
      if (stopped || document.hidden) return;
      timer = window.setTimeout(() => void refresh(), delay);
    };

    const refresh = async () => {
      if (stopped || requestInFlight || document.hidden) return;
      requestInFlight = true;
      controller = new AbortController();
      if (responseRef.current === null) setRefreshing(true);
      try {
        const fetched = await api.getNetworkIngestIfChanged(etagRef.current, controller.signal);
        if (stopped) return;
        failureCount = 0;
        if (fetched) {
          etagRef.current = fetched.etag;
          applyResponse(fetched.response);
        } else {
          // 304 Not Modified: the state shown is current.
          setLastUpdatedAt(new Date());
          setRefreshError(null);
        }
        schedule(responseRef.current ? pollInterval(responseRef.current) : IDLE_POLL_INTERVAL_MS);
      } catch (error: unknown) {
        if (stopped || (error instanceof DOMException && error.name === 'AbortError')) return;
        failureCount += 1;
        setRefreshError(readableError(error));
        const backoff = Math.min(
          MAX_ERROR_POLL_INTERVAL_MS,
          IDLE_POLL_INTERVAL_MS * (2 ** Math.min(failureCount - 1, 3)),
        );
        schedule(backoff);
      } finally {
        requestInFlight = false;
        controller = null;
        if (!stopped) setRefreshing(false);
      }
    };

    const handleVisibilityChange = () => {
      clearTimer();
      if (document.hidden) {
        controller?.abort();
        return;
      }
      schedule(0);
    };

    document.addEventListener('visibilitychange', handleVisibilityChange);
    schedule(0);
    return () => {
      stopped = true;
      clearTimer();
      controller?.abort();
      document.removeEventListener('visibilitychange', handleVisibilityChange);
    };
  }, [active, applyResponse, refreshVersion]);

  const triggerRefresh = () => {
    setRefreshing(true);
    setRefreshVersion((version) => version + 1);
  };

  const notifyCasesChanged = useCallback(() => onCasesChangedRef.current(), []);

  return {
    ingestResponse,
    lastUpdatedAt,
    refreshError,
    refreshing,
    terminalStatusRef,
    triggerRefresh,
    notifyCasesChanged,
  };
}
