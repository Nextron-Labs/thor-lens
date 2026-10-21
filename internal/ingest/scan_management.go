package ingest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// PreviewScanRemoval returns the exact receiver source that belongs to an
// opaque scan reference. It does not mutate or checkpoint the receiver.
func (r *Receiver) PreviewScanRemoval(scanRef string) (ScanRemoval, error) {
	r.processMu.RLock()
	defer r.processMu.RUnlock()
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

// RemoveScan atomically checkpoints all current spools, persists a tombstone,
// and removes one disconnected scan from the committed active source set. The
// protected spool is deliberately retained until the caller
// has rebuilt and published its live case from the returned filtered
// CommittedCheckpoint.
func (r *Receiver) RemoveScan(scanRef string) (ScanRemoval, error) {
	r.finalizeMu.Lock()
	defer r.finalizeMu.Unlock()
	r.processMu.Lock()
	defer r.processMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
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
	connectionCounts := r.scanConnectionCountsLocked()
	if connectionCounts[key] > 0 {
		return ScanRemoval{}, ErrScanConnected
	}
	r.checkpointTransportLocked()
	r.dirtyManifest = true
	if err := r.flushLocked(); err != nil {
		r.failLocked("could not checkpoint received records before scan removal")
		return ScanRemoval{}, fmt.Errorf("checkpoint received scan before removal")
	}
	removal, err := r.scanRemovalLocked(key, scan, connectionCounts)
	if err != nil {
		return ScanRemoval{}, err
	}
	next, err := cloneManifest(r.state)
	if err != nil {
		return ScanRemoval{}, fmt.Errorf("prepare received scan removal")
	}
	source := next.Sources[key]
	if source == nil {
		return ScanRemoval{}, ErrScanNotFound
	}
	now := time.Now().UTC()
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
	if err := saveManifest(r.sessionDir, next); err != nil {
		return ScanRemoval{}, fmt.Errorf("persist received scan removal: %w", err)
	}
	removal.RemovedAt = timePointer(now)
	removal.restoreKey = key
	removal.restoreScan = cloneManifestScan(scan)
	removal.restoreSource = *source
	removal.ignoredAtRemoval = 0
	r.state = next
	return removal, nil
}

// RemoveScansIfUnchanged removes a set of scans in one durable manifest
// transition. Each expected value must come from PreviewScanRemoval. The
// operation fails before changing the manifest if any scan changed, became
// connected, disappeared, or is no longer mutable.
//
// The protected source spools are retained until the caller has rebuilt and
// published the filtered live case and calls DiscardRemovedScanSource for each
// returned scan.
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
	if err := r.scanMutationStateErrorLocked(); err != nil {
		return nil, err
	}

	connectionCounts := r.scanConnectionCountsLocked()
	keys := make([]string, len(expected))
	current := make([]ScanRemoval, len(expected))
	seen := make(map[string]struct{}, len(expected))
	for index, candidate := range expected {
		if candidate.ScanRef == "" {
			return nil, ErrScanNotFound
		}
		if _, duplicate := seen[candidate.ScanRef]; duplicate {
			return nil, ErrScanRemovalConflict
		}
		seen[candidate.ScanRef] = struct{}{}
		key, scan := scanKeyForRef(r.state, candidate.ScanRef)
		if scan == nil {
			if removedScanForRef(r.state, candidate.ScanRef) != nil {
				return nil, ErrScanRemoved
			}
			return nil, ErrScanNotFound
		}
		removal, err := r.scanRemovalLocked(key, scan, connectionCounts)
		if err != nil {
			return nil, err
		}
		if removal.Connected || removal.ActiveConnections > 0 {
			return nil, ErrScanConnected
		}
		if !sameScanRemovalVersion(removal, candidate) {
			return nil, ErrScanRemovalConflict
		}
		keys[index] = key
		current[index] = removal
	}

	r.checkpointTransportLocked()
	r.dirtyManifest = true
	if err := r.flushLocked(); err != nil {
		r.failLocked("could not checkpoint received records before scan cleanup")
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
		current[index].ignoredAtRemoval = 0
	}
	if err := saveManifest(r.sessionDir, next); err != nil {
		return nil, fmt.Errorf("persist received scan cleanup: %w", err)
	}
	r.state = next
	return current, nil
}

// RestoreScan aborts a logical removal after a live-case rebuild failed. It is
// safe only while the retained spool is unchanged and no later frame for the
// tombstoned identity has been ignored.
func (r *Receiver) RestoreScan(removal ScanRemoval) error {
	r.finalizeMu.Lock()
	defer r.finalizeMu.Unlock()
	r.processMu.Lock()
	defer r.processMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.scanMutationStateErrorLocked(); err != nil {
		return err
	}
	key := removal.restoreKey
	if key == "" || removal.restoreScan.ScanRef != removal.ScanRef || removal.restoreSource.Key != key {
		return ErrScanRemovalConflict
	}
	tombstone := r.state.RemovedScans[key]
	if tombstone == nil || tombstone.ScanRef != removal.ScanRef || tombstone.SourceDiscarded ||
		tombstone.IgnoredRecords != removal.ignoredAtRemoval {
		return ErrScanRemovalConflict
	}
	if r.state.Scans[key] != nil || r.state.Sources[key] != nil {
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
	r.checkpointTransportLocked()
	r.dirtyManifest = true
	if err := r.flushLocked(); err != nil {
		r.failLocked("could not checkpoint receiver before restoring scan removal")
		return fmt.Errorf("checkpoint receiver before restoring scan removal")
	}
	next, err := cloneManifest(r.state)
	if err != nil {
		return fmt.Errorf("prepare received scan removal restore")
	}
	restoredScan := cloneManifestScan(&removal.restoreScan)
	restoredSource := removal.restoreSource
	next.Scans[key] = &restoredScan
	next.Sources[key] = &restoredSource
	delete(next.RemovedScans, key)
	next.Records += restoredSource.Records
	next.Bytes += restoredSource.Bytes
	if err := saveManifest(r.sessionDir, next); err != nil {
		return fmt.Errorf("persist received scan removal restore: %w", err)
	}
	r.state = next
	return nil
}

// RestoreScans aborts a batch removal in one durable manifest transition. It
// is safe only while every retained spool is unchanged and no records for any
// tombstoned identity have been ignored since removal.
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
			tombstone.IgnoredRecords != removal.ignoredAtRemoval || r.state.Scans[key] != nil || r.state.Sources[key] != nil {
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
		r.failLocked("could not checkpoint receiver before restoring scan cleanup")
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

// DiscardRemovedScanSource permanently deletes the retained spool after the
// caller has successfully published a rebuilt live case. The tombstone remains
// durable so reconnects can never recreate the removed scan.
func (r *Receiver) DiscardRemovedScanSource(scanRef string) error {
	r.finalizeMu.Lock()
	defer r.finalizeMu.Unlock()
	r.processMu.Lock()
	defer r.processMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	removed := removedScanForRef(r.state, scanRef)
	if removed == nil {
		return ErrScanNotFound
	}
	if removed.SourceDiscarded {
		return nil
	}
	path, err := r.sourcePath(removed.SourceRelativePath)
	if err != nil {
		return fmt.Errorf("resolve removed scan source")
	}
	info, statErr := os.Lstat(path)
	if statErr == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() != removed.Bytes {
			return fmt.Errorf("removed scan source does not match tombstone")
		}
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("discard removed scan source: %w", err)
		}
		if err := syncDirectory(filepath.Dir(path)); err != nil {
			return fmt.Errorf("sync removed scan source directory: %w", err)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("inspect removed scan source")
	}
	next, err := cloneManifest(r.state)
	if err != nil {
		return fmt.Errorf("prepare removed scan source checkpoint")
	}
	next.RemovedScans[removed.Key].SourceDiscarded = true
	if err := saveManifest(r.sessionDir, next); err != nil {
		return fmt.Errorf("checkpoint removed scan source discard: %w", err)
	}
	r.state = next
	return nil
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
		Source: Source{
			Name: source.Name, Path: path, Hostname: source.Hostname, ScanID: source.ScanID,
			Records: source.Records, Bytes: source.Bytes, Diagnostics: source.Diagnostics, Fallback: source.Fallback,
		},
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
	clone.FirstReceivedAt = copyTime(scan.FirstReceivedAt)
	clone.LastReceivedAt = copyTime(scan.LastReceivedAt)
	clone.StartupObservedAt = copyTime(scan.StartupObservedAt)
	clone.LastErrorAt = copyTime(scan.LastErrorAt)
	clone.FinishObservedAt = copyTime(scan.FinishObservedAt)
	clone.FinishEndTime = copyTime(scan.FinishEndTime)
	clone.Assessments = copyCounts(scan.Assessments)
	clone.Messages = copyCounts(scan.Messages)
	clone.ReportedAssessments = copyCounts(scan.ReportedAssessments)
	clone.ReportedMessages = copyCounts(scan.ReportedMessages)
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
