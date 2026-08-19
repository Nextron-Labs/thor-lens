// Case metadata
export interface CaseMeta {
  case_name: string;
  source_file: string;
  import_time: string;
  tool_version: string;
  input_lines: number;
  normalized_lines?: number;
  fallback_lines?: number;
  parse_errors: number;
  timestamp_errors?: number;
  import_diagnostics?: number;
  parse_error_report?: string;
  timeline_rows: number;
  untimed_rows?: number;
  min_ts: string;
  max_ts: string;
  object_type_counts: Record<string, number>;
  source_files?: string[];
  source_format?: string;
  hostnames?: string[];
  skipped_files?: string[];
}

// Server startup and browser-based import
export interface CaseSummary {
  name: string;
  import_time?: string;
  input_lines?: number;
  timeline_rows?: number;
  source_files?: string[];
  removal_token?: string;
}

export type ImportStatus = 'queued' | 'importing' | 'activating' | 'completed' | 'failed';

export interface ImportFileResult {
  file_name: string;
  format: string;
  input_lines: number;
  timeline_rows: number;
  untimed_rows: number;
  unparsed: number;
}

export interface ImportResult {
  input_lines: number;
  imported_normally: number;
  imported_with_warnings: number;
  unparsed: number;
  lost: number;
  timeline_rows: number;
  untimed_rows: number;
  diagnostics: number;
  duration_ms: number;
  file_results: ImportFileResult[];
}

export interface ImportJob {
  id: string;
  status: ImportStatus;
  phase: string;
  case_name: string;
  file_name: string;
  total_bytes: number;
  processed_bytes: number;
  input_lines: number;
  timeline_rows: number;
  diagnostics: number;
  error?: string;
  result?: ImportResult;
}

export interface ImportDiagnostic {
  source_file: string;
  format: string;
  line: number;
  kind: string;
  error: string;
  preserved: boolean;
  fallback: boolean;
  event_id?: string;
  raw_sha256: string;
  raw_line: string;
  raw_truncated?: boolean;
}

export interface ImportDiagnosticsResponse {
  items: ImportDiagnostic[];
  total: number;
}

export interface ServerAppState {
  mode: 'setup' | 'ready';
  active_case?: CaseSummary;
  active_import?: ImportJob;
}

// UI configuration
export interface UIConfig {
  timeline_min_date: string;
  timeline_future_days: number;
}

// Event in list view
export type AnnotationCategory = 'human' | 'agent';

export interface EventSummary {
  event_id: string;
  ts: string;
  ts_precision: string;
  object_type: string;
  time_kind: string;
  title: string;
  entity: string;
  score: number;
  hostname?: string;
  level?: string;
  tags?: string[];
  bookmarked?: boolean;
  bookmark_categories?: AnnotationCategory[];
  comment_count?: number;
}

// Full event detail
export interface EventDetail extends EventSummary {
  object_id: string;
  raw_object: string;
  raw_reasons: string;
  raw_references: string;
  raw_record?: string;
  tag_details?: TagAnnotation[];
  bookmarks?: BookmarkAnnotation[];
  comments?: Comment[];
}

export interface TagAnnotation {
  name: string;
  category: AnnotationCategory;
  provenance?: AnnotationProvenance;
}

export interface BookmarkAnnotation {
  event_id: string;
  label: string;
  category: AnnotationCategory;
  created_at: string;
  provenance?: AnnotationProvenance;
}

// Comment on an event
export interface Comment {
  id: number;
  event_id: string;
  comment: string;
  category: AnnotationCategory;
  created_at: string;
  provenance?: AnnotationProvenance;
}

export interface AnnotationProvenance {
  run_id: string;
  scenario_id: string;
  seed_event_id?: string;
  parent_event_id?: string;
  relationship?: string;
  relation_type?: string;
  evidence_event_ids?: string[];
  candidate_family?: string;
  severity?: string;
  disposition?: string;
  gate_version?: string;
  reason?: string;
  metadata?: Record<string, unknown>;
}

// Time bucket for histogram
export interface TimeBucket {
  bucket: string;
  total: number;
  type_counts: Record<string, number>;
  max_score: number;
}

// Score bucket for score-based histogram
export interface ScoreBucket {
  bucket: string;
  max_score: number;
  sum_score: number;
  count: number;
}

// Events response with pagination info
export interface EventsResponse {
  events: EventSummary[];
  // Older servers do not include the exact filtered total.
  total?: number;
  hidden_by_time_range: number;
  has_more: boolean;
  offset: number;
  selected_event_matches?: boolean;
}

export interface ReferenceTargetMatch extends EventSummary {
  object_id: string;
}

export interface ReferenceTargetResponse {
  target_id: string;
  events: ReferenceTargetMatch[];
  has_more: boolean;
}

export type CaseAnnotationType = 'comment' | 'tag' | 'bookmark';

export type CaseDispositionReason =
  | 'not_relevant'
  | 'incorrect_ai_interpretation'
  | 'false_positive'
  | 'benign_expected'
  | 'duplicate'
  | 'out_of_scope'
  | 'other';

export interface CaseDisposition {
  disposition: 'dismissed';
  reason: CaseDispositionReason;
  note?: string;
  created_at?: string;
  updated_at?: string;
}

export interface CaseEvent extends EventSummary {
  object_id: string;
  tag_details?: TagAnnotation[];
  bookmarks?: BookmarkAnnotation[];
  comments?: Comment[];
  case_disposition?: CaseDisposition;
}

export interface CaseEventsResponse {
  events: CaseEvent[];
  total: number;
  has_more: boolean;
  offset: number;
  dismissed_total?: number;
}

export interface CaseEventsFilter {
  types?: CaseAnnotationType[];
  categories?: AnnotationCategory[];
  disposition?: 'active' | 'dismissed';
  sortDirection?: 'asc' | 'desc';
  limit?: number;
  offset?: number;
}

// Filtered counts response
export interface FilteredCounts {
  object_types: Record<string, number>;
  time_kinds: Record<string, number>;
}

// Filter parameters for events query
export interface EventsFilter {
  from?: string;
  to?: string;
  minDate?: string;
  maxDate?: string;
  includeUntimed?: boolean;
  objectType?: string;
  objectTypes?: string[];
  objectTypeMode?: 'include' | 'exclude';
  timeKinds?: string[];
  timeKindMode?: 'include' | 'exclude';
  search?: string;
  tags?: string[];
  tagLogic?: 'or' | 'and';
  bookmarkedBy?: AnnotationCategory[];
  taggedBy?: AnnotationCategory[];
  commentedBy?: AnnotationCategory[];
  minScore?: number;
  exclusionPatterns?: string[];
  hostname?: string;
  hostnames?: string[];
  selectedEventId?: string;
  selectedEventTs?: string;
  sortBy?: 'timestamp' | 'score';
  sortDescending?: boolean;
  limit?: number;
  offset?: number;
}

// Exclusion filter for hiding events
export interface ExclusionFilter {
  id: number;
  pattern: string;
  filter_type: 'entity' | 'path';
  created_at: string;
}

// Agent types
export interface AgentRun {
  run_id: string;
  scenario_name: string;
  scenario_path: string;
  llm_provider?: string;
  llm_model?: string;
  status: 'pending' | 'running' | 'completed' | 'partial' | 'failed' | 'cancelled';
  started_at: string;
  completed_at?: string;
  error_message?: string;
  dry_run: boolean;
  annotations_reverted_at?: string;
  annotation_revert_status?: 'completed' | 'partial';
  limits?: AgentRunLimits;
  current_step?: AgentStep;
  stats?: AgentStats;
  steps?: AgentStep[];
}

export interface AgentRunLimits {
  max_runtime_seconds: number;
  max_llm_calls: number;
  max_actions: number;
  max_steps: number;
  max_depth: number;
}

export interface AgentStep {
  step_index: number;
  step_name: string;
  step_type: string;
  status: 'pending' | 'running' | 'completed' | 'partial' | 'failed' | 'cancelled';
  started_at?: string;
  completed_at?: string;
  error_message?: string;
}

export interface AgentStats {
  events_analyzed: number;
  tags_applied: number;
  comments_added: number;
  bookmarks_set: number;
  llm_calls: number;
  http_requests?: number;
  input_tokens?: number;
  output_tokens?: number;
  total_tokens?: number;
  mcp_calls?: number;
  todos_processed?: number;
  todos_skipped?: number;
  todos_failed?: number;
  steps_taken?: number;
  max_depth_reached?: number;
}

export interface AgentConfig {
  default_provider: LLMProviderName | '';
  providers: {
    openai: ProviderConfig;
    anthropic: ProviderConfig;
    openrouter: ProviderConfig;
    ollama: ProviderConfig;
    gemini: ProviderConfig;
  };
  llm: LLMConfig;
  default_limits: DefaultLimitsConfig;
  safety: SafetyConfig;
}

export type LLMProviderName = 'openai' | 'anthropic' | 'openrouter' | 'ollama';

export interface LLMConfig {
  timeout_seconds: number;
  retry_attempts: number;
  structured_output_retries: number;
  max_output_tokens: number;
}

export interface ProviderConfig {
  enabled: boolean;
  api_key?: string;
  model: string;
  base_url?: string;
  cloud?: boolean;
}

export interface DefaultLimitsConfig {
  max_events_per_expansion: number;
  max_context_tokens: number;
}

export interface SafetyConfig {
  require_cloud_explicit: boolean;
  redaction: RedactionConfig;
}

export interface RedactionConfig {
  strip_hostnames: boolean;
  strip_usernames: boolean;
  strip_paths: boolean;
  strip_ips: boolean;
}

export interface ScenarioInfo {
  path: string;
  name: string;
  description: string;
  version: string;
  steps: number;
}

export interface ScenariosResponse {
  scenarios: ScenarioInfo[];
  directory: string;
  count: number;
  errors?: string[]; // Validation and loading errors
}

export interface ScenarioDocument {
  path: string;
  content: string;
}
