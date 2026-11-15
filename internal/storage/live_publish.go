package storage

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
)

// PublishStagedLiveBatch moves a batch that WriteLiveBatch committed into a
// private staged events tree (stagedEventsDir, outside the DuckDB events
// glob) into eventsDir with one same-filesystem rename. Staging did the
// encoding, syncing and hashing, so a caller can stage without its query
// gate and hold the gate only for this rename. Like WriteLiveBatch, it adopts
// an identical batch that is already published and never overwrites a
// conflicting one.
func PublishStagedLiveBatch(stagedEventsDir, eventsDir string, batch LiveBatch) error {
	if err := validateLiveBatchID(batch.ID); err != nil {
		return err
	}
	if filepath.Clean(stagedEventsDir) == filepath.Clean(eventsDir) || pathWithin(eventsDir, stagedEventsDir) {
		return fmt.Errorf("staged live batch must be outside the events tree")
	}
	batchesDir := filepath.Join(eventsDir, "batches")
	finalDir := filepath.Join(batchesDir, batch.ID)
	if info, err := os.Lstat(finalDir); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return ErrLiveSegmentConflict
		}
		existing, loadErr := loadLiveBatch(eventsDir, finalDir)
		if loadErr != nil || !bytes.Equal(existing.Metadata, batch.Metadata) {
			return ErrLiveSegmentConflict
		}
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect live batch destination: %w", err)
	}
	if err := ensureLiveDirectory(eventsDir, 0o755); err != nil {
		return fmt.Errorf("create live events directory: %w", err)
	}
	if err := ensureLiveDirectory(batchesDir, 0o755); err != nil {
		return fmt.Errorf("create live batches directory: %w", err)
	}
	if err := os.Rename(filepath.Join(stagedEventsDir, "batches", batch.ID), finalDir); err != nil {
		return fmt.Errorf("publish staged live parquet batch: %w", err)
	}
	if err := syncLiveDirectory(batchesDir); err != nil {
		return fmt.Errorf("sync live batch directory: %w", err)
	}
	return nil
}
