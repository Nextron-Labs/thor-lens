// Package ingest receives THOR JSON Log v3 records over a durable TCP or TLS
// session. Received data remains outside finalized case directories until an
// explicit Finalize call hands stable source files to the caller.
package ingest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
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

	defaultIdleConnectionAge = time.Minute
	// DefaultMaxScans is the largest session the receiver cost benchmarks
	// cover. A THOR process sends one scan over its own connection;
	// DefaultMaxScansPerConnection leaves room for a relay that forwards many,
	// while one connection can fill no more than a tenth of a session.
	DefaultMaxScans              = 10000
	DefaultMaxScansPerConnection = 1000
	MaximumScans                 = 1000000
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

// ActiveConnectionsError is the error Finalize and CheckFinalize refuse a
// seal with while sender connections are open; it is ErrActiveConnections.
type ActiveConnectionsError struct {
	// Connections counts the open sender connections and Idle those of them
	// that have carried no frame for IdleAge, the IdleConnectionAge.
	Connections int
	Idle        int
	IdleAge     time.Duration
	// IdleHosts names the hosts whose scans the idle connections carried,
	// sorted and at most maxNamedIdleHosts of them.
	IdleHosts []string
}

func (e *ActiveConnectionsError) Error() string {
	return fmt.Sprintf("%v: %d open, %d idle", ErrActiveConnections, e.Connections, e.Idle)
}

func (e *ActiveConnectionsError) Is(target error) bool { return target == ErrActiveConnections }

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
	// MaxConnectionsPerSource bounds the connections one source IP address
	// may hold at once, so that one host, relay or NAT gateway cannot take
	// every connection. Zero means half of MaxConnections.
	MaxConnectionsPerSource int
	// MaxInFlightFrames bounds the frames that are parsed and stored at once.
	// Frames being received share MaxInFlightFrames x MaxRecordBytes bytes.
	MaxInFlightFrames int
	HandshakeTimeout  time.Duration
	FrameTimeout      time.Duration
	// MaxScans bounds the scans one session identifies, and
	// MaxScansPerConnection the scans one connection carries; zero means the
	// default. A record of a scan past either limit is refused: it is kept as
	// a receiver diagnostic and counted in Limits.RefusedRecords. The
	// connection of a Thunderstorm service is bound by MaxScans alone.
	MaxScans              int
	MaxScansPerConnection int
	// MaxDiagnosticBytes bounds the diagnostic spool; zero means the default.
	// A rejected frame past it is counted, in Limits.UnstoredDiagnostics too,
	// but not kept.
	MaxDiagnosticBytes int64
	// MaxSessionBytes bounds the bytes the session stores, and MinFreeBytes
	// is the free space receipt leaves on the volume of the cases directory;
	// zero turns either off. Past either, receipt pauses: every sender waits
	// before its next frame until there is room again.
	MaxSessionBytes int64
	MinFreeBytes    int64
	// FreeSpace returns the bytes that the volume holding path has free for
	// the receiver; nil asks the operating system.
	FreeSpace func(path string) (uint64, error)
	Finalize  FinalizeFunc
	// IdleConnectionAge is how long a sender connection must have carried no
	// frame to count as idle; zero means a minute. Idle connections are
	// counted in the snapshot and named when a seal is refused.
	IdleConnectionAge time.Duration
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
	timeline.SourceEvidence
	Path string `json:"-"`
}

type SourceSummary struct {
	timeline.SourceEvidence
}

// ScanSummary reports observed transport evidence. FinishObserved means an
// exact THOR 11 completion message was durably received; it is not a claim that
// THOR is currently running or that the receiver saw every earlier record.
type ScanSummary struct {
	ScanRef string `json:"scan_ref"`
	timeline.ScanEvidence
	Connected         bool          `json:"connected"`
	ActiveConnections int           `json:"active_connections"`
	Coverage          CoverageState `json:"coverage"`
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
	// The receiver always lists its sources and scans, [] while there are
	// none. A status that leaves the lists out, such as the one of
	// GET /api/app-state, sets them to nil, which omits the keys.
	Sources []SourceSummary `json:"sources,omitzero"`
	Scans   []ScanSummary   `json:"scans,omitzero"`

	// UnattributedFrames counts the rejected frames of connections that
	// carried no scan, which change no scan's eligibility. HealthCauses are
	// the causes of a degraded Health that no scan carries, since the last of
	// the HealthAcknowledgements (see Receiver.AcknowledgeHealth).
	UnattributedFrames     int64                                     `json:"unattributed_frames,omitempty"`
	HealthCauses           map[string]int64                          `json:"health_causes,omitempty"`
	HealthAcknowledgements []timeline.IngestionHealthAcknowledgement `json:"health_acknowledgements,omitempty"`
}

// Limits reports the receiver's limits on what senders store, and what they
// held back. A maximum of zero is off.
type Limits struct {
	MaxScans              int   `json:"max_scans"`
	MaxScansPerConnection int   `json:"max_scans_per_connection"`
	MaxDiagnosticBytes    int64 `json:"max_diagnostic_bytes"`
	MaxSessionBytes       int64 `json:"max_session_bytes"`
	MinFreeBytes          int64 `json:"min_free_bytes"`
	// RefusedRecords counts the records refused because their scan was past
	// a scan limit; each is a rejected frame too.
	RefusedRecords int64 `json:"refused_records"`
	// UnstoredDiagnostics counts the rejected frames that were counted but
	// not kept: the diagnostics had reached their limit, or the disk was full.
	UnstoredDiagnostics int64 `json:"unstored_diagnostics"`
	// Paused is set while receipt waits for space; PauseReason says for what.
	Paused      bool   `json:"paused"`
	PauseReason string `json:"pause_reason,omitempty"`
}

type Snapshot struct {
	Summary
	Transport         TransportState `json:"transport"`
	ListenAddress     string         `json:"listen_address,omitempty"`
	ActiveConnections int            `json:"active_connections"`
	Error             string         `json:"error,omitempty"`
	// SourceLimitRefusals counts the connections refused since the service
	// started because their source address held MaxConnectionsPerSource.
	SourceLimitRefusals int64 `json:"source_limit_refusals,omitempty"`
	// IdleConnections counts the active connections that have carried no
	// frame for IdleConnectionAge, and ReceiptStopped is set while an open
	// session no longer receives because StopReceipt stopped it.
	IdleConnections int    `json:"idle_connections,omitempty"`
	ReceiptStopped  bool   `json:"receipt_stopped,omitempty"`
	Limits          Limits `json:"limits"`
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
