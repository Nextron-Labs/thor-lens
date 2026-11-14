package timeline

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"
)

const (
	// UntimedTimeKind marks records that are searchable but cannot be placed on a timeline.
	UntimedTimeKind = "UNTIMED"

	// ExtractedLogTimeKind marks occurrence times parsed from the text of a log line.
	// It stays distinct from timestamps supplied by THOR or structured object fields.
	ExtractedLogTimeKind = "LOG_TIME_EXTRACTED"

	// UntimedTsPrecision marks the synthetic timestamp used for untimed records.
	UntimedTsPrecision = "none"

	// TimeBasisOccurrence marks timestamps that describe when the represented
	// activity happened (for example, an event-log occurrence time).
	TimeBasisOccurrence = "occurrence"

	// TimeBasisArtifact marks timestamps that describe the state or lifecycle
	// of an artifact (for example, file creation or modification times).
	TimeBasisArtifact = "artifact"

	// TimeBasisScheduled marks timestamps that describe planned activity (for
	// example, a scheduled task's next-run time).
	TimeBasisScheduled = "scheduled"

	// TimeBasisNone marks records that have no timestamp suitable for timeline
	// positioning. They may still have an ObservedAt scan timestamp.
	TimeBasisNone = "none"

	// WarningScore is the lowest score of THOR's Warning band; Alert and
	// Warning events score at least this much. The web interface defines the
	// same bands in web/src/utils/thorScore.ts.
	WarningScore = 60
)

// UntimedTimestamp returns the sentinel timestamp used for untimed records.
func UntimedTimestamp() time.Time {
	return time.Unix(0, 0).UTC()
}

// IsUntimedEvent reports whether an event came from a record without a usable timestamp.
func IsUntimedEvent(evt Event) bool {
	return evt.TimeKind == UntimedTimeKind || evt.TsPrecision == UntimedTsPrecision
}

// Event represents a normalized timeline event row.
// Each input audit record may produce multiple Events (one per timestamp).
type Event struct {
	// EventID is a stable deterministic ID for annotation linkage
	EventID string `json:"event_id" parquet:"event_id"`

	// ObjectID is the original record ID from the audit trail
	ObjectID string `json:"object_id" parquet:"object_id"`

	// Ts is the event timestamp used for timeline positioning.
	// Untimed records use UntimedTimestamp and TsPrecision "none".
	Ts time.Time `json:"ts" parquet:"ts,timestamp(ns)"`

	// TsPrecision indicates timestamp precision ("second", "nanosecond", or "none")
	TsPrecision string `json:"ts_precision" parquet:"ts_precision"`

	// TimeKind indicates which timestamp field produced this event
	// e.g., "CREATED", "MODIFIED", "LOG_TIME_EXTRACTED", "UNTIMED"
	TimeKind string `json:"time_kind" parquet:"time_kind"`

	// ObservedAt is when THOR observed or logged the record. It is deliberately
	// separate from Ts because observation time is not necessarily occurrence
	// time and must not position evidence on the incident timeline.
	ObservedAt *time.Time `json:"observed_at,omitempty" parquet:"observed_at,timestamp(ns),optional"`

	// TimeBasis classifies the semantics of Ts (occurrence, artifact,
	// scheduled, or none).
	TimeBasis string `json:"time_basis,omitempty" parquet:"time_basis"`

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

	// RawRecord is the complete original JSONL input record.
	RawRecord string `json:"raw_record" parquet:"raw_record"`

	// Score is the calculated score from reasons (0-100), rounded to integer
	Score int `json:"score" parquet:"score"`

	// Hostname is the source host (populated for standard THOR logs, empty for audit trail)
	Hostname string `json:"hostname" parquet:"hostname"`

	// Level is the severity level (Alert, Warning, Notice, Info) from standard THOR logs
	Level string `json:"level" parquet:"level"`

	// Module is the THOR module that produced the source record.
	Module string `json:"module,omitempty" parquet:"module"`

	// ScanID identifies the scan that produced the source record when supplied
	// by the input format.
	ScanID string `json:"scan_id,omitempty" parquet:"scan_id"`

	// RecordKind identifies the normalized source-envelope kind (for example,
	// "assessment" or "message").
	RecordKind string `json:"record_kind,omitempty" parquet:"record_kind"`

	// SourceFile and SourceLine point back to the exact imported JSONL record.
	// They are stored separately so the provenance remains reversible.
	SourceFile string `json:"source_file,omitempty" parquet:"source_file"`
	SourceLine int64  `json:"source_line,omitempty" parquet:"source_line"`
}

// GenerateEventID creates a stable deterministic event ID.
// Formula: sha256(caseName|objectID|objectType|timeKind|tsISO)[:16]
func GenerateEventID(caseName, objectID, objectType, timeKind string, ts time.Time) string {
	input := fmt.Sprintf("%s|%s|%s|%s|%s",
		caseName,
		objectID,
		objectType,
		timeKind,
		ts.UTC().Format(time.RFC3339Nano),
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

	// AmbiguousLocalTime explains how Value was chosen when it was read from
	// a zone-less wall-clock time that a UTC offset change in the log
	// timezone skips or repeats. It is empty for every other timestamp.
	AmbiguousLocalTime string
}
