import type { AgentRun, AgentRunLimits, ScenarioInfo } from '../api/types';

export function formatCount(value: number): string {
  return value.toLocaleString('en-US');
}

// 3446910 → "3.4 M", 950000 → "950 k".
export function formatTokenCount(tokens: number): string {
  if (tokens >= 1_000_000) return `${(tokens / 1_000_000).toFixed(1)} M`;
  if (tokens >= 1_000) return `${Math.round(tokens / 1_000)} k`;
  return String(Math.round(tokens));
}

// 64800 → "18 h", 5400 → "1 h 30 min", 1800 → "30 min".
export function formatRuntimeLimit(seconds: number): string {
  const minutes = Math.floor(Math.max(0, seconds) / 60);
  const hours = Math.floor(minutes / 60);
  const rest = minutes % 60;
  if (hours === 0) return `${rest} min`;
  return rest === 0 ? `${hours} h` : `${hours} h ${rest} min`;
}

export function limitsText(limits: AgentRunLimits): string {
  return [
    formatRuntimeLimit(limits.max_runtime_seconds),
    `${formatCount(limits.max_llm_calls)} LLM calls`,
    `${formatCount(limits.max_actions)} actions`,
    `${formatCount(limits.max_steps)} steps`,
    `depth ${limits.max_depth}`,
  ].join(' · ');
}

// The case's runs of the scenario that ran to their own end and used tokens:
// completed or partial ones. A cancelled or failed run says little about a
// whole run. Runs recorded without a scenario id match by name.
export function pastRunsOf(scenario: ScenarioInfo, runs: AgentRun[]): AgentRun[] {
  return runs.filter((run) => {
    const sameScenario = run.scenario_id && scenario.id
      ? run.scenario_id === scenario.id
      : run.scenario_name === scenario.name;
    return sameScenario
      && (run.status === 'completed' || run.status === 'partial')
      && (run.stats?.total_tokens ?? 0) > 0;
  });
}

function median(values: number[]): number {
  const sorted = [...values].sort((left, right) => left - right);
  const middle = Math.floor(sorted.length / 2);
  return sorted.length % 2 === 1 ? sorted[middle] : (sorted[middle - 1] + sorted[middle]) / 2;
}

export interface CostEstimate {
  // Typical tokens of a run, from the case's past runs; null without any.
  tokens: number | null;
  text: string;
}

// A cost guide for one run of the scenario on this case. The token figure
// is the median of the past runs of the scenario here, with their range;
// without past runs there is no figure, only the limits that end a run.
export function costEstimate(scenario: ScenarioInfo, runs: AgentRun[]): CostEstimate {
  const limits = scenario.effective_limits;
  const past = pastRunsOf(scenario, runs);
  if (past.length === 0) {
    const stop = limits
      ? ` A run stops after ${formatCount(limits.max_llm_calls)} LLM calls or ${formatRuntimeLimit(limits.max_runtime_seconds)}.`
      : '';
    return { tokens: null, text: `No past runs of this scenario on this case, so there is no token estimate.${stop}` };
  }
  const tokens = past.map((run) => run.stats?.total_tokens ?? 0);
  const calls = past.map((run) => run.stats?.llm_calls ?? 0);
  const typical = median(tokens);
  const range = past.length > 1
    ? ` (${formatTokenCount(Math.min(...tokens))}–${formatTokenCount(Math.max(...tokens))})`
    : '';
  const runsText = past.length === 1 ? '1 past run' : `${past.length} past runs`;
  let text = `Estimate: about ${formatTokenCount(typical)} tokens${range} and ${formatCount(Math.round(median(calls)))} LLM calls per run, from ${runsText} of this scenario on this case.`;
  const atLimit = past.filter((run) => run.limits && (run.stats?.llm_calls ?? 0) >= run.limits.max_llm_calls).length;
  if (atLimit > 0) {
    text += past.length === 1
      ? ' It stopped at the LLM call limit.'
      : ` ${atLimit} of them stopped at the LLM call limit.`;
  }
  return { tokens: typical, text };
}
