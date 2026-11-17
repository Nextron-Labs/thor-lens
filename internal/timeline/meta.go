package timeline

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// CaseMetaFormatVersion is the format_version of the meta.json this build
// writes. A meta.json without one was written before the version was recorded
// and has the format of version 1. A change that an older build would misread
// raises it, and LoadCaseMeta refuses a version above this build's.
const CaseMetaFormatVersion = 1

// CaseMeta contains metadata about an imported case
type CaseMeta struct {
	// FormatVersion is the format of meta.json; Save writes this build's.
	FormatVersion                 int              `json:"format_version,omitempty"`
	CaseName                      string           `json:"case_name"`
	SourceFile                    string           `json:"source_file"`
	ImportTime                    time.Time        `json:"import_time"`
	ToolVersion                   string           `json:"tool_version"`
	InputLines                    int64            `json:"input_lines"`
	InputBytes                    int64            `json:"input_bytes"`
	NormalizedLines               int64            `json:"normalized_lines,omitempty"`
	FallbackLines                 int64            `json:"fallback_lines,omitempty"`
	BlankLines                    int64            `json:"blank_lines,omitempty"`
	ParseErrors                   int64            `json:"parse_errors"`
	TimestampErrors               int64            `json:"timestamp_errors,omitempty"`
	ImportDiagnostics             int64            `json:"import_diagnostics,omitempty"`
	ParseErrorReport              string           `json:"parse_error_report,omitempty"`
	TimelineRows                  int64            `json:"timeline_rows"`
	UntimedRows                   int64            `json:"untimed_rows,omitempty"`
	SourceRecords                 int64            `json:"source_records,omitempty"`
	TimelineTimedRows             int64            `json:"timeline_timed_rows,omitempty"`
	ObservationOnlyRows           int64            `json:"observation_only_rows,omitempty"`
	FullyUntimedRows              int64            `json:"fully_untimed_rows,omitempty"`
	AssessmentSourceRecords       int64            `json:"assessment_source_records,omitempty"`
	TimedAssessmentRecords        int64            `json:"timed_assessment_records,omitempty"`
	DetectionBearingSourceRecords int64            `json:"detection_bearing_source_records,omitempty"`
	ExtractedLogTimes             int64            `json:"extracted_log_times,omitempty"`
	LogTimezone                   string           `json:"log_timezone,omitempty"`
	LogTimezoneResolved           string           `json:"log_timezone_resolved,omitempty"`
	ObjectTypeCounts              map[string]int64 `json:"object_type_counts"`
	SourceObjectTypeCounts        map[string]int64 `json:"source_object_type_counts,omitempty"`
	TimeBasisCounts               map[string]int64 `json:"time_basis_counts,omitempty"`
	RecordKindCounts              map[string]int64 `json:"record_kind_counts,omitempty"`
	MinTs                         *time.Time       `json:"min_ts,omitempty"`
	MaxTs                         *time.Time       `json:"max_ts,omitempty"`
	SourceFiles                   []string         `json:"source_files,omitempty"`
	SourceFormat                  string           `json:"source_format,omitempty"`
	Hostnames                     []string         `json:"hostnames,omitempty"`
	SkippedFiles                  []string         `json:"skipped_files,omitempty"`
	Ingestion                     *IngestionMeta   `json:"ingestion,omitempty"`

	// LegacyEnvelopeTimesMoved counts the envelope times of legacy audit records
	// that held local time marked as UTC and now sit at the instant their object
	// states, unset ones included. LegacyEnvelopeTimesUnchecked counts those of
	// the same input files that no object field confirms and that keep their
	// value. Both stay zero in a live case: batch metadata is hashed.
	LegacyEnvelopeTimesMoved     int64 `json:"legacy_envelope_times_moved,omitempty"`
	LegacyEnvelopeTimesUnchecked int64 `json:"legacy_envelope_times_unchecked,omitempty"`
}

// SourceCounts are the source records of a case and the timeline rows that
// have a timeline time and that have no time at all.
type SourceCounts struct {
	SourceRecords     int64
	TimelineTimedRows int64
	FullyUntimedRows  int64
}

// NormalizedSourceCounts returns the source counts of m. Metadata written
// before the importer counted source records has none; every input line that
// is not blank was one record then. Metadata written before the importer split
// the rows by time has none of the split counts; every untimed row counts as
// fully untimed then.
func (m *CaseMeta) NormalizedSourceCounts() SourceCounts {
	counts := SourceCounts{
		SourceRecords:     m.SourceRecords,
		TimelineTimedRows: m.TimelineTimedRows,
		FullyUntimedRows:  m.FullyUntimedRows,
	}
	if counts.SourceRecords == 0 && m.InputLines > 0 {
		counts.SourceRecords = m.InputLines - m.BlankLines
	}
	if counts.TimelineTimedRows == 0 && m.ObservationOnlyRows == 0 && counts.FullyUntimedRows == 0 && m.TimelineRows > 0 {
		counts.TimelineTimedRows = m.TimelineRows - m.UntimedRows
		counts.FullyUntimedRows = m.UntimedRows
	}
	return counts
}

// IngestionMeta records source-scan evidence for both finite files and
// network-received populations. NetworkReceived distinguishes receiver
// sessions from file imports. Completion, count coverage, and ingestion health
// remain separate because none of them alone proves complete evidence.
type IngestionMeta struct {
	NetworkReceived         bool                      `json:"network_received"`
	Transport               string                    `json:"transport"`
	SessionID               string                    `json:"session_id"`
	Sessions                int                       `json:"sessions"`
	ConnectionsAccepted     int64                     `json:"connections_accepted"`
	DeniedConnections       int64                     `json:"denied_connections"`
	TransportErrors         int64                     `json:"transport_errors"`
	Lifecycle               string                    `json:"lifecycle"`
	DataRevision            int64                     `json:"data_revision,omitempty"`
	MaterializedRecords     int64                     `json:"materialized_records,omitempty"`
	Health                  string                    `json:"health"`
	Completeness            string                    `json:"completeness"`
	Coverage                string                    `json:"coverage"`
	Records                 int64                     `json:"records"`
	Bytes                   int64                     `json:"bytes"`
	Rejected                int64                     `json:"rejected"`
	Diagnostics             int64                     `json:"diagnostics"`
	IdentifiedScans         int                       `json:"identified_scans"`
	ReportedCompleteScans   int                       `json:"reported_complete_scans"`
	PopulationEligibleScans int                       `json:"population_eligible_scans"`
	UnidentifiedRecords     int64                     `json:"unidentified_records"`
	FirstReceivedAt         *time.Time                `json:"first_received_at,omitempty"`
	LastReceivedAt          *time.Time                `json:"last_received_at,omitempty"`
	Finalization            IngestionFinalizationMeta `json:"finalization"`
	Sources                 []IngestionSourceMeta     `json:"sources,omitempty"`
	Scans                   []IngestionScanMeta       `json:"scans,omitempty"`

	// UnattributedFrames counts the rejected frames of connections that
	// carried no scan, HealthCauses the causes of a degraded session health
	// since its last acknowledgement, and HealthAcknowledgements those
	// acknowledgements.
	UnattributedFrames     int64                            `json:"unattributed_frames,omitempty"`
	HealthCauses           map[string]int64                 `json:"health_causes,omitempty"`
	HealthAcknowledgements []IngestionHealthAcknowledgement `json:"health_acknowledgements,omitempty"`
}

// IngestionHealthAcknowledgement records that By, through Client, acknowledged
// at AcknowledgedAt the causes that had made a receive session's health Health.
type IngestionHealthAcknowledgement struct {
	AcknowledgedAt time.Time        `json:"acknowledged_at"`
	By             string           `json:"by"`
	Client         string           `json:"client"`
	Health         string           `json:"health"`
	Causes         map[string]int64 `json:"causes,omitempty"`
}

// CloneHealthAcknowledgements returns a copy of acknowledgements that shares
// no cause map with it.
func CloneHealthAcknowledgements(acknowledgements []IngestionHealthAcknowledgement) []IngestionHealthAcknowledgement {
	if acknowledgements == nil {
		return nil
	}
	clone := make([]IngestionHealthAcknowledgement, len(acknowledgements))
	for index, acknowledgement := range acknowledgements {
		clone[index] = acknowledgement
		clone[index].Causes = cloneInt64Map(acknowledgement.Causes)
	}
	return clone
}

type IngestionFinalizationMeta struct {
	Status       string    `json:"status"`
	FinalizedAt  time.Time `json:"finalized_at"`
	AllowPartial bool      `json:"allow_partial"`
}

// SourceEvidence describes one source file of received THOR records. The
// receiver manifest, the receiver's summaries and the case ingestion metadata
// embed it, so a source field is declared once.
type SourceEvidence struct {
	Name        string `json:"name"`
	Hostname    string `json:"hostname,omitempty"`
	ScanID      string `json:"scan_id,omitempty"`
	Records     int64  `json:"records"`
	Bytes       int64  `json:"bytes"`
	Diagnostics int64  `json:"diagnostics,omitempty"`
	Fallback    bool   `json:"fallback,omitempty"`
}

type IngestionSourceMeta struct {
	SourceEvidence
}

// ScanEvidence is what was observed of one THOR scan: its records and their
// counts by level, and its startup, last error and finish. The receiver
// manifest, the receiver's scan summaries and the case ingestion metadata
// embed it, so a scan field is declared once and copied by Clone or CloneUTC.
type ScanEvidence struct {
	Hostname              string           `json:"hostname"`
	ScanID                string           `json:"scan_id"`
	Records               int64            `json:"records"`
	FirstReceivedAt       *time.Time       `json:"first_received_at,omitempty"`
	LastReceivedAt        *time.Time       `json:"last_received_at,omitempty"`
	StartupObservedAt     *time.Time       `json:"startup_observed_at,omitempty"`
	StartupTimeBasis      string           `json:"startup_time_basis,omitempty"`
	LastErrorMessage      string           `json:"last_error_message,omitempty"`
	LastErrorAt           *time.Time       `json:"last_error_at,omitempty"`
	LastErrorTimeBasis    string           `json:"last_error_time_basis,omitempty"`
	Assessments           map[string]int64 `json:"assessments,omitempty"`
	Messages              map[string]int64 `json:"messages,omitempty"`
	ReportedAssessments   map[string]int64 `json:"reported_assessments,omitempty"`
	ReportedMessages      map[string]int64 `json:"reported_messages,omitempty"`
	FinishObserved        bool             `json:"finish_observed"`
	CompletionMarkerCount int64            `json:"completion_marker_count"`
	FinishObservedAt      *time.Time       `json:"finish_observed_at,omitempty"`
	FinishEndTime         *time.Time       `json:"finish_end_time,omitempty"`
	PostFinishRecords     int64            `json:"post_finish_records,omitempty"`
	ConflictingFinish     bool             `json:"conflicting_finish,omitempty"`
	// FirstPeer and LastPeer are the network addresses that the receiver
	// recorded for the first and the last record of the scan, and
	// SeveralPeers is set once a record came from another address than the
	// first. RejectedFrames counts the frames the receiver rejected on a
	// connection that carried the scan, and the scan's records it could not
	// read. A file import sets none of them.
	FirstPeer      string `json:"first_peer,omitempty"`
	LastPeer       string `json:"last_peer,omitempty"`
	SeveralPeers   bool   `json:"several_peers,omitempty"`
	RejectedFrames int64  `json:"rejected_frames,omitempty"`
}

// Clone returns a copy of e that shares no time or count map with e.
func (e ScanEvidence) Clone() ScanEvidence {
	return e.clone(cloneTimePointer)
}

// CloneUTC is Clone with every time converted to UTC.
func (e ScanEvidence) CloneUTC() ScanEvidence {
	return e.clone(utcTimePointer)
}

func (e ScanEvidence) clone(copyTime func(*time.Time) *time.Time) ScanEvidence {
	clone := e
	clone.FirstReceivedAt = copyTime(e.FirstReceivedAt)
	clone.LastReceivedAt = copyTime(e.LastReceivedAt)
	clone.StartupObservedAt = copyTime(e.StartupObservedAt)
	clone.LastErrorAt = copyTime(e.LastErrorAt)
	clone.FinishObservedAt = copyTime(e.FinishObservedAt)
	clone.FinishEndTime = copyTime(e.FinishEndTime)
	clone.Assessments = cloneInt64Map(e.Assessments)
	clone.Messages = cloneInt64Map(e.Messages)
	clone.ReportedAssessments = cloneInt64Map(e.ReportedAssessments)
	clone.ReportedMessages = cloneInt64Map(e.ReportedMessages)
	return clone
}

type IngestionScanMeta struct {
	ScanRef string `json:"scan_ref,omitempty"`
	ScanEvidence
	Coverage           string `json:"coverage"`
	PopulationEligible bool   `json:"population_eligible"`
}

// CloneIngestionMeta returns a deep copy suitable for passing immutable
// receiver evidence into the importer while the live service keeps running.
func CloneIngestionMeta(meta *IngestionMeta) *IngestionMeta {
	if meta == nil {
		return nil
	}
	clone := *meta
	clone.FirstReceivedAt = cloneTimePointer(meta.FirstReceivedAt)
	clone.LastReceivedAt = cloneTimePointer(meta.LastReceivedAt)
	clone.Sources = append([]IngestionSourceMeta(nil), meta.Sources...)
	clone.Scans = make([]IngestionScanMeta, len(meta.Scans))
	for index, scan := range meta.Scans {
		clone.Scans[index] = scan
		clone.Scans[index].ScanEvidence = scan.ScanEvidence.Clone()
	}
	clone.HealthCauses = cloneInt64Map(meta.HealthCauses)
	clone.HealthAcknowledgements = CloneHealthAcknowledgements(meta.HealthAcknowledgements)
	return &clone
}

func cloneTimePointer(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}

func utcTimePointer(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	clone := value.UTC()
	return &clone
}

func cloneInt64Map(value map[string]int64) map[string]int64 {
	if value == nil {
		return nil
	}
	clone := make(map[string]int64, len(value))
	for key, count := range value {
		clone[key] = count
	}
	return clone
}

// Save writes the metadata to meta.json in the case directory, in the format
// of this build.
func (m *CaseMeta) Save(caseDir string) error {
	path := filepath.Join(caseDir, "meta.json")
	stamped := *m
	stamped.FormatVersion = CaseMetaFormatVersion
	data, err := json.MarshalIndent(&stamped, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

// LoadCaseMeta reads metadata from a case directory
func LoadCaseMeta(caseDir string) (*CaseMeta, error) {
	path := filepath.Join(caseDir, "meta.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var meta CaseMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, err
	}
	if meta.FormatVersion < 0 || meta.FormatVersion > CaseMetaFormatVersion {
		// A newer build may have changed what a field means.
		return nil, fmt.Errorf(
			"meta.json has format version %d, but this THOR Lens build reads versions up to %d: open the case with the newer THOR Lens build that wrote it",
			meta.FormatVersion, CaseMetaFormatVersion,
		)
	}
	return &meta, nil
}
