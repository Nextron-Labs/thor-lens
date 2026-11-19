import type { CaseSummary, CaseWorkCounts } from '../api/types';
import { formatUtcDateTime } from './eventTime';
import { formatCount } from './format';

// How the stored cases can be ordered: the most recently opened first (cases
// never opened follow, the newest first), by name, the newest first, or the
// most records first.
export type CaseSort = 'opened' | 'name' | 'created' | 'records';

export const CASE_SORT_OPTIONS: ReadonlyArray<{ value: CaseSort; label: string }> = [
  { value: 'opened', label: 'Last opened' },
  { value: 'name', label: 'Name' },
  { value: 'created', label: 'Created' },
  { value: 'records', label: 'Records' },
];

// The time in milliseconds, or null for a missing or zero time: the server
// sends 0001-01-01 for a case without an import time.
function knownTime(value: string | undefined): number | null {
  if (!value) return null;
  const time = Date.parse(value);
  return Number.isNaN(time) || time <= 0 ? null : time;
}

// Newest first; an unknown time sorts last. 0 when both are equal or unknown.
function newestFirst(left: string | undefined, right: string | undefined): number {
  const leftTime = knownTime(left);
  const rightTime = knownTime(right);
  if (leftTime === rightTime) return 0;
  if (leftTime === null) return 1;
  if (rightTime === null) return -1;
  return rightTime - leftTime;
}

function byName(left: CaseSummary, right: CaseSummary): number {
  return left.name.localeCompare(right.name, undefined, { numeric: true, sensitivity: 'base' });
}

// The source records of a case. Metadata written before the importer counted
// them has only the input lines.
export function caseRecordCount(summary: CaseSummary): number {
  return summary.source_records ?? summary.input_lines ?? 0;
}

export function sortCases(cases: readonly CaseSummary[], sort: CaseSort): CaseSummary[] {
  const compare = (left: CaseSummary, right: CaseSummary): number => {
    switch (sort) {
      case 'name':
        return byName(left, right);
      case 'created':
        return newestFirst(left.import_time, right.import_time) || byName(left, right);
      case 'records':
        return caseRecordCount(right) - caseRecordCount(left) || byName(left, right);
      case 'opened':
        return newestFirst(left.last_opened, right.last_opened)
          || newestFirst(left.import_time, right.import_time)
          || byName(left, right);
    }
  };
  return [...cases].sort(compare);
}

// Whether the case's name, one of its hosts or one of its source files
// contains the query, ignoring case.
export function caseMatches(summary: CaseSummary, query: string): boolean {
  const needle = query.trim().toLowerCase();
  if (!needle) return true;
  return [summary.name, ...(summary.hostnames ?? []), ...(summary.source_files ?? [])]
    .some((value) => value.toLowerCase().includes(needle));
}

function countOf(count: number, singular: string, plural: string): string {
  return `${formatCount(count)} ${count === 1 ? singular : plural}`;
}

export function caseRecords(summary: CaseSummary): string {
  return countOf(caseRecordCount(summary), 'record', 'records');
}

function timeFact(label: string, value: string | undefined): string | null {
  return value && knownTime(value) !== null ? `${label} ${formatUtcDateTime(value, false)}` : null;
}

export function caseCreated(summary: CaseSummary): string | null {
  return timeFact('Created', summary.import_time);
}

export function caseLastOpened(summary: CaseSummary): string | null {
  return timeFact('Last opened', summary.last_opened);
}

// What every case card says, whether the case was imported or received: its
// records, its hosts when the metadata lists them, when it was created and,
// when the server knows, when it was last opened. Times are in UTC.
export function caseFacts(summary: CaseSummary): string[] {
  const hosts = summary.hostnames?.length ?? 0;
  return [
    caseRecords(summary),
    hosts > 0 ? countOf(hosts, 'host', 'hosts') : null,
    caseCreated(summary),
    caseLastOpened(summary),
  ].filter((fact): fact is string => fact !== null);
}

// The work saved in a case, one count each: what the delete-case dialog lists
// and the case card's annotation badge explains.
export function savedWorkFacts(work: CaseWorkCounts): string[] {
  return [
    countOf(work.tags, 'tag', 'tags'),
    countOf(work.comments, 'comment', 'comments'),
    countOf(work.verdicts, 'verdict', 'verdicts'),
    countOf(work.bookmarks, 'bookmark', 'bookmarks'),
    countOf(work.agent_runs, 'agent run', 'agent runs'),
  ];
}

// What an analyst or an agent left on the evidence of a case: its tags,
// comments, verdicts and bookmarks. An agent run is work too, but it may
// have annotated nothing.
export function caseAnnotationCount(work: CaseWorkCounts): number {
  return work.tags + work.comments + work.verdicts + work.bookmarks;
}

export interface CaseAnnotationStatus {
  // The badge of the case card, such as "1,204 annotations".
  label: string;
  // Nobody annotated the case and no agent ran on it.
  untouched: boolean;
  // What the count is made of, for the badge's tooltip.
  detail: string;
}

// Whether a case was worked on, as its card says it at a glance. Null when
// the server sent no counts: the case is open in a THOR Lens process, or its
// work could not be counted.
export function caseAnnotationStatus(summary: CaseSummary): CaseAnnotationStatus | null {
  const work = summary.saved_work;
  if (!work) return null;
  const annotations = caseAnnotationCount(work);
  const runs = work.agent_runs > 0 ? countOf(work.agent_runs, 'agent run', 'agent runs') : null;
  if (annotations === 0) {
    return {
      label: runs ? `No annotations · ${runs}` : 'No annotations',
      untouched: runs === null,
      detail: runs
        ? `No tags, comments, verdicts or bookmarks, but agents ran on this case: ${runs}.`
        : 'Nobody has tagged, commented, bookmarked or assessed anything in this case, and no agent has run on it.',
    };
  }
  return {
    label: countOf(annotations, 'annotation', 'annotations'),
    untouched: false,
    detail: savedWorkFacts(work).join(' · '),
  };
}
