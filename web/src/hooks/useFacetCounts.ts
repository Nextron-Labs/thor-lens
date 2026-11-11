import { useCallback, useEffect, useRef, useState } from 'react';
import * as api from '../api/client';
import type { CaseMeta, EventsFilter, TagOrigin } from '../api/types';
import { isAbortError } from '../utils/abort';
import { shallowEqual } from '../utils/shallowEqual';

export type FacetCounts = ReturnType<typeof useFacetCounts>;

// The counts the filter panel shows: the facet counts of the event list's
// query and the case-wide tag counts, with the origin of each tag.
export function useFacetCounts() {
  const [objectTypeCounts, setObjectTypeCounts] = useState<Record<string, number>>({});
  const [objectTypeCountsReady, setObjectTypeCountsReady] = useState(false);
  const [allTags, setAllTags] = useState<Record<string, number>>({});
  const [tagOrigins, setTagOrigins] = useState<Record<string, TagOrigin>>({});
  const [allTimeKinds, setAllTimeKinds] = useState<Record<string, number>>({});
  const [allTimeBases, setAllTimeBases] = useState<Record<string, number>>({});
  const [allRecordKinds, setAllRecordKinds] = useState<Record<string, number>>({});
  const [hostnameCounts, setHostnameCounts] = useState<Record<string, number>>({});
  const [scanStateCounts, setScanStateCounts] = useState<Record<string, number>>({});
  const [facetCountsLoadError, setFacetCountsLoadError] = useState<string | null>(null);
  const filteredCountsAbortController = useRef<AbortController | null>(null);
  // The facet counts fall back to the metadata's totals. They read it here: a
  // metadata update alone must not reload them.
  const metaRef = useRef<CaseMeta | null>(null);
  // Set once a facet counts answer has applied. The case-wide hostname counts
  // of the case load only stand in until then.
  const facetCountsAppliedRef = useRef(false);
  const tagRefreshAbortController = useRef<AbortController | null>(null);
  // The tag counts this page last received.
  const knownTagCountsRef = useRef<Record<string, number>>({});

  useEffect(() => () => {
    filteredCountsAbortController.current?.abort();
    tagRefreshAbortController.current?.abort();
    filteredCountsAbortController.current = null;
    tagRefreshAbortController.current = null;
  }, []);

  // Load filtered counts (uses brushSelection if set, otherwise main filters)
  const loadFilteredCounts = useCallback(async (filter: EventsFilter) => {
    filteredCountsAbortController.current?.abort();
    const controller = new AbortController();
    filteredCountsAbortController.current = controller;
    setObjectTypeCountsReady(false);
    
    try {
      const data = await api.getFilteredCounts(filter, controller.signal);
      if (controller.signal.aborted) return;
      setObjectTypeCounts(data.object_types || {});
      setAllTimeKinds(data.time_kinds || {});
      setAllTimeBases(data.time_bases || metaRef.current?.time_basis_counts || {});
      setAllRecordKinds(data.record_kinds || metaRef.current?.record_kind_counts || {});
      setHostnameCounts(data.hostnames || {});
      setScanStateCounts(data.scan_states || {});
      setFacetCountsLoadError(null);
    } catch (err) {
      if (isAbortError(err)) return;
      if (filteredCountsAbortController.current !== controller) return;
      console.error('Failed to load filtered counts:', err);
      const clearVisibleCounts = (current: Record<string, number>) => Object.fromEntries(
        Object.keys(current).map((key) => [key, 0]),
      );
      setObjectTypeCounts(clearVisibleCounts);
      setAllTimeKinds(clearVisibleCounts);
      setAllTimeBases(clearVisibleCounts);
      setAllRecordKinds(clearVisibleCounts);
      setHostnameCounts(clearVisibleCounts);
      setScanStateCounts(clearVisibleCounts);
      setFacetCountsLoadError(
        err instanceof Error ? err.message : 'Filter counts could not be loaded.',
      );
    } finally {
      if (filteredCountsAbortController.current === controller) {
        facetCountsAppliedRef.current = true;
        setObjectTypeCountsReady(true);
      }
    }
  }, []);

  // Reloads the tag facet; a newer reload aborts this one. A failure keeps the
  // current counts and only logs: the reload runs after tag writes that
  // succeeded and from the Refresh button, and neither should fail because of it.
  const refreshTags = useCallback(async () => {
    tagRefreshAbortController.current?.abort();
    const controller = new AbortController();
    tagRefreshAbortController.current = controller;
    try {
      const { counts: nextTags, origins: nextOrigins } = await api.getAllTags(controller.signal);
      if (controller.signal.aborted) return;
      // The Timeline polls tags every 5 s: keep the previous object when the
      // counts are unchanged so the poll does not re-render the whole tree.
      knownTagCountsRef.current = nextTags;
      setAllTags((previous) => (shallowEqual(previous, nextTags) ? previous : nextTags));
      setTagOrigins((previous) => (shallowEqual(previous, nextOrigins) ? previous : nextOrigins));
    } catch (err) {
      if (isAbortError(err)) return;
      console.warn('Failed to refresh Timeline tags:', err);
    } finally {
      if (tagRefreshAbortController.current === controller) {
        tagRefreshAbortController.current = null;
      }
    }
  }, []);

  return {
    objectTypeCounts,
    objectTypeCountsReady,
    allTags,
    tagOrigins,
    allTimeKinds,
    allTimeBases,
    allRecordKinds,
    hostnameCounts,
    scanStateCounts,
    facetCountsLoadError,
    loadFilteredCounts,
    refreshTags,
    // The case load and the live refresh fill these.
    metaRef,
    facetCountsAppliedRef,
    knownTagCountsRef,
    setAllTags,
    setTagOrigins,
    setHostnameCounts,
  };
}
