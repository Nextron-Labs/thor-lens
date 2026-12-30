import type { AnnotationCategory, CaseLane, RuleRef, ScanState } from '../api/types';
import type { ViewMode } from '../App';
import { DEFAULT_FILTERS, type Filters } from '../hooks/useTimelineFilters';
import { DEFAULT_OPERATIONS_TAB, OPERATIONS_TABS, type OperationsTab } from './operationsTabs';

// What the address of an open case holds, in its query string on `/`: the
// case, the view, the event whose details are shown, the Case lane, the
// section of Operations and the Timeline's filters. A reload restores it and a copied link opens it. Other
// state (the order, the histogram, column widths, the inspected references,
// drafts) stays with the browser or the page. docs/timeline-ui.md describes
// it for analysts.
export interface UrlState {
  caseName: string | null;
  view: ViewMode | null;
  eventId: string | null;
  lane: CaseLane | null;
  // The open section of the Operations view.
  operationsTab: OperationsTab | null;
  // The section, a tree or a list, and the system the System view shows.
  systemSection: string | null;
  systemKey: string | null;
  // The rule the Rules view shows, and the host it is narrowed to.
  rule: RuleRef | null;
  ruleHost: string | null;
  filters: Filters;
  // Show full case: the Timeline includes the outliers.
  fullCase: boolean;
}

export const DEFAULT_CASE_LANE: CaseLane = 'actionable';

const VIEWS: readonly ViewMode[] = ['timeline', 'case', 'system', 'rules', 'agents', 'operations'];
const VIEW_LABELS: Record<ViewMode, string> = {
  timeline: 'Timeline',
  case: 'Case',
  system: 'System',
  rules: 'Rules',
  agents: 'Agents',
  operations: 'Operations',
};
// The ID of a tree or a list of the System view; the server knows the lists.
const SYSTEM_SECTION = /^[a-z][a-z-]{0,39}$/;
export const DEFAULT_SYSTEM_SECTION = 'processes';
const LANES: readonly CaseLane[] = ['actionable', 'needs_review', 'ai_cleared', 'dismissed'];
const CATEGORIES: readonly AnnotationCategory[] = ['human', 'agent'];
const SCAN_STATES: readonly ScanState[] = ['receiving', 'complete', 'partial', 'unknown'];
// The server's event IDs, and the forms of a time bound it accepts
// (internal/timeline/query_time.go), in the years it can store.
const EVENT_ID = /^[0-9a-f]{16}$/;
const TIME_BOUND = /^(\d{4})-(\d{2})-(\d{2})(?:T(\d{2}):(\d{2}):(\d{2})(?:\.\d{1,9})?(Z|[+-]\d{2}:\d{2})?)?$/;
const FIRST_YEAR = 1678;
const LAST_YEAR = 2261;

// The filters that hold a list, one parameter per value; the include or
// exclude modes; the annotation authors.
const LIST_PARAMS = [
  ['type', 'selectedTypes'],
  ['time_kind', 'selectedTimeKinds'],
  ['time_basis', 'selectedTimeBases'],
  ['record_kind', 'selectedRecordKinds'],
  ['tag', 'selectedTags'],
  ['host', 'selectedHostnames'],
] as const;
const MODE_PARAMS = [
  ['type_mode', 'objectTypeMode'],
  ['time_kind_mode', 'timeKindMode'],
  ['time_basis_mode', 'timeBasisMode'],
] as const;
const AUTHOR_PARAMS = [
  ['bookmarked_by', 'bookmarkedBy'],
  ['tagged_by', 'taggedBy'],
  ['commented_by', 'commentedBy'],
] as const;

function oneOf<T extends string>(values: readonly T[], value: string | null): T | null {
  return values.includes(value as T) ? value as T : null;
}

function allOf<T extends string>(values: readonly T[], params: URLSearchParams, name: string): T[] {
  return [...new Set(params.getAll(name))].filter((value): value is T => values.includes(value as T));
}

// The moment a time bound names, or null when it names none.
function boundTime(value: string | null): number | null {
  const match = value?.match(TIME_BOUND);
  if (!value || !match) return null;
  const [year, month, day, hour = 0, minute = 0, second = 0] = match.slice(1, 7).map((part) => Number(part ?? 0));
  const date = new Date(Date.UTC(year, month - 1, day));
  if (
    year < FIRST_YEAR || year > LAST_YEAR
    || date.getUTCMonth() !== month - 1 || date.getUTCDate() !== day
    || hour > 23 || minute > 59 || second > 59
  ) {
    return null;
  }
  return new Date(value.length === 10 ? `${value}T00:00:00Z` : match[7] ? value : `${value}Z`).getTime();
}

function minScore(value: string | null): number {
  if (!value || !/^\d{1,3}$/.test(value)) return DEFAULT_FILTERS.minScore;
  const score = Number(value);
  return score <= 100 ? score : DEFAULT_FILTERS.minScore;
}

// Reads an address's query string. A parameter it does not know, or a value
// it cannot use, leaves that part at its default.
export function parseUrlState(search: string): UrlState {
  const params = new URLSearchParams(search);
  const filters: Filters = { ...DEFAULT_FILTERS, search: params.get('q') ?? DEFAULT_FILTERS.search };
  for (const [name, key] of LIST_PARAMS) {
    filters[key] = [...new Set(params.getAll(name))].filter(Boolean);
  }
  for (const [name, key] of MODE_PARAMS) {
    filters[key] = params.get(name) === 'exclude' ? 'exclude' : 'include';
  }
  for (const [name, key] of AUTHOR_PARAMS) {
    filters[key] = allOf(CATEGORIES, params, name);
  }
  filters.tagLogic = params.get('tag_logic') === 'and' ? 'and' : 'or';
  filters.detectionBearing = params.get('detection') === '1';
  filters.minScore = minScore(params.get('min_score'));
  filters.selectedScanStates = allOf(SCAN_STATES, params, 'scan_state');
  const from = params.get('from');
  const to = params.get('to');
  const fromTime = boundTime(from);
  const toTime = boundTime(to);
  // A range that ends before it starts is no range.
  const ordered = fromTime === null || toTime === null || fromTime <= toTime;
  filters.from = ordered && fromTime !== null ? from : null;
  filters.to = ordered && toTime !== null ? to : null;
  const eventId = params.get('event');
  return {
    caseName: params.get('case') || null,
    view: oneOf(VIEWS, params.get('view')),
    eventId: eventId && EVENT_ID.test(eventId) ? eventId : null,
    lane: oneOf(LANES, params.get('lane')),
    operationsTab: oneOf(OPERATIONS_TABS, params.get('tab')),
    systemSection: SYSTEM_SECTION.test(params.get('section') ?? '') ? params.get('section') : null,
    systemKey: params.get('system') || null,
    rule: ruleParam(params),
    ruleHost: params.get('rule_host')?.trim() || null,
    filters,
    fullCase: params.get('full_case') === '1',
  };
}

// A rule as the address names it: rule, its name, and rule_kind, which a
// heuristic may leave out.
function ruleParam(params: URLSearchParams): RuleRef | null {
  const name = params.get('rule')?.trim();
  if (!name || name.length > 1024) return null;
  return { kind: params.get('rule_kind')?.trim() ?? '', name };
}

// The query-string parameters of the Timeline's filters, defaults left out,
// in a fixed order: equal filters give equal text.
export function filterParams(filters: Filters, fullCase: boolean): URLSearchParams {
  const params = new URLSearchParams();
  if (filters.search) params.set('q', filters.search);
  if (filters.minScore > 0) params.set('min_score', String(filters.minScore));
  if (filters.from) params.set('from', filters.from);
  if (filters.to) params.set('to', filters.to);
  for (const [name, key] of LIST_PARAMS) {
    filters[key].forEach((value) => params.append(name, value));
  }
  for (const [name, key] of MODE_PARAMS) {
    if (filters[key] === 'exclude') params.set(name, 'exclude');
  }
  if (filters.tagLogic === 'and') params.set('tag_logic', 'and');
  if (filters.detectionBearing) params.set('detection', '1');
  for (const [name, key] of AUTHOR_PARAMS) {
    filters[key].forEach((value) => params.append(name, value));
  }
  filters.selectedScanStates.forEach((value) => params.append('scan_state', value));
  if (fullCase) params.set('full_case', '1');
  return params;
}

// The query string of state, with its leading `?`.
export function formatUrlState(state: UrlState): string {
  const params = new URLSearchParams();
  if (state.caseName) params.set('case', state.caseName);
  if (state.view) params.set('view', state.view);
  if (state.eventId) params.set('event', state.eventId);
  if (state.lane && state.lane !== DEFAULT_CASE_LANE) params.set('lane', state.lane);
  if (state.view === 'operations' && state.operationsTab && state.operationsTab !== DEFAULT_OPERATIONS_TAB) {
    params.set('tab', state.operationsTab);
  }
  if (state.view === 'system') {
    if (state.systemSection && state.systemSection !== DEFAULT_SYSTEM_SECTION) params.set('section', state.systemSection);
    if (state.systemKey) params.set('system', state.systemKey);
  }
  if (state.view === 'rules') {
    if (state.rule) {
      if (state.rule.kind) params.set('rule_kind', state.rule.kind);
      params.set('rule', state.rule.name);
    }
    if (state.ruleHost) params.set('rule_host', state.ruleHost);
  }
  filterParams(state.filters, state.fullCase).forEach((value, name) => params.append(name, value));
  const text = params.toString();
  return text ? `?${text}` : '';
}

// The page title: the shown event, if any, then the view and the case, so
// that tabs and history entries can be told apart.
export function documentTitle(view: ViewMode, caseName: string, eventTitle?: string | null): string {
  return [eventTitle, VIEW_LABELS[view], caseName].filter(Boolean).join(' · ') + ' — THOR Lens';
}
