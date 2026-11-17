package importer

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/fileretry"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/version"
)

const (
	liveStateFileName     = "state.json"
	liveIngestionFileName = "ingestion.json"
)

func newLiveProjectionState(cfg LiveConfig, importTime time.Time) liveProjectionState {
	return liveProjectionState{
		Version: liveProjectionVersion, SchemaVersion: liveSchemaVersion,
		SessionID: cfg.SessionID, CaseName: cfg.CaseName, Lifecycle: "open",
		ImportTime: importTime.UTC(), LogTimezone: cfg.LogTimezone,
		Sources: make(map[string]liveSourceState),
		Result: Result{
			SourceObjectTypeCounts: make(map[string]int64),
			TimeBasisCounts:        make(map[string]int64),
			RecordKindCounts:       make(map[string]int64),
		},
		ObjectTypeCounts: make(map[string]int64), Hostnames: make(map[string]bool),
	}
}

// cloneLiveProjectionState copies state for an update that may fail. The
// clone shares the receiver's ingestion metadata, with its inventory of every
// scan and source, instead of copying it as JSON, which took a third of an
// Apply for a fleet of 10,000 scans. Sharing is safe because no update changes
// that metadata in place: each one replaces Ingestion with a copy of its own,
// and liveMetaFromState gives meta.json and every snapshot their own copy.
func cloneLiveProjectionState(state liveProjectionState) (liveProjectionState, error) {
	ingestion := state.Ingestion
	state.Ingestion = nil
	data, err := json.Marshal(state)
	if err != nil {
		return liveProjectionState{}, err
	}
	var clone liveProjectionState
	if err := json.Unmarshal(data, &clone); err != nil {
		return liveProjectionState{}, err
	}
	initializeLiveStateMaps(&clone)
	clone.Ingestion = ingestion
	return clone, nil
}

func initializeLiveStateMaps(state *liveProjectionState) {
	if state.Sources == nil {
		state.Sources = make(map[string]liveSourceState)
	}
	if state.ObjectTypeCounts == nil {
		state.ObjectTypeCounts = make(map[string]int64)
	}
	if state.Hostnames == nil {
		state.Hostnames = make(map[string]bool)
	}
	if state.Result.SourceObjectTypeCounts == nil {
		state.Result.SourceObjectTypeCounts = make(map[string]int64)
	}
	if state.Result.TimeBasisCounts == nil {
		state.Result.TimeBasisCounts = make(map[string]int64)
	}
	if state.Result.RecordKindCounts == nil {
		state.Result.RecordKindCounts = make(map[string]int64)
	}
}

func liveBatchID(metadata liveBatchMetadata) (string, error) {
	metadata.BatchID = ""
	data, err := json.Marshal(metadata)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(data)
	return fmt.Sprintf("r%012d-%s", metadata.Revision, hex.EncodeToString(digest[:12])), nil
}

// liveIngestion is the receiver's ingestion metadata that a batch is
// committed with, and its JSON encoding, which a batch names by SHA-256.
type liveIngestion struct {
	meta    *timeline.IngestionMeta
	encoded []byte
	sha256  string
}

func encodeLiveIngestion(meta *timeline.IngestionMeta) (liveIngestion, error) {
	if meta == nil {
		return liveIngestion{}, nil
	}
	encoded, err := json.Marshal(meta)
	if err != nil {
		return liveIngestion{}, err
	}
	digest := sha256.Sum256(encoded)
	return liveIngestion{meta: meta, encoded: encoded, sha256: hex.EncodeToString(digest[:])}, nil
}

// write keeps the copy of the case that recovery reads while state.json does
// not hold the newest batch yet. It must be durable before a batch that names
// it is committed.
func (ingestion liveIngestion) write(caseDir string) error {
	if ingestion.encoded == nil {
		return nil
	}
	return writeAtomicJSON(filepath.Join(caseDir, ".live", liveIngestionFileName), json.RawMessage(ingestion.encoded), 0o600)
}

// loadLiveBatchIngestion returns the receiver's ingestion metadata that a
// batch was committed with: inline in a version 1 batch, and for a version 2
// batch that names one the copy in .live/ingestion.json, which must be that
// one.
func loadLiveBatchIngestion(caseDir string, metadata liveBatchMetadata) (*timeline.IngestionMeta, error) {
	if metadata.IngestionSHA256 == "" {
		return timeline.CloneIngestionMeta(metadata.Ingestion), nil
	}
	path := filepath.Join(caseDir, ".live", liveIngestionFileName)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, ErrLiveStateCorrupt
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var encoded bytes.Buffer
	if err := json.Compact(&encoded, data); err != nil {
		return nil, ErrLiveStateCorrupt
	}
	digest := sha256.Sum256(encoded.Bytes())
	var ingestion timeline.IngestionMeta
	if hex.EncodeToString(digest[:]) != metadata.IngestionSHA256 || json.Unmarshal(encoded.Bytes(), &ingestion) != nil {
		return nil, ErrLiveStateCorrupt
	}
	return &ingestion, nil
}

// applyLiveBatchMetadata advances state by one batch. The batch's ingestion
// metadata is the caller's to set: only that of the newest batch counts.
func applyLiveBatchMetadata(state *liveProjectionState, metadata liveBatchMetadata) error {
	inline := metadata.Version == liveBatchInlineIngestionVersion && metadata.IngestionSHA256 == ""
	named := metadata.Version == liveBatchMetadataVersion && metadata.Ingestion == nil
	if (!inline && !named) || metadata.SchemaVersion != liveSchemaVersion ||
		metadata.SessionID != state.SessionID || metadata.CaseName != state.CaseName ||
		metadata.PreviousRevision != state.Revision || metadata.Revision != state.Revision+1 ||
		metadata.LogTimezone != state.LogTimezone || !metadata.ImportTime.Equal(state.ImportTime) {
		return ErrLiveStateCorrupt
	}
	wantID, err := liveBatchID(metadata)
	if err != nil || wantID != metadata.BatchID {
		return ErrLiveStateCorrupt
	}
	previousName := ""
	for _, sourceRange := range metadata.Ranges {
		if sourceRange.Name == "" || (previousName != "" && sourceRange.Name <= previousName) ||
			sourceRange.EndByte <= sourceRange.StartByte || sourceRange.EndLine <= sourceRange.StartLine {
			return ErrLiveStateCorrupt
		}
		previousName = sourceRange.Name
		cursor := state.Sources[sourceRange.Name]
		if cursor.Name == "" {
			cursor = liveSourceState{Name: sourceRange.Name, Fallback: sourceRange.Fallback}
		}
		if cursor.Bytes != sourceRange.StartByte || cursor.Lines != sourceRange.StartLine ||
			cursor.Fallback != sourceRange.Fallback || sourceRange.ReceiverRecordsAfter < cursor.ReceiverRecords {
			return ErrLiveStateCorrupt
		}
		cursor.Bytes = sourceRange.EndByte
		cursor.Lines = sourceRange.EndLine
		cursor.ReceiverRecords = sourceRange.ReceiverRecordsAfter
		state.Sources[sourceRange.Name] = cursor
	}
	mergeLiveDelta(state, metadata.Delta)
	state.Revision = metadata.Revision
	state.Batches = append(state.Batches, metadata.BatchID)
	return validateLiveAccounting(*state)
}

func mergeLiveDelta(state *liveProjectionState, delta liveDelta) {
	addLiveResult(&state.Result, delta.Result)
	addLiveCounts(state.ObjectTypeCounts, delta.ObjectTypeCounts)
	for _, hostname := range delta.Hostnames {
		if hostname != "" {
			state.Hostnames[hostname] = true
		}
	}
	if delta.MinTs != nil && (state.MinTs == nil || delta.MinTs.Before(*state.MinTs)) {
		value := delta.MinTs.UTC()
		state.MinTs = &value
	}
	if delta.MaxTs != nil && (state.MaxTs == nil || delta.MaxTs.After(*state.MaxTs)) {
		value := delta.MaxTs.UTC()
		state.MaxTs = &value
	}
	if state.Result.Diagnostics > 0 {
		state.Result.ParseErrorReport = importDiagnosticReportName
	}
}

func addLiveResult(target *Result, delta Result) {
	target.Counters.Add(delta.Counters)
	addLiveCounts(target.SourceObjectTypeCounts, delta.SourceObjectTypeCounts)
	addLiveCounts(target.TimeBasisCounts, delta.TimeBasisCounts)
	addLiveCounts(target.RecordKindCounts, delta.RecordKindCounts)
}

func addLiveCounts(target, delta map[string]int64) {
	for key, count := range delta {
		target[key] += count
	}
}

func validateLiveAccounting(state liveProjectionState) error {
	if state.Result.InputLines != state.Result.NormalizedLines+state.Result.FallbackLines ||
		state.Result.SourceRecords != state.Result.InputLines ||
		state.Result.TimelineRows != state.Result.TimelineTimedRows+state.Result.UntimedRows ||
		state.Result.UntimedRows != state.Result.ObservationOnlyRows+state.Result.FullyUntimedRows {
		return ErrLiveStateCorrupt
	}
	var bytesTotal, linesTotal int64
	for _, source := range state.Sources {
		bytesTotal += source.Bytes
		linesTotal += source.Lines
	}
	if bytesTotal != state.Result.InputBytes || linesTotal != state.Result.InputLines {
		return ErrLiveStateCorrupt
	}
	return nil
}

func (l *LiveCase) recoverExistingState() (bool, error) {
	info, err := os.Lstat(l.cfg.CaseDir)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false, ErrLiveCaseConflict
	}
	if err := discardLiveBatchStages(l.cfg.CaseDir); err != nil {
		return false, err
	}
	rebuildPending, err := recoverInterruptedLiveRebuild(l.cfg.CaseDir, l.cfg.SessionID, l.cfg.CaseName)
	if err != nil {
		return false, err
	}

	derived, batches, err := l.deriveExistingState(rebuildPending)
	if err != nil {
		return false, err
	}
	l.state = derived
	if err := materializeLiveProjection(l.cfg.CaseDir, l.state, batches); err != nil {
		return false, err
	}
	l.reportBytes = liveDiagnosticsReportSize(l.cfg.CaseDir)
	if rebuildPending {
		if err := finishLiveRebuild(l.cfg.CaseDir); err != nil {
			return false, err
		}
	}
	return true, nil
}

// deriveExistingState derives the projection state of an existing case from
// its committed batches, which it lists and verifies, and from the redundant
// state.json and meta.json, without writing anything.
func (l *LiveCase) deriveExistingState(rebuildPending bool) (liveProjectionState, []storage.LiveBatch, error) {
	persisted, persistedExists, err := loadLiveState(l.cfg.CaseDir)
	if err != nil {
		return liveProjectionState{}, nil, err
	}
	batches, err := storage.ListLiveBatches(filepath.Join(l.cfg.CaseDir, "events"))
	if err != nil {
		return liveProjectionState{}, nil, err
	}
	if len(batches) == 0 {
		return liveProjectionState{}, nil, ErrLiveCaseConflict
	}
	metadata := make([]liveBatchMetadata, 0, len(batches))
	for _, batch := range batches {
		var value liveBatchMetadata
		if err := json.Unmarshal(batch.Metadata, &value); err != nil || value.BatchID != batch.ID {
			return liveProjectionState{}, nil, ErrLiveStateCorrupt
		}
		metadata = append(metadata, value)
	}
	sort.Slice(metadata, func(i, j int) bool { return metadata[i].Revision < metadata[j].Revision })
	derived := newLiveProjectionState(l.cfg, metadata[0].ImportTime)
	for _, batch := range metadata {
		if err := applyLiveBatchMetadata(&derived, batch); err != nil {
			return liveProjectionState{}, nil, err
		}
	}
	stateCurrent := false
	if persistedExists && !rebuildPending {
		if persisted.Version != liveProjectionVersion || persisted.SchemaVersion != liveSchemaVersion ||
			persisted.SessionID != l.cfg.SessionID || persisted.CaseName != l.cfg.CaseName ||
			persisted.Revision > derived.Revision {
			return liveProjectionState{}, nil, ErrLiveStateCorrupt
		}
		if persisted.Revision == derived.Revision {
			stateCurrent = true
			derived.Ingestion = timeline.CloneIngestionMeta(persisted.Ingestion)
			derived.Lifecycle = persisted.Lifecycle
		}
	}
	if !stateCurrent {
		// state.json is missing, a crash came before it took the newest batch,
		// or a rebuild replaced every batch.
		if derived.Ingestion, err = loadLiveBatchIngestion(l.cfg.CaseDir, metadata[len(metadata)-1]); err != nil {
			return liveProjectionState{}, nil, err
		}
	}
	if meta, metaErr := timeline.LoadCaseMeta(l.cfg.CaseDir); !rebuildPending && metaErr == nil && meta.Ingestion != nil {
		if meta.Ingestion.SessionID != l.cfg.SessionID {
			return liveProjectionState{}, nil, ErrLiveCaseConflict
		}
		if strings.EqualFold(meta.Ingestion.Lifecycle, "published") ||
			strings.EqualFold(meta.Ingestion.Finalization.Status, "published") {
			derived.Lifecycle = "published"
			derived.Ingestion = timeline.CloneIngestionMeta(meta.Ingestion)
		}
	}
	return derived, batches, nil
}

func loadLiveState(caseDir string) (liveProjectionState, bool, error) {
	path := filepath.Join(caseDir, ".live", liveStateFileName)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return liveProjectionState{}, false, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return liveProjectionState{}, false, ErrLiveStateCorrupt
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return liveProjectionState{}, false, err
	}
	var state liveProjectionState
	if err := json.Unmarshal(data, &state); err != nil {
		return liveProjectionState{}, false, ErrLiveStateCorrupt
	}
	initializeLiveStateMaps(&state)
	return state, true, nil
}

func materializeLiveProjection(caseDir string, state liveProjectionState, batches []storage.LiveBatch) error {
	if err := os.MkdirAll(filepath.Join(caseDir, ".live"), 0o700); err != nil {
		return err
	}
	if state.Result.Diagnostics > 0 {
		if err := materializeLiveDiagnostics(caseDir, batches); err != nil {
			return err
		}
	} else if err := removeLiveDiagnostics(caseDir); err != nil {
		return err
	}
	return writeLiveProjectionState(caseDir, state)
}

func writeLiveProjectionState(caseDir string, state liveProjectionState) error {
	if err := writeAtomicJSON(filepath.Join(caseDir, ".live", liveStateFileName), state, 0o600); err != nil {
		return err
	}
	return writeAtomicJSON(filepath.Join(caseDir, "meta.json"), liveMetaFromState(state), 0o644)
}

// liveIngestionEqual reports whether two ingestion snapshots persist
// identically, in which case persisting the newer one changes nothing.
func liveIngestionEqual(left, right *timeline.IngestionMeta) bool {
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	return leftErr == nil && rightErr == nil && bytes.Equal(leftJSON, rightJSON)
}

// appendLiveDiagnostics adds the diagnostics of one newly committed batch to
// import_diagnostics.jsonl instead of copying those of every earlier batch
// again. Every writer of the report leaves it holding the diagnostics of all
// committed batches in revision order, so appending keeps it complete. A
// report that changed size since this process last wrote it (removed,
// truncated, or left torn by a failed append) is regenerated from the
// verified committed batches instead.
func (l *LiveCase) appendLiveDiagnostics(batch storage.LiveBatch) error {
	var diagnostics []storage.LiveArtifact
	for _, artifact := range batch.Artifacts {
		if filepath.Base(filepath.FromSlash(artifact.RelativePath)) == "diagnostics.jsonl" {
			diagnostics = append(diagnostics, artifact)
		}
	}
	if len(diagnostics) == 0 {
		return nil
	}
	path := filepath.Join(l.cfg.CaseDir, importDiagnosticReportName)
	before, err := os.Lstat(path)
	exists := err == nil
	if exists {
		// On Windows os.Lstat keeps only the path and reads the file's
		// identity when os.SameFile first compares the result, which below
		// would be after the open: by then the path can name another file.
		// Read it now.
		_ = os.SameFile(before, before)
	}
	current := int64(0)
	if exists {
		current = before.Size()
	}
	if (err != nil && !os.IsNotExist(err)) || (exists && !before.Mode().IsRegular()) || current != l.reportBytes {
		return l.rematerializeLiveDiagnostics()
	}
	flags := os.O_WRONLY | os.O_APPEND
	if !exists {
		flags |= os.O_CREATE | os.O_EXCL
	}
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	// Append only to the regular file checked above, never through a link
	// swapped in since.
	if exists {
		if opened, err := file.Stat(); err != nil || !os.SameFile(before, opened) {
			return ErrLiveStateCorrupt
		}
	}
	size := l.reportBytes
	for _, artifact := range diagnostics {
		if err := storage.CopyLiveArtifact(file, filepath.Join(l.cfg.CaseDir, "events"), artifact); err != nil {
			return err
		}
		size += artifact.Bytes
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if !exists {
		if err := syncLiveImportDirectory(l.cfg.CaseDir); err != nil {
			return err
		}
	}
	l.reportBytes = size
	return nil
}

func (l *LiveCase) rematerializeLiveDiagnostics() error {
	batches, err := storage.ListLiveBatches(filepath.Join(l.cfg.CaseDir, "events"))
	if err != nil {
		return err
	}
	if err := materializeLiveDiagnostics(l.cfg.CaseDir, batches); err != nil {
		return err
	}
	l.reportBytes = liveDiagnosticsReportSize(l.cfg.CaseDir)
	return nil
}

// liveDiagnosticsReportSize returns the size of import_diagnostics.jsonl, 0
// when there is none, and -1 when the path holds anything but a regular file.
func liveDiagnosticsReportSize(caseDir string) int64 {
	info, err := os.Lstat(filepath.Join(caseDir, importDiagnosticReportName))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil || !info.Mode().IsRegular() {
		return -1
	}
	return info.Size()
}

func removeLiveDiagnostics(caseDir string) error {
	path := filepath.Join(caseDir, importDiagnosticReportName)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return ErrLiveStateCorrupt
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return syncLiveImportDirectory(caseDir)
}

func materializeLiveDiagnostics(caseDir string, batches []storage.LiveBatch) error {
	type orderedBatch struct {
		revision int64
		batch    storage.LiveBatch
	}
	ordered := make([]orderedBatch, 0, len(batches))
	for _, batch := range batches {
		var metadata liveBatchMetadata
		if err := json.Unmarshal(batch.Metadata, &metadata); err != nil {
			return ErrLiveStateCorrupt
		}
		ordered = append(ordered, orderedBatch{revision: metadata.Revision, batch: batch})
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].revision < ordered[j].revision })
	temp, err := os.CreateTemp(caseDir, ".import-diagnostics-*.tmp")
	if err != nil {
		return err
	}
	removeTemp := true
	defer func() {
		_ = temp.Close()
		if removeTemp {
			_ = os.Remove(temp.Name())
		}
	}()
	for _, entry := range ordered {
		for _, artifact := range entry.batch.Artifacts {
			if filepath.Base(filepath.FromSlash(artifact.RelativePath)) != "diagnostics.jsonl" {
				continue
			}
			if err := storage.CopyLiveArtifact(temp, filepath.Join(caseDir, "events"), artifact); err != nil {
				return err
			}
		}
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	// The server may be reading the report: on Windows the rename waits for it.
	if err := fileretry.Rename(temp.Name(), filepath.Join(caseDir, importDiagnosticReportName)); err != nil {
		return err
	}
	removeTemp = false
	return syncLiveImportDirectory(caseDir)
}

func liveMetaFromState(state liveProjectionState) *timeline.CaseMeta {
	sources := make([]string, 0, len(state.Sources))
	hostnames := make([]string, 0, len(state.Hostnames))
	allFallback := len(state.Sources) > 0
	anyFallback := false
	for name, source := range state.Sources {
		sources = append(sources, name)
		anyFallback = anyFallback || source.Fallback
		allFallback = allFallback && source.Fallback
	}
	for hostname := range state.Hostnames {
		hostnames = append(hostnames, hostname)
	}
	sort.Strings(sources)
	sort.Strings(hostnames)
	sourceFormat := "thor_log"
	if allFallback {
		sourceFormat = "audit_trail"
	} else if anyFallback {
		sourceFormat = "mixed"
	}
	ingestion := timeline.CloneIngestionMeta(state.Ingestion)
	if ingestion != nil {
		ingestion.DataRevision = state.Revision
		ingestion.MaterializedRecords = state.Result.SourceRecords
	}
	meta := &timeline.CaseMeta{
		CaseName: state.CaseName, SourceFile: strings.Join(sources, ", "),
		ImportTime: state.ImportTime, ToolVersion: version.Version,
		ParseErrorReport: state.Result.ParseErrorReport, LogTimezone: state.LogTimezone,
		LogTimezoneResolved:    resolvedLogTimezone(state.LogTimezone),
		ObjectTypeCounts:       cloneLiveCounts(state.ObjectTypeCounts),
		SourceObjectTypeCounts: cloneLiveCounts(state.Result.SourceObjectTypeCounts),
		TimeBasisCounts:        cloneLiveCounts(state.Result.TimeBasisCounts),
		RecordKindCounts:       cloneLiveCounts(state.Result.RecordKindCounts),
		SourceFiles:            sources, SourceFormat: sourceFormat, Hostnames: hostnames,
		Ingestion: ingestion,
	}
	// meta.json is written from here, not with CaseMeta.Save.
	meta.FormatVersion = timeline.CaseMetaFormatVersion
	state.Result.fillMeta(meta)
	if state.MinTs != nil {
		value := state.MinTs.UTC()
		meta.MinTs = &value
	}
	if state.MaxTs != nil {
		value := state.MaxTs.UTC()
		meta.MaxTs = &value
	}
	return meta
}

func cloneLiveCounts(input map[string]int64) map[string]int64 {
	result := make(map[string]int64, len(input))
	for key, value := range input {
		result[key] = value
	}
	return result
}

func writeAtomicJSON(path string, value any, mode os.FileMode) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(directory, ".live-json-*.tmp")
	if err != nil {
		return err
	}
	removeTemp := true
	defer func() {
		_ = temp.Close()
		if removeTemp {
			_ = os.Remove(temp.Name())
		}
	}()
	if err := temp.Chmod(mode); err != nil {
		return err
	}
	if _, err := temp.Write(data); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	// The server may be reading the file: on Windows the rename waits for it.
	if err := fileretry.Rename(temp.Name(), path); err != nil {
		return err
	}
	removeTemp = false
	return syncLiveImportDirectory(directory)
}
