package mcpclient

import "time"

// Event represents a forensic event from the MCP server
type Event struct {
	EventID       string    `json:"event_id"`
	Timestamp     time.Time `json:"ts"`
	TsPrecision   string    `json:"ts_precision"`
	ObjectType    string    `json:"object_type"`
	ObjectID      string    `json:"object_id"`
	TimeKind      string    `json:"time_kind"`
	Title         string    `json:"title"`
	Entity        string    `json:"entity"`
	Score         float64   `json:"score"`
	Hostname      string    `json:"hostname,omitempty"`
	Level         string    `json:"level,omitempty"`
	Tags          []Tag     `json:"tags,omitempty"`
	Bookmarked    bool      `json:"bookmarked,omitempty"`
	Comments      []Comment `json:"comments,omitempty"`
	RawObject     string    `json:"raw_object,omitempty"`
	RawReasons    string    `json:"raw_reasons,omitempty"`
	RawReferences string    `json:"raw_references,omitempty"`
	RawRecord     string    `json:"raw_record,omitempty"`
	MatchTypes    []string  `json:"match_types,omitempty"`
	Direct        bool      `json:"direct,omitempty"`
}

// Tag represents a tag with category
type Tag struct {
	Name     string `json:"name"`
	Category string `json:"category"`
}

// Comment represents a comment on an event
type Comment struct {
	ID        int       `json:"id"`
	Comment   string    `json:"comment"`
	CreatedAt time.Time `json:"created_at"`
}

// CaseInfo represents information about the current case
type CaseInfo struct {
	CaseName         string         `json:"case_name"`
	SourceFile       string         `json:"source_file"`
	ImportTime       time.Time      `json:"import_time"`
	ToolVersion      string         `json:"tool_version"`
	InputLines       int            `json:"input_lines"`
	TimelineRows     int            `json:"timeline_rows"`
	MinTimestamp     time.Time      `json:"min_ts"`
	MaxTimestamp     time.Time      `json:"max_ts"`
	ObjectTypeCounts map[string]int `json:"object_type_counts"`
}

// SearchParams defines parameters for searching events
type SearchParams struct {
	Query      string `json:"query,omitempty"`
	MinScore   int    `json:"min_score,omitempty"`
	ObjectType string `json:"object_type,omitempty"`
	TimeFrom   string `json:"from,omitempty"`
	TimeTo     string `json:"to,omitempty"`
	Limit      int    `json:"limit,omitempty"`
	Offset     int    `json:"offset,omitempty"`
}

// HighScoreEventsResult is a bounded, score-ordered high-score query result.
// HasMore remains true when the server reports candidates beyond the requested
// overall cap. Pages is the number of MCP calls used to assemble the result.
type HighScoreEventsResult struct {
	Events  []Event
	HasMore bool
	Pages   int
}
