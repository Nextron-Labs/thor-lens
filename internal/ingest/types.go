// Package ingest receives THOR JSON Log v3 records over a durable TCP or TLS
// session. Received data remains outside finalized case directories until an
// explicit Finalize call hands stable source files to the caller.
package ingest

import (
	"context"
	"errors"
	"time"
)

const (
	defaultMaxRecordBytes     = 4 << 20
	maximumRecordBytes        = 64 << 20
	defaultInFlightByteBudget = 128 << 20
	defaultMaxConnections     = 1024
	maximumConnections        = 65536
	defaultHandshakeTimeout   = 10 * time.Second
	defaultFrameTimeout       = time.Minute
	defaultMaxInFlightFrames  = 8
	minimumRecordBytes        = 1 << 10
	checkpointRecordLimit     = 256
	checkpointInterval        = 100 * time.Millisecond
)

var (
	ErrIncomplete            = errors.New("ingestion is incomplete or inconsistent")
	ErrAlreadyFinalized      = errors.New("ingestion is already finalized")
	ErrFinalizing            = errors.New("ingestion is being finalized")
	ErrNoRecords             = errors.New("ingestion contains no records")
	ErrClosed                = errors.New("receiver is closed")
	ErrReceiveFailed         = errors.New("receiving stopped because received evidence could not be stored or verified")
	ErrNoFinalizer           = errors.New("no finalizer is configured")
	ErrSessionLocked         = errors.New("ingestion session is already open in another process")
	ErrActiveConnections     = errors.New("ingestion still has active connections")
	ErrCaseConflict          = errors.New("destination case belongs to a different ingestion session")
	ErrAutomaticCaseConflict = errors.New("automatic receiver case is no longer available")
	ErrScanNotFound          = errors.New("received scan was not found")
	ErrScanConnected         = errors.New("received scan still has an active connection")
	ErrScanRemoved           = errors.New("received scan was already removed")
	ErrScanRemovalConflict   = errors.New("received scan removal can no longer be restored")
)

// Config configures one receiver session. One receiver maps to one future case.
// AllowedCIDRs is required for a non-loopback listener and is enforced against
// every accepted connection. TLS authenticates the server, not the sender; the
// allowlist therefore remains mandatory even when TLS is enabled.
type Config struct {
	ListenAddress string
	CasesDir      string
	CaseName      string
	// CaseNameAutomatic marks a name allocated by the server shorthand. It is
	// persisted so later automatic starts resume only automatically managed
	// sessions; an explicit CaseName can still open one deliberately.
	CaseNameAutomatic bool
	TLSCertFile       string
	TLSKeyFile        string
	AllowedCIDRs      []string
	MaxRecordBytes    int
	MaxConnections    int
	// MaxInFlightFrames bounds the frames that are parsed and stored at once.
	// Frames being received share MaxInFlightFrames x MaxRecordBytes bytes.
	MaxInFlightFrames int
	HandshakeTimeout  time.Duration
	FrameTimeout      time.Duration
	Finalize          FinalizeFunc
}

// LifecycleState is persisted in the receiver manifest.
type LifecycleState string

const (
	LifecycleOpen               LifecycleState = "open"
	LifecycleFinalizing         LifecycleState = "finalizing"
	LifecyclePublished          LifecycleState = "published"
	LifecycleFinalizationFailed LifecycleState = "finalization_failed"
	// LifecycleReceiveFailed means receipt stopped because received evidence
	// could not be stored or verified. Unlike a failed seal, sealing again
	// cannot fix it: Finalize refuses it, and the next Open continues the
	// session from its last checkpoint if the spools validate.
	LifecycleReceiveFailed LifecycleState = "receive_failed"
)

type TransportState string

const (
	TransportReceiving TransportState = "receiving"
	TransportIdle      TransportState = "idle"
	TransportClosed    TransportState = "closed"
)

type HealthState string

const (
	HealthHealthy  HealthState = "healthy"
	HealthDegraded HealthState = "degraded"
	HealthFailed   HealthState = "failed"
)

type CompletenessState string

const (
	CompletenessPartialUnknown   CompletenessState = "partial_unknown"
	CompletenessReportedComplete CompletenessState = "reported_complete"
)

type CoverageState string

const (
	CoverageUnknown    CoverageState = "unknown"
	CoverageConsistent CoverageState = "count_consistent"
	CoverageMismatch   CoverageState = "count_mismatch"
)

// Source is a stable source handed only to the trusted finalization callback.
// Path is deliberately absent from Snapshot and from the persistent manifest.
type Source struct {
	Name        string `json:"name"`
	Path        string `json:"-"`
	Hostname    string `json:"hostname,omitempty"`
	ScanID      string `json:"scan_id,omitempty"`
	Records     int64  `json:"records"`
	Bytes       int64  `json:"bytes"`
	Diagnostics int64  `json:"diagnostics,omitempty"`
	Fallback    bool   `json:"fallback,omitempty"`
}

type SourceSummary struct {
	Name        string `json:"name"`
	Hostname    string `json:"hostname,omitempty"`
	ScanID      string `json:"scan_id,omitempty"`
	Records     int64  `json:"records"`
	Bytes       int64  `json:"bytes"`
	Diagnostics int64  `json:"diagnostics,omitempty"`
	Fallback    bool   `json:"fallback,omitempty"`
}

// ScanSummary reports observed transport evidence. FinishObserved means an
// exact THOR 11 completion message was durably received; it is not a claim that
// THOR is currently running or that the receiver saw every earlier record.
type ScanSummary struct {
	ScanRef               string           `json:"scan_ref"`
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
	Connected             bool             `json:"connected"`
	ActiveConnections     int              `json:"active_connections"`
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
	Coverage              CoverageState    `json:"coverage"`
	// PopulationEligible is the receiver's verdict on whether this scan may be
	// a denominator element in population statistics. It already folds in the
	// session health, so it cannot be rebuilt from this scan's other fields;
	// see ScanPopulationEligible. It is always encoded, so a client can tell
	// "not eligible" from a payload that predates the field.
	PopulationEligible bool `json:"population_eligible"`
}

const (
	ScanTimeBasisTHORStartupRecord = "thor_startup_record_meta_time"
	ScanTimeBasisTHORRecord        = "thor_record_meta_time"
	ScanTimeBasisReceiverReceipt   = "receiver_received_at"
)

// ScanRemoval is trusted receiver-side metadata used to coordinate rebuilding
// a live case without the selected scan. Source.Path is a protected local
// capability and is never included when this value is encoded as JSON.
type ScanRemoval struct {
	ScanRef           string     `json:"scan_ref"`
	Hostname          string     `json:"hostname"`
	ScanID            string     `json:"scan_id"`
	Records           int64      `json:"records"`
	Bytes             int64      `json:"bytes"`
	FirstReceivedAt   *time.Time `json:"first_received_at,omitempty"`
	LastReceivedAt    *time.Time `json:"last_received_at,omitempty"`
	StartupObservedAt *time.Time `json:"startup_observed_at,omitempty"`
	FinishObserved    bool       `json:"finish_observed"`
	Connected         bool       `json:"connected"`
	ActiveConnections int        `json:"active_connections"`
	RemovedAt         *time.Time `json:"removed_at,omitempty"`
	Source            Source     `json:"-"`
	restoreKey        string
	restoreScan       manifestScan
	restoreSource     manifestSource
}

// Summary is the immutable ingestion summary supplied to FinalizeFunc.
type Summary struct {
	SessionID               string            `json:"session_id"`
	CaseName                string            `json:"case_name"`
	Sessions                int               `json:"sessions"`
	ConnectionsAccepted     int64             `json:"connections_accepted"`
	DeniedConnections       int64             `json:"denied_connections"`
	TransportErrors         int64             `json:"transport_errors"`
	Lifecycle               LifecycleState    `json:"lifecycle"`
	Health                  HealthState       `json:"health"`
	Completeness            CompletenessState `json:"completeness"`
	Coverage                CoverageState     `json:"coverage"`
	Records                 int64             `json:"records"`
	Bytes                   int64             `json:"bytes"`
	Rejected                int64             `json:"rejected"`
	Diagnostics             int64             `json:"diagnostics"`
	IdentifiedScans         int               `json:"identified_scans"`
	ReportedCompleteScans   int               `json:"reported_complete_scans"`
	PopulationEligibleScans int               `json:"population_eligible_scans"`
	UnidentifiedRecords     int64             `json:"unidentified_records"`
	FirstReceivedAt         *time.Time        `json:"first_received_at,omitempty"`
	LastReceivedAt          *time.Time        `json:"last_received_at,omitempty"`
	FinalizedAt             *time.Time        `json:"finalized_at,omitempty"`
	AllowPartial            bool              `json:"allow_partial"`
	Sources                 []SourceSummary   `json:"sources"`
	Scans                   []ScanSummary     `json:"scans"`
}

type Snapshot struct {
	Summary
	Transport         TransportState `json:"transport"`
	ListenAddress     string         `json:"listen_address,omitempty"`
	ActiveConnections int            `json:"active_connections"`
	Error             string         `json:"error,omitempty"`
	// AutoManaged identifies a receiver session allocated by the server's
	// automatic case-name workflow. Resumed is true only when that durable
	// session existed before this receiver process opened it.
	AutoManaged bool `json:"-"`
	Resumed     bool `json:"-"`
}

type FinalizeRequest struct {
	CaseName         string   `json:"case_name"`
	Sources          []Source `json:"sources"`
	IngestionSummary Summary  `json:"ingestion_summary"`
}

type FinalizeFunc func(context.Context, FinalizeRequest) error

// Checkpoint is one exact, durable receiver-manifest generation. Sources may
// have a physical tail beyond Bytes while receipt is active; consumers must
// read only the committed prefix. Paths are trusted local capabilities and are
// deliberately excluded from JSON.
type Checkpoint struct {
	Summary Summary  `json:"summary"`
	Sources []Source `json:"sources"`
}
