package ingest

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/rs/zerolog/log"
)

type Receiver struct {
	cfg          Config
	sessionDir   string
	allowedCIDRs []netip.Prefix
	lock         *sessionLock
	// resumed is process-local opening context. It is true only when Open
	// recovered an existing automatically managed manifest instead of creating
	// the receiver session during this service run.
	resumed bool

	mu            sync.RWMutex
	state         manifest
	listener      net.Listener
	listenAddress string
	closed        bool
	serving       bool
	// receiptStopped is set by StopReceipt.
	receiptStopped bool
	// receiptPauses counts the PauseReceipt calls not yet resumed, and
	// receiptResumed is closed once the last of them resumes.
	receiptPauses  int
	receiptResumed chan struct{}
	// spacePause is set while receipt waits for room (see waitForSpace), and
	// is closed when it resumes; spaceReason says for what. diskFull is set
	// after a write found the disk full.
	spacePause  chan struct{}
	spaceReason string
	diskFull    bool

	connectionsMu sync.Mutex
	connections   map[net.Conn]*connectionState
	connectionsWG sync.WaitGroup
	processMu     sync.RWMutex
	finalizeMu    sync.Mutex
	// flushMu keeps one group checkpoint in flight outside r.mu, and writeMu
	// keeps the spool syncs and manifest writes of two checkpoints apart (see
	// checkpoint). writeFailed is guarded by writeMu. Lock order: finalizeMu,
	// processMu, appendsMu, a source's append lock, flushMu, mu, writeMu.
	flushMu     sync.Mutex
	writeMu     sync.Mutex
	writeFailed bool
	// Records are written to their spools outside mu, each under its source's
	// append lock in appendLocks, so that the records of different sources are
	// written at the same time (see processFrameFrom). They hold appendsMu for
	// reading; PreviewScanRemoval and CheckFinalize, which compare the spools
	// with the bytes the state counts, hold it for writing. appendLocks and
	// newSources, the sources whose first record is being written, are
	// guarded by mu.
	appendsMu   sync.RWMutex
	appendLocks map[string]*sync.Mutex
	newSources  map[string]*manifestSource
	// services holds the scan ID and host name of each Thunderstorm service
	// the session knows (see thunderstorm.go), guarded by mu. thunderstorm is
	// set while it holds one, so that a session without a service does not
	// take mu to look.
	services     map[string]string
	thunderstorm atomic.Bool

	deniedConnections atomic.Int64
	transportErrors   atomic.Int64
	framePermits      chan struct{}
	frameBudget       *frameBudget
	// interruptedConnections and discardedFrames count the sender connections
	// the receiver ended itself by stopping, and the frames it had started to
	// read on them. They are neither transport errors nor rejected evidence;
	// Close logs them.
	interruptedConnections atomic.Int64
	discardedFrames        atomic.Int64

	// sourceConnections counts the connections per source address (see
	// sourceAddress), guarded by connectionsMu. sourceLimitRefusals counts
	// the connections refused for MaxConnectionsPerSource; the warnings log
	// refused connections at a bounded rate.
	sourceConnections       map[string]int
	sourceLimitRefusals     atomic.Int64
	sourceLimitWarnings     refusalWarnings
	connectionLimitWarnings refusalWarnings

	dirtySources map[string]struct{}
	// dirtyKeys are the identities whose source, scan or removed scan changed
	// since the last checkpoint: what its scan log write adds.
	dirtyKeys      map[string]struct{}
	dirtyManifest  bool
	pendingRecords int
	// publishedScanLog is the scan log that the last published checkpoint
	// names, and sweepScanLogs is set when a compaction left an old log for
	// sweepScanLogsLocked.
	publishedScanLog string
	sweepScanLogs    bool
	// generation counts the receiver states fixed for a checkpoint,
	// publishedGeneration is the newest one renamed into place, and inFlight
	// is the one a checkpoint prepares outside r.mu, if any.
	generation          uint64
	publishedGeneration uint64
	inFlight            *checkpointSnapshot
	persistFailed       bool
	// stopUnrecorded is set when failLocked could write neither the stop on
	// the manifest nor the stop marker. The flush loop tries again when the
	// receiver closes.
	stopUnrecorded bool
	flushStop      chan struct{}
	flushDone      chan struct{}
	flushStopOnce  sync.Once
	shutdown       chan struct{}
	shutdownOnce   sync.Once
}

type connectionState struct {
	scanKeys map[string]struct{}
	source   string
	// thunderstorm is set once the connection carried a record of a
	// Thunderstorm service or of one of its collections (see
	// markThunderstormConnectionLocked), guarded by connectionsMu.
	thunderstorm bool
	// inFrame is set while a frame is read or processed, and lastFrame holds
	// when the connection was taken or its latest frame began or ended, in
	// Unix nanoseconds (see idle).
	inFrame   atomic.Bool
	lastFrame atomic.Int64
	// peer is the sender's address (see peerAddress) once peerRead is set.
	peer     string
	peerRead bool
	// frames counts the frames the connection's handler has read.
	frames int
}

// Open validates the listener safety policy, recovers durable state, takes an
// exclusive process lock for the configured case session, and opens the TCP or
// TLS listener. It does not start accepting connections until Serve is called.
func Open(cfg Config) (*Receiver, error) {
	normalized, prefixes, err := validateConfig(cfg)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(normalized.CasesDir, 0o700); err != nil {
		return nil, fmt.Errorf("create cases directory: %w", err)
	}
	incomingDir := filepath.Join(normalized.CasesDir, ".incoming")
	if err := ensureManagedDirectory(incomingDir, 0o700); err != nil {
		return nil, fmt.Errorf("create protected incoming directory: %w", err)
	}
	sessionDir := filepath.Join(incomingDir, normalized.CaseName)
	if err := ensureManagedDirectory(sessionDir, 0o700); err != nil {
		return nil, fmt.Errorf("create protected ingestion session directory: %w", err)
	}
	lock, err := acquireSessionLock(filepath.Join(sessionDir, sessionLockFileName))
	if err != nil {
		if errors.Is(err, ErrSessionLocked) {
			return nil, err
		}
		return nil, fmt.Errorf("lock ingestion session: %w", err)
	}
	releaseOnError := true
	defer func() {
		if releaseOnError {
			_ = lock.Close()
		}
	}()

	state, created, err := loadOrCreateManifest(sessionDir, normalized.CaseName, normalized.CaseNameAutomatic)
	if err != nil {
		return nil, err
	}
	if err := adoptReceiveStopMarker(sessionDir, &state); err != nil {
		return nil, err
	}
	receiver := &Receiver{
		cfg: normalized, sessionDir: sessionDir, allowedCIDRs: prefixes, lock: lock,
		state: state, connections: make(map[net.Conn]*connectionState), sourceConnections: make(map[string]int),
		framePermits: make(chan struct{}, normalized.MaxInFlightFrames),
		// One record of the MaxInFlightFrames x MaxRecordBytes budget is the
		// overdraft, see frameBudget.
		frameBudget:  newFrameBudget((normalized.MaxInFlightFrames - 1) * normalized.MaxRecordBytes),
		dirtySources: make(map[string]struct{}), dirtyKeys: make(map[string]struct{}),
		flushStop: make(chan struct{}), flushDone: make(chan struct{}),
		shutdown: make(chan struct{}), appendLocks: make(map[string]*sync.Mutex), newSources: make(map[string]*manifestSource),
	}
	receiver.deniedConnections.Store(state.DeniedConnections)
	receiver.transportErrors.Store(state.TransportErrors)
	receiver.indexThunderstormServices()
	spoolsValid, err := receiver.recoverSpools()
	if err != nil {
		return nil, err
	}
	// A failed recovery put the manifest back.
	receiver.indexThunderstormServices()
	// A removal that stopped, or failed, before it discarded its scans'
	// spools left them behind; no removal is in progress yet.
	if err := receiver.DiscardPendingRemovedScanSources(); err != nil {
		log.Warn().Err(err).Str("case", normalized.CaseName).
			Msg("Network ingestion could not discard the spools of removed scans; the next start tries again")
	}
	caseSession, caseInspectErr := inspectPublishedCaseSession(normalized.CasesDir, normalized.CaseName)
	if caseInspectErr != nil {
		return nil, caseInspectErr
	}
	if caseSession.Exists && caseSession.SessionID != receiver.state.SessionID {
		// Every Open checks the destination, so the clash is not recorded in
		// the session: once the clashing case is gone, the session continues.
		return nil, ErrCaseConflict
	}
	if normalized.CaseNameAutomatic && caseSession.Exists &&
		caseSession.SessionID == receiver.state.SessionID && caseSession.Published {
		return nil, ErrAutomaticCaseConflict
	}
	if caseSession.Exists && caseSession.SessionID == receiver.state.SessionID && caseSession.Published {
		receiver.state.Lifecycle = LifecyclePublished
		receiver.state.Error = ""
		if err := saveManifest(sessionDir, receiver.state); err != nil {
			return nil, err
		}
	} else if receiver.state.Lifecycle == LifecycleFinalizing || receiver.state.Lifecycle == LifecyclePublished {
		// A process can be terminated after persisting the transition but before
		// publishing. Retain the spools and make the retry state explicit.
		receiver.state.Error = "finalization was interrupted and must be retried"
		if receiver.state.Lifecycle == LifecyclePublished {
			// The default receiver start leaves such a session alone (see
			// selectAutomaticReceiverCase in package server); it was named.
			receiver.state.Error = "the case this session published is gone; sealing again publishes it from the received records"
		}
		receiver.state.Lifecycle = LifecycleFinalizationFailed
		if err := saveManifest(sessionDir, receiver.state); err != nil {
			return nil, err
		}
	} else if spoolsValid && receiptStopped(receiver.state) {
		resumeStoppedReceipt(&receiver.state)
		if err := saveManifest(sessionDir, receiver.state); err != nil {
			return nil, err
		}
	}
	if receiver.state.Lifecycle == LifecycleOpen {
		listener, listenErr := net.Listen("tcp", normalized.ListenAddress)
		if listenErr != nil {
			return nil, fmt.Errorf("listen for THOR JSON Log v3: %w", listenErr)
		}
		if normalized.TLSCertFile != "" {
			certificate, certErr := tls.LoadX509KeyPair(normalized.TLSCertFile, normalized.TLSKeyFile)
			if certErr != nil {
				_ = listener.Close()
				return nil, fmt.Errorf("load receiver TLS certificate: %w", certErr)
			}
			listener = tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12})
		}
		receiver.listener = listener
		receiver.listenAddress = listener.Addr().String()
	}
	receiver.resumed = !created && receiver.state.AutoManaged && receiver.state.Lifecycle == LifecycleOpen
	receiver.publishedScanLog = receiver.state.ScanLog.File
	// The saves above replaced the scan log, and every one of them is durable.
	removeScanLogs(sessionDir, receiver.publishedScanLog)
	go receiver.flushLoop()
	releaseOnError = false
	return receiver, nil
}

// receiptStopped reports whether an earlier run stopped receipt. Older
// binaries recorded such a stop, and a destination name clash, as
// finalization_failed. Finalize sets FinalizedAt just before it hands the
// sources to the finalizer, so finalization_failed without it means that no
// seal got that far.
func receiptStopped(state manifest) bool {
	return state.Lifecycle == LifecycleReceiveFailed ||
		(state.Lifecycle == LifecycleFinalizationFailed && state.FinalizedAt == nil)
}

// resumeStoppedReceipt continues a stopped session whose spools validated
// again. A session that never reached the finalizer receives again; one that
// did must be sealed again. Records sent while receipt was stopped may be
// missing, so a failed session stays degraded.
func resumeStoppedReceipt(state *manifest) {
	log.Warn().Str("case", state.CaseName).Str("lifecycle", string(state.Lifecycle)).Str("reason", state.Error).
		Msg("Network ingestion continues a session whose receipt stopped in an earlier run")
	if state.Health == HealthFailed {
		state.Health = HealthDegraded
		state.addHealthCause(healthCauseReceiptInterrupted)
	}
	if state.FinalizedAt == nil {
		state.Lifecycle = LifecycleOpen
		state.Error = ""
		return
	}
	state.Lifecycle = LifecycleFinalizationFailed
	state.Error = "finalization did not complete and must be retried"
}

type caseSessionInspection struct {
	SessionID string
	Exists    bool
	Published bool
}

func inspectPublishedCaseSession(casesDir, caseName string) (caseSessionInspection, error) {
	entries, err := os.ReadDir(casesDir)
	if err != nil {
		return caseSessionInspection{}, fmt.Errorf("inspect destination cases")
	}
	for _, entry := range entries {
		if entry.Name() != caseName && !strings.EqualFold(entry.Name(), ".incoming") && strings.EqualFold(entry.Name(), caseName) {
			return caseSessionInspection{Exists: true}, nil
		}
	}
	caseDir := filepath.Join(casesDir, caseName)
	info, err := os.Lstat(caseDir)
	if os.IsNotExist(err) {
		return caseSessionInspection{}, nil
	}
	if err != nil {
		return caseSessionInspection{}, fmt.Errorf("inspect destination case")
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return caseSessionInspection{Exists: true}, nil
	}
	data, err := os.ReadFile(filepath.Join(caseDir, "meta.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return caseSessionInspection{Exists: true}, nil
		}
		return caseSessionInspection{}, fmt.Errorf("read destination case metadata")
	}
	var metadata struct {
		Ingestion *struct {
			SessionID    string `json:"session_id"`
			Lifecycle    string `json:"lifecycle"`
			Finalization struct {
				Status string `json:"status"`
			} `json:"finalization"`
		} `json:"ingestion"`
	}
	if err := json.Unmarshal(data, &metadata); err != nil || metadata.Ingestion == nil {
		return caseSessionInspection{Exists: true}, nil
	}
	return caseSessionInspection{
		SessionID: metadata.Ingestion.SessionID, Exists: true,
		Published: IsPublishedMarker(metadata.Ingestion.Lifecycle, metadata.Ingestion.Finalization.Status),
	}, nil
}

// IsPublishedMarker reports whether the ingestion lifecycle and finalization
// status of a case's metadata mark the case published. Metadata created before
// live cases has neither marker; it stays published, for recovery too.
func IsPublishedMarker(lifecycle, finalization string) bool {
	lifecycle = strings.TrimSpace(lifecycle)
	finalization = strings.TrimSpace(finalization)
	return (lifecycle == "" && finalization == "") ||
		strings.EqualFold(lifecycle, string(LifecyclePublished)) ||
		strings.EqualFold(finalization, string(LifecyclePublished))
}

func validateConfig(cfg Config) (Config, []netip.Prefix, error) {
	cfg.ListenAddress = strings.TrimSpace(cfg.ListenAddress)
	if cfg.ListenAddress == "" {
		cfg.ListenAddress = "127.0.0.1:8090"
	}
	if strings.TrimSpace(cfg.CasesDir) == "" {
		cfg.CasesDir = "cases"
	}
	absCasesDir, err := filepath.Abs(cfg.CasesDir)
	if err != nil {
		return Config{}, nil, fmt.Errorf("resolve cases directory: %w", err)
	}
	cfg.CasesDir = absCasesDir
	if err := ValidateReceiverCaseName(cfg.CasesDir, cfg.CaseName); err != nil {
		return Config{}, nil, err
	}
	if (cfg.TLSCertFile == "") != (cfg.TLSKeyFile == "") {
		return Config{}, nil, fmt.Errorf("TLS certificate and key must be configured together")
	}
	if cfg.MaxRecordBytes == 0 {
		cfg.MaxRecordBytes = defaultMaxRecordBytes
	} else if cfg.MaxRecordBytes < minimumRecordBytes || cfg.MaxRecordBytes > maximumRecordBytes {
		return Config{}, nil, fmt.Errorf("maximum record size must be between %d and %d bytes", minimumRecordBytes, maximumRecordBytes)
	}
	if cfg.MaxConnections == 0 {
		cfg.MaxConnections = defaultMaxConnections
	} else if cfg.MaxConnections < 1 || cfg.MaxConnections > maximumConnections {
		return Config{}, nil, fmt.Errorf("maximum connections must be between 1 and %d", maximumConnections)
	}
	if cfg.MaxConnectionsPerSource == 0 {
		cfg.MaxConnectionsPerSource = max(1, cfg.MaxConnections/2)
	} else if cfg.MaxConnectionsPerSource < 1 || cfg.MaxConnectionsPerSource > cfg.MaxConnections {
		return Config{}, nil, fmt.Errorf("maximum connections per source must be between 1 and the maximum connections (%d)", cfg.MaxConnections)
	}
	if cfg.MaxInFlightFrames == 0 {
		cfg.MaxInFlightFrames = defaultMaxInFlightFrames
		if cfg.MaxInFlightFrames > cfg.MaxConnections {
			cfg.MaxInFlightFrames = cfg.MaxConnections
		}
		if budgetLimit := max(1, defaultInFlightByteBudget/cfg.MaxRecordBytes); cfg.MaxInFlightFrames > budgetLimit {
			cfg.MaxInFlightFrames = budgetLimit
		}
	} else if budgetLimit := max(1, defaultInFlightByteBudget/cfg.MaxRecordBytes); cfg.MaxInFlightFrames < 1 || cfg.MaxInFlightFrames > cfg.MaxConnections || cfg.MaxInFlightFrames > budgetLimit {
		return Config{}, nil, fmt.Errorf("maximum in-flight frames exceeds the connection or %d-byte frame budget", defaultInFlightByteBudget)
	}
	if cfg.HandshakeTimeout == 0 {
		cfg.HandshakeTimeout = defaultHandshakeTimeout
	} else if cfg.HandshakeTimeout < 0 {
		return Config{}, nil, fmt.Errorf("TLS handshake timeout must not be negative")
	}
	if cfg.FrameTimeout == 0 {
		cfg.FrameTimeout = defaultFrameTimeout
	} else if cfg.FrameTimeout < 0 {
		return Config{}, nil, fmt.Errorf("frame completion timeout must not be negative")
	}
	if cfg.IdleConnectionAge == 0 {
		cfg.IdleConnectionAge = defaultIdleConnectionAge
	} else if cfg.IdleConnectionAge < 0 {
		return Config{}, nil, fmt.Errorf("idle connection age must not be negative")
	}
	if err := validateLimits(&cfg); err != nil {
		return Config{}, nil, err
	}
	host, _, err := net.SplitHostPort(cfg.ListenAddress)
	if err != nil {
		return Config{}, nil, fmt.Errorf("invalid listen address: %w", err)
	}
	loopback := isLoopbackHost(host)
	prefixes := make([]netip.Prefix, 0, len(cfg.AllowedCIDRs))
	for _, value := range cfg.AllowedCIDRs {
		prefix, parseErr := netip.ParsePrefix(strings.TrimSpace(value))
		if parseErr != nil {
			return Config{}, nil, fmt.Errorf("invalid allowed CIDR %q", value)
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	if !loopback && len(prefixes) == 0 {
		return Config{}, nil, fmt.Errorf("a non-loopback listener requires at least one allowed CIDR")
	}
	return cfg, prefixes, nil
}

// ValidateReceiverCaseName checks the case name of a receiver that writes below
// casesDir. A new case must also be a valid Windows folder name, as for import
// --case and browser imports. A name that a receive session or a case directory
// already uses needs only the general rules, so a session that an older version
// started under such a name can still receive and be sealed.
func ValidateReceiverCaseName(casesDir, caseName string) error {
	if err := timeline.ValidateCaseName(caseName); err != nil {
		return err
	}
	if strings.TrimSpace(casesDir) == "" {
		casesDir = "cases"
	}
	for _, path := range []string{filepath.Join(casesDir, ".incoming", caseName), filepath.Join(casesDir, caseName)} {
		// Sessions and cases are directories; nothing else makes the name exist.
		if info, err := os.Lstat(path); err == nil && info.IsDir() {
			return nil
		}
	}
	return timeline.ValidateNewCaseName(caseName)
}

func isLoopbackHost(host string) bool {
	host = strings.TrimSpace(strings.Trim(host, "[]"))
	if strings.EqualFold(host, "localhost") {
		return true
	}
	address, err := netip.ParseAddr(host)
	return err == nil && address.IsLoopback()
}

const (
	minAcceptRetryDelay   = 5 * time.Millisecond
	maxAcceptRetryDelay   = time.Second
	acceptWarningInterval = time.Minute
)

// acceptRetry paces Accept after a failure that leaves the listener open, such
// as EMFILE or ENFILE at the descriptor limit. Like net/http, it waits 5 ms
// after the first failure, doubles the wait up to 1 s, and starts over after
// a successful accept. It logs at most one warning per minute, with the number
// of failures since the previous warning.
type acceptRetry struct {
	delay      time.Duration
	failures   int
	lastWarned time.Time
}

func (a *acceptRetry) failed(err error) time.Duration {
	a.delay = min(max(2*a.delay, minAcceptRetryDelay), maxAcceptRetryDelay)
	a.failures++
	if now := time.Now(); now.Sub(a.lastWarned) >= acceptWarningInterval {
		log.Warn().Err(err).Int("failures", a.failures).Stringer("retry_in", a.delay).
			Msg("Network ingestion receiver could not accept a connection; retrying")
		a.failures = 0
		a.lastWarned = now
	}
	return a.delay
}

// Serve accepts connections until the context is cancelled, Close is called,
// or finalization closes admission. A normal receiver shutdown returns nil.
// Any other accept error is retried with a backoff, see acceptRetry.
func (r *Receiver) Serve(ctx context.Context) error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ErrClosed
	}
	if r.state.Lifecycle != LifecycleOpen || r.listener == nil {
		state := r.state.Lifecycle
		r.mu.Unlock()
		if state == LifecyclePublished {
			return ErrAlreadyFinalized
		}
		return ErrFinalizing
	}
	if r.serving {
		r.mu.Unlock()
		return fmt.Errorf("receiver is already serving")
	}
	r.serving = true
	listener := r.listener
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.serving = false
		r.mu.Unlock()
	}()

	stop := context.AfterFunc(ctx, func() { _ = r.Close() })
	defer stop()
	var retry acceptRetry
	var accepted, denied connectionLog
	for {
		connection, err := listener.Accept()
		if err != nil {
			r.mu.RLock()
			closed := r.closed || r.state.Lifecycle != LifecycleOpen || r.listener == nil
			r.mu.RUnlock()
			if closed || errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
				return nil
			}
			timer := time.NewTimer(retry.failed(err))
			select {
			case <-timer.C:
				continue
			case <-ctx.Done():
			case <-r.shutdown:
			}
			timer.Stop()
			return nil
		}
		retry.delay = 0
		if !r.remoteAllowed(connection.RemoteAddr()) {
			_ = connection.Close()
			r.recordDeniedConnection()
			r.logConnection(&denied, connection.RemoteAddr(), false)
			continue
		}
		if !r.admitConnection(connection) {
			_ = connection.Close()
			continue
		}
		r.logConnection(&accepted, connection.RemoteAddr(), true)
		go r.handleConnectionGuarded(connection)
	}
}

// PauseReceipt keeps the receiver from taking new sender connections until
// the returned resume is called; the connections it has taken stay. A sender
// that connects meanwhile, and every sender after it, waits: it is taken once
// receipt resumes, or turned away if Finalize or Close has stopped receipt by
// then. While receipt is paused, Finalize therefore sees the senders that
// CheckFinalize saw. Pauses can overlap; resume may be called more than once.
func (r *Receiver) PauseReceipt() (resume func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.receiptPauses == 0 {
		r.receiptResumed = make(chan struct{})
	}
	r.receiptPauses++
	return sync.OnceFunc(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.receiptPauses--
		if r.receiptPauses == 0 {
			close(r.receiptResumed)
			r.receiptResumed = nil
		}
	})
}

// admitConnection takes a connection that Serve accepted, waiting while
// receipt is paused, and reports whether the receiver took it.
func (r *Receiver) admitConnection(connection net.Conn) bool {
	for {
		added, paused := r.addConnection(connection)
		if paused == nil {
			return added
		}
		select {
		case <-paused:
		case <-r.shutdown:
			return false
		}
	}
}

func (r *Receiver) remoteAllowed(remote net.Addr) bool {
	if len(r.allowedCIDRs) == 0 {
		return true
	}
	host, _, err := net.SplitHostPort(remote.String())
	if err != nil {
		return false
	}
	address, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return false
	}
	// A link-local sender's address names the interface it came in on
	// (fe80::1%eth0). A CIDR names none, and Contains never matches a zoned
	// address, so compare the address alone.
	address = address.WithZone("")
	for _, prefix := range r.allowedCIDRs {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

// addConnection registers connection and reports whether it did. While
// receipt is paused it registers nothing and returns a channel that is closed
// when receipt resumes. A connection beyond MaxConnections, or beyond
// MaxConnectionsPerSource from its source address, is refused and counted.
func (r *Receiver) addConnection(connection net.Conn) (bool, <-chan struct{}) {
	source := sourceAddress(connection.RemoteAddr())
	refused, perSource := false, false
	// Runs after r.mu is released, so the warning is not written under it.
	defer func() {
		if refused {
			r.warnRefusedConnection(source, perSource)
		}
	}()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.receiptStopped || r.state.Lifecycle != LifecycleOpen {
		return false, nil
	}
	if r.receiptPauses > 0 {
		return false, r.receiptResumed
	}
	r.connectionsMu.Lock()
	if len(r.connections) >= r.cfg.MaxConnections {
		r.connectionsMu.Unlock()
		r.transportErrors.Add(1)
		refused = true
		return false, nil
	}
	if r.sourceConnections[source] >= r.cfg.MaxConnectionsPerSource {
		r.connectionsMu.Unlock()
		r.sourceLimitRefusals.Add(1)
		refused, perSource = true, true
		return false, nil
	}
	r.state.ConnectionsAccepted++
	r.markDirtyLocked(nil)
	state := &connectionState{scanKeys: make(map[string]struct{}), source: source}
	state.lastFrame.Store(time.Now().UnixNano())
	r.connections[connection] = state
	r.sourceConnections[source]++
	r.connectionsWG.Add(1)
	r.connectionsMu.Unlock()
	return true, nil
}

func (r *Receiver) handleConnection(connection net.Conn) {
	defer func() {
		_ = connection.Close()
		r.connectionsMu.Lock()
		if state := r.connections[connection]; state != nil {
			r.releaseSourceLocked(state.source)
		}
		delete(r.connections, connection)
		r.connectionsMu.Unlock()
		r.connectionsWG.Done()
	}()
	if tlsConnection, ok := connection.(*tls.Conn); ok {
		handshakeContext, cancel := context.WithTimeout(context.Background(), r.cfg.HandshakeTimeout)
		err := tlsConnection.HandshakeContext(handshakeContext)
		cancel()
		if err != nil {
			r.recordConnectionError()
			return
		}
	}
	r.connectionsMu.Lock()
	state := r.connections[connection]
	r.connectionsMu.Unlock()
	reader := bufio.NewReaderSize(connection, 4<<10)
	for r.receiveFrame(connection, state, reader) {
	}
}

// receiveFrame reads and processes one frame and reports whether the
// connection can carry another. The frame buffer is charged to the frame budget
// as it grows, and the frame permit is taken only once the frame is complete,
// so a sender that stalls mid-frame holds no permit and only the bytes it sent.
// state is the connection's, for its idle time.
func (r *Receiver) receiveFrame(connection net.Conn, state *connectionState, reader *bufio.Reader) bool {
	// A quiet THOR module is not transport failure: wait for the next frame
	// without a deadline.
	_ = connection.SetReadDeadline(time.Time{})
	if _, err := reader.Peek(1); err != nil {
		if !errors.Is(err, io.EOF) {
			r.recordConnectionError()
		}
		return false
	}
	state.beginFrame()
	defer state.endFrame()
	if !r.waitForSpace() {
		return false
	}
	charge := frameCharge{budget: r.frameBudget, cancel: r.shutdown}
	defer charge.release()
	var deadline time.Time
	if r.cfg.FrameTimeout > 0 {
		deadline = time.Now().Add(r.cfg.FrameTimeout)
		_ = connection.SetReadDeadline(deadline)
	}
	frame, err := readFrame(reader, r.cfg.MaxRecordBytes, func(n int) error {
		waited, err := charge.grow(n)
		if waited > 0 && !deadline.IsZero() {
			// Waiting for the frame budget is the receiver's delay, not the sender's.
			deadline = deadline.Add(waited)
			_ = connection.SetReadDeadline(deadline)
		}
		return err
	})
	switch {
	case errors.Is(err, errFrameTooLarge):
		r.recordUnpersistedRejection(connection)
		// The bare error means readFrame consumed the whole frame, so the next
		// frame starts at the reader's position.
		return err == errFrameTooLarge
	case errors.Is(err, io.EOF) && len(frame) == 0:
		return false
	case err != nil && r.stopping():
		// The receiver closed the connection, or stopped the frame's wait for
		// budget (ErrClosed), while the frame was being read. The frame is
		// incomplete because of the receiver, so it is not a rejected frame.
		r.recordInterruptedConnection(true)
		return false
	case err != nil && len(frame) == 0:
		r.recordTransportError()
		return false
	case len(frame) == 0:
		return true
	}
	state.frames++
	if state.frames == 1 && err == nil && isHTTPRequestLine(frame) {
		r.refuseHTTPRequest(connection)
		return false
	}
	// The frame is read, in full or as far as its sender sent it, so a stop
	// that begins now does not change what it is: wait for a permit even then.
	// Close waits for this handler before its last checkpoint, and after a
	// receive failure the frame is not stored.
	r.framePermits <- struct{}{}
	defer func() { <-r.framePermits }()
	r.processMu.RLock()
	defer r.processMu.RUnlock()
	if err != nil {
		r.recordDiagnosticFrame(connection, frame, "invalid or truncated transport frame")
		return false
	}
	r.processFrameFrom(connection, frame)
	return true
}

// processFrameFrom receives one frame. The caller holds processMu for reading,
// which a checkpoint that the frame asks for needs. A record is written to its
// source's spool outside r.mu and counted under r.mu afterwards, so that the
// records of other sources are received meanwhile. The source's append lock,
// held from the write to the count, keeps the records of one source in the
// order of its spool.
func (r *Receiver) processFrameFrom(connection net.Conn, frame []byte) {
	payload, envelope, err := parseRecordGuarded(frame)
	if err != nil {
		r.recordDiagnosticFrame(connection, frame, err.Error())
		return
	}
	var checkpoint checkpointRequest
	defer r.checkpointIfRequested(&checkpoint)
	r.appendsMu.RLock()
	defer r.appendsMu.RUnlock()
	key, hostname, scanID, ambiguous := canonicalIdentity(envelope.Meta.Hostname, envelope.Meta.ScanID)
	sampleScanID := false
	if !ambiguous && r.thunderstorm.Load() {
		// A sample of a Thunderstorm service belongs to the collection of
		// its host, which has the service's scan ID.
		if base, known := r.sampleScanBase(scanID); known {
			key, hostname, scanID, _ = canonicalIdentity(hostname, base)
			sampleScanID = true
		}
	}
	source, appendLock, refusal := r.recordSource(connection, key, hostname, scanID, ambiguous)
	if refusal != "" {
		r.refuseRecord(frame, refusal)
		return
	}
	if source == nil {
		if r.spoolNameTaken(key, hostname, scanID, ambiguous) {
			// Appending it to the other scan's spool would give projection
			// two sources of one name, and it would stop.
			r.refuseRecord(frame, "record refused: another scan's spool already has the name of this scan's spool")
		}
		return
	}
	appendLock.Lock()
	defer appendLock.Unlock()
	written, appendErr := r.appendSpool(source.RelativePath, source.Bytes, payload)
	r.mu.Lock()
	defer r.mu.Unlock()
	if errors.Is(appendErr, errNoSpace) && r.state.Lifecycle == LifecycleOpen && r.noSpaceLocked() {
		// The spool is as it was. The record is counted as a rejected frame
		// that could not be kept; the next frames wait until there is room.
		r.state.Rejected++
		r.state.Diagnostics++
		r.state.UnstoredDiagnostics++
		r.chargeRejectionLocked(connection)
		r.markDirtyLocked(nil)
		return
	}
	if appendErr != nil {
		r.failLocked("could not persist received THOR record", appendErr)
		return
	}
	if r.state.Lifecycle != LifecycleOpen {
		// Receipt failed while the record was written. Like each record that
		// no checkpoint lists, it stays in its spool and a restart replays it.
		return
	}
	if r.state.Sources[key] == nil {
		// The next group checkpoint lists the new source, like any other
		// change. A crash before it leaves the spool unlisted, and recovery
		// adopts it (see unlistedSpools).
		r.state.Sources[key] = source
		delete(r.newSources, key)
	}
	now := time.Now().UTC()
	source.Records++
	source.Bytes += written
	source.SampleScanIDs = source.SampleScanIDs || sampleScanID
	r.state.Records++
	r.state.Bytes += written
	if r.state.FirstReceivedAt == nil {
		r.state.FirstReceivedAt = timePointer(now)
	}
	r.state.LastReceivedAt = timePointer(now)
	if ambiguous {
		r.state.addHealthCause(healthCauseUnidentifiedRecords)
		r.state.Diagnostics++
		source.Diagnostics++
	} else {
		r.updateScanLocked(key, hostname, scanID, envelope, now)
		r.recordPeerLocked(connection, key)
		r.markThunderstormConnectionLocked(connection, key)
	}
	r.checkSessionBytesLocked()
	if r.markDirtyLocked(source) {
		checkpoint = r.checkpointRequestLocked("could not checkpoint received THOR record")
	} else if finishObserved, _, _, _ := exactFinishEvidence(envelope); finishObserved {
		// A completion marker is lifecycle evidence, so force the current group
		// (including all records before the footer) across the durable boundary.
		checkpoint = r.checkpointRequestLocked("could not checkpoint THOR completion evidence")
	}
}

// recordSource returns the source that a record of the scan with this
// identity is written to, and the source's append lock, or nil when receipt
// has stopped or the scan was removed; refusal says why a scan limit refuses
// the record. A record of a listed source needs r.mu for reading only; the
// first record of a source and a record of a removed scan take it for
// writing. A new source stays in newSources, which no checkpoint lists, until
// its first record is counted.
func (r *Receiver) recordSource(connection net.Conn, key, hostname, scanID string, ambiguous bool) (source *manifestSource, appendLock *sync.Mutex, refusal string) {
	r.mu.RLock()
	source, appendLock = r.state.Sources[key], r.appendLocks[key]
	if r.state.Lifecycle == LifecycleOpen && source != nil && appendLock != nil {
		// A listed scan is not a removed one: removal moves it from Sources to
		// RemovedScans.
		if !ambiguous {
			if refusal = r.scanLimitRefusalLocked(connection, key); refusal != "" {
				r.mu.RUnlock()
				return nil, nil, refusal
			}
			r.bindConnectionIdentityLocked(connection, key)
		}
		r.mu.RUnlock()
		return source, appendLock, ""
	}
	r.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state.Lifecycle != LifecycleOpen {
		return nil, nil, ""
	}
	if !ambiguous {
		if r.state.RemovedScans[key] == nil {
			if refusal = r.scanLimitRefusalLocked(connection, key); refusal != "" {
				return nil, nil, refusal
			}
		}
		r.bindConnectionIdentityLocked(connection, key)
		if removed := r.state.RemovedScans[key]; removed != nil {
			now := time.Now().UTC()
			removed.IgnoredRecords++
			removed.LastIgnoredAt = timePointer(now)
			r.markDirtyLocked(nil)
			r.dirtyKeys[key] = struct{}{}
			return nil, nil, ""
		}
	}
	source = r.state.Sources[key]
	if source == nil {
		source = r.newSources[key]
	}
	if source == nil {
		if err := ensureManagedDirectory(filepath.Join(r.sessionDir, "sources"), 0o700); err != nil {
			r.failLocked("could not create protected source spool directory", err)
			return nil, nil, ""
		}
		source = sourceForIdentity(key, hostname, scanID, ambiguous)
		if r.spoolOwnerLocked(key, source.RelativePath) != "" {
			// processFrameFrom keeps the record as a receiver diagnostic.
			return nil, nil, ""
		}
		r.newSources[key] = source
	}
	appendLock = r.appendLocks[key]
	if appendLock == nil {
		appendLock = new(sync.Mutex)
		r.appendLocks[key] = appendLock
	}
	return source, appendLock, ""
}

func (r *Receiver) updateScanLocked(key, hostname, scanID string, envelope recordEnvelope, receivedAt time.Time) {
	scan := r.state.Scans[key]
	created := scan == nil
	if created {
		scan = &manifestScan{
			Key: key, ScanRef: stableScanRef(r.state.SessionID, key), ScanEvidence: timeline.ScanEvidence{
				Hostname: hostname, ScanID: scanID,
				Assessments: make(map[string]int64), Messages: make(map[string]int64),
			},
		}
		r.state.Scans[key] = scan
	}
	r.classifyThunderstormLocked(scan, created, envelope)
	// An empty count map is omitted from the manifest (omitempty), so a scan that
	// was loaded from it or copied by cloneManifest can have nil maps, which
	// appendCount would silently skip.
	if scan.Assessments == nil {
		scan.Assessments = make(map[string]int64)
	}
	if scan.Messages == nil {
		scan.Messages = make(map[string]int64)
	}
	if scan.FirstReceivedAt == nil || receivedAt.Before(*scan.FirstReceivedAt) {
		scan.FirstReceivedAt = timePointer(receivedAt)
	}
	if scan.LastReceivedAt == nil || receivedAt.After(*scan.LastReceivedAt) {
		scan.LastReceivedAt = timePointer(receivedAt)
	}
	if envelope.Type == "THOR message" && envelope.Meta.Module == "Startup" {
		if startupAt, valid := ParseV3Time(envelope.Meta.Time); valid &&
			(scan.StartupObservedAt == nil || startupAt.Before(*scan.StartupObservedAt)) {
			scan.StartupObservedAt = timePointer(startupAt)
			scan.StartupTimeBasis = ScanTimeBasisTHORStartupRecord
		}
	}
	if envelope.Type == "THOR message" && normalizedLevel(envelope.Meta.Level) == "errors" {
		errorAt, valid := ParseV3Time(envelope.Meta.Time)
		if valid {
			scan.LastErrorTimeBasis = ScanTimeBasisTHORRecord
		} else {
			errorAt = receivedAt
			scan.LastErrorTimeBasis = ScanTimeBasisReceiverReceipt
		}
		scan.LastErrorMessage = truncateText(strings.TrimSpace(envelope.Message), maxErrorMessageBytes)
		scan.LastErrorAt = timePointer(errorAt)
	}
	finishObserved, _, finishObservedAt, finishEndTime := exactFinishEvidence(envelope)
	if scan.FinishObserved && !finishObserved {
		scan.PostFinishRecords++
	}
	scan.Records++
	if module := strings.TrimSpace(envelope.Meta.Module); module != "" {
		scan.LastModule = truncateText(module, maxModuleNameBytes)
	}
	if active, ok := envelope.activeModules(); ok {
		scan.ActiveModules = active
	}
	if module, finished, ok := envelope.moduleEvent(); ok {
		// A snapshot may share a list, so each change makes a new one.
		without := func(list []string) []string {
			return slices.DeleteFunc(slices.Clone(list), func(name string) bool { return name == module })
		}
		if finished {
			scan.RunningModules = without(scan.RunningModules)
			if len(scan.FinishedModules) < maxScanModules && !slices.Contains(scan.FinishedModules, module) {
				scan.FinishedModules = append(slices.Clip(scan.FinishedModules), module)
			}
		} else {
			// A module that starts again runs again.
			scan.FinishedModules = without(scan.FinishedModules)
			if len(scan.RunningModules) < maxScanModules && !slices.Contains(scan.RunningModules, module) {
				scan.RunningModules = append(slices.Clip(scan.RunningModules), module)
			}
		}
	}
	if version, ok := envelope.thorVersion(); ok {
		scan.THORVersion = version
	}
	if family, name, ok := envelope.systemPlatform(); ok {
		scan.OSFamily, scan.OSName = family, name
	}
	if envelope.Type == "THOR assessment" || envelope.Type == "THOR finding" {
		appendCount(scan.Assessments, normalizedLevel(envelope.Meta.Level))
	}
	if isFooterStart(envelope) {
		scan.FooterStarted = true
	}
	// A v2 report counts no messages but the errors.
	if envelope.Type == "THOR message" && !scan.FooterStarted &&
		(envelope.v2 == nil || normalizedLevel(envelope.Meta.Level) == "errors") {
		appendCount(scan.Messages, normalizedLevel(envelope.Meta.Level))
	}
	// A v2 report names its totals on "Results" and again on "Thor Scan
	// finished". One without readable totals leaves the coverage unknown.
	if findings, messages, ok := envelope.v2ReportedTotals(); ok {
		scan.ReportedAssessments, scan.ReportedMessages = findings, messages
	}
	if envelope.Type == "THOR message" && envelope.Meta.Module == "Report" && envelope.Message == "Assessments" {
		if counts, valid := reportCounts(envelope, "assessments"); valid {
			scan.ReportedAssessments = counts
		} else {
			// Totals that cannot be read are this scan's cause, not the session's.
			scan.RejectedFrames++
			r.state.Diagnostics++
		}
	}
	if envelope.Type == "THOR message" && envelope.Meta.Module == "Report" && envelope.Message == "Messages" {
		if counts, valid := reportCounts(envelope, "messages"); valid {
			scan.ReportedMessages = counts
		} else {
			scan.RejectedFrames++
			r.state.Diagnostics++
		}
	}
	if finishObserved {
		scan.CompletionMarkerCount++
		if scan.FinishObserved && scan.FinishEndTime != nil && !scan.FinishEndTime.Equal(finishEndTime) {
			// ConflictingFinish makes this scan, and no other, ineligible.
			scan.ConflictingFinish = true
			r.state.Diagnostics++
		}
		if !scan.FinishObserved {
			scan.FinishObserved = true
			scan.FinishObservedAt = timePointer(finishObservedAt)
			scan.FinishEndTime = timePointer(finishEndTime)
		}
	}
}

// bindConnectionIdentityLocked associates an accepted connection with every
// identified scan it has actually carried. The caller holds r.mu, preserving
// the receiver's established r.mu -> connectionsMu lock order.
func (r *Receiver) bindConnectionIdentityLocked(connection net.Conn, key string) {
	if connection == nil || key == "" {
		return
	}
	r.connectionsMu.Lock()
	defer r.connectionsMu.Unlock()
	if state := r.connections[connection]; state != nil {
		state.scanKeys[key] = struct{}{}
	}
}

// scanConnectionCountsLocked returns exact current connections for scan keys
// that have already been observed on accepted connections. The caller holds
// r.mu so admission and scan removal cannot cross this snapshot boundary.
func (r *Receiver) scanConnectionCountsLocked() map[string]int {
	counts := make(map[string]int)
	r.connectionsMu.Lock()
	defer r.connectionsMu.Unlock()
	for _, connection := range r.connections {
		for key := range connection.scanKeys {
			counts[key]++
		}
	}
	return counts
}

// recordUnpersistedRejection counts a frame of connection that was too large
// to keep, and charges it to the connection's scans.
func (r *Receiver) recordUnpersistedRejection(connection net.Conn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state.Lifecycle != LifecycleOpen {
		return
	}
	r.state.Rejected++
	r.state.Diagnostics++
	r.chargeRejectionLocked(connection)
	r.markDirtyLocked(nil)
}

// recordDiagnosticFrame keeps a frame of connection that is not a record, and
// charges it to the connection's scans (see chargeRejectionLocked). The caller
// holds processMu for reading, which a checkpoint that the frame asks for
// needs.
func (r *Receiver) recordDiagnosticFrame(connection net.Conn, frame []byte, reason string) {
	var checkpoint checkpointRequest
	defer r.checkpointIfRequested(&checkpoint)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state.Lifecycle != LifecycleOpen {
		return
	}
	oldBytes := int64(0)
	if r.state.Diagnostic != nil {
		oldBytes = r.state.Diagnostic.Bytes
	}
	err := r.appendDiagnostic(frame, reason)
	unstored := errors.Is(err, errDiagnosticsFull) || (errors.Is(err, errNoSpace) && r.noSpaceLocked())
	if err != nil && !unstored {
		r.failLocked("could not persist receiver diagnostic", err)
		return
	}
	stored := r.state.Diagnostic
	if unstored {
		// Past the diagnostics limit, or on a full disk, a frame is counted
		// as before but not kept.
		r.state.UnstoredDiagnostics++
		stored = nil
	}
	r.state.Rejected++
	r.state.Diagnostics++
	r.state.Bytes += r.state.Diagnostic.Bytes - oldBytes
	now := time.Now().UTC()
	if r.state.FirstReceivedAt == nil {
		r.state.FirstReceivedAt = timePointer(now)
	}
	r.state.LastReceivedAt = timePointer(now)
	r.chargeRejectionLocked(connection)
	if r.markDirtyLocked(stored) {
		checkpoint = r.checkpointRequestLocked("could not checkpoint receiver diagnostic")
	}
}

func (r *Receiver) recordDeniedConnection() {
	r.deniedConnections.Add(1)
}

func (r *Receiver) recordTransportError() {
	r.transportErrors.Add(1)
}

// stopping reports whether Close, a receive failure or StopReceipt is
// stopping the receiver. Each closes r.shutdown before it closes the
// connections, so a connection error seen afterwards is the receiver's own
// doing.
func (r *Receiver) stopping() bool {
	select {
	case <-r.shutdown:
		return true
	default:
		return false
	}
}

// recordConnectionError counts a connection that failed outside a frame: a
// transport error, unless the receiver is stopping and ended it itself.
func (r *Receiver) recordConnectionError() {
	if r.stopping() {
		r.recordInterruptedConnection(false)
		return
	}
	r.recordTransportError()
}

func (r *Receiver) recordInterruptedConnection(frameDiscarded bool) {
	r.interruptedConnections.Add(1)
	if frameDiscarded {
		r.discardedFrames.Add(1)
	}
}

func (r *Receiver) checkpointTransportLocked() {
	r.state.DeniedConnections = r.deniedConnections.Load()
	r.state.TransportErrors = r.transportErrors.Load()
}

// failLocked stops receipt after a persistence failure. message is the
// redacted public error; cause is only logged, because it can name local paths.
func (r *Receiver) failLocked(message string, cause error) {
	log.Error().Err(cause).Str("case", r.cfg.CaseName).Msg("Network ingestion persistence failed: " + message)
	if r.persistFailed {
		// A checkpoint outside r.mu can fail after another failure stopped
		// receipt. The first failure's error stays, as on the manifest.
		return
	}
	r.state.Health = HealthFailed
	r.state.Lifecycle = LifecycleReceiveFailed
	r.state.Error = message
	// Never checkpoint live offsets after an append/fsync/checkpoint failure.
	// The previous manifest remains the recovery boundary and any surviving
	// spool tail will be replayed on restart. Once persistFailed is set,
	// flushLocked refuses to checkpoint, so neither the flush loop nor
	// Finalize nor Close writes the in-memory state, and a checkpoint that
	// was being prepared outside r.mu is dropped. Only the stop itself is
	// recorded on that manifest, so that a restart does not report the
	// session healthy.
	r.persistFailed = true
	r.recordReceiveStopLocked()
	if r.listener != nil {
		_ = r.listener.Close()
		r.listener = nil
	}
	r.shutdownOnce.Do(func() { close(r.shutdown) })
	// Do not wait here: failLocked is called with r.mu held and may run on one
	// of these handlers. Closing a snapshot wakes idle Peek/read/permit waits;
	// handler defers remove themselves and drive active_connections to zero.
	r.closeConnections()
}

// activeConnections counts the registered sender connections. addConnection
// acquires r.mu before registering a connection, so a caller that holds r.mu
// gets one atomic admission and finalization boundary without exposing peer
// identities.
func (r *Receiver) activeConnections() int {
	r.connectionsMu.Lock()
	defer r.connectionsMu.Unlock()
	return len(r.connections)
}

func (r *Receiver) closeNetwork() {
	r.mu.Lock()
	listener := r.listener
	r.listener = nil
	r.mu.Unlock()
	if listener != nil {
		_ = listener.Close()
	}
	r.closeConnections()
	r.connectionsWG.Wait()
}

// closeConnections closes a snapshot of the sender connections and does not
// wait for their handlers.
func (r *Receiver) closeConnections() {
	r.connectionsMu.Lock()
	connections := make([]net.Conn, 0, len(r.connections))
	for connection := range r.connections {
		connections = append(connections, connection)
	}
	r.connectionsMu.Unlock()
	for _, connection := range connections {
		_ = connection.Close()
	}
}

// Close stops network receipt and releases the exclusive session lock. An open
// manifest remains recoverable on the next Open call.
func (r *Receiver) Close() error {
	r.finalizeMu.Lock()
	defer r.finalizeMu.Unlock()
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	r.mu.Unlock()
	r.shutdownOnce.Do(func() { close(r.shutdown) })
	r.closeNetwork()
	if connections := r.interruptedConnections.Load(); connections > 0 {
		// Whatever these senders had not sent completely is lost: THOR does not
		// resend, and Report-count coverage shows the gap once a scan reports.
		log.Warn().Str("case", r.cfg.CaseName).Int64("connections", connections).
			Int64("discarded_frames", r.discardedFrames.Load()).
			Msg("Network ingestion receiver stopped while THOR senders were connected; records still in transit were not received")
	}
	r.stopFlushLoop()
	r.processMu.Lock()
	r.mu.Lock()
	var flushErr error
	// After a persistence failure the last durable manifest stays the recovery
	// boundary (see failLocked), so Close writes nothing.
	if !r.persistFailed {
		r.checkpointTransportLocked()
		r.dirtyManifest = true
		flushErr = r.flushLocked()
		if flushErr != nil {
			r.failLocked("could not checkpoint receiver while closing", flushErr)
		}
	}
	r.mu.Unlock()
	r.processMu.Unlock()
	var lockErr error
	if r.lock != nil {
		lockErr = r.lock.Close()
		r.lock = nil
	}
	if flushErr != nil {
		return fmt.Errorf("checkpoint receiver while closing")
	}
	return lockErr
}

func timePointer(value time.Time) *time.Time {
	copy := value.UTC()
	return &copy
}

func maxHealth(current, next HealthState) HealthState {
	rank := map[HealthState]int{HealthHealthy: 0, HealthDegraded: 1, HealthFailed: 2}
	if rank[next] > rank[current] {
		return next
	}
	return current
}

func sortedScanKeys(scans map[string]*manifestScan) []string {
	keys := make([]string, 0, len(scans))
	for key := range scans {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
