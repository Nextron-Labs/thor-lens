package importer

import (
	"errors"
	"sync"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

const (
	liveProjectionVersion = 1
	liveSchemaVersion     = 1
	defaultLiveBatchBytes = int64(64 << 20)
	defaultLiveRecordSize = 64 << 20
	defaultLiveWorkers    = 4
)

// Versions of the batch metadata. A version 1 batch, which earlier releases
// wrote, carries the receiver's ingestion metadata inline, and with it the
// inventory of every scan and source received so far. A version 2 batch
// names that metadata by the SHA-256 of its JSON encoding instead, and the
// case keeps one copy of it in .live/ingestion.json.
const (
	liveBatchInlineIngestionVersion = 1
	liveBatchMetadataVersion        = 2
)

var (
	ErrLiveCaseConflict   = errors.New("live case belongs to a different session")
	ErrLiveCasePublished  = errors.New("live case is already published")
	ErrLiveSourceChanged  = errors.New("live source identity or committed prefix changed")
	ErrLiveStateCorrupt   = errors.New("live projection state is inconsistent")
	ErrLiveProjectionFail = errors.New("live projection requires recovery before it can continue")
	ErrLiveRebuildInvalid = errors.New("live projection cannot be rebuilt from this checkpoint")
)

type LiveConfig struct {
	CaseName       string
	CaseDir        string
	SessionID      string
	LogTimezone    string
	MaxBatchBytes  int64
	MaxRecordBytes int
	// Workers is the number of goroutines that parse the records of a batch,
	// 1 to MaxWorkers; 0 selects 4. It does not change what a batch holds.
	Workers int
}

type LiveSource struct {
	Name             string `json:"name"`
	Path             string `json:"-"`
	CommittedBytes   int64  `json:"committed_bytes"`
	CommittedRecords int64  `json:"committed_records"`
	Fallback         bool   `json:"fallback,omitempty"`
}

type LiveCheckpoint struct {
	SessionID string                  `json:"session_id"`
	Sources   []LiveSource            `json:"sources"`
	Ingestion *timeline.IngestionMeta `json:"ingestion"`
}

type LiveSourceCursor struct {
	Name            string `json:"name"`
	Bytes           int64  `json:"bytes"`
	Lines           int64  `json:"lines"`
	ReceiverRecords int64  `json:"receiver_records"`
	Fallback        bool   `json:"fallback,omitempty"`
}

type LiveSnapshot struct {
	SessionID        string             `json:"session_id"`
	CaseName         string             `json:"case_name"`
	Lifecycle        string             `json:"lifecycle"`
	Revision         int64              `json:"revision"`
	Materialized     bool               `json:"materialized"`
	CaughtUp         bool               `json:"caught_up"`
	ProjectedBytes   int64              `json:"projected_bytes"`
	ProjectedRecords int64              `json:"projected_records"`
	Sources          []LiveSourceCursor `json:"sources"`
	Result           Result             `json:"result"`
	Meta             *timeline.CaseMeta `json:"meta,omitempty"`
}

type LiveCase struct {
	mu       sync.Mutex
	cfg      LiveConfig
	state    liveProjectionState
	location *time.Location
	failed   bool
	caughtUp bool
	// reportBytes is the size import_diagnostics.jsonl had when recovery, the
	// first publication or the last append left it (0 for no report).
	// appendLiveDiagnostics regenerates a report of any other size; Rebuild
	// does not update it, so the first append after a rebuild usually does.
	reportBytes int64
}

type liveProjectionState struct {
	Version          int                        `json:"version"`
	SchemaVersion    int                        `json:"schema_version"`
	SessionID        string                     `json:"session_id"`
	CaseName         string                     `json:"case_name"`
	Lifecycle        string                     `json:"lifecycle"`
	Revision         int64                      `json:"revision"`
	ImportTime       time.Time                  `json:"import_time"`
	LogTimezone      string                     `json:"log_timezone"`
	Sources          map[string]liveSourceState `json:"sources"`
	Result           Result                     `json:"result"`
	ObjectTypeCounts map[string]int64           `json:"object_type_counts"`
	Hostnames        map[string]bool            `json:"hostnames"`
	MinTs            *time.Time                 `json:"min_ts,omitempty"`
	MaxTs            *time.Time                 `json:"max_ts,omitempty"`
	Ingestion        *timeline.IngestionMeta    `json:"ingestion,omitempty"`
	Batches          []string                   `json:"batches"`
}

type liveSourceState struct {
	Name            string `json:"name"`
	Bytes           int64  `json:"bytes"`
	Lines           int64  `json:"lines"`
	ReceiverRecords int64  `json:"receiver_records"`
	Fallback        bool   `json:"fallback,omitempty"`
}

type liveSourceRange struct {
	Name                 string `json:"name"`
	StartByte            int64  `json:"start_byte"`
	EndByte              int64  `json:"end_byte"`
	StartLine            int64  `json:"start_line"`
	EndLine              int64  `json:"end_line"`
	ReceiverRecordsAfter int64  `json:"receiver_records_after"`
	Fallback             bool   `json:"fallback,omitempty"`
	CaughtUp             bool   `json:"caught_up"`
}

type liveDelta struct {
	Result           Result           `json:"result"`
	ObjectTypeCounts map[string]int64 `json:"object_type_counts"`
	Hostnames        []string         `json:"hostnames,omitempty"`
	MinTs            *time.Time       `json:"min_ts,omitempty"`
	MaxTs            *time.Time       `json:"max_ts,omitempty"`
}

type liveBatchMetadata struct {
	Version          int                     `json:"version"`
	SchemaVersion    int                     `json:"schema_version"`
	SessionID        string                  `json:"session_id"`
	CaseName         string                  `json:"case_name"`
	BatchID          string                  `json:"batch_id"`
	PreviousRevision int64                   `json:"previous_revision"`
	Revision         int64                   `json:"revision"`
	ImportTime       time.Time               `json:"import_time"`
	LogTimezone      string                  `json:"log_timezone"`
	Ranges           []liveSourceRange       `json:"ranges"`
	Delta            liveDelta               `json:"delta"`
	Ingestion        *timeline.IngestionMeta `json:"ingestion,omitempty"`
	IngestionSHA256  string                  `json:"ingestion_sha256,omitempty"`
}
