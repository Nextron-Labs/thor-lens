package importer

import (
	"os"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// LiveRecovery is OpenLive in two steps, for a caller with query readers.
// PrepareLiveRecovery reads and verifies every committed batch, which hashes
// the whole case, and derives the projection state without writing anything,
// so it needs no query gate. Open writes what it derived (the diagnostics
// report, state.json and meta.json) and returns the live case; that is the
// step a query must not see half done. The caller keeps every other writer of
// the case out between the two, as the server's projectionMu does. A case
// whose recovery moves batch trees, after an interrupted rebuild, is left
// whole to Open, which runs OpenLive.
type LiveRecovery struct {
	cfg     LiveConfig
	live    *LiveCase
	batches []storage.LiveBatch
}

// PrepareLiveRecovery verifies the live case of cfg and derives its state.
func PrepareLiveRecovery(cfg LiveConfig) (*LiveRecovery, error) {
	normalized, location, err := validateLiveConfig(cfg)
	if err != nil {
		return nil, err
	}
	if !liveRecoveryReadOnly(normalized.CaseDir) {
		return &LiveRecovery{cfg: cfg}, nil
	}
	if err := discardLiveBatchStages(normalized.CaseDir); err != nil {
		return nil, err
	}
	live := &LiveCase{cfg: normalized, location: location}
	state, batches, err := live.deriveExistingState(false)
	if err != nil {
		return nil, err
	}
	live.state = state
	return &LiveRecovery{cfg: cfg, live: live, batches: batches}, nil
}

// liveRecoveryReadOnly reports whether recovering the case at caseDir only
// derives and writes its state: the case exists, and no rebuild left a
// journal, a staged replacement or a backup of the batches it replaced.
func liveRecoveryReadOnly(caseDir string) bool {
	info, err := os.Lstat(caseDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	stageRoot, backupDir, journalPath := liveRebuildPaths(caseDir)
	for _, path := range []string{stageRoot, backupDir, journalPath} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return false
		}
	}
	return true
}

// Open writes the recovered state and returns the live case.
func (r *LiveRecovery) Open() (*LiveCase, error) {
	if r.live == nil {
		return OpenLive(r.cfg)
	}
	if err := materializeLiveProjection(r.live.cfg.CaseDir, r.live.state, r.batches); err != nil {
		return nil, err
	}
	r.live.reportBytes = liveDiagnosticsReportSize(r.live.cfg.CaseDir)
	return r.live, nil
}
