// Case metadata. /api/meta sends every key; a time bound, list or map that
// the case does not have is null.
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
  source_records?: number;
  timeline_timed_rows?: number;
  observation_only_rows?: number;
  fully_untimed_rows?: number;
  assessment_source_records?: number;
  timed_assessment_records?: number;
  detection_bearing_source_records?: number;
  // null for a case without timed events
  min_ts: string | null;
  max_ts: string | null;
  object_type_counts: Record<string, number>;
  source_object_type_counts?: Record<string, number> | null;
  record_kind_counts?: Record<string, number> | null;
  time_basis_counts?: Record<string, number> | null;
  source_files?: string[] | null;
  source_format?: string;
  hostnames?: string[] | null;
  skipped_files?: string[] | null;
  ingestion?: CaseIngestionMeta | null;
  data_version?: number;
}

export type IngestTransportState =
  | 'open'
  | 'receive_failed'
  | 'finalizing'
  | 'published'
  | 'finalization_failed';

export type ScanState = 'receiving' | 'complete' | 'partial' | 'unknown';

export type IngestCompletionEvidence = 'partial_unknown' | 'reported_complete';
export type IngestCoverageStatus = 'unknown' | 'count_consistent' | 'count_mismatch';
export type IngestHealth = 'healthy' | 'degraded' | 'failed';

// What a Thunderstorm service sent instead of the scan of a host: its own
// records, or the findings of the files one host submitted to it.
export type IngestScanKind = 'thunderstorm_service' | 'thunderstorm_collection';

export interface IngestScanSummary {
  scan_ref?: string;
  hostname?: string;
  scan_id?: string;
  // kind is absent for the scan of a host. service_hostname names, on a
  // collection, the host of the Thunderstorm service that scanned the files.
  kind?: IngestScanKind | string;
  service_hostname?: string;
  connected?: boolean;
  active_connections?: number;
  startup_observed_at?: string;
  startup_time_basis?: string;
  first_received_at?: string;
  last_received_at?: string;
  // The THOR module of the last record the receiver took for the scan.
  last_module?: string;
  // The modules THOR said it will run, in its order ("active_modules" of
  // its "Scan Information" record), those that have started and not yet
  // finished, and those that have finished. THOR runs its modules one after
  // another, so together they say how far a scan is.
  active_modules?: string[];
  running_modules?: string[];
  finished_modules?: string[];
  // "windows", "linux" or "macos", and the platform's name and version, as
  // THOR's "System Information" record names them; the THOR version of its
  // startup record. A scan whose records carry none has none.
  os_family?: string;
  os_name?: string;
  thor_version?: string;
  last_error_message?: string;
  last_error_at?: string;
  last_error_time_basis?: string;
  coverage?: IngestCoverageStatus;
  records?: number;
  assessments?: Record<string, number>;
  messages?: Record<string, number>;
  reported_assessments?: Record<string, number>;
  reported_messages?: Record<string, number>;
  finish_observed?: boolean;
  finish_observed_at?: string;
  finish_end_time?: string;
  completion_marker_count?: number;
  post_finish_records?: number;
  conflicting_finish?: boolean;
  population_eligible?: boolean;
  // The addresses of the first and last sender the receiver recorded for the
  // scan; several_peers is set once a record came from another address than
  // the first. rejected_frames counts the frames the receiver rejected on a
  // connection that carried the scan. File imports have none of them.
  first_peer?: string;
  last_peer?: string;
  several_peers?: boolean;
  rejected_frames?: number;
}

// An analyst's acknowledgement of the causes that degraded a receive
// session's health.
export interface IngestHealthAcknowledgement {
  acknowledged_at?: string;
  by?: string;
  client?: string;
  health?: IngestHealth;
  causes?: Record<string, number>;
}

export interface IngestScanRemovalPreview {
  scan: IngestScanSummary;
  removable: boolean;
  blocking_reason?: string;
  annotation_references?: number;
  affected_events?: number;
  confirmation_token?: string;
  expires_at?: string;
}

// The answer to a received scan's deletion. warning says that the scan left
// the case but some of its raw records could not be deleted.
export interface IngestScanRemovalResult {
  removed_scan?: IngestScanSummary;
  warning?: string;
}

export interface IngestFinalizeCleanupScan {
  scan_ref: string;
  confirmation_token: string;
}

export interface IngestSourceSummary {
  name?: string;
  hostname?: string;
  scan_id?: string;
  records?: number;
  bytes?: number;
  diagnostics?: number;
  fallback?: boolean;
  // Set once the source holds records that carry scan_id with a sample
  // counter appended, as a THOR 11 Thunderstorm service logs them.
  sample_scan_ids?: boolean;
}

// The THOR log of one received scan, as the receiver keeps it on disk.
export interface ReceivedLogInfo {
  file_name: string;
  hostname?: string;
  scan_id?: string;
  scan_ref?: string;
  records: number;
  bytes: number;
}

// GET /api/cases/{name}/received-logs. location is the folder of the logs
// below the cases directory.
export interface ReceivedLogsResponse {
  case_name: string;
  location: string;
  records: number;
  bytes: number;
  logs: ReceivedLogInfo[];
}

// One startup message of a scan, beside its system and scan information.
export interface ScanInitMessage {
  time?: string;
  level?: string;
  module?: string;
  message: string;
  fields?: Record<string, unknown>;
}

// GET /api/cases/{name}/received-logs/files/{file}/init: what a received scan
// said before its first module started. `system` and `scan` are THOR's
// "system information" and "THOR invocation information" objects as it sent
// them, so their fields depend on the THOR version and the platform; the
// server removes the values of secret arguments and the license hash.
export interface ScanInitResponse {
  file_name: string;
  hostname?: string;
  scan_id?: string;
  system?: Record<string, unknown>;
  scan?: Record<string, unknown>;
  disabled_components?: Record<string, unknown>;
  messages: ScanInitMessage[];
  more_messages?: boolean;
}

export interface CaseIngestionMeta {
  network_received?: boolean;
  transport?: string;
  session_id?: string;
  sessions?: number;
  connections_accepted?: number;
  denied_connections?: number;
  transport_errors?: number;
  lifecycle?: IngestTransportState;
  data_revision?: number;
  materialized_records?: number;
  health?: IngestHealth;
  completeness?: IngestCompletionEvidence;
  coverage?: IngestCoverageStatus;
  records?: number;
  bytes?: number;
  rejected?: number;
  diagnostics?: number;
  identified_scans?: number;
  reported_complete_scans?: number;
  population_eligible_scans?: number;
  unidentified_records?: number;
  first_received_at?: string;
  last_received_at?: string;
  finalization?: {
    status?: string;
    finalized_at?: string;
    allow_partial?: boolean;
  };
  sources?: IngestSourceSummary[];
  scans?: IngestScanSummary[];
  unattributed_frames?: number;
  health_causes?: Record<string, number>;
  health_acknowledgements?: IngestHealthAcknowledgement[];
}

// How far the live case has caught up with the received records. "retrying"
// means preparing received records failed; projection_error then explains it.
export type LiveProjectionStatus = 'waiting' | 'processing' | 'current' | 'retrying' | 'complete';

export interface NetworkIngestSnapshot {
  session_id?: string;
  case_name?: string;
  sessions?: number;
  connections_accepted?: number;
  lifecycle?: IngestTransportState;
  data_revision?: number;
  materialized_records?: number;
  transport?: 'receiving' | 'idle' | 'closed';
  completeness?: IngestCompletionEvidence;
  coverage?: IngestCoverageStatus;
  health?: IngestHealth;
  active_connections?: number;
  denied_connections?: number;
  transport_errors?: number;
  records?: number;
  rejected?: number;
  diagnostics?: number;
  bytes?: number;
  identified_scans?: number;
  reported_complete_scans?: number;
  population_eligible_scans?: number;
  unidentified_records?: number;
  first_received_at?: string;
  last_received_at?: string;
  finalized_at?: string;
  allow_partial?: boolean;
  error?: string;
  listen_address?: string;
  // GET /api/ingest always sends both lists. GET /api/app-state leaves them
  // out unless include=scans or include=sources asks for them.
  sources?: IngestSourceSummary[];
  scans?: IngestScanSummary[];
  case_available?: boolean;
  projection_status?: LiveProjectionStatus;
  projection_error?: string;
  // While preparing received records fails: the failures in a row, and when
  // the next retry is due (each retry waits twice as long, at most 30 s).
  projection_failures?: number;
  projection_retry_at?: string;
  // Connections refused because their source address held its share, the
  // connections that carried no record for a minute, and whether Stop
  // receiving stopped this open session.
  source_limit_refusals?: number;
  idle_connections?: number;
  receipt_stopped?: boolean;
  limits?: IngestReceiverLimits;
  // Rejected frames of connections that carried no scan: noise that changes
  // no scan. health_causes are the causes of a degraded health that no scan
  // carries, since the last acknowledgement.
  unattributed_frames?: number;
  health_causes?: Record<string, number>;
  health_acknowledgements?: IngestHealthAcknowledgement[];
}

// The receiver's limits on what senders store, and what they held back. A
// maximum of 0 is off. While paused, senders wait before their next frame.
export interface IngestReceiverLimits {
  max_scans?: number;
  max_scans_per_connection?: number;
  max_diagnostic_bytes?: number;
  max_session_bytes?: number;
  min_free_bytes?: number;
  refused_records?: number;
  unstored_diagnostics?: number;
  paused?: boolean;
  pause_reason?: string;
}

export interface NetworkIngestResponse {
  enabled: boolean;
  accepting?: boolean;
  case_automatic?: boolean;
  session_resumed?: boolean;
  display_address?: string;
  listen_address?: string;
  sender_address?: string;
  transport?: string;
  case_name?: string;
  allowed_sender_cidrs?: string[];
  log_timezone?: string;
  max_connections?: number;
  session?: NetworkIngestSnapshot;
}

export interface OperationsStorageVolume {
  total_bytes: number;
  free_bytes: number;
  available_bytes: number;
}

export interface OperationsResponse {
  case_name: string;
  case_storage_bytes: number;
  input_bytes: number;
  measured_at: string;
  observed_host_count?: number;
  host_count_basis?: 'metadata' | 'audit_environment';
  storage_volume?: OperationsStorageVolume;
}

// Server startup and browser-based import
export interface CaseSummary {
  name: string;
  hostnames?: string[];
  import_time?: string;
  input_lines?: number;
  timeline_rows?: number;
  source_records?: number;
  timeline_timed_rows?: number;
  observation_only_rows?: number;
  fully_untimed_rows?: number;
  assessment_source_records?: number;
  timed_assessment_records?: number;
  detection_bearing_source_records?: number;
  source_files?: string[];
  removal_token?: string;
  ingestion?: CaseIngestionMeta;
  // When a service last opened the case; only GET /api/cases sends it.
  last_opened?: string;
  // The tags, comments, verdicts, bookmarks and agent runs in the case; only
  // GET /api/cases sends it. Missing while a THOR Lens process has the case
  // open, when the work could not be counted, and from an older server.
  saved_work?: CaseWorkCounts;
}

// What the delete-case dialog shows besides the facts of the case card.
export interface CaseRemovalPreview {
  name: string;
  min_ts?: string;
  max_ts?: string;
  // The raw records the receiver kept for the case are deleted with it.
  receive_session?: boolean;
  // Another THOR Lens process has the case open: its work is not counted,
  // and the case cannot be deleted.
  open_elsewhere?: boolean;
  // Missing when the work could not be counted.
  saved_work?: CaseWorkCounts;
}

export interface CaseWorkCounts {
  tags: number;
  comments: number;
  verdicts: number;
  bookmarks: number;
  agent_runs: number;
}

export interface CaseSystemInfo {
  hostname: string;
  observed_at?: string;
  system?: {
    hostname?: string;
    domain?: string;
    platform?: Record<string, string>;
    system_type?: string;
    cpu_count?: number;
    memory?: number;
    uptime?: number;
    timezone?: string;
    language?: string;
    interfaces?: {
      name?: string;
      ip_address?: string;
      ipv6_address?: string;
      mac_address?: string;
    }[];
  };
  scan?: {
    scan_id?: string;
    versions?: Record<string, string>;
    user?: string;
    elevated?: boolean;
    active_modules?: string[];
    active_features?: string[];
    threads?: number;
    cpu_limit?: number;
    file_size_limit?: number;
    timeout?: number;
  };
}

export type ImportStatus = 'queued' | 'importing' | 'activating' | 'completed' | 'failed' | 'cancelled';

export interface ImportFileResult {
  file_name: string;
  format: string;
  input_lines: number;
  source_records?: number;
  timeline_rows: number;
  timeline_timed_rows?: number;
  observation_only_rows?: number;
  fully_untimed_rows?: number;
  assessment_source_records?: number;
  timed_assessment_records?: number;
  detection_bearing_source_records?: number;
  untimed_rows: number;
  unparsed: number;
}

export interface ImportResult {
  input_lines: number;
  source_records?: number;
  imported_normally: number;
  imported_with_warnings: number;
  unparsed: number;
  lost: number;
  timeline_rows: number;
  timeline_timed_rows?: number;
  observation_only_rows?: number;
  fully_untimed_rows?: number;
  assessment_source_records?: number;
  timed_assessment_records?: number;
  detection_bearing_source_records?: number;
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
  // Optional on newer servers. Keep file_name as the single-file fallback.
  file_names?: string[];
  current_file?: string;
  current_file_index?: number;
  file_count?: number;
  total_bytes: number;
  processed_bytes: number;
  input_lines: number;
  source_records?: number;
  timeline_rows: number;
  timeline_timed_rows?: number;
  observation_only_rows?: number;
  fully_untimed_rows?: number;
  assessment_source_records?: number;
  timed_assessment_records?: number;
  detection_bearing_source_records?: number;
  diagnostics: number;
  error?: string;
  result?: ImportResult;
  // Set once the import was asked to cancel. It may still complete: a cancel
  // that arrives after its case was created changes nothing.
  cancel_requested?: boolean;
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

export interface MCPInfo {
  enabled: boolean;
  available: boolean;
  endpoint: string;
  transport: string;
  local_only: boolean;
  authentication: string;
  server_name: string;
  version: string;
  tool_count: number;
  resource_count: number;
  active_case: string;
  // Optional on newer servers. The UI keeps the legacy active-case fallback
  // so it can still connect to older THOR Lens versions.
  binding_mode?: 'receiver' | 'manual';
  status_reason?:
    | 'waiting_for_first_batch'
    | 'waiting_for_service_case'
    | 'ready'
    | 'blocked_by_active_case'
    | 'blocked_by_active_import'
    | 'blocked_by_service_operation'
    | 'activation_failed'
    | 'deactivated';
  active_requests?: number;
  active_agent_runs?: number;
  // Opaque identity for the currently installed service-case runtime. It is
  // used as an If-Match precondition for safe deactivation across browser tabs.
  case_activation_id?: string;
}

// A release folder next to this one that holds cases, and the command that
// starts THOR Lens with them.
export interface CasesElsewhere {
  data_dir: string;
  cases: number;
  command: string;
}

export interface ServerAppState {
  mode: 'setup' | 'ready';
  // 'workstation' or 'service'; see utils/operatingMode.ts. Earlier services
  // report none.
  operating_mode?: string;
  // Without hostnames, source_files, ingestion.scans and ingestion.sources,
  // and ingestion below without session.scans and session.sources, unless
  // include on GET /api/app-state asks for them.
  active_case?: CaseSummary;
  active_import?: ImportJob;
  ingestion?: NetworkIngestResponse;
  mcp?: MCPInfo;
  // Changes whenever an exclusion filter of the active case is added or
  // removed, here, in another tab or over MCP.
  exclusion_filters_version?: string;
  // Only when the case list was empty at start, usually after an upgrade.
  cases_elsewhere?: CasesElsewhere[];
}

// UI configuration
export interface UIConfig {
  timeline_min_date: string;
  timeline_future_days: number;
}

// Event in list view
export type AnnotationCategory = 'human' | 'agent';

// Who added a tag to the events that carry it: an analyst, an agent, or both.
export type TagOrigin = AnnotationCategory | 'both';

// One tag of GET /api/tags?include=origin: the events that carry it, and how
// many of them an analyst and an agent tagged.
export interface TagOriginCounts {
  count: number;
  human: number;
  agent: number;
}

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
  observed_at?: string;
  time_basis?: string;
  module?: string;
  scan_id?: string;
  scan_state?: ScanState;
  scan_first_received_at?: string;
  scan_last_received_at?: string;
  record_kind?: string;
  source_file?: string;
  source_line?: number;
  tags?: string[];
  bookmarked?: boolean;
  bookmark_categories?: AnnotationCategory[];
  comment_count?: number;
}

// Full event detail
export interface EventDetail extends EventSummary {
  object_id: string;
  // The score THOR gave the event, present when a muted rule took part of
  // it away: score is then what the other reasons give.
  thor_score?: number;
  // Absent when the record has no such section.
  raw_object?: string;
  raw_reasons?: string;
  raw_references?: string;
  raw_record?: string;
  tag_details?: TagAnnotation[];
  bookmarks?: BookmarkAnnotation[];
  comments?: Comment[];
  ai_assessments?: AIAssessment[];
  // The analyst's current case decision, absent when none was ever recorded.
  case_disposition?: CaseDecisionState;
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
  hostname_counts?: Record<string, number>;
  max_score: number;
  // Latest timestamp inside the bucket after the filters.
  latest_ts?: string;
}

// Score bucket for score-based histogram
export interface ScoreBucket {
  bucket: string;
  max_score: number;
  sum_score: number;
  count: number;
  hostname_counts?: Record<string, number>;
  // Latest timestamp inside the bucket after the filters.
  latest_ts?: string;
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

// How a process relates to the process of the event its tree was asked for.
export type ProcessRelation = 'pivot' | 'ancestor' | 'child' | 'descendant' | 'sibling' | 'other';

// Where a node of a process tree comes from: a process THOR logged as its own
// object, a parent known from a child's parent_info, or an earlier ancestor
// known only by its image path in THOR's ancestor chain.
export type ProcessSource = 'object' | 'parent_info' | 'tree';

export interface ProcessTreeNode {
  // The node's position in the tree's nodes plus one.
  id: number;
  // Absent for a root.
  parent_id?: number;
  depth: number;
  relation: ProcessRelation;
  source: ProcessSource;
  pid?: number;
  // The parent PID THOR recorded, also when the tree does not link to it.
  parent_pid?: number;
  name?: string;
  image?: string;
  command?: string;
  owner?: string;
  created?: string;
  score: number;
  // Only a logged process has an event.
  event_id?: string;
  // The parent link rests on THOR's ancestor chain, not on a PID.
  parent_inferred?: boolean;
  child_count: number;
  // The logon session, such as Console or Services.
  session?: string;
  // The ports the process listens on, ascending.
  listen_ports?: number[];
  // The connections that name a remote address.
  remote_connections?: number;
  handle_count?: number;
  // What PE-Sieve reported for the process's memory.
  memory_findings?: number;
}

// GET /api/event/{id}/process-tree: the processes of the event's scan in tree
// order, a parent before its children.
export interface ProcessTreeResponse {
  event_id: string;
  pivot_node_id: number;
  // The key of the scan in GET /api/systems.
  scan_key: string;
  // The processes THOR logged; nodes also holds the unlogged ancestors.
  process_count: number;
  truncated: boolean;
  nodes: ProcessTreeNode[];
}

// One scan of one system: the unit whose processes, files and registry keys
// the System view shows as trees.
export interface SystemScan {
  // Names the scan among those of the case; ProcessTreeResponse.scan_key is
  // the key of a tree's scan.
  key: string;
  hostname?: string;
  scan_id?: string;
  // Set when host and scan ID do not identify the scan.
  source_file?: string;
  rows: number;
  max_score: number;
  process_count: number;
  // The process event with the highest score, which opens the scan's process
  // tree; absent for a scan without process objects.
  process_event_id?: string;
}

// GET /api/systems.
export interface SystemsResponse {
  systems: SystemScan[];
  truncated: boolean;
}

// The trees of a system besides its processes.
export type SystemTreeKind = 'files' | 'registry';
// The trees of the System view.
export type SystemTreeTab = 'processes' | SystemTreeKind;

// A list of the System view that a scan has objects for, such as its
// services.
export interface SystemSection {
  id: string;
  label: string;
  group: string;
  // The number of objects; absent for the network connections, which are
  // counted when the list is read.
  count?: number;
}

// GET /api/system-sections.
export interface SystemSectionsResponse {
  system: string;
  sections: SystemSection[];
}

export interface SystemListColumn {
  id: string;
  label: string;
  kind: 'text' | 'time' | 'number';
  // The value is an account or a file path, which lead to the other
  // sections of the system.
  link?: 'user' | 'path';
}

// One object of a list. cells holds the values of the list's columns as
// text, null for a value the object does not have.
export interface SystemListRow {
  event_id: string;
  score: number;
  object_type: string;
  cells: Array<string | null>;
}

// GET /api/system-list: a list of a scan, the highest score first.
export interface SystemListResponse {
  system: string;
  list: string;
  label: string;
  columns: SystemListColumn[];
  rows: SystemListRow[];
  // The rows before rows, and those of the whole list. truncated says that
  // rows follow, which a higher offset returns.
  offset: number;
  total: number;
  truncated: boolean;
}

// An entry of a file or registry tree: a folder, a file, a key or a value,
// as far as the log names it. An entry can be an object of its own and the
// parent of others.
export interface SystemTreeNode {
  // The entry's own name; in a search result, its whole path.
  name: string;
  // Names the entry in a request for its children.
  path: string;
  // The whole path as the log writes it.
  display_path: string;
  // The paths below the entry that the scan logged.
  descendants: number;
  // The objects THOR logged for the entry itself, their types, their highest
  // score and the event of the one with the highest score.
  objects: number;
  types?: string[];
  score: number;
  event_id?: string;
  // The highest score of the entry and everything below it.
  max_score: number;
  // A path of a file tree that other objects name while the log has neither
  // a file nor an MFT entry for it.
  referenced?: boolean;
  // The owner THOR recorded for the file or folder itself.
  owner?: string;
}

// GET /api/system-tree: the entries below a path, or what a search found.
export interface SystemTreeResponse {
  kind: SystemTreeKind;
  system: string;
  path: string;
  search?: string;
  nodes: SystemTreeNode[];
  // The entries before nodes, and those of the whole level or search.
  // truncated says that entries follow, which a higher offset returns.
  offset: number;
  total: number;
  truncated: boolean;
}

// GET /api/event/{id}/system-location: where an event is in the trees of its
// scan. kind is absent for an event that has no place in a tree.
export interface SystemLocation {
  system: string;
  kind?: SystemTreeTab;
  path?: string;
  display_path?: string;
}

export interface ProcessConnection {
  // LISTEN, ESTABLISHED or another state THOR recorded.
  status?: string;
  ip?: string;
  port?: number;
  remote_ip?: string;
  remote_port?: number;
  protocol?: string;
}

export interface ProcessHandle {
  name: string;
  type?: string;
  handle?: string;
}

// One count of the PE-Sieve report of a process.
export interface ProcessMemoryFinding {
  kind: string;
  count: number;
}

// A memory range THOR recorded for a process.
export interface ProcessMemorySection {
  // The mapped file, absent for memory without one.
  name?: string;
  address: number;
  size: number;
  // r, w and x, each a dash when not set.
  permissions: string;
  has_data?: boolean;
}

// The objects of one type that the same scan holds for the image of a
// process. event_id and title name the one with the highest score.
export interface ProcessRelatedGroup {
  object_type: string;
  objects: number;
  rows: number;
  max_score: number;
  event_id: string;
  title?: string;
}

// GET /api/event/{id}/process: what THOR recorded about a process beyond its
// place in the tree. The counts are those of the whole process when a list
// was cut.
export interface ProcessDetail {
  event_id: string;
  pid?: number;
  name?: string;
  image?: string;
  session?: string;
  // THOR's finding on the signature embedded in the image; absent when it
  // read no PE information.
  signed?: boolean;
  signers?: string[];
  company?: string;
  description?: string;
  md5?: string;
  sha1?: string;
  sha256?: string;
  // Listening sockets first.
  connections: ProcessConnection[];
  connection_count: number;
  handles: ProcessHandle[];
  handle_count: number;
  thread_count: number;
  // Whether the process has a PE-Sieve report, and its non-zero counts.
  memory_scanned: boolean;
  memory_findings: ProcessMemoryFinding[];
  sections: ProcessMemorySection[];
  section_count: number;
  related: ProcessRelatedGroup[];
}

export type CaseAnnotationType = 'assessment' | 'comment' | 'tag' | 'bookmark';

export type ThreatVerdict = 'malicious' | 'suspicious' | 'benign' | 'unknown';

export type CaseLane = 'actionable' | 'needs_review' | 'ai_cleared' | 'dismissed';

// Why a lane holds an event when its verdicts alone do not say it:
// benign_high_score is a benign AI verdict on an event in THOR's Warning band
// or higher, which waits in Needs review for the analyst.
export type CaseLaneReason = 'benign_high_score';

export type CaseLaneTotals = Record<CaseLane, number>;

export interface AIAssessment {
  id?: number;
  event_id: string;
  run_id?: string;
  scenario_id?: string;
  scenario_version?: string;
  verdict: ThreatVerdict;
  confidence: number;
  summary: string;
  evidence_event_ids?: string[];
  provider?: string;
  model?: string;
  worker_version?: string;
  schema_version?: number;
  dry_run?: boolean;
  assessed_at?: string;
  created_at?: string;
}

export type CaseDispositionReason =
  | 'not_relevant'
  | 'incorrect_ai_interpretation'
  | 'false_positive'
  | 'benign_expected'
  | 'duplicate'
  | 'out_of_scope'
  | 'other';

// An analyst's verdict that an event is malicious or suspicious.
export type CaseConfirmation = 'malicious' | 'suspicious';

// A decision PUT /api/event/{id}/case-disposition records.
export type CaseDecision =
  | { disposition: 'confirmed'; reason: CaseConfirmation; note?: string }
  | { disposition: 'dismissed'; reason: CaseDispositionReason; note?: string };

// The decision recorded for an event: 'active' once the analyst withdrew it.
export type CaseDecisionState = (CaseDecision | { disposition: 'active'; reason?: undefined; note?: undefined }) & {
  created_at?: string;
  updated_at?: string;
};

export interface CaseEvent extends EventSummary {
  object_id: string;
  tag_details?: TagAnnotation[];
  bookmarks?: BookmarkAnnotation[];
  comments?: Comment[];
  case_lane?: CaseLane;
  case_lane_reason?: CaseLaneReason;
  ai_assessments?: AIAssessment[];
  case_disposition?: CaseDecisionState;
}

export interface CaseEventsResponse {
  events: CaseEvent[];
  total: number;
  has_more: boolean;
  offset: number;
  lane_totals?: CaseLaneTotals;
  // Compatibility with servers predating lane totals.
  dismissed_total?: number;
}

export interface CaseEventsFilter {
  types?: CaseAnnotationType[];
  categories?: AnnotationCategory[];
  lane: CaseLane;
  // Only the events this agent run assessed or annotated.
  runId?: string;
  // Only the events this text matches, as the Timeline's search does.
  search?: string;
  // Only the events that score at least this much.
  minScore?: number;
  sortBy?: 'time' | 'score';
  sortDirection?: 'asc' | 'desc';
  limit?: number;
  offset?: number;
}

// One decision of POST /api/case-dispositions and the events it covers:
// active ends the current decision.
export type CaseDispositionDecision =
  | (CaseDecision & { event_ids: string[] })
  | { disposition: 'active'; event_ids: string[] };

// A timeline point a decision covered, and the decision it had before.
export interface CaseDecidedPoint {
  event_id: string;
  previous: CaseDecisionState | null;
  changed: boolean;
}

export interface CaseDispositionsResponse {
  // One per named event, in request order: the points of its source record.
  results: Array<{ event_id: string; points: CaseDecidedPoint[] }>;
  changed: number;
}

// Filtered counts response
export interface FilteredCounts {
  object_types: Record<string, number>;
  time_kinds: Record<string, number>;
  time_bases?: Record<string, number>;
  record_kinds?: Record<string, number>;
  hostnames?: Record<string, number>;
  scan_states?: Record<string, number>;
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
  timeBases?: string[];
  timeBasisMode?: 'include' | 'exclude';
  recordKinds?: string[];
  detectionBearing?: boolean;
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
  scanStates?: ScanState[];
  selectedEventId?: string;
  selectedEventTs?: string;
  sortBy?: 'timestamp' | 'observation' | 'score';
  sortDescending?: boolean;
  limit?: number;
  offset?: number;
}

// Exclusion filter for hiding events. Both filter types match the same way:
// the type says whether the pattern came from an entity or its folder.
export interface ExclusionFilter {
  id: number;
  pattern: string;
  filter_type: 'entity' | 'path';
  created_at: string;
  // Who saved it: the analyst in the web UI, an agent over MCP, or unknown
  // for a filter saved before THOR Lens recorded it (it counts as the
  // analyst's).
  origin?: 'analyst' | 'agent' | 'unknown';
  // 'web', or the name the MCP client gave.
  client?: string;
  // The run provenance an agent gave.
  run_id?: string;
  scenario_id?: string;
}

// The timeline rows that an exclusion pattern, or the saved filters together,
// hide over the whole case, regardless of the other filters.
export interface ExclusionMatches {
  hidden_events: number;
  total_events: number;
  // The highest score among the hidden rows; null when none is hidden.
  hidden_max_score: number | null;
  count_basis: 'timeline_rows';
}

// Agent types
export interface AgentRun {
  run_id: string;
  // The id of the scenario; absent from runs recorded without one.
  scenario_id?: string;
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
  stats?: AgentStats;
  steps?: AgentStep[];
  // The entries trace retention removed from the run's stored trace.
  trace_entries_trimmed?: number;
}

export interface AgentRunLimits {
  max_runtime_seconds: number;
  max_llm_calls: number;
  // Input plus output tokens; absent for runs recorded before runs had a token budget.
  max_llm_tokens?: number;
  max_actions: number;
  max_steps: number;
  max_depth: number;
}

// GET /api/agents/runs/{id}/outcome: what a run left in the case.
export interface AgentRunOutcome {
  run_id: string;
  // The run's assessments that were not undone, by verdict.
  verdicts: Record<'malicious' | 'suspicious' | 'benign' | 'unknown', number>;
  // Events that still carry a tag, comment or bookmark of the run.
  annotated_events: number;
  // The run's timeline points in the Case view.
  case_events: number;
  decisions: { open: number; confirmed: number; dismissed: number };
  // Up to three items the analyst did not dismiss, the most severe first.
  top: AgentRunOutcomeItem[];
}

export interface AgentRunOutcomeItem {
  event_id: string;
  title: string;
  score: number;
  // Absent when the run annotated the event without a verdict.
  verdict?: 'malicious' | 'suspicious' | 'unknown';
  confirmed?: boolean;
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
    openai_compatible: ProviderConfig;
    gemini: ProviderConfig;
  };
  llm: LLMConfig;
  default_limits: DefaultLimitsConfig;
  safety: SafetyConfig;
}

// GET /api/agents/config. load_error is set when the stored file exists but
// does not load: the settings are then the fallback, and saving replaces the
// file. Saves reject it, because it is not a setting.
export interface AgentConfigResponse extends AgentConfig {
  load_error?: string;
}

export type LLMProviderName = 'openai' | 'anthropic' | 'openrouter' | 'ollama' | 'openai_compatible';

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
  // Whether a key is stored: GET /api/agents/config never returns the key. A
  // save with has_key false and no api_key removes the stored key.
  has_key?: boolean;
}

export interface DefaultLimitsConfig {
  max_events_per_expansion: number;
  max_context_tokens: number;
}

export interface SafetyConfig {
  /** Deprecated and ignored by the server: cloud providers no longer need approval. */
  require_cloud_explicit?: boolean;
  redaction: RedactionConfig;
}

export interface RedactionConfig {
  strip_hostnames: boolean;
  strip_usernames: boolean;
  strip_paths: boolean;
  strip_ips: boolean;
}

// Limits a scenario file declares. Missing, zero, or negative values use the
// runtime default (scenarios/README.md, "Limits").
export interface ScenarioLimits {
  max_total_actions: number;
  max_runtime?: string;
  max_steps?: number;
  max_todos?: number;
  max_llm_calls?: number;
  max_llm_tokens?: number;
  max_depth?: number;
  skip_pattern_threshold?: number;
}

export type ScenarioAnnotationContext = 'all' | 'human_only' | 'none';

export interface ScenarioInfo {
  // The scenario's id, which its runs record as scenario_id.
  id?: string;
  path: string;
  name: string;
  description: string;
  version: string;
  steps: number;
  goal_count: number;
  // Effective value: "all" when the file omits it.
  annotation_context: ScenarioAnnotationContext;
  // Absent when the file has no limits section.
  limits?: ScenarioLimits;
  // The budget a run starts with: the declared limits, and the runtime
  // defaults for the others.
  effective_limits?: AgentRunLimits;
  // The scenario investigates one event: it starts in the details of an
  // event, not in Start Agent.
  starts_from_event?: boolean;
}

// What an AI investigation that starts from an event searches the case for
// besides the event itself.
export type EventInvestigationDimensionId = 'folder' | 'user' | 'rule';

export interface EventInvestigationDimension {
  id: EventInvestigationDimensionId;
  label: string;
  // The text the dimension searches the case for; absent when the event has
  // nothing for it.
  value?: string;
  available: boolean;
}

// GET /api/event/{id}/investigation: what an investigation of the event
// would do, before it is started.
export interface EventInvestigation {
  event_id: string;
  scenario_path: string;
  // Whether the service can start it; reason says why not.
  available: boolean;
  reason?: string;
  dimensions: EventInvestigationDimension[];
  // The most events each dimension contributes.
  quota: number;
}

export interface ScenariosResponse {
  scenarios: ScenarioInfo[];
  directory: string;
  count: number;
  errors?: string[]; // Validation and loading errors
  // The runs that may be active at once (serve --max-agent-runs), which is
  // also the most scenarios one batch may name.
  max_active_runs?: number;
}

export interface ScenarioDocument {
  path: string;
  content: string;
  // Identifies the content; a save sends it back as base_hash. Absent from
  // servers that predate the check.
  hash?: string;
}

// PUT /api/agents/scenarios/content. backup names the copy the save kept of
// a built-in scenario it replaced, relative to the scenario directory.
export interface ScenarioSaveResult {
  status: string;
  hash?: string;
  backup?: { path: string; kept: number };
}

// A rule or heuristic of THOR that the case leaves out of its scores. The
// events that carry it keep it; it no longer counts towards their score.
export interface MutedReason {
  id: number;
  // Such as "Sigma Rule" or "Internal Heuristic".
  kind: string;
  // The name of the rule, or the summary of a reason that has no rule.
  name: string;
  // The one host it is muted on, as its log names it; absent for a rule
  // muted in the whole case.
  host?: string;
  created_at: string;
}

// GET /api/muted-reasons, and the answer to every change of the list.
export interface MutedReasonsResponse {
  reasons: MutedReason[];
  // The case shows THOR's own scores while it keeps the list.
  paused: boolean;
}

// One rule or heuristic that gave events of the case a score.
export interface ReasonRule {
  kind: string;
  name: string;
  // The timeline rows, objects and hosts that carry it, and its highest
  // score.
  events: number;
  objects: number;
  hosts: number;
  max_score: number;
  // Its ID on the list of muted reasons; absent for a rule that counts.
  muted_id?: number;
}

// GET /api/reason-rules: where the scores of the case come from.
export interface ReasonRulesResponse {
  // The rules that reach most objects, and every muted one.
  rules: ReasonRule[];
  total: number;
  truncated: boolean;
  // The objects THOR gave a score, the objects that have one without the
  // muted rules, and the highest score of THOR among the events without one.
  thor_scored_objects: number;
  scored_objects: number;
  muted_max_score: number;
}

// The objects of a rule by the band of a score (see THOR_SCORE_BANDS); low
// counts the scores from 1 to 20, which Lens draws as none.
export interface RuleBands {
  alert: number;
  warning: number;
  notice: number;
  info: number;
  low: number;
}

// A host of the case: key as the server compares hosts (trimmed, lower
// case), host as its log names it.
export interface RuleHost {
  key: string;
  host: string;
  objects: number;
}

// A rule by its kind and name, or a heuristic by its summary.
export interface RuleRef {
  kind: string;
  name: string;
}

// One rule or heuristic of the Rules view. An object is an object on one
// host; every count is made on THOR's scores.
export interface Rule {
  kind: string;
  name: string;
  objects: number;
  rows: number;
  hosts: number;
  // The rule's own score: the highest where its objects differ, and the
  // lowest.
  score: number;
  score_min: number;
  // Its objects by THOR's score of the object.
  bands: RuleBands;
  // Its objects no other rule with a score matched.
  only_rule: number;
  // Its objects that have a score with the muted rules left out.
  scored: number;
  first_seen?: string;
  last_seen?: string;
  // The entries of the muted list for it: the whole case, single hosts.
  muted: MutedReason[];
}

// GET /api/rules.
export interface RulesResponse {
  rules: Rule[];
  truncated: boolean;
  objects: number;
  scored: number;
  hosts: RuleHost[];
  paused: boolean;
}

// One object a rule matched.
export interface RuleObject {
  // The row to open: the one with THOR's highest score.
  event_id: string;
  object_id: string;
  object_type: string;
  title: string;
  entity: string;
  host?: string;
  score: number;
  thor_score: number;
  rows: number;
  other_rules: RuleRef[];
  first_seen?: string;
  last_seen?: string;
}

// GET /api/rules/objects.
export interface RuleObjectsResponse {
  objects: RuleObject[];
  total: number;
  offset: number;
  has_more: boolean;
}

// What muting a rule (in the case, or on one host) would do to its objects.
export interface RuleImpact {
  host?: string;
  objects: number;
  // Objects that would have no score, by the band of their score now.
  loses: RuleBands;
  // Objects that keep a score: another rule matched them, or their reasons
  // do not explain THOR's score; lowered is how many of them get a lower one.
  keep_other: number;
  keep_unexplained: number;
  lowered: number;
  // Objects that have no score now already.
  unscored: number;
}

export interface RuleFolder {
  folder: string;
  objects: number;
}

export interface RuleCount extends RuleRef {
  objects: number;
}

export interface RuleTypeCount {
  type: string;
  objects: number;
}

// What a rule says about itself in THOR's log.
export interface RuleAbout {
  origin?: string;
  description?: string;
  author?: string;
  date?: string;
  id?: string;
  tags: string[];
  references: string[];
  false_positives: string[];
}

// GET /api/rules/detail.
export interface RuleDetail extends RuleRef {
  impact: RuleImpact;
  folders: RuleFolder[];
  with_path: number;
  without_path: RuleTypeCount[];
  types: RuleTypeCount[];
  hosts: RuleHost[];
  also_matched: RuleCount[];
  about: RuleAbout;
}
