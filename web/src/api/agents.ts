import type {
  AgentRun,
  AgentRunOutcome,
  AgentConfig,
  AgentConfigResponse,
  ScenarioDocument,
  ScenarioSaveResult,
  ScenariosResponse,
} from './types';
import { fetchJSON, fetchOK } from './client';

const API_BASE = '/api';

// List all agent runs
export async function listAgentRuns(statusFilter?: string, signal?: AbortSignal): Promise<AgentRun[]> {
  const url = statusFilter
    ? `${API_BASE}/agents/runs?status=${statusFilter}`
    : `${API_BASE}/agents/runs`;
  return fetchJSON<AgentRun[]>(url, { signal });
}

// Get a single agent run
export async function getAgentRun(runId: string, signal?: AbortSignal): Promise<AgentRun> {
  return fetchJSON<AgentRun>(`${API_BASE}/agents/runs/${runId}`, { signal });
}

// Start a single agent run. A run uses the stored agent configuration; the
// server refuses a request that brings its own.
export async function startAgentRun(request: {
  scenario_path: string;
  dry_run?: boolean;
  max_actions?: number;
}): Promise<{ run_id: string }> {
  return fetchJSON<{ run_id: string }>(`${API_BASE}/agents/runs`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(request),
  });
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

// What a run left in the case: its verdicts, the analyst's decisions on its
// items and its top items.
export async function getAgentRunOutcome(runId: string, signal?: AbortSignal): Promise<AgentRunOutcome> {
  return fetchJSON<AgentRunOutcome>(`${API_BASE}/agents/runs/${runId}/outcome`, { signal });
}

// Get progress for a run
export async function getAgentProgress(runId: string, signal?: AbortSignal): Promise<AgentProgress> {
  return fetchJSON<AgentProgress>(`${API_BASE}/agents/runs/${runId}/progress`, { signal });
}

// Types for thinking log
export interface ThinkingEntry {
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
