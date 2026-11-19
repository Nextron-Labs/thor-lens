package mcpclient

import (
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

const AnnotationGateScoreShadowV1 = "score-shadow-v1"

// AnnotationProvenance identifies the investigation branch responsible for an
// annotation. RunID and ScenarioID are required as a pair by the MCP server;
// the remaining fields explain the evidence relationship within that run.
type AnnotationProvenance struct {
	RunID            string   `json:"run_id,omitempty"`
	ScenarioID       string   `json:"scenario_id,omitempty"`
	SeedEventID      string   `json:"seed_event_id,omitempty"`
	ParentEventID    string   `json:"parent_event_id,omitempty"`
	Relationship     string   `json:"relationship,omitempty"`
	RelationType     string   `json:"relation_type,omitempty"`
	EvidenceEventIDs []string `json:"evidence_event_ids,omitempty"`
	CandidateFamily  string   `json:"candidate_family,omitempty"`
	Severity         string   `json:"severity,omitempty"`
	Disposition      string   `json:"disposition,omitempty"`
	GateVersion      string   `json:"gate_version,omitempty"`
	Reason           string   `json:"reason,omitempty"`
}

// Event represents a forensic event from the MCP server
type Event struct {
	EventID                string           `json:"event_id"`
	Timestamp              time.Time        `json:"ts"`
	TsPrecision            string           `json:"ts_precision"`
	ObjectType             string           `json:"object_type"`
	ObjectID               string           `json:"object_id"`
	TimeKind               string           `json:"time_kind"`
	ObservedAt             *time.Time       `json:"observed_at,omitempty"`
	TimeBasis              string           `json:"time_basis,omitempty"`
	Title                  string           `json:"title"`
	Entity                 string           `json:"entity"`
	Score                  float64          `json:"score"`
	Hostname               string           `json:"hostname,omitempty"`
	Level                  string           `json:"level,omitempty"`
	Module                 string           `json:"module,omitempty"`
	ScanID                 string           `json:"scan_id,omitempty"`
	RecordKind             string           `json:"record_kind,omitempty"`
	SourceFile             string           `json:"source_file,omitempty"`
	SourceLine             int64            `json:"source_line,omitempty"`
	ScanState              string           `json:"scan_state,omitempty"`
	ScanCompletionEvidence string           `json:"scan_completion_evidence,omitempty"`
	ScanCoverage           string           `json:"scan_coverage,omitempty"`
	ScanPopulationEligible *bool            `json:"scan_population_eligible,omitempty"`
	ScanFirstReceivedAt    *time.Time       `json:"scan_first_received_at,omitempty"`
	ScanLastReceivedAt     *time.Time       `json:"scan_last_received_at,omitempty"`
	Tags                   []Tag            `json:"tags,omitempty"`
	Bookmarked             bool             `json:"bookmarked,omitempty"`
	Comments               []Comment        `json:"comments,omitempty"`
	CaseDisposition        *CaseDisposition `json:"case_disposition,omitempty"`
	RawObject              string           `json:"raw_object,omitempty"`
	RawReasons             string           `json:"raw_reasons,omitempty"`
	RawReferences          string           `json:"raw_references,omitempty"`
	RawRecord              string           `json:"raw_record,omitempty"`
	MatchTypes             []string         `json:"match_types,omitempty"`
	Direct                 bool             `json:"direct,omitempty"`
	LineIndex              int64            `json:"line_index,omitempty"`
	Line                   string           `json:"line,omitempty"`
	LineOffset             int64            `json:"line_offset,omitempty"`
	LineDistance           int64            `json:"line_distance,omitempty"`
	Direction              string           `json:"direction,omitempty"`
	SharedOriginIDs        []string         `json:"shared_origin_ids,omitempty"`
}

// Tag represents a tag with category
type Tag struct {
	Name       string                `json:"name"`
	Category   string                `json:"category"`
	Provenance *AnnotationProvenance `json:"provenance,omitempty"`
}

// Comment represents a comment on an event
type Comment struct {
	ID         int64                 `json:"id"`
	Comment    string                `json:"comment"`
	Category   string                `json:"category"`
	CreatedAt  time.Time             `json:"created_at"`
	Provenance *AnnotationProvenance `json:"provenance,omitempty"`
}

// CaseDisposition is the current explicit human decision for an event. A
// dismissed disposition is enforced by the server independently of scenario
// annotation visibility.
type CaseDisposition struct {
	Disposition string    `json:"disposition"`
	Reason      string    `json:"reason,omitempty"`
	Note        string    `json:"note,omitempty"`
	Category    string    `json:"category"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// CaseInfo represents information about the current case
// TagList is a page of list_tags: tags with the number of events that carry
// them, the most used first, and the number of distinct tags in the case.
type TagList struct {
	Tags  []TagCount `json:"tags"`
	Total int        `json:"total_tags"`
}

// TagCount is a tag and the number of events that carry it.
type TagCount struct {
	Tag   string `json:"tag"`
	Count int64  `json:"count"`
}

type CaseInfo struct {
	CaseName                      string                  `json:"case_name"`
	SourceFile                    string                  `json:"source_file"`
	ImportTime                    time.Time               `json:"import_time"`
	ToolVersion                   string                  `json:"tool_version"`
	InputLines                    int64                   `json:"input_lines"`
	TimelineRows                  int64                   `json:"timeline_rows"`
	SourceRecords                 int64                   `json:"source_records"`
	TimelineTimedRows             int64                   `json:"timeline_timed_rows"`
	ObservationOnlyRows           int64                   `json:"observation_only_rows"`
	FullyUntimedRows              int64                   `json:"fully_untimed_rows"`
	AssessmentSourceRecords       int64                   `json:"assessment_source_records"`
	TimedAssessmentRecords        int64                   `json:"timed_assessment_records"`
	DetectionBearingSourceRecords int64                   `json:"detection_bearing_source_records"`
	MinTimestamp                  time.Time               `json:"min_ts"`
	MaxTimestamp                  time.Time               `json:"max_ts"`
	ObjectTypeCounts              map[string]int64        `json:"object_type_counts"`
	Ingestion                     *timeline.IngestionMeta `json:"ingestion,omitempty"`
	DataVersion                   uint64                  `json:"data_version"`
	PopulationContext             PopulationContext       `json:"population_context"`
}

// PopulationContext explains which scan populations can safely contribute
// negative evidence. Receiving, partial, and coverage-ineligible scans remain
// useful sources of positive findings, but do not belong in a completed-scan
// absence denominator.
type PopulationContext struct {
	DataVersion               uint64         `json:"data_version"`
	ObservedHosts             int            `json:"observed_hosts"`
	TrackedScans              int            `json:"tracked_scans"`
	ScanStates                map[string]int `json:"scan_states"`
	PopulationEligibleScans   int            `json:"population_eligible_scans"`
	PopulationIneligibleScans int            `json:"population_ineligible_scans"`
	DenominatorScope          string         `json:"denominator_scope"`
	Warning                   string         `json:"warning"`
}

// SearchParams defines parameters for searching events
type SearchParams struct {
	Query            string `json:"query,omitempty"`
	MinScore         int    `json:"min_score,omitempty"`
	MaxScore         *int   `json:"max_score,omitempty"`
	IncludeUntimed   bool   `json:"include_untimed,omitempty"`
	ObjectType       string `json:"object_type,omitempty"`
	TimeFrom         string `json:"from,omitempty"`
	TimeTo           string `json:"to,omitempty"`
	SortBy           string `json:"sort_by,omitempty"`
	SortDescending   bool   `json:"sort_descending,omitempty"`
	DataVersion      uint64 `json:"data_version,omitempty"`
	ExclusionVersion string `json:"exclusion_version,omitempty"`
	Limit            int    `json:"limit,omitempty"`
	Offset           int    `json:"offset,omitempty"`
}

// SearchEventsPage carries the query generation required for stable offset
// pagination while a live case may be publishing new data.
type SearchEventsPage struct {
	Events           []Event `json:"events"`
	HasMore          bool    `json:"has_more"`
	NextOffset       int     `json:"next_offset"`
	DataVersion      uint64  `json:"data_version"`
	ExclusionVersion string  `json:"exclusion_version"`
}

// HighScoreEventsResult is a bounded, score-ordered high-score query result.
// HasMore remains true when the server reports candidates beyond the requested
// overall cap. Pages is the number of MCP calls used to assemble the result.
type HighScoreEventsResult struct {
	Events  []Event
	HasMore bool
	Pages   int
}

// EventsAroundTimeResult is returned by get_events_around_time: the events of
// the window nearest to its center, up to the limit. Total counts every event
// in the window, and HasMore reports that Events leaves some of them out.
type EventsAroundTimeResult struct {
	Events  []Event `json:"events"`
	Total   int     `json:"total"`
	HasMore bool    `json:"has_more"`
}

// RelatedEventsResult is returned by find_related_events. Events holds the
// reference, entity and temporal matches in that order, each event once. Each
// group reports whether it left matches out, and Scope says where the groups
// were searched.
type RelatedEventsResult struct {
	Events           []Event             `json:"events"`
	Scope            RelatedEventsScope  `json:"scope"`
	ReferenceMatches RelatedEventMatches `json:"reference_matches"`
	EntityMatches    RelatedEventMatches `json:"entity_matches"`
	TemporalMatches  RelatedEventMatches `json:"temporal_matches"`
}

// RelatedEventMatches is one group of a find_related_events result. HasMore
// reports that the group found, or may have found, more matches than it
// lists. Reason says why a group is empty or was not searched, such as
// "result limit reached by reference matches" or "source event is untimed";
// Warning reports reference targets that were not searched.
type RelatedEventMatches struct {
	Events  []Event `json:"events"`
	HasMore bool    `json:"has_more"`
	Reason  string  `json:"reason,omitempty"`
	Warning string  `json:"warning,omitempty"`
}

// RelatedEventsScope says where find_related_events searched each group. Mode
// "source_scan" keeps the inferred matches in the pivot's scan (Hostname and
// ScanID); "case_legacy" searches the whole case because the pivot has no
// complete scan identity.
type RelatedEventsScope struct {
	Mode             string `json:"mode"`
	Hostname         string `json:"hostname,omitempty"`
	ScanID           string `json:"scan_id,omitempty"`
	ReferenceMatches string `json:"reference_matches"`
	EntityMatches    string `json:"entity_matches"`
	TemporalMatches  string `json:"temporal_matches"`
	Note             string `json:"note"`
}

// LogLinePivot describes the timed or untimed log-line event used as the center
// of a source-file line-index neighborhood.
type LogLinePivot struct {
	Event
	OriginIDs []string `json:"origin_ids"`
}

// LogLineNeighborhoodResult is returned by get_log_line_neighborhood. Events
// are ordered by line distance, then line index, then event ID.
type LogLineNeighborhoodResult struct {
	Pivot        LogLinePivot `json:"pivot"`
	Events       []Event      `json:"events"`
	Count        int          `json:"count"`
	Total        int          `json:"total"`
	HasMore      bool         `json:"has_more"`
	Radius       int          `json:"radius"`
	IncludePivot bool         `json:"include_pivot"`
	Ordering     string       `json:"ordering"`
}

// PopulationCondition is one condition of count_conditions as the engine
// writes it: exact values of event fields that must all match.
type PopulationCondition struct {
	Exact map[string]string `json:"exact"`
}

// ConditionCount is the count of one PopulationCondition. Matches counts the
// whole case; CompletedEligible counts the scans and hosts of the completed
// eligible denominator that match, the only ones whose non-matches are
// negative evidence.
type ConditionCount struct {
	Index   int `json:"index"`
	Matches struct {
		SourceRecords int64   `json:"source_records"`
		AffectedHosts int64   `json:"affected_hosts"`
		AffectedScans int64   `json:"affected_scans"`
		MaxScore      float64 `json:"max_score"`
	} `json:"matches"`
	CompletedEligible struct {
		MatchingScans int64 `json:"matching_scans"`
		MatchingHosts int64 `json:"matching_hosts"`
	} `json:"completed_eligible"`
}

// ConditionCounts is the reply of count_conditions: one count per condition,
// in the order given, against one denominator.
type ConditionCounts struct {
	Denominator struct {
		CompletedEligibleScans int64 `json:"completed_eligible_scans"`
		CompletedEligibleHosts int64 `json:"completed_eligible_hosts"`
	} `json:"denominator"`
	Conditions        []ConditionCount  `json:"conditions"`
	PopulationContext PopulationContext `json:"population_context"`
}
