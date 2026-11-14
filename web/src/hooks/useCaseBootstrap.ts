import { useCallback, useEffect, useRef, useState } from 'react';
import * as api from '../api/client';
import type { CaseMeta, ExclusionFilter, UIConfig } from '../api/types';
import type { FacetCounts } from './useFacetCounts';

export type CaseBootstrap = ReturnType<typeof useCaseBootstrap>;

const DEFAULT_CONFIG: UIConfig = {
  timeline_min_date: '2000-01-01T00:00:00Z',
  timeline_future_days: 7,
};

// "a", "a and b", "a, b and c".
function joinParts(parts: string[]): string {
  return parts.length > 1
    ? `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}`
    : parts[0];
}

export function liveMetaSignature(meta: CaseMeta): string {
  return JSON.stringify({
    dataRevision: meta.ingestion?.data_revision ?? meta.data_version,
    lifecycle: meta.ingestion?.lifecycle,
    materializedRecords: meta.ingestion?.materialized_records,
    lastReceivedAt: meta.ingestion?.last_received_at,
    scans: (meta.ingestion?.scans ?? []).map((scan) => [
      scan.hostname,
      scan.scan_id,
      scan.finish_observed,
      scan.last_received_at,
    ]),
  });
}

// The case load fills these in the facet counts.
type CaseBootstrapOptions = Pick<
  FacetCounts,
  'metaRef' | 'facetCountsAppliedRef' | 'knownTagCountsRef' | 'setAllTags' | 'setTagOrigins' | 'setHostnameCounts'
>;

// Loads the case: its metadata, the Timeline settings, the saved exclusion
// filters, the tag counts and the case-wide hostname counts. Saves the
// Timeline settings, and loads the exclusion filters again when they change.
export function useCaseBootstrap({
  metaRef,
  facetCountsAppliedRef,
  knownTagCountsRef,
  setAllTags,
  setTagOrigins,
  setHostnameCounts,
}: CaseBootstrapOptions) {
  const [meta, setMeta] = useState<CaseMeta | null>(null);
  const [initialMetaSettled, setInitialMetaSettled] = useState(false);
  // Counts the case loads: retryBootstrap starts another.
  const [bootstrapAttempt, setBootstrapAttempt] = useState(0);
  const [bootstrapError, setBootstrapError] = useState<string | null>(null);
  const [uiConfig, setUiConfig] = useState<UIConfig>(DEFAULT_CONFIG);
  const [showSettings, setShowSettings] = useState(false);
  const [exclusionFilters, setExclusionFilters] = useState<ExclusionFilter[]>([]);
  // The revision and the signature of the loaded metadata. The live refresh
  // compares the metadata it polls with them.
  const liveDataRevisionRef = useRef<number | undefined>(undefined);
  const liveMetaSignatureRef = useRef<string | undefined>(undefined);

  // Load the case. Each answer applies on its own: a failed request keeps its
  // default (or the value of an earlier attempt). The tag and hostname counts
  // reload with the Timeline, so only the failures that leave the case
  // misrepresented are reported: no metadata, the default date window, or no
  // exclusions listed while the server applies them.
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    async function init() {
      const [metaResult, configResult, tagsResult, exclusionsResult, hostnameResult] = await Promise.allSettled([
        api.getMeta(signal),
        api.getConfig(signal),
        api.getAllTags(signal),
        api.getExclusionFilters(signal),
        api.getHostnameCounts(signal),
      ]);
      if (signal.aborted) return;
      if (metaResult.status === 'fulfilled') {
        const metaData = metaResult.value;
        liveDataRevisionRef.current = metaData.ingestion?.data_revision ?? metaData.data_version;
        liveMetaSignatureRef.current = liveMetaSignature(metaData);
        metaRef.current = metaData;
        setMeta(metaData);
      }
      if (configResult.status === 'fulfilled') setUiConfig(configResult.value);
      if (tagsResult.status === 'fulfilled') {
        knownTagCountsRef.current = tagsResult.value.counts;
        setAllTags(knownTagCountsRef.current);
        setTagOrigins(tagsResult.value.origins);
      }
      if (exclusionsResult.status === 'fulfilled') setExclusionFilters(exclusionsResult.value || []);
      if (hostnameResult.status === 'fulfilled' && !facetCountsAppliedRef.current) {
        setHostnameCounts(hostnameResult.value || {});
      }

      for (const result of [metaResult, configResult, tagsResult, exclusionsResult, hostnameResult]) {
        if (result.status === 'rejected') console.error('Failed to load initial data:', result.reason);
      }
      const failures = ([
        ['the case metadata', metaResult],
        ['the Timeline settings', configResult],
        ['the saved exclusion filters', exclusionsResult],
      ] as const).flatMap(([part, result]) => (result.status === 'rejected' ? [{ part, reason: result.reason }] : []));
      if (failures.length > 0) {
        const { reason } = failures[0];
        setBootstrapError(`Could not load ${joinParts(failures.map(({ part }) => part))}: ${
          reason instanceof Error ? reason.message : 'the request failed'
        }`);
      }
      setInitialMetaSettled(true);
    }
    void init();
    return () => controller.abort();
  }, [bootstrapAttempt, facetCountsAppliedRef, knownTagCountsRef, metaRef, setAllTags, setTagOrigins, setHostnameCounts]);

  // Loads the saved exclusion filters again. The state changes only when the
  // list did, so an unchanged list reruns no Timeline query.
  const reloadExclusionFilters = useCallback(async (signal?: AbortSignal) => {
    const filters = (await api.getExclusionFilters(signal)) || [];
    if (signal?.aborted) return;
    setExclusionFilters((previous) => (JSON.stringify(previous) === JSON.stringify(filters) ? previous : filters));
  }, []);

  // The filter-set version the app state reports (polled every 5 s, see App)
  // changes whenever a filter is added or removed, in this tab, another tab or
  // over MCP. A version this tab has not seen loads the filters again; their
  // change reloads the events, histogram and counts. The first version seen
  // loads them too, in case they changed after the case load.
  const exclusionFiltersVersionRef = useRef<string | undefined>(undefined);
  const noteExclusionFiltersVersion = useCallback((version: string | undefined) => {
    if (!version || version === exclusionFiltersVersionRef.current) return;
    exclusionFiltersVersionRef.current = version;
    reloadExclusionFilters().catch((error: unknown) => {
      // The next poll tries again.
      if (exclusionFiltersVersionRef.current === version) exclusionFiltersVersionRef.current = undefined;
      console.warn('Could not load the saved exclusion filters:', error);
    });
  }, [reloadExclusionFilters]);

  // Loads the case again after a failure. The error clears while it loads.
  const retryBootstrap = useCallback(() => {
    setBootstrapError(null);
    setBootstrapAttempt((attempt) => attempt + 1);
  }, []);

  // Save settings
  const saveSettings = useCallback(async (newConfig: UIConfig) => {
    await api.saveConfig(newConfig);
    setUiConfig(newConfig);
    setShowSettings(false);
  }, []);

  return {
    meta,
    initialMetaSettled,
    bootstrapError,
    retryBootstrap,
    uiConfig,
    saveSettings,
    showSettings,
    setShowSettings,
    exclusionFilters,
    reloadExclusionFilters,
    noteExclusionFiltersVersion,
    // The annotation actions and the live refresh update these.
    setExclusionFilters,
    setMeta,
    liveDataRevisionRef,
    liveMetaSignatureRef,
  };
}
