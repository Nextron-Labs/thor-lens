package timeline

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"
)

// Event represents a normalized timeline event row.
// Each input audit record may produce multiple Events (one per timestamp).
type Event struct {
	// EventID is a stable deterministic ID for annotation linkage
	EventID string `json:"event_id" parquet:"event_id"`

	// ObjectID is the original record ID from the audit trail
	ObjectID string `json:"object_id" parquet:"object_id"`

	// Ts is the event timestamp used for timeline positioning
	Ts time.Time `json:"ts" parquet:"ts,timestamp(us)"`

	// TsPrecision indicates timestamp precision ("second" or "nanosecond")
	TsPrecision string `json:"ts_precision" parquet:"ts_precision"`

	// TimeKind indicates which timestamp field produced this event
	// e.g., "CREATED", "MODIFIED", "ACCESSED", "IMAGE_CREATED"
	TimeKind string `json:"time_kind" parquet:"time_kind"`

	// ObjectType is from object.type (34 possible kinds)
	ObjectType string `json:"object_type" parquet:"object_type"`

	// Title is a short summary for list view
	Title string `json:"title" parquet:"title"`

	// Entity is the primary entity (path, name, PID, etc.)
	Entity string `json:"entity" parquet:"entity"`

	// RawObject is the JSON blob of the object field
	RawObject string `json:"raw_object" parquet:"raw_object"`

	// RawReasons is the JSON blob of reasons (may be null/empty)
	RawReasons string `json:"raw_reasons" parquet:"raw_reasons"`

	// RawReferences is the JSON blob of references (may be null/empty)
	RawReferences string `json:"raw_references" parquet:"raw_references"`

	// Score is the calculated score from reasons (0-100), rounded to integer
	Score int `json:"score" parquet:"score"`
}

// GenerateEventID creates a stable deterministic event ID.
// Formula: sha256(caseName|objectID|objectType|timeKind|tsISO)[:16]
func GenerateEventID(caseName, objectID, objectType, timeKind string, ts time.Time) string {
	input := fmt.Sprintf("%s|%s|%s|%s|%s",
		caseName,
		objectID,
		objectType,
		timeKind,
		ts.UTC().Format(time.RFC3339),
	)
	hash := sha256.Sum256([]byte(input))
	return hex.EncodeToString(hash[:])[:16]
}

// TimestampCandidate represents a potential timestamp extracted from a record
type TimestampCandidate struct {
	// TimeKind is the name of the timestamp field (e.g., "CREATED", "MODIFIED")
	TimeKind string

	// Value is the parsed timestamp
	Value time.Time

	// Source indicates where this timestamp came from
	// e.g., "timestamps", "object.file_times", "object.created"
	Source string
}

