import { useCallback, useEffect, useRef, useState } from 'react';
import * as api from '../api/client';
import { shallowEqual } from '../utils/shallowEqual';
import { liveMetaSignature, type CaseBootstrap } from './useCaseBootstrap';
import type { EventList } from './useEventList';
import type { FacetCounts } from './useFacetCounts';
import type { HistogramData } from './useHistogramData';
import type { TimelineFilters } from './useTimelineFilters';

export type LiveCaseRefresh = ReturnType<typeof useLiveCaseRefresh>;

const LIVE_CASE_REFRESH_INTERVAL_MS = 5_000;

type TimelineQueryName = 'histogram' | 'list' | 'listAnnotations' | 'counts';

// Records that a Timeline query runs for key, and says whether it has to: it
// already ran for the same key when the Timeline is shown again and nothing
// it shows changed while it was hidden.
function claimTimelineQuery(
  ran: { current: Partial<Record<TimelineQueryName, string>> },
  query: TimelineQueryName,
  key: string,
): boolean {
  if (ran.current[query] === key) return false;
  ran.current[query] = key;
  return true;
}

type LiveCaseRefreshOptions = {
  // False while the Case, Agents or Operations view replaces the Timeline.
  timelineActive: boolean;
  // Counts the changes of the muted rules: the scores of the case changed.
  scoreRevision: number;
}
  & Pick<FacetCounts, 'metaRef' | 'knownTagCountsRef' | 'loadFilteredCounts' | 'refreshTags'>
  & Pick<
    CaseBootstrap,
    | 'meta'
    | 'setMeta'
    | 'initialMetaSettled'
    | 'exclusionFilters'
    | 'reloadExclusionFilters'
    | 'liveDataRevisionRef'
    | 'liveMetaSignatureRef'
  >
  & Pick<
    TimelineFilters,
    | 'filters'
    | 'debouncedSearch'
    | 'setDebouncedSearch'
    | 'sortModeSettled'
    | 'histogramQuery'
    | 'countsFilter'
    | 'listFilter'
  >
  & Pick<HistogramData, 'loadHistogram'>
  & Pick<
    EventList,
    | 'loadEvents'
    | 'reloadLoadedEvents'
    | 'loadEventDetail'
    | 'selectedEvent'
    | 'selectedEventRef'
    | 'eventDetailAbortController'
  >;

// Keeps the Timeline's data current. It runs the histogram, event list and
// facet count queries when their requests change while the Timeline is shown,
// catches a hidden Timeline up when it is shown again, reloads on Refresh and
// on Enter in the search box, and polls a live case for new data.
export function useLiveCaseRefresh({
  timelineActive,
  scoreRevision,
  metaRef,
  knownTagCountsRef,
  loadFilteredCounts,
  refreshTags,
  meta,
  setMeta,
  initialMetaSettled,
  exclusionFilters,
  reloadExclusionFilters,
  liveDataRevisionRef,
  liveMetaSignatureRef,
  filters,
  debouncedSearch,
  setDebouncedSearch,
  sortModeSettled,
  histogramQuery,
  countsFilter,
  listFilter,
  loadHistogram,
  loadEvents,
  reloadLoadedEvents,
  loadEventDetail,
  selectedEvent,
  selectedEventRef,
  eventDetailAbortController,
}: LiveCaseRefreshOptions) {
  const exclusionFilterKey = JSON.stringify(exclusionFilters);
  const liveMetaAbortController = useRef<AbortController | null>(null);
  const timelineShownRef = useRef(timelineActive);
  // The key each Timeline query last ran for (claimTimelineQuery).
  const ranTimelineQueries = useRef<Partial<Record<TimelineQueryName, string>>>({});
  // Counts the case data revisions that arrived while the Timeline was hidden.
  const [hiddenDataRevisions, setHiddenDataRevisions] = useState(0);
  // Counts the annotation changes made while the Timeline was hidden.
  const [hiddenAnnotationChanges, setHiddenAnnotationChanges] = useState(0);

  useEffect(() => () => {
    liveMetaAbortController.current?.abort();
    liveMetaAbortController.current = null;
    // The aborted queries have to run again if the hook mounts again (as
    // StrictMode does in development).
    ranTimelineQueries.current = {};
  }, []);

  // The Timeline queries run only while the Timeline is shown, whenever their
  // request changes. Showing it again runs a query only if its request or the
  // case data changed while it was hidden: otherwise it keeps its loaded pages
  // and scroll position. Annotations changed meanwhile reload the loaded rows
  // in place, and the counts and the histogram only when an annotation filter
  // makes them depend on annotations. Only load the visible histogram mode.
  // The other mode is fetched when the user switches to it, avoiding a second
  // full aggregation on every range change. Saved exclusions apply on the
  // server: a change reloads the same requests.
  // Muted rules change the scores on the server too.
  const timelineDataKey = `${exclusionFilterKey}|${hiddenDataRevisions}|${scoreRevision}`;
  const annotationFiltered = filters.selectedTags.length > 0
    || filters.bookmarkedBy.length > 0
    || filters.taggedBy.length > 0
    || filters.commentedBy.length > 0;
  const aggregateDataKey = `${timelineDataKey}|${annotationFiltered ? hiddenAnnotationChanges : 0}`;
  // The histogram waits for the case load: the case's evidence range sizes
  // its bars, and the window size would be loaded only to be replaced. The
  // wait comes before the claim, so the first histogram after the case load
  // still runs.
  useEffect(() => {
    if (!timelineActive || !initialMetaSettled) return;
    if (!claimTimelineQuery(ranTimelineQueries, 'histogram', JSON.stringify([histogramQuery, aggregateDataKey]))) return;
    void loadHistogram(histogramQuery);
  }, [histogramQuery, aggregateDataKey, timelineActive, initialMetaSettled, loadHistogram]);

  useEffect(() => {
    if (!timelineActive || !sortModeSettled) return;
    const queryChanged = claimTimelineQuery(ranTimelineQueries, 'list', JSON.stringify([listFilter, timelineDataKey]));
    const annotationsChanged = claimTimelineQuery(ranTimelineQueries, 'listAnnotations', String(hiddenAnnotationChanges));
    if (queryChanged) {
      void loadEvents(listFilter);
    } else if (annotationsChanged) {
      void reloadLoadedEvents(listFilter);
    }
  }, [listFilter, timelineDataKey, hiddenAnnotationChanges, timelineActive, sortModeSettled, loadEvents, reloadLoadedEvents]);

  useEffect(() => {
    if (!timelineActive) return;
    if (!claimTimelineQuery(ranTimelineQueries, 'counts', JSON.stringify([countsFilter, aggregateDataKey]))) return;
    void loadFilteredCounts(countsFilter);
  }, [countsFilter, aggregateDataKey, timelineActive, loadFilteredCounts]);

  const retryHistogram = useCallback(async () => {
    await loadHistogram(histogramQuery);
  }, [histogramQuery, loadHistogram]);

  const retryFacetCounts = useCallback(async () => {
    await loadFilteredCounts(countsFilter);
  }, [countsFilter, loadFilteredCounts]);

  // Annotations changed, here or in another view. A hidden Timeline reloads
  // what shows them when it is shown again (see the query effects).
  const noteAnnotationsChanged = useCallback(() => {
    if (!timelineShownRef.current) setHiddenAnnotationChanges((count) => count + 1);
  }, []);

  // The other views can change annotations. When the Timeline is shown again,
  // reload the tag facet and the selected event (unless that event is already
  // loading because a pivot just selected it). Tag counts that changed without
  // a change noted here come from outside this page, such as an MCP client or
  // an agent run: they reload the rows too.
  useEffect(() => {
    const wasShown = timelineShownRef.current;
    timelineShownRef.current = timelineActive;
    if (!timelineActive || wasShown) return;
    const knownTagCounts = knownTagCountsRef.current;
    void refreshTags().then(() => {
      if (!shallowEqual(knownTagCounts, knownTagCountsRef.current)) {
        setHiddenAnnotationChanges((count) => count + 1);
      }
    });
    const selected = selectedEventRef.current;
    if (selected && !eventDetailAbortController.current) {
      void loadEventDetail(selected.event_id);
    }
  }, [timelineActive, loadEventDetail, refreshTags, knownTagCountsRef, selectedEventRef, eventDetailAbortController]);

  // Enter in the search box applies the typed text without waiting. With
  // nothing pending it reruns the event query, as before.
  const submitSearch = useCallback(() => {
    if (filters.search !== debouncedSearch) {
      setDebouncedSearch(filters.search);
      return;
    }
    void loadEvents(listFilter);
  }, [debouncedSearch, filters.search, loadEvents, listFilter, setDebouncedSearch]);

  // Refresh also loads the saved exclusion filters, which another tab or an
  // MCP client may have changed; a changed list reloads the queries again.
  const refreshData = useCallback(async () => {
    const tasks: Promise<unknown>[] = [
      loadEvents(listFilter),
      loadFilteredCounts(countsFilter),
      loadHistogram(histogramQuery),
      refreshTags(),
      reloadExclusionFilters().catch((error: unknown) => {
        console.warn('Could not load the saved exclusion filters:', error);
      }),
    ];
    if (selectedEvent) {
      tasks.push(loadEventDetail(selectedEvent.event_id));
    }
    await Promise.all(tasks);
  }, [
    listFilter,
    countsFilter,
    histogramQuery,
    loadEvents,
    loadFilteredCounts,
    loadHistogram,
    refreshTags,
    reloadExclusionFilters,
    selectedEvent,
    loadEventDetail,
  ]);

  const refreshLiveCaseData = useCallback(async () => {
    const tasks: Promise<unknown>[] = [];
    // A hidden Timeline reloads when it is shown again. The selected event
    // stays current: the Case view shows it in its detail pane.
    if (timelineActive) {
      tasks.push(loadEvents(listFilter), loadFilteredCounts(countsFilter));
      tasks.push(loadHistogram(histogramQuery, true));
    } else {
      setHiddenDataRevisions((count) => count + 1);
    }
    if (selectedEventRef.current) {
      tasks.push(loadEventDetail(selectedEventRef.current.event_id));
    }
    await Promise.all(tasks);
  }, [
    listFilter,
    countsFilter,
    histogramQuery,
    loadEventDetail,
    loadEvents,
    loadFilteredCounts,
    loadHistogram,
    timelineActive,
    selectedEventRef,
  ]);

  useEffect(() => {
    const lifecycle = meta?.ingestion?.lifecycle;
    if (!meta?.ingestion?.network_received || (lifecycle !== 'open' && lifecycle !== 'finalizing')) {
      return undefined;
    }

    let stopped = false;
    let timer: number | null = null;
    const schedule = (delay: number) => {
      if (stopped || document.hidden) return;
      timer = window.setTimeout(() => void poll(), delay);
    };
    const poll = async () => {
      if (stopped || document.hidden) return;
      const controller = new AbortController();
      liveMetaAbortController.current?.abort();
      liveMetaAbortController.current = controller;
      try {
        const nextMeta = await api.getMeta(controller.signal);
        if (stopped || controller.signal.aborted) return;
        const nextRevision = nextMeta.ingestion?.data_revision ?? nextMeta.data_version;
        const revisionChanged = nextRevision !== undefined
          && nextRevision !== liveDataRevisionRef.current;
        liveDataRevisionRef.current = nextRevision;
        const nextSignature = liveMetaSignature(nextMeta);
        if (nextSignature !== liveMetaSignatureRef.current) {
          liveMetaSignatureRef.current = nextSignature;
          metaRef.current = nextMeta;
          setMeta(nextMeta);
        }
        if (revisionChanged) {
          await refreshLiveCaseData();
        }
        const nextLifecycle = nextMeta.ingestion?.lifecycle;
        if (nextLifecycle === 'open' || nextLifecycle === 'finalizing') {
          schedule(LIVE_CASE_REFRESH_INTERVAL_MS);
        }
      } catch (error) {
        if (stopped || (error instanceof DOMException && error.name === 'AbortError')) return;
        console.warn('Failed to refresh live case metadata:', error);
        schedule(5_000);
      }
    };
    const handleVisibilityChange = () => {
      if (document.hidden) {
        if (timer !== null) window.clearTimeout(timer);
        liveMetaAbortController.current?.abort();
        return;
      }
      schedule(0);
    };

    document.addEventListener('visibilitychange', handleVisibilityChange);
    schedule(LIVE_CASE_REFRESH_INTERVAL_MS);
    return () => {
      stopped = true;
      if (timer !== null) window.clearTimeout(timer);
      liveMetaAbortController.current?.abort();
      document.removeEventListener('visibilitychange', handleVisibilityChange);
    };
  }, [
    meta?.case_name,
    meta?.ingestion?.lifecycle,
    meta?.ingestion?.network_received,
    refreshLiveCaseData,
    metaRef,
    liveDataRevisionRef,
    liveMetaSignatureRef,
    setMeta,
  ]);

  return {
    noteAnnotationsChanged,
    retryHistogram,
    retryFacetCounts,
    submitSearch,
    refreshData,
    // The annotation actions read it.
    timelineShownRef,
  };
}
