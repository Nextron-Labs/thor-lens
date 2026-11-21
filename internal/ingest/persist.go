package ingest

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/rs/zerolog/log"
)

// manifestVersion 2 keeps the sources, scans and removed scans in the scan
// log that the manifest names (see scan_log.go). Version 1 kept them in the
// manifest itself; Open upgrades such a session, and the committed-state
// readers still read it.
const (
	manifestVersion           = 2
	manifestVersionSingleFile = 1
)

const (
	manifestFileName    = "manifest.json"
	diagnosticFileName  = "receiver-diagnostics.jsonl"
	sessionLockFileName = ".receiver.lock"
)

// errCheckpointsStopped is returned by flushLocked after failLocked. Only a
// restart continues the session, from its last durable checkpoint.
var errCheckpointsStopped = errors.New("no checkpoint is written after a persistence failure; restarting the receiver recovers from the last checkpoint")

type manifest struct {
	Version             int                             `json:"version"`
	SessionID           string                          `json:"session_id"`
	CaseName            string                          `json:"case_name"`
	AutoManaged         bool                            `json:"auto_managed,omitempty"`
	ConnectionsAccepted int64                           `json:"connections_accepted"`
	DeniedConnections   int64                           `json:"denied_connections"`
	TransportErrors     int64                           `json:"transport_errors"`
	Lifecycle           LifecycleState                  `json:"lifecycle"`
	Health              HealthState                     `json:"health"`
	Records             int64                           `json:"records"`
	Bytes               int64                           `json:"bytes"`
	Rejected            int64                           `json:"rejected"`
	Diagnostics         int64                           `json:"diagnostics"`
	FirstReceivedAt     *time.Time                      `json:"first_received_at,omitempty"`
	LastReceivedAt      *time.Time                      `json:"last_received_at,omitempty"`
	FinalizedAt         *time.Time                      `json:"finalized_at,omitempty"`
	AllowPartial        bool                            `json:"allow_partial"`
	Error               string                          `json:"error,omitempty"`
	RefusedRecords      int64                           `json:"refused_records,omitempty"`
	UnstoredDiagnostics int64                           `json:"unstored_diagnostics,omitempty"`
	ScanLog             *manifestScanLog                `json:"scan_log,omitempty"`
	Sources             map[string]*manifestSource      `json:"sources,omitempty"`
	Scans               map[string]*manifestScan        `json:"scans,omitempty"`
	RemovedScans        map[string]*manifestRemovedScan `json:"removed_scans,omitempty"`
	Diagnostic          *manifestSource                 `json:"diagnostic_source,omitempty"`

	// The rejected frames of connections that carried no scan, the causes of
	// a degraded health since the last acknowledgement, and the
	// acknowledgements (see provenance.go and health_acknowledgement.go).
	UnattributedFrames     int64                                     `json:"unattributed_frames,omitempty"`
	HealthCauses           map[string]int64                          `json:"health_causes,omitempty"`
	HealthAcknowledgements []timeline.IngestionHealthAcknowledgement `json:"health_acknowledgements,omitempty"`
}

type manifestSource struct {
	Key          string `json:"key"`
	RelativePath string `json:"relative_path"`
	timeline.SourceEvidence
}

type manifestScan struct {
	Key     string `json:"key"`
	ScanRef string `json:"scan_ref,omitempty"`
	timeline.ScanEvidence
	FooterStarted bool `json:"footer_started,omitempty"`
}

type manifestRemovedScan struct {
	Key                string     `json:"key"`
	ScanRef            string     `json:"scan_ref"`
	Hostname           string     `json:"hostname"`
	ScanID             string     `json:"scan_id"`
	Records            int64      `json:"records"`
	Bytes              int64      `json:"bytes"`
	FirstReceivedAt    *time.Time `json:"first_received_at,omitempty"`
	LastReceivedAt     *time.Time `json:"last_received_at,omitempty"`
	RemovedAt          *time.Time `json:"removed_at"`
	SourceName         string     `json:"source_name,omitempty"`
	SourceRelativePath string     `json:"source_relative_path,omitempty"`
	SourceDiscarded    bool       `json:"source_discarded,omitempty"`
	IgnoredRecords     int64      `json:"ignored_records,omitempty"`
	LastIgnoredAt      *time.Time `json:"last_ignored_at,omitempty"`
}

func newManifest(caseName string, automatic ...bool) (manifest, error) {
	sessionID, err := newSessionID()
	if err != nil {
		return manifest{}, fmt.Errorf("create ingestion session identity: %w", err)
	}
	autoManaged := len(automatic) > 0 && automatic[0]
	return manifest{
		Version:      manifestVersion,
		SessionID:    sessionID,
		CaseName:     caseName,
		AutoManaged:  autoManaged,
		Lifecycle:    LifecycleOpen,
		Health:       HealthHealthy,
		ScanLog:      &manifestScanLog{},
		Sources:      make(map[string]*manifestSource),
		Scans:        make(map[string]*manifestScan),
		RemovedScans: make(map[string]*manifestRemovedScan),
	}, nil
}

// loadOrCreateManifest returns created=true only when this call durably created
// the receiver manifest. Callers can therefore distinguish a new session from
// recovery of a session that was already owned by an earlier receiver run.
func loadOrCreateManifest(sessionDir, caseName string, automatic bool) (state manifest, created bool, err error) {
	path := filepath.Join(sessionDir, manifestFileName)
	if info, statErr := os.Lstat(path); statErr == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return manifest{}, false, fmt.Errorf("ingestion manifest is not a protected regular file")
		}
	} else if !os.IsNotExist(statErr) {
		return manifest{}, false, fmt.Errorf("inspect ingestion manifest: %w", statErr)
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		state, createErr := newManifest(caseName, automatic)
		if createErr != nil {
			return manifest{}, false, createErr
		}
		if err := saveManifest(sessionDir, state); err != nil {
			return manifest{}, false, err
		}
		return state, true, nil
	}
	if err != nil {
		return manifest{}, false, fmt.Errorf("read ingestion manifest: %w", err)
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return manifest{}, false, fmt.Errorf("decode ingestion manifest: %w", err)
	}
	upgrade := false
	switch state.Version {
	case manifestVersion:
		if err := readScanLog(sessionDir, &state); err != nil {
			return manifest{}, false, fmt.Errorf("read ingestion scan log: %w", err)
		}
	case manifestVersionSingleFile:
		// The sources and scans are in the manifest. Saving it below moves them
		// into a scan log; a binary that knows only version 1 refuses the
		// session from then on.
		upgrade = true
		state.Version = manifestVersion
		state.ScanLog = nil
	default:
		return manifest{}, false, fmt.Errorf("unsupported ingestion manifest version %d", state.Version)
	}
	if state.CaseName != caseName {
		return manifest{}, false, fmt.Errorf("ingestion manifest belongs to a different case")
	}
	if state.SessionID == "" {
		return manifest{}, false, fmt.Errorf("ingestion manifest has no session identity")
	}
	if automatic && !state.AutoManaged {
		return manifest{}, false, ErrAutomaticCaseConflict
	}
	changed := normalizeManifestAdditions(&state) || upgrade
	if state.Health == "" {
		state.Health = HealthHealthy
		changed = true
	}
	if changed {
		if err := saveManifest(sessionDir, state); err != nil {
			return manifest{}, false, err
		}
	}
	return state, false, nil
}

func normalizeManifestAdditions(state *manifest) bool {
	changed := false
	if state.ScanLog == nil {
		state.ScanLog = &manifestScanLog{}
		changed = true
	}
	if state.Sources == nil {
		state.Sources = make(map[string]*manifestSource)
		changed = true
	}
	if state.Scans == nil {
		state.Scans = make(map[string]*manifestScan)
		changed = true
	}
	if state.RemovedScans == nil {
		state.RemovedScans = make(map[string]*manifestRemovedScan)
		changed = true
	}
	for key, source := range state.Sources {
		if source != nil && source.Key == "" {
			source.Key = key
			changed = true
		}
	}
	for key, scan := range state.Scans {
		if scan == nil {
			continue
		}
		if scan.Key == "" {
			scan.Key = key
			changed = true
		}
		if scan.ScanRef == "" {
			scan.ScanRef = stableScanRef(state.SessionID, key)
			changed = true
		}
		// What a receiver before the bounds kept of sender-chosen levels and
		// error text.
		for _, counts := range []*map[string]int64{&scan.Assessments, &scan.Messages, &scan.ReportedAssessments, &scan.ReportedMessages} {
			if folded, refolded := foldedCounts(*counts); refolded {
				*counts = folded
				changed = true
			}
		}
		if message := truncateText(scan.LastErrorMessage, maxErrorMessageBytes); message != scan.LastErrorMessage {
			scan.LastErrorMessage = message
			changed = true
		}
	}
	for key, removed := range state.RemovedScans {
		if removed == nil {
			continue
		}
		if removed.Key == "" {
			removed.Key = key
			changed = true
		}
		if removed.ScanRef == "" {
			removed.ScanRef = stableScanRef(state.SessionID, key)
			changed = true
		}
	}
	return changed
}

func stableScanRef(sessionID, key string) string {
	digest := sha256.Sum256([]byte("thorlens-ingest-scan-v1\x00" + sessionID + "\x00" + key))
	return "scan-" + hex.EncodeToString(digest[:16])
}

func newSessionID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}

// saveManifest publishes state in full: it writes every identity to a new
// scan log and then a manifest that names it. Once that manifest is durable,
// it points state.ScanLog, which the caller's copy of state shares, at the new
// log, so that the caller's next checkpoint appends to it. A save that fails
// leaves the caller's scan log as it was; the new log has a name no manifest
// used before, so the caller never writes into a log that a published
// manifest names.
func saveManifest(sessionDir string, state manifest) error {
	shared := state.ScanLog
	if shared != nil {
		local := *shared
		state.ScanLog = &local
	}
	write, _, err := compactScanLog(&state)
	if err != nil {
		return err
	}
	if err := writeScanLog(sessionDir, []scanLogWrite{write}); err != nil {
		return err
	}
	if err := saveManifestHeader(sessionDir, state); err != nil {
		return err
	}
	if shared != nil {
		*shared = *state.ScanLog
	}
	return nil
}

// saveManifestHeader publishes state's manifest file alone. The scan log it
// names must hold state's sources and scans already, up to its length: state
// is a committed manifest that changes only outside them.
func saveManifestHeader(sessionDir string, state manifest) error {
	data, err := encodeManifest(state)
	if err != nil {
		return err
	}
	temp, err := writeManifestFile(sessionDir, data)
	if err != nil {
		return err
	}
	if err := renameManifest(sessionDir, temp); err != nil {
		return err
	}
	return syncManifestDirectory(sessionDir)
}

// encodeManifest encodes the manifest file of state: everything but the
// sources, scans and removed scans, which are in the scan log it names.
func encodeManifest(state manifest) ([]byte, error) {
	state.Version = manifestVersion
	state.Sources, state.Scans, state.RemovedScans = nil, nil, nil
	// Compact: every group checkpoint rewrites the whole manifest, and
	// indenting it doubles the encoding time and adds 40% to its size.
	data, err := json.Marshal(state)
	if err != nil {
		return nil, fmt.Errorf("encode ingestion manifest: %w", err)
	}
	return data, nil
}

// writeManifestFile writes data to a new synced temporary file in sessionDir
// and returns its path, for renameManifest.
func writeManifestFile(sessionDir string, data []byte) (string, error) {
	temp, err := os.CreateTemp(sessionDir, ".manifest-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temporary ingestion manifest: %w", err)
	}
	removeTemp := true
	defer func() {
		_ = temp.Close()
		if removeTemp {
			_ = os.Remove(temp.Name())
		}
	}()
	if err := temp.Chmod(0o600); err != nil {
		return "", fmt.Errorf("protect temporary ingestion manifest: %w", err)
	}
	if _, err := temp.Write(data); err != nil {
		return "", fmt.Errorf("write temporary ingestion manifest: %w", err)
	}
	if err := temp.Sync(); err != nil {
		return "", fmt.Errorf("sync temporary ingestion manifest: %w", err)
	}
	if err := temp.Close(); err != nil {
		return "", fmt.Errorf("close temporary ingestion manifest: %w", err)
	}
	removeTemp = false
	return temp.Name(), nil
}

// renameManifest replaces the manifest in sessionDir with the temporary file
// temp, or removes temp if it cannot.
func renameManifest(sessionDir, temp string) error {
	defer manifestPublications.Add(1)
	if err := renameWithRetry(temp, filepath.Join(sessionDir, manifestFileName)); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("publish ingestion manifest: %w", err)
	}
	return nil
}

// syncManifestDirectory makes the rename of a manifest durable.
func syncManifestDirectory(sessionDir string) error {
	if err := syncDirectory(sessionDir); err != nil {
		return fmt.Errorf("sync ingestion session directory: %w", err)
	}
	return nil
}

// markDirtyLocked records a change for the next group checkpoint. It returns
// true when the record that the change appended to source fills a group of
// checkpointRecordLimit records; the caller then asks for a checkpoint (see
// checkpointRequestLocked).
func (r *Receiver) markDirtyLocked(source *manifestSource) bool {
	r.dirtyManifest = true
	if source == nil {
		return false
	}
	if source != r.state.Diagnostic {
		r.dirtyKeys[source.Key] = struct{}{}
	}
	r.dirtySources[source.RelativePath] = struct{}{}
	r.pendingRecords++
	return r.pendingRecords >= checkpointRecordLimit
}

// checkpointSnapshot is a receiver state fixed for a group checkpoint: its
// generation, its encoded manifest, the spools that must be synced before the
// manifest may list their bytes, the scan log writes it makes first and the
// log its manifest names.
type checkpointSnapshot struct {
	generation  uint64
	manifest    []byte
	spools      []string
	scanLog     []scanLogWrite
	scanLogFile string
}

// checkpointRequest asks for a group checkpoint once the caller has released
// r.mu: need is the generation the checkpoint must reach, failure the public
// error if it fails. The zero request asks for none.
type checkpointRequest struct {
	need    uint64
	failure string
}

// checkpointRequestLocked asks for a checkpoint of every change so far.
func (r *Receiver) checkpointRequestLocked(failure string) checkpointRequest {
	return checkpointRequest{need: r.generation + 1, failure: failure}
}

// checkpointIfRequested runs the checkpoint that request asks for, if any.
// Callers defer it before they defer releasing r.mu, so it runs after that.
func (r *Receiver) checkpointIfRequested(request *checkpointRequest) {
	if request.need != 0 {
		r.checkpoint(*request)
	}
}

// checkpoint is the group commit of the flush loop and of a sender whose
// record asked for one. It fixes the state under r.mu, syncs the spools and
// writes the new manifest after releasing r.mu, so records keep arriving
// meanwhile, and renames the manifest into place under r.mu again. flushMu
// keeps one such checkpoint in flight. The caller holds processMu for reading,
// which keeps the checkpoint apart from Finalize, scan removal and Close. A
// request that an earlier checkpoint reached returns at once: that checkpoint
// was published, or the receiver has stopped.
func (r *Receiver) checkpoint(request checkpointRequest) {
	r.flushMu.Lock()
	defer r.flushMu.Unlock()
	r.mu.Lock()
	if r.transportChangedLocked() {
		// A denied connection or transport error alone reaches the next
		// checkpoint, which takes the counters (see snapshotLocked).
		r.dirtyManifest = true
	}
	if r.persistFailed || !r.dirtyManifest || r.generation >= request.need {
		r.mu.Unlock()
		return
	}
	snapshot, err := r.snapshotLocked()
	if err != nil {
		r.failLocked(request.failure, err)
		r.mu.Unlock()
		return
	}
	r.inFlight = &snapshot
	r.mu.Unlock()

	temp, err := r.prepareCheckpoint(snapshot)

	r.mu.Lock()
	r.inFlight = nil
	published := false
	if err == nil {
		published, err = r.publishCheckpointLocked(snapshot, temp)
	}
	// errCheckpointsStopped means that another checkpoint failed first, and
	// its caller stops the receiver.
	if err != nil && !errors.Is(err, errCheckpointsStopped) {
		r.failLocked(request.failure, err)
	}
	sweep := published && r.sweepScanLogs
	r.mu.Unlock()
	if !published {
		return
	}
	if err := syncManifestDirectory(r.sessionDir); err != nil {
		r.mu.Lock()
		r.failLocked(request.failure, err)
		r.mu.Unlock()
		return
	}
	if sweep {
		r.mu.Lock()
		r.sweepScanLogsLocked()
		r.mu.Unlock()
	}
}

// flushLocked is the group-commit boundary for callers that hold r.mu until
// the checkpoint is published: Finalize, scan removal, Close and the first
// diagnostic. Every dirty spool is fsynced before the manifest can advertise
// its new byte/count state. A crash before the manifest rename leaves only a
// replayable spool tail; a crash afterward has a checkpoint whose source sizes
// are already durable. A checkpoint in flight outside r.mu is included, so the
// manifest in place holds the current state when flushLocked returns.
//
// After failLocked it writes nothing and returns errCheckpointsStopped: a
// retried fsync can report success for data that never reached the disk.
func (r *Receiver) flushLocked() error {
	if r.persistFailed {
		return errCheckpointsStopped
	}
	if !r.dirtyManifest && r.inFlight == nil {
		return nil
	}
	snapshot, err := r.snapshotLocked()
	if err != nil {
		return err
	}
	temp, err := r.prepareCheckpoint(snapshot)
	if err != nil {
		return err
	}
	if _, err := r.publishCheckpointLocked(snapshot, temp); err != nil {
		return err
	}
	if err := syncManifestDirectory(r.sessionDir); err != nil {
		return err
	}
	r.sweepScanLogsLocked()
	return nil
}

// snapshotLocked fixes the receiver state for a checkpoint. Its spools are
// the dirty ones and those of a checkpoint in flight, which may not have
// synced them yet although this manifest lists their bytes too; so are its
// scan log writes: those of the checkpoint in flight, and one that appends
// the identities that changed or compacts the log. The changes count as
// checkpointed from here on: if the checkpoint fails, its caller stops the
// receiver.
func (r *Receiver) snapshotLocked() (checkpointSnapshot, error) {
	r.checkpointTransportLocked()
	var writes []scanLogWrite
	if r.inFlight != nil {
		writes = append(writes, r.inFlight.scanLog...)
	}
	if len(r.dirtyKeys) > 0 || r.state.ScanLog == nil || r.state.ScanLog.File == "" {
		keys := make([]string, 0, len(r.dirtyKeys))
		for key := range r.dirtyKeys {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		write, retired, err := planScanLogWrite(&r.state, keys)
		if err != nil {
			return checkpointSnapshot{}, err
		}
		writes = append(writes, write)
		r.sweepScanLogs = r.sweepScanLogs || retired != ""
	}
	data, err := encodeManifest(r.state)
	if err != nil {
		return checkpointSnapshot{}, err
	}
	spools := make([]string, 0, len(r.dirtySources))
	for relative := range r.dirtySources {
		spools = append(spools, relative)
	}
	if r.inFlight != nil {
		for _, relative := range r.inFlight.spools {
			if _, dirty := r.dirtySources[relative]; !dirty {
				spools = append(spools, relative)
			}
		}
	}
	sort.Strings(spools)
	r.generation++
	clear(r.dirtySources)
	clear(r.dirtyKeys)
	r.dirtyManifest = false
	r.pendingRecords = 0
	return checkpointSnapshot{
		generation: r.generation, manifest: data, spools: spools,
		scanLog: writes, scanLogFile: r.state.ScanLog.File,
	}, nil
}

// prepareCheckpoint syncs the spools of snapshot and writes its manifest to a
// synced temporary file: the part of a checkpoint that may run outside r.mu.
// writeMu keeps two of them apart. After a failure it writes nothing more and
// returns errCheckpointsStopped: a retried fsync can report success for data
// that never reached the disk.
func (r *Receiver) prepareCheckpoint(snapshot checkpointSnapshot) (string, error) {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	if r.writeFailed {
		return "", errCheckpointsStopped
	}
	temp := ""
	err := r.syncSpools(snapshot.spools)
	if err == nil {
		err = writeScanLog(r.sessionDir, snapshot.scanLog)
	}
	if err == nil {
		temp, err = writeManifestFile(r.sessionDir, snapshot.manifest)
	}
	r.writeFailed = err != nil
	return temp, err
}

func (r *Receiver) syncSpools(paths []string) error {
	for _, relative := range paths {
		path, err := r.sourcePath(relative)
		if err != nil {
			return fmt.Errorf("validate dirty source %s before checkpoint: %w", relative, err)
		}
		file, err := openWriteNoFollow(path, 0o600)
		if err != nil {
			return fmt.Errorf("open dirty source before checkpoint: %w", err)
		}
		syncErr := file.Sync()
		closeErr := file.Close()
		if syncErr != nil || closeErr != nil {
			return fmt.Errorf("sync dirty source before checkpoint: %w", errors.Join(syncErr, closeErr))
		}
	}
	return nil
}

// publishCheckpointLocked renames temp, the prepared manifest of snapshot,
// into place, and reports whether it did. A newer manifest in place lists the
// same spool bytes and scan log writes, which its checkpoint synced and made
// (see snapshotLocked), so an older snapshot is dropped instead, as is one
// that a receiver failure overtook: the last manifest stays the recovery
// boundary.
func (r *Receiver) publishCheckpointLocked(snapshot checkpointSnapshot, temp string) (bool, error) {
	if r.persistFailed || snapshot.generation <= r.publishedGeneration {
		_ = os.Remove(temp)
		return false, nil
	}
	if err := renameManifest(r.sessionDir, temp); err != nil {
		return false, err
	}
	r.publishedGeneration = snapshot.generation
	r.publishedScanLog = snapshot.scanLogFile
	return true, nil
}

// sweepScanLogsLocked removes the scan logs that a compaction replaced, once
// a later checkpoint is published and its directory synced. It keeps the log
// of the last published checkpoint, the current log and that of a checkpoint
// in flight: any of them can still be published or be the recovery boundary.
// A full save (saveManifest) replaces the log too, and leaves the old one to
// this sweep or to the next Open.
func (r *Receiver) sweepScanLogsLocked() {
	if !r.sweepScanLogs {
		return
	}
	r.sweepScanLogs = false
	keep := []string{r.publishedScanLog, r.state.ScanLog.File}
	if r.inFlight != nil {
		keep = append(keep, r.inFlight.scanLogFile)
	}
	removeScanLogs(r.sessionDir, keep...)
}

func (r *Receiver) flushLoop() {
	ticker := time.NewTicker(checkpointInterval)
	defer func() {
		ticker.Stop()
		close(r.flushDone)
	}()
	for {
		select {
		case <-ticker.C:
			r.checkSpace()
			r.processMu.RLock()
			r.mu.RLock()
			request := r.checkpointRequestLocked("could not checkpoint received THOR records")
			r.mu.RUnlock()
			r.checkpoint(request)
			r.processMu.RUnlock()
		case <-r.flushStop:
			// The receiver is closing, perhaps after the cause of a failure was
			// fixed: a stop that failLocked could not record gets one more try.
			r.mu.Lock()
			if r.stopUnrecorded {
				r.recordReceiveStopLocked()
			}
			r.mu.Unlock()
			return
		}
	}
}

func (r *Receiver) stopFlushLoop() {
	r.flushStopOnce.Do(func() { close(r.flushStop) })
	<-r.flushDone
}

// ensureManagedDirectory creates exactly one managed directory component and
// refuses pre-existing symlinks or non-directories. Its parent must already be
// trusted and present; callers use it component-by-component so MkdirAll never
// follows an attacker-controlled .incoming/session/sources symlink.
func ensureManagedDirectory(path string, mode os.FileMode) error {
	info, err := os.Lstat(path)
	created := false
	if os.IsNotExist(err) {
		if err := os.Mkdir(path, mode); err != nil && !os.IsExist(err) {
			return err
		}
		created = true
		info, err = os.Lstat(path)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("managed path is not a directory")
	}
	if err := os.Chmod(path, mode); err != nil {
		return err
	}
	verified, err := os.Lstat(path)
	if err != nil || verified.Mode()&os.ModeSymlink != 0 || !verified.IsDir() {
		return fmt.Errorf("managed directory changed during validation")
	}
	if created {
		if err := syncDirectory(path); err != nil {
			return err
		}
		return syncDirectory(filepath.Dir(path))
	}
	return nil
}

// recoverSpools replays the spool tails beyond the last checkpoint, including
// the spools of sources created after it. valid is false when a spool does not
// match the checkpoint or cannot be attributed; receipt then stays stopped.
func (r *Receiver) recoverSpools() (valid bool, err error) {
	original, err := cloneManifest(r.state)
	if err != nil {
		return false, fmt.Errorf("prepare transactional spool recovery")
	}
	changed, torn, err := r.replaySpoolTails()
	if err != nil {
		r.state = original
		r.state.Health = HealthFailed
		r.state.Lifecycle = LifecycleReceiveFailed
		r.state.Error = "one or more durable source spools failed recovery validation"
		// As in failLocked, the cause is only logged: it can name local paths.
		log.Error().Err(err).Str("case", r.cfg.CaseName).Msg("Network ingestion recovery failed: " + r.state.Error)
		// Do not overwrite the last checkpoint after a partial replay failure.
		// A later restart must replay from the same durable offsets without
		// double-counting lines already reduced in this failed attempt. Only
		// the stop is recorded on it, as failLocked does, so that a restart
		// after a crash does not report the session healthy. Open has started
		// no other goroutine yet, so r.mu is not needed.
		r.recordReceiveStopLocked()
		return false, nil
	}
	if changed {
		if err := saveManifest(r.sessionDir, r.state); err != nil {
			return true, err
		}
	}
	// A torn spool is set aside only once the manifest counts it: a crash in
	// between counts it again on the next start, rather than not at all.
	for _, relative := range torn {
		if err := r.setAsideTornSpool(relative); err != nil {
			return true, fmt.Errorf("set aside torn source spool: %w", err)
		}
	}
	return true, nil
}

// replaySpoolTails replays into the manifest the tail of each listed spool,
// of the diagnostic spool and of each spool that the manifest does not list
// yet, and counts the torn spools it returns. changed reports whether the
// manifest changed. It stops at the first spool that fails validation and
// returns the failure, with the manifest partly replayed.
func (r *Receiver) replaySpoolTails() (changed bool, torn []string, err error) {
	for _, source := range r.state.Sources {
		replayed, err := r.recoverSpool(source, false)
		if err != nil {
			return false, nil, err
		}
		changed = changed || replayed
	}
	replayed, err := r.recoverSpool(r.state.Diagnostic, true)
	if err != nil {
		return false, nil, err
	}
	changed = changed || replayed
	unlisted, torn, attributed := r.unlistedSpools()
	if !attributed {
		return false, nil, errors.New("an unlisted source spool cannot be attributed")
	}
	for _, source := range unlisted {
		// Created after the last checkpoint, so all of the spool is a tail.
		r.state.Sources[source.Key] = source
		replayed, err := r.recoverSpool(source, false)
		if err != nil {
			return false, nil, err
		}
		changed = changed || replayed
	}
	for range torn {
		// Counted as the same bytes were counted when a new source was listed
		// before its first append.
		r.state.Rejected++
		r.state.Diagnostics++
		r.state.addHealthCause(healthCauseRecoveredRejections)
		changed = true
	}
	return changed, torn, nil
}

// recoverSpool replays the tail of the spool of source beyond its checkpoint:
// it validates the spool against the checkpoint, replays the tail, makes it
// durable and advances the checkpoint past it. replayed is false when the
// spool holds no tail. A failure leaves the manifest partly replayed, and its
// error names the spool for the log.
func (r *Receiver) recoverSpool(source *manifestSource, diagnostic bool) (replayed bool, err error) {
	if source == nil {
		return false, nil
	}
	defer func() {
		if err != nil {
			err = fmt.Errorf("spool %s: %w", source.RelativePath, err)
		}
	}()
	path, info, err := r.statSpool(source)
	if err != nil || info == nil {
		return false, err
	}
	partial, err := r.replaySpoolTail(path, info, source, diagnostic)
	if err != nil {
		return false, err
	}
	addedDelimiter, err := delimitOrSyncSpool(path, partial)
	if err != nil {
		return false, err
	}
	r.advanceRecoveredSource(source, info.Size()+addedDelimiter, info.ModTime().UTC())
	return true, nil
}

// statSpool validates the spool of source against its checkpoint. It returns
// the spool's path and file information when the spool holds a tail beyond
// the checkpoint, and nil information when it holds none: the spool is as
// long as the checkpoint, or a source listed before its first append has no
// spool yet.
func (r *Receiver) statSpool(source *manifestSource) (path string, info os.FileInfo, err error) {
	path, err = r.sourcePath(source.RelativePath)
	if err != nil {
		return "", nil, err
	}
	info, err = os.Lstat(path)
	if os.IsNotExist(err) && source.Bytes == 0 {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", nil, errors.New("source spool is not a regular file")
	}
	if info.Size() < source.Bytes {
		return "", nil, errors.New("source spool is shorter than its checkpoint")
	}
	if info.Size() == source.Bytes {
		return "", nil, nil
	}
	return path, info, nil
}

// replaySpoolTail reduces the tail of the spool at path beyond the checkpoint
// of source into the manifest (see replayDurableTail). partial reports a tail
// whose last line has no newline.
func (r *Receiver) replaySpoolTail(path string, info os.FileInfo, source *manifestSource, diagnostic bool) (partial bool, err error) {
	file, openErr := os.Open(path)
	if openErr != nil {
		return false, openErr
	}
	if _, seekErr := file.Seek(source.Bytes, io.SeekStart); seekErr != nil {
		_ = file.Close()
		return false, seekErr
	}
	partial, readErr := r.replayDurableTail(file, info.Size()-source.Bytes, source, diagnostic, info.ModTime().UTC())
	closeErr := file.Close()
	if readErr != nil || closeErr != nil {
		return false, errors.Join(readErr, closeErr)
	}
	return partial, nil
}

// delimitOrSyncSpool makes the replayed tail of the spool at path durable
// before the checkpoint advances past it. A partial tail is delimited first,
// so that the next record starts on a line of its own; addedDelimiter is the
// byte that adds.
func delimitOrSyncSpool(path string, partial bool) (addedDelimiter int64, err error) {
	if partial {
		appendFile, appendErr := openAppendNoFollow(path, 0o600)
		if appendErr != nil {
			return 0, appendErr
		}
		written, writeErr := appendFile.Write([]byte{'\n'})
		if writeErr == nil && written != 1 {
			writeErr = io.ErrShortWrite
		}
		if writeErr == nil {
			writeErr = appendFile.Sync()
		}
		closeAppendErr := appendFile.Close()
		if writeErr != nil || closeAppendErr != nil {
			return 0, errors.Join(writeErr, closeAppendErr)
		}
		return 1, nil
	}
	// The tail may have survived only in the OS page cache after the
	// previous process died. Make it durable before advancing the
	// manifest checkpoint to the observed physical EOF.
	syncFile, syncOpenErr := openWriteNoFollow(path, 0o600)
	if syncOpenErr != nil {
		return 0, syncOpenErr
	}
	syncErr := syncFile.Sync()
	closeSyncErr := syncFile.Close()
	if syncErr != nil || closeSyncErr != nil {
		return 0, errors.Join(syncErr, closeSyncErr)
	}
	return 0, nil
}

// advanceRecoveredSource advances the checkpoint of source to size, past its
// replayed tail, which was received when its spool was last written: observed.
func (r *Receiver) advanceRecoveredSource(source *manifestSource, size int64, observed time.Time) {
	delta := size - source.Bytes
	r.state.Bytes += delta
	source.Bytes = size
	if r.state.FirstReceivedAt == nil || observed.Before(*r.state.FirstReceivedAt) {
		r.state.FirstReceivedAt = timePointer(observed)
	}
	if r.state.LastReceivedAt == nil || observed.After(*r.state.LastReceivedAt) {
		r.state.LastReceivedAt = timePointer(observed)
	}
}

// unlistedSpools returns a source for each spool in sources/ that the
// manifest does not list. A new source's records reach its spool at once, but
// only the next group checkpoint lists the source, so a crash in between
// leaves the spool unlisted. Spools retained for removed scans are skipped.
// torn lists the unlisted spools that hold nothing but a cut-off first write
// (see unlistedSpoolSource). attributed is false when any other unlisted spool
// that holds bytes cannot be attributed: recovery must not leave it for a
// later record of a scan to append to.
func (r *Receiver) unlistedSpools() (sources []*manifestSource, torn []string, attributed bool) {
	directory := filepath.Join(r.sessionDir, "sources")
	info, err := os.Lstat(directory)
	if os.IsNotExist(err) {
		return nil, nil, true
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, nil, false
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, nil, false
	}
	known := make(map[string]bool, len(r.state.Sources)+len(r.state.RemovedScans))
	for _, source := range r.state.Sources {
		if source != nil {
			known[filepath.Clean(source.RelativePath)] = true
		}
	}
	for _, removed := range r.state.RemovedScans {
		if removed != nil && removed.SourceRelativePath != "" {
			known[filepath.Clean(removed.SourceRelativePath)] = true
		}
	}
	for _, entry := range entries {
		name := entry.Name()
		relative := filepath.Join("sources", name)
		if known[relative] || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		source, cutOff, attributed := r.unlistedSpoolSource(relative)
		if !attributed {
			log.Error().Str("case", r.cfg.CaseName).Str("spool", relative).
				Msg("Network ingestion recovery cannot attribute an unlisted spool to the scan it is named after")
			return nil, nil, false
		}
		if cutOff {
			torn = append(torn, relative)
		} else if source != nil {
			sources = append(sources, source)
		}
	}
	return sources, torn, true
}

// unlistedSpoolSource returns the source that a spool not in the manifest
// belongs to: the scan of its first record, which the receiver names the spool
// after. A crash can cut that record off; its scan is then read from the
// record's meta object, if that was written in full. source is nil for an
// empty spool and for one of a removed scan. torn is true for a spool that
// holds at most one record's bytes, no newline and no complete meta object:
// nothing but a first write that a crash cut off, which names no scan.
func (r *Receiver) unlistedSpoolSource(relative string) (source *manifestSource, torn, attributed bool) {
	path, err := r.sourcePath(relative)
	if err != nil {
		return nil, false, false
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, false, false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, false, false
	}
	first, err := bufio.NewReader(io.LimitReader(file, int64(r.cfg.MaxRecordBytes)+1)).ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, false, false
	}
	if len(first) == 0 {
		return nil, false, true
	}
	if ambiguous := sourceForIdentity("ambiguous", "", "", true); relative == ambiguous.RelativePath {
		// Replay counts each line that is not an ambiguous record as a diagnostic.
		return ambiguous, false, true
	}
	record, complete := bytes.CutSuffix(first, []byte{'\n'})
	hostname, scanID, identified := spoolRecordIdentity(record, complete)
	if !identified {
		torn = !complete && int64(len(first)) == info.Size() && len(first) <= r.cfg.MaxRecordBytes
		return nil, torn, torn
	}
	key, hostname, scanID, ambiguous := canonicalIdentity(hostname, scanID)
	if folded, ok := foldedSampleIdentity(hostname, scanID); ok && !ambiguous && folded.RelativePath == relative {
		// The spool of a Thunderstorm collection starts with a sample, whose
		// scan ID has the sample counter (see thunderstorm.go).
		folded.SampleScanIDs = true
		if r.state.RemovedScans[folded.Key] != nil || r.state.Sources[folded.Key] != nil {
			return nil, false, r.state.RemovedScans[folded.Key] != nil
		}
		return folded, false, true
	}
	if r.state.RemovedScans[key] != nil {
		return nil, false, true
	}
	source = sourceForIdentity(key, hostname, scanID, ambiguous)
	if legacy := spoolName(key, hostname, scanID, legacySpoolDigestBytes); !ambiguous && relative == filepath.Join("sources", legacy) {
		source = sourceNamed(key, hostname, scanID, legacy)
	}
	if source.RelativePath != relative || r.state.Sources[key] != nil {
		return nil, false, false
	}
	return source, false, true
}

// setAsideTornSpool renames a spool that holds only a cut-off first write.
// The bytes stay next to the spools as evidence, under a name that does not
// end in .jsonl: recovery skips it and no spool can take it, so the next
// record of the scan starts a new spool.
func (r *Receiver) setAsideTornSpool(relative string) error {
	path, err := r.sourcePath(relative)
	if err != nil {
		return err
	}
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	aside := path + ".cut-" + hex.EncodeToString(suffix[:])
	if err := renameWithRetry(path, aside); err != nil {
		return err
	}
	log.Warn().Str("case", r.cfg.CaseName).Str("spool", relative).Str("kept_as", filepath.Base(aside)).
		Msg("Network ingestion recovery set aside a new spool that holds only a cut-off first record")
	return syncDirectory(filepath.Dir(path))
}

// spoolRecordIdentity returns the hostname and scan ID of a spooled record.
// When the record is not complete, they come from its meta object, which must
// be complete.
func spoolRecordIdentity(record []byte, complete bool) (hostname, scanID string, identified bool) {
	if complete {
		_, envelope, err := parseRecord(record)
		return envelope.Meta.Hostname, envelope.Meta.ScanID, err == nil
	}
	decoder := json.NewDecoder(bytes.NewReader(record))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return "", "", false
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return "", "", false
		}
		if name, _ := token.(string); !strings.EqualFold(name, "meta") {
			var skipped json.RawMessage
			if err := decoder.Decode(&skipped); err != nil {
				return "", "", false
			}
			continue
		}
		var meta struct {
			Hostname string `json:"hostname"`
			ScanID   string `json:"scan_id"`
		}
		if err := decoder.Decode(&meta); err != nil {
			return "", "", false
		}
		return meta.Hostname, meta.ScanID, true
	}
	return "", "", false
}

func cloneManifest(input manifest) (manifest, error) {
	encoded, err := json.Marshal(input)
	if err != nil {
		return manifest{}, err
	}
	var clone manifest
	if err := json.Unmarshal(encoded, &clone); err != nil {
		return manifest{}, err
	}
	normalizeManifestAdditions(&clone)
	return clone, nil
}

// replayDurableTail closes the fsync-before-manifest crash window without
// discarding evidence. Fully committed JSONL records are reduced into the
// manifest. Any incomplete, malformed, or identity-conflicting tail remains in
// the original spool for importer fallback and makes the session partial.
func (r *Receiver) replayDurableTail(reader io.Reader, length int64, source *manifestSource, diagnostic bool, receivedAt time.Time) (bool, error) {
	lineLimit := r.cfg.MaxRecordBytes
	if diagnostic {
		// Base64 expands a rejected frame by 4/3. Keep recovery bounded while
		// allowing every envelope emitted by appendDiagnostic.
		lineLimit += lineLimit/2 + 8192
	}
	limited := &io.LimitedReader{R: reader, N: length}
	buffered := bufio.NewReaderSize(limited, 64<<10)
	line := make([]byte, 0, min(lineLimit, 64<<10))
	oversized := false
	for {
		fragment, err := buffered.ReadSlice('\n')
		if !oversized {
			if len(line)+len(fragment) > lineLimit+1 {
				oversized = true
				line = line[:0]
			} else {
				line = append(line, fragment...)
			}
		}
		complete := len(fragment) > 0 && fragment[len(fragment)-1] == '\n'
		if complete {
			if oversized {
				r.markRecoveryDiagnostic(source)
			} else {
				record := bytes.TrimSuffix(line[:len(line)-1], []byte{'\r'})
				r.replayRecoveredLine(source, record, diagnostic, receivedAt)
			}
			line = line[:0]
			oversized = false
		}
		switch {
		case err == nil:
			continue
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			if limited.N != 0 {
				return false, io.ErrUnexpectedEOF
			}
			if oversized || len(line) > 0 {
				r.markRecoveryDiagnostic(source)
				return true, nil
			}
			return false, nil
		default:
			return false, err
		}
	}
}

func (r *Receiver) replayRecoveredLine(source *manifestSource, line []byte, diagnostic bool, receivedAt time.Time) {
	if diagnostic {
		if isReceiverDiagnosticEnvelope(line) {
			source.Records++
			source.Diagnostics++
			r.state.Rejected++
			r.state.Diagnostics++
			// Its connection is gone, so the session carries it.
			r.state.addHealthCause(healthCauseRecoveredRejections)
			return
		}
		r.markRecoveryDiagnostic(source)
		return
	}
	_, envelope, err := parseRecord(line)
	if err != nil {
		r.markRecoveryDiagnostic(source)
		return
	}
	key, hostname, scanID, ambiguous := canonicalIdentity(envelope.Meta.Hostname, envelope.Meta.ScanID)
	if key != source.Key && !ambiguous {
		// A sample of a Thunderstorm service is in the spool of its host's
		// collection (see thunderstorm.go).
		if folded, ok := foldedSampleIdentity(hostname, scanID); ok && folded.Key == source.Key {
			key, hostname, scanID = folded.Key, folded.Hostname, folded.ScanID
			source.SampleScanIDs = true
		}
	}
	if key != source.Key {
		r.markRecoveryDiagnostic(source)
		return
	}
	source.Records++
	r.state.Records++
	if ambiguous {
		source.Diagnostics++
		r.state.Diagnostics++
		r.state.addHealthCause(healthCauseUnidentifiedRecords)
	} else {
		r.updateScanLocked(key, hostname, scanID, envelope, receivedAt)
	}
}

// markRecoveryDiagnostic counts a spool line that recovery could not read,
// against the scan of the spool if the session lists it.
func (r *Receiver) markRecoveryDiagnostic(source *manifestSource) {
	source.Diagnostics++
	r.state.Rejected++
	r.state.Diagnostics++
	if scan := r.state.Scans[source.Key]; scan != nil && source != r.state.Diagnostic {
		scan.RejectedFrames++
		return
	}
	r.state.addHealthCause(healthCauseRecoveredRejections)
}

func isReceiverDiagnosticEnvelope(line []byte) bool {
	var envelope struct {
		ID     string `json:"id"`
		Object struct {
			Type      string `json:"type"`
			RawBase64 string `json:"raw_base64"`
			RawBytes  int    `json:"raw_bytes"`
			SHA256    string `json:"sha256"`
		} `json:"object"`
	}
	if json.Unmarshal(line, &envelope) != nil || !strings.HasPrefix(envelope.ID, "receiver-diagnostic:") ||
		envelope.Object.Type != "receiver ingestion diagnostic" || envelope.Object.RawBytes < 0 {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(envelope.Object.RawBase64)
	if err != nil || len(raw) != envelope.Object.RawBytes {
		return false
	}
	digest := sha256.Sum256(raw)
	return strings.EqualFold(envelope.Object.SHA256, hex.EncodeToString(digest[:]))
}

func (r *Receiver) sourcePath(relative string) (string, error) {
	return sessionSourcePath(r.sessionDir, relative)
}

// sessionSourcePath returns the path of the source at relative below
// sessionDir. It refuses a path that leaves the session directory or passes a
// symbolic link, and a source that exists but is no regular file.
func sessionSourcePath(sessionDir, relative string) (string, error) {
	if relative == "" || filepath.IsAbs(relative) {
		return "", fmt.Errorf("invalid relative source path")
	}
	clean := filepath.Clean(relative)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("source path escapes ingestion session")
	}
	path := filepath.Join(sessionDir, clean)
	relativeCheck, err := filepath.Rel(sessionDir, path)
	if err != nil || relativeCheck == ".." || strings.HasPrefix(relativeCheck, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("source path escapes ingestion session")
	}
	if info, err := os.Lstat(sessionDir); err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", fmt.Errorf("ingestion session directory is not protected")
	}
	components := strings.Split(clean, string(filepath.Separator))
	current := sessionDir
	for index, component := range components {
		current = filepath.Join(current, component)
		info, statErr := os.Lstat(current)
		if os.IsNotExist(statErr) {
			if index != len(components)-1 {
				return "", fmt.Errorf("source parent directory is missing")
			}
			break
		}
		if statErr != nil || info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("source path is not protected")
		}
		if index < len(components)-1 && !info.IsDir() {
			return "", fmt.Errorf("source parent is not a directory")
		}
		if index == len(components)-1 && !info.Mode().IsRegular() {
			return "", fmt.Errorf("source is not a regular file")
		}
	}
	return path, nil
}

func sourceForIdentity(key, hostname, scanID string, ambiguous bool) *manifestSource {
	if ambiguous {
		return &manifestSource{
			Key: "ambiguous", RelativePath: filepath.Join("sources", "ambiguous.jsonl"),
			SourceEvidence: timeline.SourceEvidence{Name: "ambiguous.jsonl"},
		}
	}
	return sourceNamed(key, hostname, scanID, spoolName(key, hostname, scanID, sha256.Size))
}

// legacySpoolDigestBytes is how many bytes of the digest earlier receivers
// put in a spool name. A session such a receiver started keeps those names:
// its manifest lists them, and recovery adopts an unlisted spool by either
// name (see unlistedSpoolSource).
const legacySpoolDigestBytes = 8

// spoolName names the spool of a scan after its host, its scan ID and the
// first digestBytes bytes of the SHA-256 of its key, in hex. New spools get
// the whole digest, so that two scans cannot be given one spool.
func spoolName(key, hostname, scanID string, digestBytes int) string {
	digest := sha256.Sum256([]byte(key))
	return safeSourceComponent(hostname) + "_" + safeSourceComponent(scanID) + "_" + hex.EncodeToString(digest[:digestBytes]) + ".jsonl"
}

// foldedSampleIdentity returns the source of the collection that a record
// with this host name and scan ID belongs to if the scan ID is one of a
// Thunderstorm sample: the source of the same host and the scan ID without
// its sample counter. Recovery compares it with the spool the record is in.
func foldedSampleIdentity(hostname, scanID string) (*manifestSource, bool) {
	base, _, ok := timeline.SplitSampleScanID(scanID)
	if !ok {
		return nil, false
	}
	key, hostname, base, ambiguous := canonicalIdentity(hostname, base)
	if ambiguous {
		return nil, false
	}
	return sourceForIdentity(key, hostname, base, false), true
}

func sourceNamed(key, hostname, scanID, name string) *manifestSource {
	return &manifestSource{
		Key: key, RelativePath: filepath.Join("sources", name),
		SourceEvidence: timeline.SourceEvidence{Name: name, Hostname: hostname, ScanID: scanID},
	}
}

// spoolOwnerLocked returns the key of a scan other than key whose source has
// the spool at relative: a listed one, a new one, or one kept for a removed
// scan. It returns "" when no other scan has it. Names are compared without
// case, as Windows and macOS compare file names.
func (r *Receiver) spoolOwnerLocked(key, relative string) string {
	relative = filepath.Clean(relative)
	for _, sources := range []map[string]*manifestSource{r.state.Sources, r.newSources} {
		for owner, source := range sources {
			if owner != key && source != nil && strings.EqualFold(filepath.Clean(source.RelativePath), relative) {
				return owner
			}
		}
	}
	for owner, removed := range r.state.RemovedScans {
		if owner != key && removed != nil && removed.SourceRelativePath != "" &&
			strings.EqualFold(filepath.Clean(removed.SourceRelativePath), relative) {
			return owner
		}
	}
	return ""
}

// spoolNameTaken reports whether the scan with this identity has no source
// because the spool it would get is another scan's (see recordSource). Scan
// removal, restore and discard hold processMu for writing, so no source goes
// away while a frame is processed, and it answers as recordSource decided.
func (r *Receiver) spoolNameTaken(key, hostname, scanID string, ambiguous bool) bool {
	if ambiguous {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.state.Sources[key] != nil || r.newSources[key] != nil || r.state.RemovedScans[key] != nil {
		return false
	}
	return r.spoolOwnerLocked(key, sourceForIdentity(key, hostname, scanID, false).RelativePath) != ""
}

// appendSpool appends line and a newline to the spool at relative, which
// holds committed bytes, and returns the number of bytes it wrote; a failed
// write is truncated back to committed. It changes no receiver state, so a
// record is written outside r.mu (see processFrameFrom).
func (r *Receiver) appendSpool(relative string, committed int64, line []byte) (int64, error) {
	path, err := r.sourcePath(relative)
	if err != nil {
		return 0, err
	}
	existed := true
	if _, statErr := os.Lstat(path); os.IsNotExist(statErr) {
		existed = false
	} else if statErr != nil {
		return 0, fmt.Errorf("inspect source spool: %w", statErr)
	}
	file, err := openAppendNoFollow(path, 0o600)
	if err != nil {
		if IsDiskFull(err) {
			return 0, fmt.Errorf("open source spool: %w: %w", errNoSpace, err)
		}
		return 0, fmt.Errorf("open source spool: %w", err)
	}
	if !existed {
		if err := file.Chmod(0o600); err != nil {
			_ = file.Close()
			return 0, fmt.Errorf("protect source spool: %w", err)
		}
	}
	written, writeErr := file.Write(append(append([]byte(nil), line...), '\n'))
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil || written != len(line)+1 {
		rollback, rollbackErr := openWriteNoFollow(path, 0o600)
		if rollbackErr == nil {
			rollbackErr = rollback.Truncate(committed)
			if rollbackErr == nil {
				rollbackErr = rollback.Sync()
			}
			_ = rollback.Close()
		}
		if rollbackErr != nil {
			return 0, fmt.Errorf("source spool write and rollback failed: %w", errors.Join(writeErr, closeErr, rollbackErr))
		}
		if IsDiskFull(writeErr) || IsDiskFull(closeErr) {
			return 0, fmt.Errorf("write source spool: %w: %w", errNoSpace, errors.Join(writeErr, closeErr))
		}
		if writeErr != nil {
			return 0, fmt.Errorf("write source spool: %w", writeErr)
		}
		if closeErr != nil {
			return 0, fmt.Errorf("close source spool: %w", closeErr)
		}
		return 0, fmt.Errorf("short write to source spool")
	}
	if !existed {
		if err := syncDirectory(filepath.Dir(path)); err != nil {
			return 0, fmt.Errorf("sync source spool directory: %w", err)
		}
	}
	return int64(written), nil
}

func (r *Receiver) appendDiagnostic(frame []byte, reason string) error {
	if r.state.Diagnostic == nil {
		r.state.Diagnostic = &manifestSource{
			Key: "receiver-diagnostics", RelativePath: diagnosticFileName,
			SourceEvidence: timeline.SourceEvidence{Name: diagnosticFileName, Fallback: true},
		}
		// Checkpoint the source identity before its first append so a crash before the
		// next group checkpoint cannot leave an undiscoverable orphan.
		r.dirtyManifest = true
		if err := r.flushLocked(); err != nil {
			r.state.Diagnostic = nil
			return err
		}
	}
	digest := sha256.Sum256(frame)
	sequence := r.state.Diagnostic.Records + 1
	envelope := map[string]any{
		"id": fmt.Sprintf("receiver-diagnostic:%d:%s", sequence, hex.EncodeToString(digest[:8])),
		"object": map[string]any{
			"type":       "receiver ingestion diagnostic",
			"reason":     reason,
			"raw_base64": base64.StdEncoding.EncodeToString(frame),
			"raw_bytes":  len(frame),
			"sha256":     hex.EncodeToString(digest[:]),
		},
	}
	encoded, err := json.Marshal(envelope)
	if err != nil {
		return fmt.Errorf("encode receiver diagnostic")
	}
	if bytes.Contains(encoded, []byte{'\n'}) {
		return fmt.Errorf("receiver diagnostic is not newline safe")
	}
	if r.state.Diagnostic.Bytes+int64(len(encoded))+1 > r.cfg.MaxDiagnosticBytes {
		return errDiagnosticsFull
	}
	written, err := r.appendSpool(r.state.Diagnostic.RelativePath, r.state.Diagnostic.Bytes, encoded)
	if err != nil {
		return err
	}
	r.state.Diagnostic.Bytes += written
	r.state.Diagnostic.Records++
	r.state.Diagnostic.Diagnostics++
	return nil
}

func (r *Receiver) trustedSourcesLocked() ([]Source, error) {
	sources := make([]Source, 0, len(r.state.Sources)+1)
	appendSource := func(source *manifestSource) error {
		if source == nil || source.Bytes == 0 {
			return nil
		}
		path, err := r.sourcePath(source.RelativePath)
		if err != nil {
			return err
		}
		sources = append(sources, Source{SourceEvidence: source.SourceEvidence, Path: path})
		return nil
	}
	keys := make([]string, 0, len(r.state.Sources))
	for key := range r.state.Sources {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if err := appendSource(r.state.Sources[key]); err != nil {
			return nil, err
		}
	}
	if err := appendSource(r.state.Diagnostic); err != nil {
		return nil, err
	}
	return sources, nil
}
