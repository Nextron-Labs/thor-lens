// Case metadata
export interface CaseMeta {
  case_name: string;
  source_file: string;
  import_time: string;
  tool_version: string;
  input_lines: number;
  timeline_rows: number;
  min_ts: string;
  max_ts: string;
  object_type_counts: Record<string, number>;
}

// UI configuration
export interface UIConfig {
  timeline_min_date: string;
  timeline_future_days: number;
}

// Event in list view
export interface EventSummary {
  event_id: string;
  ts: string;
  object_type: string;
  time_kind: string;
  title: string;
  entity: string;
  score: number;
  tags?: string[];
  bookmarked?: boolean;
  comment_count?: number;
}

// Full event detail
export interface EventDetail extends EventSummary {
  object_id: string;
  raw_object: string;
  raw_reasons: string;
  raw_references: string;
  comments?: Comment[];
}

// Comment on an event
export interface Comment {
  id: number;
  event_id: string;
  comment: string;
  created_at: string;
}

// Time bucket for histogram
export interface TimeBucket {
  bucket: string;
  total: number;
  type_counts: Record<string, number>;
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
  total: number;
  hidden_by_time_range: number;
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
  objectType?: string;
  timeKinds?: string[];
  search?: string;
  tags?: string[];
  tagLogic?: 'or' | 'and';
  bookmarked?: boolean;
  tagged?: boolean;
  minScore?: number;
  exclusionPatterns?: string[];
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

