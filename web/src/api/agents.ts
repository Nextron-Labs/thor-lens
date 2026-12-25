import type {
  AgentRun,
  EventInvestigation,
  EventInvestigationDimensionId,
  AgentRunOutcome,
  AgentConfig,
  AgentConfigResponse,
  LLMProviderName,
  ProviderConfig,
  ScenarioDocument,
  ScenarioSaveResult,
  ScenariosResponse,
} from './types';
import { fetchJSON, fetchOK } from './client';

const API_BASE = '/api';

// A page of the run list: at most limit runs (the server's default is 500),
// after the run afterRun when it is set.
export interface AgentRunsPage {
  limit?: number;
  afterRun?: string;
}

// List agent runs, newest first.
export async function listAgentRuns(
  statusFilter?: string,
  signal?: AbortSignal,
  page: AgentRunsPage = {},
): Promise<AgentRun[]> {
  const params = new URLSearchParams();
  if (statusFilter) params.set('status', statusFilter);
  if (page.limit) params.set('limit', String(page.limit));
  if (page.afterRun) params.set('after_run', page.afterRun);
  const query = params.toString();
  return fetchJSON<AgentRun[]>(`${API_BASE}/agents/runs${query ? `?${query}` : ''}`, { signal });
}

// Get a single agent run
export async function getAgentRun(runId: string, signal?: AbortSignal): Promise<AgentRun> {
  return fetchJSON<AgentRun>(`${API_BASE}/agents/runs/${runId}`, { signal });
}

// Start a single agent run. A run uses the stored agent configuration; the
// server refuses a request that brings its own. With seed_event_id the run
// investigates that event along the dimensions (all the event has when none
// is named), with the built-in event investigation unless a scenario is
// named.
export async function startAgentRun(request: {
  scenario_path?: string;
  seed_event_id?: string;
  dimensions?: EventInvestigationDimensionId[];
  dry_run?: boolean;
  max_actions?: number;
}): Promise<{ run_id: string }> {
  return fetchJSON<{ run_id: string }>(`${API_BASE}/agents/runs`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(request),
  });
}

// What an investigation that starts from an event would search the case for.
export async function getEventInvestigation(eventId: string, signal?: AbortSignal): Promise<EventInvestigation> {
  return fetchJSON<EventInvestigation>(
    `${API_BASE}/event/${encodeURIComponent(eventId)}/investigation`,
    { signal, cache: 'no-store' },
  );
}

// A scenario of a batch request that did not start.
export interface BatchRunFailure {
  scenario_path: string;
  error: string;
}

export interface BatchRunsResult {
  run_ids: string[];
  // Absent from servers that predate per-scenario failure reporting.
  failed?: BatchRunFailure[];
}

// Start multiple agent runs in parallel. The request succeeds when at least
// one run started; `failed` names the scenarios that did not.
export async function startMultipleAgentRuns(request: {
  scenario_paths: string[];
  dry_run?: boolean;
  max_actions?: number;
}): Promise<BatchRunsResult> {
  return fetchJSON<BatchRunsResult>(`${API_BASE}/agents/runs/batch`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(request),
  });
}

// Stop a running agent
export async function stopAgentRun(runId: string): Promise<void> {
  await fetchOK(`${API_BASE}/agents/runs/${runId}/stop`, {
    method: 'POST',
  });
}

// Pause a running agent
export async function pauseAgentRun(runId: string): Promise<void> {
  await fetchOK(`${API_BASE}/agents/runs/${runId}/pause`, {
    method: 'POST',
  });
}

// Resume a paused agent
export async function resumeAgentRun(runId: string): Promise<void> {
  await fetchOK(`${API_BASE}/agents/runs/${runId}/resume`, {
    method: 'POST',
  });
}

// Delete an agent run
export async function deleteAgentRun(runId: string): Promise<void> {
  await fetchOK(`${API_BASE}/agents/runs/${runId}`, {
    method: 'DELETE',
  });
}

export interface AgentAnnotationRevertResult {
  run_id: string;
  assessments_reverted: number;
  tags_removed: number;
  tags_preserved: number;
  comments_removed: number;
  bookmarks_removed: number;
  bookmarks_restored: number;
  bookmarks_preserved: number;
  // The exclusion filters the run saved, which the undo withdraws.
  exclusion_filters_removed?: number;
  skipped: number;
}

export async function revertAgentRunAnnotations(runId: string): Promise<{
  status: 'completed' | 'partial';
  result: AgentAnnotationRevertResult;
}> {
  return fetchJSON(`${API_BASE}/agents/runs/${encodeURIComponent(runId)}/revert-annotations`, {
    method: 'POST',
  });
}

// What undoing a run would withdraw now, as the undo reports it, and the
// number of events that would leave each Case lane. It changes nothing.
export interface AgentRunRevertPreview {
  run_id: string;
  result: AgentAnnotationRevertResult;
  lane_exits: Record<string, number>;
}

export async function getAgentRunRevertPreview(runId: string, signal?: AbortSignal): Promise<AgentRunRevertPreview> {
  return fetchJSON<AgentRunRevertPreview>(`${API_BASE}/agents/runs/${encodeURIComponent(runId)}/revert-preview`, { signal });
}

// A run that still has changes in the case but no run record: a run of
// thorlens-agents or another MCP client, or a deleted run.
export interface AnnotationOnlyAgentRun {
  run_id: string;
  scenario_id: string;
  tags: number;
  comments: number;
  bookmarks: number;
  assessments: number;
}

export async function listAnnotationOnlyAgentRuns(signal?: AbortSignal): Promise<AnnotationOnlyAgentRun[]> {
  const response = await fetchJSON<{ runs: AnnotationOnlyAgentRun[] }>(`${API_BASE}/agents/annotation-runs`, { signal });
  return response.runs;
}

// Get thinking log for a run
export async function getAgentThinking(
  runId: string,
  limit = 50,
  signal?: AbortSignal,
): Promise<ThinkingLogResponse> {
  return fetchJSON<ThinkingLogResponse>(`${API_BASE}/agents/runs/${runId}/thinking?limit=${limit}`, { signal });
}

// The cursors and filters of a page of a run's stored trace. after reads
// forward from a sequence number, before back from one; without after, the
// page holds the newest entries before before.
export interface AgentTraceQuery {
  after?: number;
  before?: number;
  phase?: string;
  kind?: string;
  q?: string;
  limit?: number;
}

// The most entries the server answers in one trace page.
export const AGENT_TRACE_PAGE_MAX = 5000;

// A before cursor after every entry: the newest page.
export const AGENT_TRACE_END = Number.MAX_SAFE_INTEGER;

// Get one page of a run's stored trace, also of a running run.
export async function getAgentTracePage(
  runId: string,
  query: AgentTraceQuery,
  signal?: AbortSignal,
): Promise<ThinkingLogResponse> {
  const params = new URLSearchParams();
  for (const [name, value] of Object.entries(query)) {
    if (value !== undefined && value !== '') params.set(name, String(value));
  }
  return fetchJSON<ThinkingLogResponse>(
    `${API_BASE}/agents/runs/${encodeURIComponent(runId)}/thinking?${params}`,
    { signal },
  );
}

// The most runs one outcomes request names.
export const AGENT_RUN_OUTCOMES_MAX = 100;

export interface AgentRunOutcomes {
  outcomes: AgentRunOutcome[];
  // The runs without a record.
  not_found: string[];
}

// What several runs left in the case, from one request: each run's
// verdicts, the analyst's decisions on its items and its top items.
export async function getAgentRunOutcomes(runIds: string[], signal?: AbortSignal): Promise<AgentRunOutcomes> {
  const params = new URLSearchParams();
  for (const runId of runIds) params.append('run_id', runId);
  return fetchJSON<AgentRunOutcomes>(`${API_BASE}/agents/run-outcomes?${params}`, { signal });
}

// Get progress for a run
export async function getAgentProgress(runId: string, signal?: AbortSignal): Promise<AgentProgress> {
  return fetchJSON<AgentProgress>(`${API_BASE}/agents/runs/${runId}/progress`, { signal });
}

// Types for thinking log
export interface ThinkingEntry {
  // The entry's place in the run's trace; absent from a live log.
  sequence?: number;
  timestamp: string;
  phase: string;
  kind?: string;
  summary: string;
  details?: string;
  event_id?: string;
  todo_id?: string;
  tool_name?: string;
  query?: string;
  result_count?: number;
  decision?: string;
  metadata?: Record<string, unknown>;
}

export interface ThinkingLogResponse {
  entries: ThinkingEntry[];
  count: number;
  // An answer from the stored trace also has these: the entries that match
  // its filters, whether matching entries come before and after the page,
  // and how many entries trace retention removed from the run.
  total?: number;
  more_before?: boolean;
  more_after?: boolean;
  trimmed_entries?: number;
}

export interface AgentProgress {
  control_state: string;
  total_discovered: number;
  processed: number;
  pending: number;
  skipped: number;
  failed: number;
  current_todo: string;
}

// Get agent configuration
export async function getAgentConfig(): Promise<AgentConfigResponse> {
  return fetchJSON<AgentConfigResponse>(`${API_BASE}/agents/config`);
}

export interface AgentConfigSaveResult {
  status: string;
  // Providers whose stored key the save removed because their base URL now
  // points to another scheme, host or port. Absent when there are none.
  cleared_api_keys?: string[];
}

// Save agent configuration
export async function saveAgentConfig(config: AgentConfig): Promise<AgentConfigSaveResult> {
  return fetchJSON<AgentConfigSaveResult>(`${API_BASE}/agents/config`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(config),
  });
}

// The answer of a connection test. A provider that cannot be reached, or that
// refuses the key or the model, is ok false with the reason.
export interface AgentConnectionTestResult {
  ok: boolean;
  error?: string;
  duration_ms: number;
}

// Send one short request without case data to a provider, with settings that
// are not saved. A blank key stands for the stored one of the same endpoint.
export async function testAgentConnection(
  provider: LLMProviderName,
  settings: ProviderConfig,
  signal?: AbortSignal,
): Promise<AgentConnectionTestResult> {
  return fetchJSON<AgentConnectionTestResult>(`${API_BASE}/agents/config/test`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ provider, settings }),
    signal,
  });
}

// List available scenarios
export async function listScenarios(): Promise<ScenariosResponse> {
  return fetchJSON<ScenariosResponse>(`${API_BASE}/agents/scenarios`);
}

// Load one scenario's editable YAML source.
export async function getScenario(path: string): Promise<ScenarioDocument> {
  const params = new URLSearchParams({ path });
  return fetchJSON<ScenarioDocument>(
    `${API_BASE}/agents/scenarios/content?${params}`,
    { cache: 'no-store' }
  );
}

// Validate and save one scenario's YAML source. baseHash is the hash of the
// content the editor loaded: the server answers 409 when the file changed
// since.
export async function saveScenario(path: string, content: string, baseHash?: string): Promise<ScenarioSaveResult> {
  const params = new URLSearchParams({ path });
  return fetchJSON<ScenarioSaveResult>(
    `${API_BASE}/agents/scenarios/content?${params}`,
    {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(baseHash ? { content, base_hash: baseHash } : { content }),
    }
  );
}
