import type {
  CaseDecision,
  CaseDispositionDecision,
  CaseDispositionsResponse,
  CaseEventsFilter,
  CaseEventsResponse,
  CaseMeta,
  CaseRemovalPreview,
  CaseSummary,
  CaseSystemInfo,
  EventDetail,
  EventsFilter,
  EventsResponse,
  ExclusionFilter,
  ExclusionMatches,
  FilteredCounts,
  ImportDiagnosticsResponse,
  ImportJob,
  IngestFinalizeCleanupScan,
  IngestScanRemovalPreview,
  IngestScanRemovalResult,
  MutedReasonsResponse,
  NetworkIngestResponse,
  OperationsResponse,
  ProcessDetail,
  ProcessTreeResponse,
  ReasonRulesResponse,
  ReceivedLogsResponse,
  ReferenceTargetResponse,
  RuleDetail,
  RuleObjectsResponse,
  RuleRef,
  RulesResponse,
  ScanInitResponse,
  ScoreBucket,
  ServerAppState,
  SystemListResponse,
  SystemLocation,
  SystemSectionsResponse,
  SystemsResponse,
  SystemTreeKind,
  SystemTreeResponse,
  TagOrigin,
  TagOriginCounts,
  TimeBucket,
  UIConfig,
} from './types';

const API_BASE = '/api';
const GET_NETWORK_RETRY_DELAY_MS = 150;
// Firefox and Safari can read a download's blob URL after click() returns;
// FileSaver.js keeps it for 40 s.
const DOWNLOAD_URL_LIFETIME_MS = 40_000;
// The service refuses an API request that changes something unless it carries
// this header, which a page on another site cannot send.
const SETUP_REQUEST_HEADER = 'X-THOR-Lens-Request';
const CASE_ACTIVATION_HEADER = 'Thor-Lens-Case-Activation-ID';
// The service marks an answer it refused for the missing access token.
const ACCESS_REQUIRED_HEADER = 'X-THOR-Lens-Access';

let caseAPIBinding: { caseName: string; activationID: string } | null = null;
const caseAPIBindingListeners = new Set<() => void>();
const caseAPIConflictListeners = new Set<() => void>();
const accessRequiredListeners = new Set<() => void>();

export function bindCaseAPIToAppState(appState: ServerAppState): void {
  const caseName = appState.active_case?.name?.trim() || '';
  const activationID = appState.mcp?.case_activation_id?.trim() || '';
  const previous = caseAPIBinding;
  caseAPIBinding = appState.mode === 'ready' && caseName && activationID
    ? { caseName, activationID }
    : null;
  if (caseAPIBinding?.caseName !== previous?.caseName
    || caseAPIBinding?.activationID !== previous?.activationID) {
    caseAPIBindingListeners.forEach((listener) => listener());
  }
}

// Calls listener whenever the API is bound to another case activation or to
// none, so that data kept for one case is not shown in the next.
export function onCaseAPIBindingChange(listener: () => void): () => void {
  caseAPIBindingListeners.add(listener);
  return () => {
    caseAPIBindingListeners.delete(listener);
  };
}

// Calls listener when a request bound to a case answers 409 Conflict. The
// service refuses so a request for a case that another tab or client closed
// or replaced; the listener reads the service state again to find out.
export function onCaseAPIConflict(listener: () => void): () => void {
  caseAPIConflictListeners.add(listener);
  return () => {
    caseAPIConflictListeners.delete(listener);
  };
}

// Calls listener when the service refuses a request for the missing access
// token: the browser signed out in another tab, or the service was restarted
// with another token. The root component then loads the page again, which the
// service answers with its sign-in page.
export function onAccessRequired(listener: () => void): () => void {
  accessRequiredListeners.add(listener);
  return () => {
    accessRequiredListeners.delete(listener);
  };
}

// Makes the service take back the cookie of its sign-in page. A form would be
// refused: under the no-referrer policy of this page a browser posts it with
// "Origin: null", while fetch names the origin.
export async function signOut(): Promise<void> {
  const response = await fetch('/sign-out', { method: 'POST', redirect: 'manual' });
  if (response.type !== 'opaqueredirect' && !response.ok) {
    throw new Error(`Sign out failed: ${response.status} ${response.statusText}`);
  }
}

export async function fetchWithCaseBinding(input: RequestInfo | URL, options?: RequestInit): Promise<Response> {
  const headers = new Headers(options?.headers);
  const bound = caseAPIBinding !== null;
  if (caseAPIBinding) {
    headers.set(CASE_ACTIVATION_HEADER, caseAPIBinding.activationID);
  }
  const method = (options?.method || 'GET').toUpperCase();
  if (method !== 'GET' && method !== 'HEAD') {
    headers.set(SETUP_REQUEST_HEADER, '1');
  }
  const response = await fetch(input, { ...options, headers });
  if (response.status === 401 && response.headers.get(ACCESS_REQUIRED_HEADER)) {
    accessRequiredListeners.forEach((listener) => listener());
  }
  if (bound && response.status === 409) caseAPIConflictListeners.forEach((listener) => listener());
  return response;
}

async function apiResponseError(res: Response): Promise<Error> {
  let detail = `${res.status} ${res.statusText}`;
  try {
    const body = await res.json();
    if (body?.error) {
      detail = `${detail}: ${body.error}`;
    }
  } catch {
    // Ignore non-JSON error bodies.
  }
  return new Error(`API error: ${detail}`);
}

// The wait before fetchJSON repeats a GET. Aborting signal ends it at once
// with the abort's reason, as it would end the request, so that a poll that
// was cancelled is no longer in flight when the page shows it again.
function waitBeforeRetry(signal?: AbortSignal | null): Promise<void> {
  return new Promise((resolve, reject) => {
    const abort = () => {
      window.clearTimeout(timer);
      reject(signal?.reason);
    };
    const timer = window.setTimeout(() => {
      signal?.removeEventListener('abort', abort);
      resolve();
    }, GET_NETWORK_RETRY_DELAY_MS);
    signal?.addEventListener('abort', abort, { once: true });
  });
}

// The request helpers of the API modules. Both send the case binding and turn
// an error answer into an Error with the server's message; fetchJSON also
// reads the JSON body and repeats a GET once after a network error.
export async function fetchOK(input: RequestInfo | URL, options?: RequestInit): Promise<Response> {
  const response = await fetchWithCaseBinding(input, options);
  if (!response.ok) {
    throw await apiResponseError(response);
  }
  return response;
}

// Sends a request with the case binding and repeats a GET once after a
// network error.
async function fetchRepeatingGET(url: string, options?: RequestInit): Promise<Response> {
  const method = (options?.method || 'GET').toUpperCase();
  try {
    return await fetchWithCaseBinding(url, options);
  } catch (error) {
    const canRetry = method === 'GET'
      && error instanceof TypeError
      && !options?.signal?.aborted;
    if (!canRetry) throw error;

    // A filter change can briefly race a closing keep-alive connection. GETs
    // are safe to repeat, so absorb that one transport-level interruption.
    await waitBeforeRetry(options?.signal);
    return fetchWithCaseBinding(url, options);
  }
}

export async function fetchJSON<T>(url: string, options?: RequestInit): Promise<T> {
  const res = await fetchRepeatingGET(url, options);
  if (!res.ok) {
    throw await apiResponseError(res);
  }
  return res.json();
}

// Server startup and browser-based import
export async function getAppState(signal?: AbortSignal): Promise<ServerAppState> {
  return fetchJSON<ServerAppState>(`${API_BASE}/app-state`, {
    cache: 'no-store',
    signal,
  });
}

// The access token of a service that asks for one, and the environment
// variable from which AI clients read it. The service shows it to whoever
// presented it; a service without a token answers 404.
export interface AccessToken {
  token: string;
  variable: string;
}

export async function getAccessToken(signal?: AbortSignal): Promise<AccessToken> {
  return fetchJSON<AccessToken>(`${API_BASE}/access-token`, {
    cache: 'no-store',
    signal,
  });
}

export async function getCases(signal?: AbortSignal): Promise<CaseSummary[]> {
  return fetchJSON<CaseSummary[]>(`${API_BASE}/cases`, {
    cache: 'no-store',
    signal,
  });
}

export async function getCaseSystemInfo(caseName: string, signal?: AbortSignal): Promise<CaseSystemInfo> {
  return fetchJSON<CaseSystemInfo>(`${API_BASE}/cases/${encodeURIComponent(caseName)}/system-info`, {
    cache: 'no-store',
    signal,
  });
}

// What deleting the case destroys besides what the case list says. Ask for it
// when the delete dialog opens: it reads the case's databases.
export async function getCaseRemovalPreview(caseName: string, signal?: AbortSignal): Promise<CaseRemovalPreview> {
  return fetchJSON<CaseRemovalPreview>(`${API_BASE}/cases/${encodeURIComponent(caseName)}/removal-preview`, {
    cache: 'no-store',
    signal,
  });
}

export async function getNetworkIngest(signal?: AbortSignal): Promise<NetworkIngestResponse> {
  return fetchJSON<NetworkIngestResponse>(`${API_BASE}/ingest`, {
    cache: 'no-store',
    signal,
  });
}

// The THOR logs a case was received as: one per scan. A case that was
// imported from files has none, and the request fails with 404.
export async function getReceivedLogs(caseName: string, signal?: AbortSignal): Promise<ReceivedLogsResponse> {
  return fetchJSON<ReceivedLogsResponse>(`${receivedLogsBase(caseName)}`, { cache: 'no-store', signal });
}

function receivedLogsBase(caseName: string): string {
  return `${API_BASE}/cases/${encodeURIComponent(caseName)}/received-logs`;
}

// The address a browser downloads the log of one scan from. A link to it
// needs no script: the browser sends the sign-in cookie itself and writes the
// file to disk as it arrives, however large it is.
export function receivedLogURL(caseName: string, fileName: string): string {
  return `${receivedLogsBase(caseName)}/files/${encodeURIComponent(fileName)}`;
}

// What the scan of a received log said about its system and its start.
export function getScanInit(caseName: string, fileName: string, signal?: AbortSignal): Promise<ScanInitResponse> {
  return fetchJSON<ScanInitResponse>(`${receivedLogURL(caseName, fileName)}/init`, { cache: 'no-store', signal });
}

// The address of a ZIP archive with the logs of all scans of a case.
export function receivedLogArchiveURL(caseName: string): string {
  return `${receivedLogsBase(caseName)}/archive`;
}

// The receiver status unless it is still the one etag names: the status and
// its ETag, or null when the server answers 304 Not Modified.
export async function getNetworkIngestIfChanged(
  etag: string | null,
  signal?: AbortSignal,
): Promise<{ response: NetworkIngestResponse; etag: string | null } | null> {
  const res = await fetchRepeatingGET(`${API_BASE}/ingest`, {
    cache: 'no-store',
    headers: etag ? { 'If-None-Match': etag } : undefined,
    signal,
  });
  if (etag && res.status === 304) {
    // Read the empty body: a browser cancels a request whose body is left
    // unread, and a cancelled request can close its connection.
    await res.text();
    return null;
  }
  if (!res.ok) {
    throw await apiResponseError(res);
  }
  return { response: await res.json(), etag: res.headers.get('ETag') };
}

export async function finalizeNetworkIngest(
  allowPartial: boolean,
  cleanupScans: IngestFinalizeCleanupScan[] = [],
): Promise<void> {
  const response = await fetchWithCaseBinding(`${API_BASE}/ingest/finalize`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      allow_partial: allowPartial,
      ...(cleanupScans.length > 0 ? { cleanup_scans: cleanupScans } : {}),
    }),
  });
  if (!response.ok) {
    throw await apiResponseError(response);
  }
}

// Stops receiving without sealing: the receiver closes its listener and every
// sender connection. Returns the receiver status, as getNetworkIngest does.
export async function stopNetworkIngest(): Promise<NetworkIngestResponse> {
  return fetchJSON<NetworkIngestResponse>(`${API_BASE}/ingest/stop`, { method: 'POST' });
}

export async function previewNetworkIngestScanRemoval(
  scanRef: string,
): Promise<IngestScanRemovalPreview> {
  return fetchJSON<IngestScanRemovalPreview>(
    `${API_BASE}/ingest/scans/${encodeURIComponent(scanRef)}/removal-preview`,
    { method: 'POST' },
  );
}

// The answer's warning says that some of the scan's raw records could not be
// deleted.
export async function removeNetworkIngestScan(
  scanRef: string,
  removalToken: string,
): Promise<IngestScanRemovalResult> {
  const response = await fetchWithCaseBinding(`${API_BASE}/ingest/scans/${encodeURIComponent(scanRef)}`, {
    method: 'DELETE',
    headers: { 'If-Match': `"${removalToken}"` },
  });
  if (!response.ok) {
    throw await apiResponseError(response);
  }
  return response.json().catch(() => ({}));
}

// Acknowledges the session-level health causes the analyst saw, as
// session.health_causes gave them; causes that arrived since stay.
export async function acknowledgeNetworkIngestHealth(
  causes: Record<string, number>,
): Promise<NetworkIngestResponse> {
  return fetchJSON<NetworkIngestResponse>(`${API_BASE}/ingest/health/acknowledge`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ causes }),
  });
}

interface ImportUploadOptions {
  files: File[];
  caseName: string;
  logTimezone: string;
  onProgress?: (loaded: number, total: number) => void;
  // Aborting ends the upload; the promise rejects with an AbortError.
  signal?: AbortSignal;
}

export function createImport({
  files,
  caseName,
  logTimezone,
  onProgress,
  signal,
}: ImportUploadOptions): Promise<ImportJob> {
  return new Promise((resolve, reject) => {
    if (files.length === 0) {
      reject(new Error('Choose at least one THOR log file.'));
      return;
    }
    if (signal?.aborted) {
      reject(new DOMException('The upload was cancelled.', 'AbortError'));
      return;
    }

    const evidenceBytes = files.reduce((total, file) => total + file.size, 0);
    const request = new XMLHttpRequest();
    request.open('POST', `${API_BASE}/imports`);
    request.setRequestHeader(SETUP_REQUEST_HEADER, '1');
    request.responseType = 'json';

    request.upload.addEventListener('progress', (event) => {
      onProgress?.(event.loaded, event.lengthComputable ? event.total : evidenceBytes);
    });
    request.addEventListener('load', () => {
      if (request.status >= 200 && request.status < 300) {
        resolve(request.response as ImportJob);
        return;
      }

      const body = request.response as { error?: string } | null;
      const detail = body?.error || `${request.status} ${request.statusText}`;
      reject(new Error(`API error: ${detail}`));
    });
    request.addEventListener('error', () => {
      reject(new Error('The upload could not reach the THOR Lens server.'));
    });
    request.addEventListener('abort', () => {
      reject(new DOMException('The upload was cancelled.', 'AbortError'));
    });
    const abortUpload = () => request.abort();
    signal?.addEventListener('abort', abortUpload, { once: true });
    request.addEventListener('loadend', () => signal?.removeEventListener('abort', abortUpload));

    const form = new FormData();
    form.append('case_name', caseName);
    form.append('log_timezone', logTimezone);
    files.forEach((file) => form.append('file', file, file.name));
    request.send(form);
  });
}

export async function getImportJob(jobId: string, signal?: AbortSignal): Promise<ImportJob> {
  return fetchJSON<ImportJob>(`${API_BASE}/imports/${encodeURIComponent(jobId)}`, {
    cache: 'no-store',
    signal,
  });
}

// Asks the service to cancel a running import. The answer is the job, still
// running until the importer stops; it completes instead if it created its
// case before the cancel arrived.
export async function cancelImport(jobId: string): Promise<ImportJob> {
  return fetchJSON<ImportJob>(`${API_BASE}/imports/${encodeURIComponent(jobId)}/cancel`, {
    method: 'POST',
  });
}

export async function getImportDiagnostics(
  jobId: string,
  limit = 100,
  signal?: AbortSignal,
): Promise<ImportDiagnosticsResponse> {
  const params = new URLSearchParams({ limit: String(limit) });
  return fetchJSON<ImportDiagnosticsResponse>(
    `${API_BASE}/imports/${encodeURIComponent(jobId)}/diagnostics?${params}`,
    { cache: 'no-store', signal },
  );
}

export async function activateCase(caseName: string): Promise<ServerAppState> {
  const appState = await fetchJSON<ServerAppState>(
    `${API_BASE}/cases/${encodeURIComponent(caseName)}/activate`,
    { method: 'POST' },
  );
  bindCaseAPIToAppState(appState);
  return appState;
}

export async function closeCase(caseActivationID: string): Promise<ServerAppState> {
  if (!caseActivationID.trim()) {
    throw new Error('THOR Lens could not confirm which case is open. Refresh the service state and try again.');
  }
  const appState = await fetchJSON<ServerAppState>(`${API_BASE}/case/close`, {
    method: 'POST',
    headers: { 'If-Match': `"${caseActivationID}"` },
  });
  bindCaseAPIToAppState(appState);
  return appState;
}

export async function removeCase(
  caseName: string,
  removalToken: string,
): Promise<{ removed_case: string; removed_receive_session?: boolean }> {
  return fetchJSON<{ removed_case: string; removed_receive_session?: boolean }>(
    `${API_BASE}/cases/${encodeURIComponent(caseName)}`,
    {
      method: 'DELETE',
      headers: { 'If-Match': `"${removalToken}"` },
    },
  );
}

// Metadata
export async function getMeta(signal?: AbortSignal): Promise<CaseMeta> {
  return fetchJSON<CaseMeta>(`${API_BASE}/meta`, { cache: 'no-store', signal });
}

export async function getOperations(signal?: AbortSignal): Promise<OperationsResponse> {
  return fetchJSON<OperationsResponse>(`${API_BASE}/operations`, {
    cache: 'no-store',
    signal,
  });
}

// UI Config
export async function getConfig(signal?: AbortSignal): Promise<UIConfig> {
  return fetchJSON<UIConfig>(`${API_BASE}/config`, { signal });
}

export async function saveConfig(config: UIConfig): Promise<void> {
  await fetchOK(`${API_BASE}/config`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(config),
  });
}

function appendEventsFilterParams(params: URLSearchParams, filter: EventsFilter): void {
  if (filter.from) params.set('from', filter.from);
  if (filter.to) params.set('to', filter.to);
  if (filter.minDate) params.set('min_date', filter.minDate);
  if (filter.maxDate) params.set('max_date', filter.maxDate);
  if (filter.includeUntimed) params.set('include_untimed', 'true');
  if (filter.objectTypes?.length) {
    params.set('object_types', filter.objectTypes.join(','));
    params.set('object_type_mode', filter.objectTypeMode || 'include');
  } else if (filter.objectType) {
    params.set('object_type', filter.objectType);
  }
  if (filter.timeKinds?.length) {
    params.set('time_kinds', filter.timeKinds.join(','));
    params.set('time_kind_mode', filter.timeKindMode || 'include');
  }
  if (filter.timeBases?.length) {
    params.set('time_bases', filter.timeBases.join(','));
    params.set('time_basis_mode', filter.timeBasisMode || 'include');
  }
  if (filter.recordKinds?.length) params.set('record_kinds', filter.recordKinds.join(','));
  if (filter.detectionBearing !== undefined) {
    params.set('detection_bearing', String(filter.detectionBearing));
  }
  if (filter.search) params.set('q', filter.search);
  if (filter.tags?.length) {
    // One tag parameter per tag: a tag name may contain a comma, which the
    // comma-separated tags parameter would split.
    for (const tag of filter.tags) params.append('tag', tag);
    params.set('tag_logic', filter.tagLogic || 'or');
  }
  if (filter.bookmarkedBy?.length) params.set('bookmarked_by', filter.bookmarkedBy.join(','));
  if (filter.taggedBy?.length) params.set('tagged_by', filter.taggedBy.join(','));
  if (filter.commentedBy?.length) params.set('commented_by', filter.commentedBy.join(','));
  if (filter.minScore && filter.minScore > 0) params.set('min_score', String(filter.minScore));
  if (filter.hostname) params.set('hostname', filter.hostname);
  if (filter.hostnames?.length) params.set('hostnames', filter.hostnames.join(','));
  if (filter.scanStates?.length) params.set('scan_states', filter.scanStates.join(','));
}

// Time buckets for histogram (count mode)
export async function getBucketsByType(
  filter: EventsFilter,
  bucket: string = 'day',
  minDate?: string,
  signal?: AbortSignal,
): Promise<TimeBucket[]> {
  const params = new URLSearchParams({ bucket });
  appendEventsFilterParams(params, filter);
  if (minDate) params.set('min_date', minDate);
  return fetchJSON<TimeBucket[]>(`${API_BASE}/buckets-by-type?${params}`, { signal });
}

// Score buckets for histogram (score mode)
export async function getBucketsByScore(
  filter: EventsFilter,
  bucket: string = 'day',
  minDate?: string,
  signal?: AbortSignal,
): Promise<ScoreBucket[]> {
  const params = new URLSearchParams({ bucket });
  appendEventsFilterParams(params, filter);
  if (minDate) params.set('min_date', minDate);
  return fetchJSON<ScoreBucket[]>(`${API_BASE}/buckets-by-score?${params}`, { signal });
}

export async function getHostnameCounts(signal?: AbortSignal): Promise<Record<string, number>> {
  return fetchJSON<Record<string, number>>(`${API_BASE}/hostname-counts`, { signal });
}

// Filtered counts (for sidebar)
export async function getFilteredCounts(
	filter: EventsFilter,
	signal?: AbortSignal,
): Promise<FilteredCounts> {
  const params = new URLSearchParams();
  appendEventsFilterParams(params, filter);
  return fetchJSON<FilteredCounts>(`${API_BASE}/filtered-counts?${params}`, { signal });
}

// Events list
export async function getEvents(filter: EventsFilter, signal?: AbortSignal): Promise<EventsResponse> {
  const params = new URLSearchParams();
  appendEventsFilterParams(params, filter);
  if (filter.selectedEventId) params.set('selected_event_id', filter.selectedEventId);
  if (filter.selectedEventTs) params.set('selected_event_ts', filter.selectedEventTs);
  if (filter.sortBy) params.set('sort_by', filter.sortBy);
  if (filter.sortDescending !== undefined) {
    params.set('sort_direction', filter.sortDescending ? 'desc' : 'asc');
  }
  if (filter.limit) params.set('limit', String(filter.limit));
  if (filter.offset) params.set('offset', String(filter.offset));
  return fetchJSON<EventsResponse>(`${API_BASE}/events?${params}`, { signal });
}

// Chronological case narrative, classified into assessment-aware lanes.
export async function getCaseEvents(
  filter: CaseEventsFilter,
  signal?: AbortSignal,
): Promise<CaseEventsResponse> {
  const params = new URLSearchParams();
  if (filter.types?.length) params.set('types', filter.types.join(','));
  if (filter.categories?.length) params.set('categories', filter.categories.join(','));
  params.set('lane', filter.lane);
  if (filter.runId) params.set('run_id', filter.runId);
  setCaseLaneSearch(params, filter);
  if (filter.sortDirection) params.set('sort_direction', filter.sortDirection);
  if (filter.limit) params.set('limit', String(filter.limit));
  if (filter.offset) params.set('offset', String(filter.offset));
  return fetchJSON<CaseEventsResponse>(`${API_BASE}/case-events?${params}`, { signal });
}

// The search, score filter and score order within a Case lane; the defaults
// send nothing.
function setCaseLaneSearch(params: URLSearchParams, filter: CaseEventsFilter) {
  if (filter.search?.trim()) params.set('q', filter.search.trim());
  if (filter.minScore) params.set('min_score', String(filter.minScore));
  if (filter.sortBy === 'score') params.set('sort_by', 'score');
}

function getCaseExportURL(
  format: 'csv' | 'html',
  filter: CaseEventsFilter,
): string {
  const params = new URLSearchParams({ format, lane: filter.lane });
  if (filter.types?.length) params.set('types', filter.types.join(','));
  if (filter.categories?.length) params.set('categories', filter.categories.join(','));
  if (filter.runId) params.set('run_id', filter.runId);
  setCaseLaneSearch(params, filter);
  if (filter.sortDirection) params.set('sort_direction', filter.sortDirection);
  return `${API_BASE}/case-events/export?${params}`;
}

export async function downloadCaseExport(
  format: 'csv' | 'html',
  filter: CaseEventsFilter,
): Promise<void> {
  const response = await fetchWithCaseBinding(getCaseExportURL(format, filter));
  if (!response.ok) {
    throw await apiResponseError(response);
  }
  const blob = await response.blob();
  const disposition = response.headers.get('Content-Disposition') || '';
  const reportedName = /filename="([^"\\]+)"/i.exec(disposition)?.[1];
  saveBlobAs(blob, reportedName || `thor-lens-case.${format}`);
}

// Hands blob to the browser as a download named filename.
export function saveBlobAs(blob: Blob, filename: string): void {
  const objectURL = URL.createObjectURL(blob);
  try {
    const link = document.createElement('a');
    link.href = objectURL;
    link.download = filename;
    link.click();
  } finally {
    window.setTimeout(() => URL.revokeObjectURL(objectURL), DOWNLOAD_URL_LIFETIME_MS);
  }
}

// Records an analyst's confirmation or dismissal; restoreCaseEvent ends it.
export async function setCaseDisposition(eventId: string, decision: CaseDecision): Promise<void> {
  const { disposition, reason, note } = decision;
  const res = await fetchWithCaseBinding(`${API_BASE}/event/${encodeURIComponent(eventId)}/case-disposition`, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ disposition, reason, ...(note?.trim() ? { note: note.trim() } : {}) }),
  });
  if (!res.ok) {
    throw await apiResponseError(res);
  }
}

// Records several decisions in one request, whole or not at all. Each covers
// the source records of its events; scope 'event' covers the named events
// only, as Undo needs.
export async function setCaseDispositions(
  decisions: CaseDispositionDecision[],
  scope: 'record' | 'event' = 'record',
): Promise<CaseDispositionsResponse> {
  const body = {
    ...(scope === 'event' ? { scope } : {}),
    decisions: decisions.map((decision) => {
      if (decision.disposition === 'active') return { disposition: 'active', event_ids: decision.event_ids };
      const { disposition, reason, note, event_ids: eventIds } = decision;
      return { disposition, reason, ...(note?.trim() ? { note: note.trim() } : {}), event_ids: eventIds };
    }),
  };
  return fetchJSON<CaseDispositionsResponse>(`${API_BASE}/case-dispositions`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
}

export async function restoreCaseEvent(eventId: string): Promise<void> {
  const res = await fetchWithCaseBinding(`${API_BASE}/event/${encodeURIComponent(eventId)}/case-disposition`, {
    method: 'DELETE',
  });
  if (!res.ok) {
    throw await apiResponseError(res);
  }
}

// Event detail
export async function getEventDetail(eventId: string, signal?: AbortSignal): Promise<EventDetail> {
  return fetchJSON<EventDetail>(`${API_BASE}/event/${encodeURIComponent(eventId)}`, { signal });
}

export async function getProcessTree(eventId: string, signal?: AbortSignal): Promise<ProcessTreeResponse> {
  return fetchJSON<ProcessTreeResponse>(`${API_BASE}/event/${encodeURIComponent(eventId)}/process-tree`, {
    cache: 'no-store',
    signal,
  });
}

export async function getProcessDetail(eventId: string, signal?: AbortSignal): Promise<ProcessDetail> {
  return fetchJSON<ProcessDetail>(`${API_BASE}/event/${encodeURIComponent(eventId)}/process`, {
    cache: 'no-store',
    signal,
  });
}

export async function getSystems(signal?: AbortSignal): Promise<SystemsResponse> {
  return fetchJSON<SystemsResponse>(`${API_BASE}/systems`, { cache: 'no-store', signal });
}

// One level of a system's file or registry tree, or, with search, the paths
// that contain it.
export async function getSystemTree(
  query: {
    kind: SystemTreeKind;
    system: string;
    path?: string;
    search?: string;
    // The entries with this score or a higher one, at or below them.
    minScore?: number;
    referencedOnly?: boolean;
    // Of a file tree: the files and folders this account owns.
    owner?: string;
    // The number of entries before the page asked for.
    offset?: number;
  },
  signal?: AbortSignal,
): Promise<SystemTreeResponse> {
  const params = new URLSearchParams({ kind: query.kind, system: query.system });
  if (query.search) params.set('q', query.search);
  else if (query.path) params.set('path', query.path);
  if (query.minScore) params.set('min_score', String(query.minScore));
  if (query.referencedOnly) params.set('referenced', '1');
  if (query.owner) params.set('owner', query.owner);
  if (query.offset) params.set('offset', String(query.offset));
  return fetchJSON<SystemTreeResponse>(`${API_BASE}/system-tree?${params}`, { cache: 'no-store', signal });
}

// Where an event is in the trees of its scan. With tree 'files' a process is
// placed by its image in the file tree.
export async function getSystemLocation(
  eventId: string,
  tree?: 'files',
  signal?: AbortSignal,
): Promise<SystemLocation> {
  const query = tree ? `?tree=${tree}` : '';
  return fetchJSON<SystemLocation>(`${API_BASE}/event/${encodeURIComponent(eventId)}/system-location${query}`, {
    cache: 'no-store',
    signal,
  });
}

export async function getSystemSections(system: string, signal?: AbortSignal): Promise<SystemSectionsResponse> {
  const params = new URLSearchParams({ system });
  return fetchJSON<SystemSectionsResponse>(`${API_BASE}/system-sections?${params}`, { cache: 'no-store', signal });
}

// A page of a list of a system; offset is the number of rows before it.
export async function getSystemList(
  system: string,
  list: string,
  offset = 0,
  signal?: AbortSignal,
): Promise<SystemListResponse> {
  const params = new URLSearchParams({ system, list });
  if (offset) params.set('offset', String(offset));
  return fetchJSON<SystemListResponse>(`${API_BASE}/system-list?${params}`, { cache: 'no-store', signal });
}

export async function resolveReferenceTarget(
  targetId: string,
  limit = 20,
): Promise<ReferenceTargetResponse> {
  const params = new URLSearchParams({
    target_id: targetId,
    limit: String(limit),
  });
  return fetchJSON<ReferenceTargetResponse>(`${API_BASE}/reference-targets?${params}`, {
    cache: 'no-store',
  });
}

// Tags

// The case's tags: the number of events that carry each one, in the server's
// order, and who added it.
export interface TagSummary {
  counts: Record<string, number>;
  origins: Record<string, TagOrigin>;
}

function tagOrigin({ human, agent }: TagOriginCounts): TagOrigin | undefined {
  if (human > 0 && agent > 0) return 'both';
  if (human > 0) return 'human';
  return agent > 0 ? 'agent' : undefined;
}

export async function getAllTags(signal?: AbortSignal): Promise<TagSummary> {
  const tags = await fetchJSON<Record<string, number | TagOriginCounts>>(
    `${API_BASE}/tags?include=origin`,
    { cache: 'no-store', signal },
  );
  const summary: TagSummary = { counts: {}, origins: {} };
  for (const [tag, value] of Object.entries(tags || {})) {
    // A server without include=origin answers the count alone.
    if (typeof value === 'number') {
      summary.counts[tag] = value;
      continue;
    }
    summary.counts[tag] = value.count;
    const origin = tagOrigin(value);
    if (origin) summary.origins[tag] = origin;
  }
  return summary;
}

export async function clearAllTags(): Promise<void> {
  await fetchOK(`${API_BASE}/tags`, {
    method: 'DELETE',
  });
}

// The tag a dismissal adds as a human tag; clearAllTags keeps it on a
// dismissed event (storage.ReservedCaseDispositionTag).
const DISMISSAL_TAG = 'case:not-relevant';

// What clearAllTags deletes: the human tags of all events, and the number of
// tag names they use. A dismissal's tag is left out, as it is kept; one an
// analyst added before that tag was reserved is deleted without being
// counted. Resolves to null when the server does not tell who added a tag.
export async function getHumanTagCount(
  signal?: AbortSignal,
): Promise<{ tags: number; names: number } | null> {
  const tags = await fetchJSON<Record<string, number | TagOriginCounts>>(
    `${API_BASE}/tags?include=origin`,
    { cache: 'no-store', signal },
  );
  let count = 0;
  let names = 0;
  for (const [tag, value] of Object.entries(tags || {})) {
    if (typeof value === 'number') return null;
    if (value.human <= 0 || tag.trim().toLowerCase() === DISMISSAL_TAG) continue;
    count += value.human;
    names += 1;
  }
  return { tags: count, names };
}

// The case's tags with the events that carry each one, and those that an
// analyst and AI tagged.
export async function getTagOriginCounts(signal?: AbortSignal): Promise<Record<string, TagOriginCounts>> {
  return fetchJSON<Record<string, TagOriginCounts>>(`${API_BASE}/tags?include=origin`, { cache: 'no-store', signal });
}

// What a merge did: undoTagMerge takes merge_id. human and agent count the
// tags it renamed by origin, collapsed those it dropped because their event
// already had the target.
export interface TagMerge {
  merge_id: number;
  target: string;
  sources: string[];
  human: number;
  agent: number;
  collapsed: number;
}

// Gives every tag named in sources, an analyst's or AI's, the name target.
export async function mergeTags(sources: string[], target: string): Promise<TagMerge> {
  const res = await fetchOK(`${API_BASE}/tags/merge`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ sources, target }),
  });
  return res.json();
}

export async function undoTagMerge(mergeId: number): Promise<void> {
  await fetchOK(`${API_BASE}/tags/merge/${mergeId}/undo`, { method: 'POST' });
}

// Resolves to whether the tag was added: false when the event already had it.
export async function addTag(eventId: string, tag: string): Promise<boolean> {
  const res = await fetchOK(`${API_BASE}/event/${eventId}/tags`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ tag }),
  });
  const body: { created?: boolean } = await res.json();
  return body.created === true;
}

export async function removeTag(eventId: string, tag: string): Promise<void> {
  await fetchOK(`${API_BASE}/event/${eventId}/tags/${encodeURIComponent(tag)}`, {
    method: 'DELETE',
  });
}

// Bookmarks
export async function setBookmark(eventId: string, label?: string): Promise<void> {
  await fetchOK(`${API_BASE}/event/${eventId}/bookmark`, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ label }),
  });
}

export async function deleteBookmark(eventId: string): Promise<void> {
  await fetchOK(`${API_BASE}/event/${eventId}/bookmark`, {
    method: 'DELETE',
  });
}

// Comments
export async function addComment(eventId: string, comment: string): Promise<void> {
  await fetchOK(`${API_BASE}/event/${eventId}/comments`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ comment }),
  });
}

// Hides a comment from every view and export; restoreComment brings it back.
export async function deleteComment(eventId: string, commentId: number): Promise<void> {
  await fetchOK(`${API_BASE}/event/${eventId}/comments/${commentId}`, {
    method: 'DELETE',
  });
}

export async function restoreComment(eventId: string, commentId: number): Promise<void> {
  await fetchOK(`${API_BASE}/event/${eventId}/comments/${commentId}/restore`, {
    method: 'POST',
  });
}

// Exclusion filters
export async function getExclusionFilters(signal?: AbortSignal): Promise<ExclusionFilter[]> {
  return fetchJSON<ExclusionFilter[]>(`${API_BASE}/exclusion-filters`, { signal });
}

// created is false when the pattern was already saved; id is then the existing filter's.
export async function addExclusionFilter(
  pattern: string,
  filterType: 'entity' | 'path',
): Promise<{ id: number; created: boolean }> {
  const res = await fetchOK(`${API_BASE}/exclusion-filters`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ pattern, filter_type: filterType }),
  });
  return res.json();
}

export async function removeExclusionFilter(id: number): Promise<void> {
  await fetchOK(`${API_BASE}/exclusion-filters/${id}`, {
    method: 'DELETE',
  });
}

// The rules the case leaves out of its scores.
export async function getMutedReasons(signal?: AbortSignal): Promise<MutedReasonsResponse> {
  return fetchJSON<MutedReasonsResponse>(`${API_BASE}/muted-reasons`, { signal, cache: 'no-store' });
}

// Mutes a rule: the events keep it, and it no longer counts towards their
// score; with host, on that host's events alone. Every change of the list
// answers with the list.
export async function addMutedReason(kind: string, name: string, host?: string): Promise<MutedReasonsResponse> {
  return fetchJSON<MutedReasonsResponse>(`${API_BASE}/muted-reasons`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(host ? { kind, name, host } : { kind, name }),
  });
}

export async function removeMutedReason(id: number): Promise<MutedReasonsResponse> {
  return fetchJSON<MutedReasonsResponse>(`${API_BASE}/muted-reasons/${id}`, { method: 'DELETE' });
}

// Shows THOR's own scores while the list is kept, or applies it again.
export async function setMutedReasonsPaused(paused: boolean): Promise<MutedReasonsResponse> {
  return fetchJSON<MutedReasonsResponse>(`${API_BASE}/muted-reasons/paused`, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ paused }),
  });
}

// The rules and heuristics that gave events a score, the one that reaches
// most objects first.
export async function getReasonRules(signal?: AbortSignal): Promise<ReasonRulesResponse> {
  return fetchJSON<ReasonRulesResponse>(`${API_BASE}/reason-rules`, { signal, cache: 'no-store' });
}

// The rules and heuristics that gave objects a score, for the Rules view;
// with host, that host's objects alone.
export async function getRules(host: string, signal?: AbortSignal): Promise<RulesResponse> {
  const params = new URLSearchParams();
  if (host) params.set('host', host);
  const query = params.toString();
  return fetchJSON<RulesResponse>(`${API_BASE}/rules${query ? `?${query}` : ''}`, { signal, cache: 'no-store' });
}

export type RuleObjectOrder = '' | 'score' | 'entity' | 'host' | 'first_seen' | 'last_seen' | 'rules';

// A page of the objects a rule matched, one per object and host.
export async function getRuleObjects(
  rule: RuleRef,
  options: { host?: string; order?: RuleObjectOrder; offset?: number; limit?: number },
  signal?: AbortSignal,
): Promise<RuleObjectsResponse> {
  const params = new URLSearchParams({ kind: rule.kind, name: rule.name });
  if (options.host) params.set('host', options.host);
  if (options.order) params.set('order', options.order);
  if (options.offset) params.set('offset', String(options.offset));
  if (options.limit) params.set('limit', String(options.limit));
  return fetchJSON<RuleObjectsResponse>(`${API_BASE}/rules/objects?${params}`, { signal, cache: 'no-store' });
}

// What the Rules view says about one rule; muteHost asks what muting it on
// that host alone would do. Null for a rule that matched nothing here.
export async function getRuleDetail(
  rule: RuleRef,
  options: { host?: string; muteHost?: string },
  signal?: AbortSignal,
): Promise<RuleDetail | null> {
  const params = new URLSearchParams({ kind: rule.kind, name: rule.name });
  if (options.host) params.set('host', options.host);
  if (options.muteHost) params.set('mute_host', options.muteHost);
  const res = await fetchRepeatingGET(`${API_BASE}/rules/detail?${params}`, { signal, cache: 'no-store' });
  if (res.status === 404) return null;
  if (!res.ok) throw await apiResponseError(res);
  return res.json();
}

// The rows the pattern would hide as an exclusion filter; nothing is saved.
export async function previewExclusionFilter(pattern: string, signal?: AbortSignal): Promise<ExclusionMatches> {
  const params = new URLSearchParams({ pattern });
  return fetchJSON<ExclusionMatches>(`${API_BASE}/exclusion-filters/preview?${params}`, { signal });
}

// The rows the saved exclusion filters hide together.
export async function getExclusionHiddenRows(signal?: AbortSignal): Promise<ExclusionMatches> {
  return fetchJSON<ExclusionMatches>(`${API_BASE}/exclusion-filters/hidden`, { signal });
}
