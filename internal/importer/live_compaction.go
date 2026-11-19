package importer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// LiveCompaction replaces the batches of an open live case with as few as a
// fresh projection of the same checkpoint writes. A long receipt leaves one
// batch per projection step, each with one Parquet file for every month its
// rows touch, and every query opens every file.
//
// StageCompaction projects the committed source prefixes again from the
// receiver's spools into a staged events tree, without the query gate, as a
// scan removal's Rebuild does: every source is parsed again from byte zero,
// so the rows and their event IDs stay the same, and a compaction whose
// accounting differs from the case's is refused. Each new batch holds up to
// MaxBatchBytes of input and is an ordinary batch: its ID is the digest of
// its metadata, and recovery verifies it. Commit swaps the batch trees under
// the rebuild journal, so that recovery finishes or rolls back an interrupted
// swap, and Discard removes a staged compaction. As for LiveStage, the caller
// serializes both with every other change of the case, and Commit refuses a
// compaction that the case has moved past.
type LiveCompaction struct {
	live     *LiveCase
	revision int64
	base     string
	next     liveProjectionState
	journal  liveRebuildJournal
	batches  []storage.LiveBatch
	staged   bool
}

// ExcessBatches returns how many batches an open live case has beyond those a
// compaction would leave: zero or one right after one, and one more with
// every batch the projection publishes since. It is zero for a case that is
// not open.
func (l *LiveCase) ExcessBatches() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed || l.state.Lifecycle != "open" {
		return 0
	}
	return max(0, int64(len(l.state.Batches))-(l.state.Result.InputBytes/l.cfg.MaxBatchBytes+1))
}

// StageCompaction stages the compaction of an open live case that has caught
// up with checkpoint exactly, such as the checkpoint a seal publishes. It
// returns nil when the case has at most one batch more than a compaction
// would write.
func (l *LiveCase) StageCompaction(ctx context.Context, checkpoint LiveCheckpoint) (*LiveCompaction, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed {
		return nil, ErrLiveProjectionFail
	}
	if l.state.Lifecycle != "open" || int64(len(l.state.Batches)) <= l.state.Result.InputBytes/l.cfg.MaxBatchBytes+1 {
		return nil, nil
	}
	checkpoint = cloneLiveCheckpoint(checkpoint)
	if err := l.validateFinalCheckpoint(checkpoint); err != nil {
		return nil, err
	}
	next, journal, err := l.stageLiveRebuild(ctx, checkpoint)
	if err != nil {
		return nil, err
	}
	compaction := &LiveCompaction{
		live: l, revision: l.state.Revision, base: l.newestBatchLocked(),
		next: next, journal: journal, staged: true,
	}
	// Verify the staged batches here, without the query gate, so that
	// Commit does not read and hash them under it.
	stageRoot, _, _ := liveRebuildPaths(l.cfg.CaseDir)
	if compaction.batches, err = storage.ListLiveBatches(filepath.Join(stageRoot, "events")); err != nil {
		return nil, errors.Join(err, compaction.Discard())
	}
	if !liveCompactionMatches(l.state, next) {
		return nil, errors.Join(ErrLiveStateCorrupt, compaction.Discard())
	}
	return compaction, nil
}

// liveCompactionMatches reports whether a compacted state holds what the
// current one holds: the same sources, prefixes and accounting.
func liveCompactionMatches(current, compacted liveProjectionState) bool {
	compacted.Revision, compacted.Batches = current.Revision, current.Batches
	current.Ingestion, compacted.Ingestion = nil, nil
	left, leftErr := json.Marshal(current)
	right, rightErr := json.Marshal(compacted)
	return leftErr == nil && rightErr == nil && bytes.Equal(left, right)
}

// Commit swaps the compacted batches in. StageCompaction verified them, so
// the swap does not read and hash the case again.
func (c *LiveCompaction) Commit() error {
	l := c.live
	l.mu.Lock()
	defer l.mu.Unlock()
	if !c.staged {
		return fmt.Errorf("live compaction is not staged")
	}
	if l.failed {
		return errors.Join(ErrLiveProjectionFail, c.Discard())
	}
	if l.state.Lifecycle != "open" || l.state.Revision != c.revision || l.newestBatchLocked() != c.base {
		return errors.Join(ErrLiveStageStale, c.Discard())
	}
	c.staged = false
	if err := l.publishLiveRebuild(c.next, c.journal, c.batches); err != nil {
		l.failed = true
		return fmt.Errorf("%w: replace live projection: %v", ErrLiveProjectionFail, err)
	}
	l.state = c.next
	l.reportBytes = liveDiagnosticsReportSize(l.cfg.CaseDir)
	return nil
}

// Discard removes a staged compaction that is not committed. It may be
// called more than once, and after Commit.
func (c *LiveCompaction) Discard() error {
	if c == nil || !c.staged {
		return nil
	}
	c.staged = false
	stageRoot, _, _ := liveRebuildPaths(c.live.cfg.CaseDir)
	return discardOrphanLiveRebuildStage(stageRoot)
}
