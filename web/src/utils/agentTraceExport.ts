import { AGENT_TRACE_PAGE_MAX, getAgentTracePage, type ThinkingEntry } from '../api/agents';
import type { AgentRun } from '../api/types';
import { formatUtcDateTime } from './eventTime';

export interface WholeTrace {
  entries: ThinkingEntry[];
  // The entries trace retention removed from the run's stored trace.
  trimmedEntries: number;
}

// Reads a run's whole stored trace, oldest first, one page after the other.
// Retention bounds a trace, so this is a few requests at most.
export async function fetchWholeTrace(runId: string, signal?: AbortSignal): Promise<WholeTrace> {
  const entries: ThinkingEntry[] = [];
  let trimmedEntries = 0;
  let after = 0;
  for (;;) {
    const page = await getAgentTracePage(runId, { after, limit: AGENT_TRACE_PAGE_MAX }, signal);
    entries.push(...page.entries);
    trimmedEntries = page.trimmed_entries ?? 0;
    const last = page.entries[page.entries.length - 1]?.sequence;
    if (!page.more_after || last === undefined || last <= after) break;
    after = last;
  }
  return { entries, trimmedEntries };
}

// The trace as a JSON document: the run, when it was exported, and every
// entry as the API sends it.
export function traceAsJSON(run: AgentRun, trace: WholeTrace, exportedAt: Date): string {
  return `${JSON.stringify({
    run_id: run.run_id,
    scenario_name: run.scenario_name,
    status: run.status,
    exported_at: exportedAt.toISOString(),
    trimmed_entries: trace.trimmedEntries,
    entries: trace.entries,
  }, null, 2)}\n`;
}

// The trace as plain text: a header, then each entry with its full text.
export function traceAsText(run: AgentRun, trace: WholeTrace, exportedAt: Date): string {
  const lines = [
    `Investigation trace of run ${run.run_id}`,
    `Scenario: ${run.scenario_name}`,
    `Status: ${run.status}`,
    `Entries: ${trace.entries.length}`
      + (trace.trimmedEntries > 0 ? ` (retention removed ${trace.trimmedEntries} older entries)` : ''),
    `Exported: ${formatUtcDateTime(exportedAt.toISOString())}`,
  ];
  for (const entry of trace.entries) {
    const heading = [
      `#${entry.sequence ?? '?'}`,
      formatUtcDateTime(entry.timestamp),
      entry.kind ? `${entry.phase} / ${entry.kind}` : entry.phase,
      ...(entry.tool_name ? [entry.tool_name] : []),
      ...(entry.result_count !== undefined ? [`${entry.result_count} results`] : []),
    ].join('  ');
    lines.push('', heading, entry.summary);
    const fields: Array<[string, string | undefined]> = [
      ['Details', entry.details],
      ['Query', entry.query],
      ['Decision', entry.decision],
      ['Event', entry.event_id],
      ['Todo', entry.todo_id],
      ['Metadata', entry.metadata && Object.keys(entry.metadata).length > 0 ? JSON.stringify(entry.metadata) : undefined],
    ];
    for (const [label, value] of fields) {
      if (value) lines.push(`  ${label}: ${value}`);
    }
  }
  return `${lines.join('\n')}\n`;
}
