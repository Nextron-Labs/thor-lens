import type {
  AgentRun,
  AgentStats,
  AgentStep,
  AgentConfig,
  ScenarioDocument,
  ScenariosResponse,
} from './types';
import { fetchWithCaseBinding } from './client';

const API_BASE = '/api';

async function fetchJSON<T>(url: string, options?: RequestInit): Promise<T> {
  const res = await fetchWithCaseBinding(url, options);
  if (!res.ok) {
    let detail = `${res.status} ${res.statusText}`;
    try {
      const body = await res.json();
      if (body?.error) {
        detail = `${detail}: ${body.error}`;
      }
    } catch {
      // Ignore non-JSON error bodies.
    }
    throw new Error(`API error: ${detail}`);
  }
  return res.json();
}

async function fetchVoid(url: string, options?: RequestInit): Promise<void> {
  const res = await fetchWithCaseBinding(url, options);
  if (!res.ok) {
    let detail = `${res.status} ${res.statusText}`;
    try {
      const body = await res.json();
      if (body?.error) {
        detail = `${detail}: ${body.error}`;
      }
    } catch {
      // Ignore non-JSON error bodies.
    }
    throw new Error(`API error: ${detail}`);
  }
}

// List all agent runs
export async function listAgentRuns(statusFilter?: string): Promise<AgentRun[]> {
  const url = statusFilter
    ? `${API_BASE}/agents/runs?status=${statusFilter}`
    : `${API_BASE}/agents/runs`;
  return fetchJSON<AgentRun[]>(url);
}

// Get a single agent run
export async function getAgentRun(runId: string): Promise<AgentRun> {
  return fetchJSON<AgentRun>(`${API_BASE}/agents/runs/${runId}`);
}

// Start a single agent run
export async function startAgentRun(request: {
  scenario_path: string;
  dry_run?: boolean;
  max_actions?: number;
  config?: AgentConfig;
}): Promise<{ run_id: string }> {
  return fetchJSON<{ run_id: string }>(`${API_BASE}/agents/runs`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(request),
  });
}

// Start all scenarios sequentially (single agent)
export async function startAllScenarios(request: {
  dry_run?: boolean;
  max_actions?: number;
  config?: AgentConfig;
}): Promise<{ run_id: string }> {
  return fetchJSON<{ run_id: string }>(`${API_BASE}/agents/runs/all`, {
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
  config?: AgentConfig;
}): Promise<BatchRunsResult> {
  return fetchJSON<BatchRunsResult>(`${API_BASE}/agents/runs/batch`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(request),
  });
}

// Stop a running agent
export async function stopAgentRun(runId: string): Promise<void> {
  await fetchVoid(`${API_BASE}/agents/runs/${runId}/stop`, {
    method: 'POST',
  });
}

// Pause a running agent
export async function pauseAgentRun(runId: string): Promise<void> {
  await fetchVoid(`${API_BASE}/agents/runs/${runId}/pause`, {
    method: 'POST',
  });
}

// Resume a paused agent
export async function resumeAgentRun(runId: string): Promise<void> {
  await fetchVoid(`${API_BASE}/agents/runs/${runId}/resume`, {
    method: 'POST',
  });
}

// Delete an agent run
export async function deleteAgentRun(runId: string): Promise<void> {
  await fetchVoid(`${API_BASE}/agents/runs/${runId}`, {
    method: 'DELETE',
  });
}

export interface AgentAnnotationRevertResult {
  run_id: string;
  tags_removed: number;
  tags_preserved: number;
  comments_removed: number;
  bookmarks_removed: number;
  bookmarks_restored: number;
  bookmarks_preserved: number;
  skipped: number;
}

export async function revertAgentRunAnnotations(runId: string): Promise<{
  status: 'completed' | 'partial';
  result: AgentAnnotationRevertResult;
}> {
  return fetchJSON(`${API_BASE}/agents/runs/${runId}/revert-annotations`, {
    method: 'POST',
  });
}

// Get thinking log for a run
export async function getAgentThinking(runId: string, limit = 50): Promise<ThinkingLogResponse> {
  return fetchJSON<ThinkingLogResponse>(`${API_BASE}/agents/runs/${runId}/thinking?limit=${limit}`);
}

// Get progress for a run
export async function getAgentProgress(runId: string): Promise<AgentProgress> {
  return fetchJSON<AgentProgress>(`${API_BASE}/agents/runs/${runId}/progress`);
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

// Get steps for a run
export async function getAgentRunSteps(runId: string): Promise<AgentStep[]> {
  return fetchJSON<AgentStep[]>(`${API_BASE}/agents/runs/${runId}/steps`);
}

// Get statistics for a run
export async function getAgentRunStats(runId: string): Promise<AgentStats> {
  return fetchJSON<AgentStats>(`${API_BASE}/agents/runs/${runId}/stats`);
}

// Get agent configuration
export async function getAgentConfig(): Promise<AgentConfig> {
  return fetchJSON<AgentConfig>(`${API_BASE}/agents/config`);
}

// Save agent configuration
export async function saveAgentConfig(config: AgentConfig): Promise<void> {
  await fetchJSON<{ status: string }>(`${API_BASE}/agents/config`, {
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

// Validate and save one scenario's YAML source.
export async function saveScenario(path: string, content: string): Promise<void> {
  const params = new URLSearchParams({ path });
  await fetchJSON<{ status: string }>(
    `${API_BASE}/agents/scenarios/content?${params}`,
    {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ content }),
    }
  );
}
