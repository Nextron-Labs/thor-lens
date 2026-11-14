package ingest

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"time"
)

// PreviewScanRemoval returns the exact receiver source that belongs to an
// opaque scan reference. It does not mutate or checkpoint the receiver.
func (r *Receiver) PreviewScanRemoval(scanRef string) (ScanRemoval, error) {
	r.processMu.RLock()
	defer r.processMu.RUnlock()
	// A record written and not counted yet would make its spool look changed.
	r.appendsMu.Lock()
	defer r.appendsMu.Unlock()
	r.mu.RLock()
	defer r.mu.RUnlock()
	if err := r.scanMutationStateErrorLocked(); err != nil {
		return ScanRemoval{}, err
	}
	key, scan := scanKeyForRef(r.state, scanRef)
	if scan == nil {
		if removedScanForRef(r.state, scanRef) != nil {
			return ScanRemoval{}, ErrScanRemoved
		}
		return ScanRemoval{}, ErrScanNotFound
	}
	return r.scanRemovalLocked(key, scan, nil)
}

// RemoveScansIfUnchanged removes a set of scans in one durable manifest
// transition. Each expected value must come from PreviewScanRemoval. The
// operation fails before changing the manifest if any scan changed, became
// connected, disappeared, or is no longer mutable.
//
// The protected source spools are retained until the caller has rebuilt and
// published the filtered live case and calls DiscardRemovedScanSources for
// the returned scans.
func (r *Receiver) RemoveScansIfUnchanged(expected []ScanRemoval) ([]ScanRemoval, error) {
	if len(expected) == 0 {
		return nil, nil
	}
	r.finalizeMu.Lock()
	defer r.finalizeMu.Unlock()
	r.processMu.Lock()
	defer r.processMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	keys, current, err := r.unchangedScanRemovalsLocked(expected)
	if err != nil {
		return nil, err
	}

	r.checkpointTransportLocked()
	r.dirtyManifest = true
	if err := r.flushLocked(); err != nil {
		r.failLocked("could not checkpoint received records before scan cleanup", err)
		return nil, fmt.Errorf("checkpoint received scans before cleanup")
	}
	next, err := cloneManifest(r.state)
	if err != nil {
		return nil, fmt.Errorf("prepare received scan cleanup")
	}
	now := time.Now().UTC()
	for index, key := range keys {
		scan := next.Scans[key]
		source := next.Sources[key]
		if scan == nil || source == nil {
			return nil, ErrScanRemovalConflict
		}
		next.RemovedScans[key] = &manifestRemovedScan{
			Key: key, ScanRef: scan.ScanRef, Hostname: scan.Hostname, ScanID: scan.ScanID,
			Records: scan.Records, Bytes: source.Bytes,
			FirstReceivedAt: copyTime(scan.FirstReceivedAt), LastReceivedAt: copyTime(scan.LastReceivedAt),
			RemovedAt: timePointer(now), SourceName: source.Name, SourceRelativePath: source.RelativePath,
		}
		delete(next.Scans, key)
		delete(next.Sources, key)
		next.Records = subtractFloor(next.Records, source.Records)
		next.Bytes = subtractFloor(next.Bytes, source.Bytes)

		current[index].RemovedAt = timePointer(now)
		current[index].restoreKey = key
		current[index].restoreScan = cloneManifestScan(scan)
		current[index].restoreSource = *source
	}
	if err := saveManifest(r.sessionDir, next); err != nil {
		return nil, fmt.Errorf("persist received scan cleanup: %w", err)
	}
	r.state = next
	return current, nil
}

// unchangedScanRemovalsLocked returns the manifest keys and current removals
// of the expected scans, or the error RemoveScansIfUnchanged refuses them
// with. The caller holds r.mu.
func (r *Receiver) unchangedScanRemovalsLocked(expected []ScanRemoval) ([]string, []ScanRemoval, error) {
	if err := r.scanMutationStateErrorLocked(); err != nil {
		return nil, nil, err
	}

	connectionCounts := r.scanConnectionCountsLocked()
	keys := make([]string, len(expected))
	current := make([]ScanRemoval, len(expected))
	seen := make(map[string]struct{}, len(expected))
	for index, candidate := range expected {
		if candidate.ScanRef == "" {
			return nil, nil, ErrScanNotFound
		}
		if _, duplicate := seen[candidate.ScanRef]; duplicate {
			return nil, nil, ErrScanRemovalConflict
		}
		seen[candidate.ScanRef] = struct{}{}
		key, scan := scanKeyForRef(r.state, candidate.ScanRef)
		if scan == nil {
			if removedScanForRef(r.state, candidate.ScanRef) != nil {
				return nil, nil, ErrScanRemoved
			}
			return nil, nil, ErrScanNotFound
		}
		removal, err := r.scanRemovalLocked(key, scan, connectionCounts)
		if err != nil {
			return nil, nil, err
		}
		if removal.Connected || removal.ActiveConnections > 0 {
			return nil, nil, ErrScanConnected
		}
		if !sameScanRemovalVersion(removal, candidate) {
			return nil, nil, ErrScanRemovalConflict
		}
		keys[index] = key
		current[index] = removal
	}
	return keys, current, nil
}

// manifestWithoutScans returns state as RemoveScansIfUnchanged leaves it
// once the scans with these keys are removed, for a summary: the copy
// shares everything with state except its scan and source maps.
func manifestWithoutScans(state manifest, keys []string) manifest {
	next := state
	next.Scans = maps.Clone(state.Scans)
	next.Sources = maps.Clone(state.Sources)
	for _, key := range keys {
		if source := next.Sources[key]; source != nil {
			next.Records = subtractFloor(next.Records, source.Records)
			next.Bytes = subtractFloor(next.Bytes, source.Bytes)
		}
		delete(next.Scans, key)
		delete(next.Sources, key)
	}
	return next
}

// RestoreScans aborts a removal by RemoveScansIfUnchanged after a live-case
// rebuild failed, in one durable manifest transition. It is safe only while
// every retained spool is unchanged and no records for any tombstoned
// identity have been ignored since removal.
func (r *Receiver) RestoreScans(removals []ScanRemoval) error {
	if len(removals) == 0 {
		return nil
	}
	r.finalizeMu.Lock()
	defer r.finalizeMu.Unlock()
	r.processMu.Lock()
	defer r.processMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.scanMutationStateErrorLocked(); err != nil {
		return err
	}

	seen := make(map[string]struct{}, len(removals))
	for _, removal := range removals {
		key := removal.restoreKey
		if key == "" || removal.restoreScan.ScanRef != removal.ScanRef || removal.restoreSource.Key != key {
			return ErrScanRemovalConflict
		}
		if _, duplicate := seen[key]; duplicate {
			return ErrScanRemovalConflict
		}
		seen[key] = struct{}{}
		tombstone := r.state.RemovedScans[key]
		if tombstone == nil || tombstone.ScanRef != removal.ScanRef || tombstone.SourceDiscarded ||
			tombstone.IgnoredRecords != 0 || r.state.Scans[key] != nil || r.state.Sources[key] != nil {
			return ErrScanRemovalConflict
		}
		path, err := r.sourcePath(removal.restoreSource.RelativePath)
		if err != nil {
			return ErrScanRemovalConflict
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() != removal.restoreSource.Bytes {
			return ErrScanRemovalConflict
		}
	}

	r.checkpointTransportLocked()
	r.dirtyManifest = true
	if err := r.flushLocked(); err != nil {
		r.failLocked("could not checkpoint receiver before restoring scan cleanup", err)
		return fmt.Errorf("checkpoint receiver before restoring scan cleanup")
	}
	next, err := cloneManifest(r.state)
	if err != nil {
		return fmt.Errorf("prepare received scan cleanup restore")
	}
	for _, removal := range removals {
		key := removal.restoreKey
		restoredScan := cloneManifestScan(&removal.restoreScan)
		restoredSource := removal.restoreSource
		next.Scans[key] = &restoredScan
		next.Sources[key] = &restoredSource
		delete(next.RemovedScans, key)
		next.Records += restoredSource.Records
		next.Bytes += restoredSource.Bytes
	}
	if err := saveManifest(r.sessionDir, next); err != nil {
		return fmt.Errorf("persist received scan cleanup restore: %w", err)
	}
	r.state = next
	return nil
}

// DiscardRemovedScanSources permanently deletes the retained spools of
// removed scans after the caller has successfully published a rebuilt live
// case. It syncs their directory once and marks them discarded in one
// manifest write. The tombstones remain durable so reconnects can never
// recreate a removed scan. A spool that does not match its tombstone, or
// cannot be deleted, is kept and named in the error; the others are
// discarded.
//
// A crash before the manifest write leaves tombstones not yet marked
// discarded whose spools may be gone. Recovery accepts them, and discarding
// them again marks them.
func (r *Receiver) DiscardRemovedScanSources(scanRefs []string) error {
	r.finalizeMu.Lock()
	defer r.finalizeMu.Unlock()
	r.processMu.Lock()
	defer r.processMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.discardRemovedScanSourcesLocked(scanRefs)
}

// DiscardPendingRemovedScanSources discards the retained spools of every
// removed scan whose tombstone does not record the discard yet: a discard that
// failed, or one that a stopped process never reached. Only a removal that is
// still rebuilding its case needs a retained spool, to restore the scan if the
// rebuild fails; call this only where no removal is in progress (Open, and the
// projection under its lock).
func (r *Receiver) DiscardPendingRemovedScanSources() error {
	r.finalizeMu.Lock()
	defer r.finalizeMu.Unlock()
	r.processMu.Lock()
	defer r.processMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	var pending []string
	for _, removed := range r.state.RemovedScans {
		if removed != nil && !removed.SourceDiscarded {
			pending = append(pending, removed.ScanRef)
		}
	}
	return r.discardRemovedScanSourcesLocked(pending)
}

func (r *Receiver) discardRemovedScanSourcesLocked(scanRefs []string) error {
	var failures []error
	keys := make([]string, 0, len(scanRefs))
	directories := make(map[string]struct{})
	for _, scanRef := range scanRefs {
		key, err := r.discardRemovedSpoolLocked(scanRef, directories)
		if err != nil {
			failures = append(failures, fmt.Errorf("scan %s: %w", scanRef, err))
		} else if key != "" {
			keys = append(keys, key)
		}
	}
	if err := r.recordDiscardedSpoolsLocked(keys, directories); err != nil {
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

// recordDiscardedSpoolsLocked syncs the directories of deleted spools, and
// then marks the tombstones with these keys discarded in one manifest write.
func (r *Receiver) recordDiscardedSpoolsLocked(keys []string, directories map[string]struct{}) error {
	for directory := range directories {
		if err := syncDirectory(directory); err != nil {
			return fmt.Errorf("sync removed scan source directory: %w", err)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	next, err := cloneManifest(r.state)
	if err != nil {
		return fmt.Errorf("prepare removed scan source checkpoint")
	}
	for _, key := range keys {
		next.RemovedScans[key].SourceDiscarded = true
	}
	if err := saveManifest(r.sessionDir, next); err != nil {
		return fmt.Errorf("checkpoint removed scan source discard: %w", err)
	}
	r.state = next
	return nil
}

// discardRemovedSpoolLocked deletes the retained spool of the removed scan
// scanRef, if it is still there, and adds its directory to directories. It
// returns the scan's tombstone key, or "" when the tombstone already records
// the discard.
func (r *Receiver) discardRemovedSpoolLocked(scanRef string, directories map[string]struct{}) (string, error) {
	removed := removedScanForRef(r.state, scanRef)
	if removed == nil {
		return "", ErrScanNotFound
	}
	if removed.SourceDiscarded {
		return "", nil
	}
	path, err := r.sourcePath(removed.SourceRelativePath)
	if err != nil {
		return "", fmt.Errorf("resolve removed scan source")
	}
	info, statErr := os.Lstat(path)
	if statErr == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() != removed.Bytes {
			return "", fmt.Errorf("removed scan source does not match tombstone")
		}
		if err := removeWithRetry(path); err != nil {
			return "", fmt.Errorf("discard removed scan source: %w", err)
		}
		directories[filepath.Dir(path)] = struct{}{}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", fmt.Errorf("inspect removed scan source")
	}
	return removed.Key, nil
}

func (r *Receiver) scanMutationStateErrorLocked() error {
	if r.closed {
		return ErrClosed
	}
	switch r.state.Lifecycle {
	case LifecycleOpen:
		return nil
	case LifecyclePublished:
		return ErrAlreadyFinalized
	case LifecycleReceiveFailed:
		return ErrReceiveFailed
	default:
		return ErrFinalizing
	}
}

func (r *Receiver) scanRemovalLocked(key string, scan *manifestScan, counts map[string]int) (ScanRemoval, error) {
	source := r.state.Sources[key]
	if source == nil {
		return ScanRemoval{}, ErrScanNotFound
	}
	path, err := r.sourcePath(source.RelativePath)
	if err != nil {
		return ScanRemoval{}, fmt.Errorf("resolve received scan source")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() != source.Bytes {
		return ScanRemoval{}, fmt.Errorf("received scan source does not match receiver state")
	}
	active := 0
	if counts == nil {
		counts = r.scanConnectionCountsLocked()
	}
	active = counts[key]
	return ScanRemoval{
		ScanRef: scan.ScanRef, Hostname: scan.Hostname, ScanID: scan.ScanID,
		Records: scan.Records, Bytes: source.Bytes,
		FirstReceivedAt: copyTime(scan.FirstReceivedAt), LastReceivedAt: copyTime(scan.LastReceivedAt),
		StartupObservedAt: copyTime(scan.StartupObservedAt), FinishObserved: scan.FinishObserved,
		Connected: active > 0, ActiveConnections: active,
		Source: Source{SourceEvidence: source.SourceEvidence, Path: path},
	}, nil
}

func scanKeyForRef(state manifest, scanRef string) (string, *manifestScan) {
	for key, scan := range state.Scans {
		if scan != nil && scan.ScanRef == scanRef {
			return key, scan
		}
	}
	return "", nil
}

func removedScanForRef(state manifest, scanRef string) *manifestRemovedScan {
	for _, removed := range state.RemovedScans {
		if removed != nil && removed.ScanRef == scanRef {
			return removed
		}
	}
	return nil
}

func cloneManifestScan(scan *manifestScan) manifestScan {
	clone := *scan
	clone.ScanEvidence = scan.ScanEvidence.CloneUTC()
	return clone
}

func sameScanRemovalVersion(left, right ScanRemoval) bool {
	return left.ScanRef == right.ScanRef && left.Hostname == right.Hostname && left.ScanID == right.ScanID &&
		left.Records == right.Records && left.Bytes == right.Bytes &&
		timePointerEqual(left.FirstReceivedAt, right.FirstReceivedAt) &&
		timePointerEqual(left.LastReceivedAt, right.LastReceivedAt)
}

func timePointerEqual(left, right *time.Time) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return left.Equal(*right)
}

func subtractFloor(total, value int64) int64 {
	if value >= total {
		return 0
	}
	return total - value
}
