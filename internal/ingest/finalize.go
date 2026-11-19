package ingest

import (
	"context"
	"fmt"
	"maps"
	"os"
	"sort"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// Snapshot returns a redacted, JSON-safe status. It never includes spool paths,
// credentials, certificate paths, or raw records. Peer addresses appear only as
// the senders of each scan.
func (r *Receiver) Snapshot() Snapshot {
	r.mu.RLock()
	summary := r.summaryLocked()
	connectionCounts := r.scanConnectionCountsLocked()
	keyByRef := make(map[string]string, len(r.state.Scans))
	for key, scan := range r.state.Scans {
		if scan != nil {
			keyByRef[scan.ScanRef] = key
		}
	}
	for index := range summary.Scans {
		count := connectionCounts[keyByRef[summary.Scans[index].ScanRef]]
		summary.Scans[index].ActiveConnections = count
		summary.Scans[index].Connected = count > 0
	}
	lifecycle := r.state.Lifecycle
	errorMessage := r.state.Error
	listenerOpen := r.listener != nil
	closed := r.closed
	listenAddress := r.listenAddress
	autoManaged := r.state.AutoManaged
	resumed := r.resumed
	receiptStopped := r.receiptStopped && lifecycle == LifecycleOpen
	limits := r.limitsLocked()
	r.mu.RUnlock()
	active := r.activeConnections()
	idle := r.idleConnections(time.Now())
	transport := TransportIdle
	if closed || !listenerOpen || lifecycle != LifecycleOpen {
		transport = TransportClosed
	} else if active > 0 {
		transport = TransportReceiving
	}
	return Snapshot{
		Summary: summary, Transport: transport, ListenAddress: listenAddress,
		ActiveConnections: active, Error: errorMessage, SourceLimitRefusals: r.sourceLimitRefusals.Load(),
		IdleConnections: idle, ReceiptStopped: receiptStopped, Limits: limits,
		AutoManaged: autoManaged, Resumed: resumed,
	}
}

func (r *Receiver) summaryLocked() Summary {
	return summaryFromManifest(r.state, r.deniedConnections.Load(), r.transportErrors.Load())
}

func summaryFromManifest(state manifest, deniedConnections, transportErrors int64) Summary {
	sources := make([]SourceSummary, 0, len(state.Sources)+1)
	for _, source := range state.Sources {
		sources = append(sources, sourceSummary(source))
	}
	if state.Diagnostic != nil && state.Diagnostic.Bytes > 0 {
		sources = append(sources, sourceSummary(state.Diagnostic))
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].Name < sources[j].Name })

	scans := make([]ScanSummary, 0, len(state.Scans))
	reportedComplete := 0
	aggregateCoverage := CoverageUnknown
	hasConsistent := false
	hasMismatch := false
	completeness := CompletenessReportedComplete
	for _, key := range sortedScanKeys(state.Scans) {
		scan := state.Scans[key]
		coverage := scanCoverage(scan)
		if coverage == CoverageMismatch {
			hasMismatch = true
		}
		if coverage == CoverageConsistent {
			hasConsistent = true
		}
		if scan.FinishObserved {
			reportedComplete++
		}
		if !scan.FinishObserved || scan.ConflictingFinish || scan.PostFinishRecords > 0 {
			completeness = CompletenessPartialUnknown
		}
		scans = append(scans, ScanSummary{
			ScanRef: scan.ScanRef, ScanEvidence: scan.ScanEvidence.CloneUTC(), Coverage: coverage,
		})
	}
	if hasMismatch {
		aggregateCoverage = CoverageMismatch
	} else if len(scans) > 0 && hasConsistent {
		allConsistent := true
		for _, scan := range scans {
			if scan.Coverage != CoverageConsistent {
				allConsistent = false
				break
			}
		}
		if allConsistent {
			aggregateCoverage = CoverageConsistent
		}
	}
	unidentified := int64(0)
	if ambiguous := state.Sources["ambiguous"]; ambiguous != nil {
		unidentified = ambiguous.Records
	}
	if len(scans) == 0 || unidentified > 0 {
		completeness = CompletenessPartialUnknown
	}
	// The session health has only the causes that no scan carries. A count
	// mismatch, like a rejected frame of its connection, makes its scan
	// ineligible, and no other: the receiver charges a rejected frame to the
	// scans of its connection, so another scan's evidence is not in question.
	health := state.Health
	populationEligible := 0
	for index := range scans {
		scan := &scans[index]
		scanHealth := health
		if scan.RejectedFrames > 0 || scan.SeveralPeers {
			// Several senders: the receiver cannot tell which of them sent the
			// records that make the scan look complete.
			scanHealth = maxHealth(scanHealth, HealthDegraded)
		}
		// A Thunderstorm service scanned no host, and a collection covers
		// only the files submitted (see thunderstorm.go).
		scan.PopulationEligible = scan.Kind == "" && ScanPopulationEligible(
			scanHealth, scan.Coverage, scan.FinishObserved, scan.PostFinishRecords, scan.ConflictingFinish,
		)
		if scan.PopulationEligible {
			populationEligible++
		}
	}
	return Summary{
		SessionID: state.SessionID, CaseName: state.CaseName, Sessions: 1,
		ConnectionsAccepted: state.ConnectionsAccepted,
		DeniedConnections:   deniedConnections, TransportErrors: transportErrors,
		Lifecycle: state.Lifecycle, Health: health, Completeness: completeness, Coverage: aggregateCoverage,
		Records: state.Records, Bytes: state.Bytes, Rejected: state.Rejected, Diagnostics: state.Diagnostics,
		IdentifiedScans: len(scans), ReportedCompleteScans: reportedComplete,
		PopulationEligibleScans: populationEligible, UnidentifiedRecords: unidentified,
		FirstReceivedAt: copyTime(state.FirstReceivedAt), LastReceivedAt: copyTime(state.LastReceivedAt),
		FinalizedAt: copyTime(state.FinalizedAt), AllowPartial: state.AllowPartial,
		Sources: sources, Scans: scans,
		UnattributedFrames: state.UnattributedFrames, HealthCauses: maps.Clone(state.HealthCauses),
		HealthAcknowledgements: timeline.CloneHealthAcknowledgements(state.HealthAcknowledgements),
	}
}

func sourceSummary(source *manifestSource) SourceSummary {
	return SourceSummary{SourceEvidence: source.SourceEvidence}
}

func scanCoverage(scan *manifestScan) CoverageState {
	if scan == nil || scan.ReportedAssessments == nil || scan.ReportedMessages == nil {
		return CoverageUnknown
	}
	if scan.Kind != "" {
		// The report of a Thunderstorm service totals the findings of every
		// sample, which the receiver keeps with the collections of the hosts
		// that submitted them: the totals of one scan say nothing here.
		return CoverageUnknown
	}
	if mapsEqual(scan.Assessments, scan.ReportedAssessments) && mapsEqual(scan.Messages, scan.ReportedMessages) {
		return CoverageConsistent
	}
	return CoverageMismatch
}

// ScanPopulationEligible reports whether a scan may serve as an element of a
// population denominator, that is, whether not finding something in it is
// evidence of absence on its host. All of these must hold:
//
//   - the scan's health is clean: the session's, degraded by what the scan
//     carries itself. The receiver degrades it for a frame it rejected on a
//     connection that carried the scan, and for records of the scan from more
//     than one sender; a cause it cannot charge to a scan degrades the
//     session, and with it every scan;
//   - THOR's exact finish marker was observed;
//   - THOR's Report totals match the records received (count-consistent); and
//   - no record followed the marker and the markers do not conflict.
//
// The receiver applies this to every scan of a host it reports, and the file
// importer to the scans of finite inputs, so both mean the same thing. What
// the receiver reports of a Thunderstorm service is never eligible (see
// thunderstorm.go).
func ScanPopulationEligible(
	health HealthState, coverage CoverageState, finishObserved bool, postFinishRecords int64, conflictingFinish bool,
) bool {
	return health == HealthHealthy && finishObserved && coverage == CoverageConsistent &&
		postFinishRecords == 0 && !conflictingFinish
}

func copyTime(input *time.Time) *time.Time {
	if input == nil {
		return nil
	}
	copy := input.UTC()
	return &copy
}

// Finalize explicitly closes receipt and hands the committed source spools to
// the configured callback. Finish markers, EOF, inactivity, and restarts never
// invoke this method automatically.
func (r *Receiver) Finalize(ctx context.Context, allowPartial bool) error {
	r.finalizeMu.Lock()
	defer r.finalizeMu.Unlock()
	if r.cfg.Finalize == nil {
		return ErrNoFinalizer
	}

	r.processMu.Lock()
	r.mu.Lock()
	if r.closed {
		// Close released the session lock, so another receiver may own the
		// session and its manifest now.
		r.mu.Unlock()
		r.processMu.Unlock()
		return ErrClosed
	}
	switch r.state.Lifecycle {
	case LifecyclePublished:
		r.mu.Unlock()
		r.processMu.Unlock()
		return ErrAlreadyFinalized
	case LifecycleFinalizing:
		r.mu.Unlock()
		r.processMu.Unlock()
		return ErrFinalizing
	case LifecycleReceiveFailed:
		// The receiver cannot trust its in-memory state after a persistence
		// failure (see failLocked), and a spool that failed validation fails
		// it again. Reopening continues from the last checkpoint.
		r.mu.Unlock()
		r.processMu.Unlock()
		return ErrReceiveFailed
	}
	if err := r.activeConnectionsErrorLocked(time.Now()); err != nil {
		r.mu.Unlock()
		r.processMu.Unlock()
		return err
	}
	r.checkpointTransportLocked()
	r.dirtyManifest = true
	if err := r.flushLocked(); err != nil {
		r.failLocked("could not checkpoint received records for finalization", err)
		r.mu.Unlock()
		r.processMu.Unlock()
		return fmt.Errorf("checkpoint received records for finalization")
	}
	if err := finalizeRefusal(r.summaryLocked(), allowPartial); err != nil {
		r.mu.Unlock()
		r.processMu.Unlock()
		return err
	}
	if err := r.validateCommittedSpoolsLocked(); err != nil {
		// Sealing again would fail the same check. Stop receipt; a restart
		// validates the spools again.
		r.failLocked("one or more durable source spools failed finalization validation", err)
		r.mu.Unlock()
		r.processMu.Unlock()
		return err
	}
	now := time.Now().UTC()
	r.state.Lifecycle = LifecycleFinalizing
	r.state.AllowPartial = allowPartial
	r.state.FinalizedAt = timePointer(now)
	r.state.Error = ""
	if err := saveManifest(r.sessionDir, r.state); err != nil {
		r.failLocked("could not persist finalization transition", err)
		r.mu.Unlock()
		r.processMu.Unlock()
		return fmt.Errorf("persist finalization transition")
	}
	r.mu.Unlock()
	r.processMu.Unlock()

	r.closeNetwork()

	r.mu.RLock()
	sources, sourceErr := r.trustedSourcesLocked()
	requestSummary := r.summaryLocked()
	r.mu.RUnlock()
	if sourceErr != nil {
		r.setFinalizationFailure("could not prepare committed sources")
		return sourceErr
	}
	request := FinalizeRequest{CaseName: r.cfg.CaseName, Sources: sources, IngestionSummary: requestSummary}
	if err := r.cfg.Finalize(ctx, request); err != nil {
		r.setFinalizationFailure("case finalization failed")
		return fmt.Errorf("finalize received THOR logs")
	}
	r.mu.Lock()
	r.state.Lifecycle = LifecyclePublished
	r.state.Error = ""
	persistErr := saveManifest(r.sessionDir, r.state)
	if persistErr != nil {
		r.state.Lifecycle = LifecycleFinalizationFailed
		r.state.Error = "case was published but receiver state could not be committed"
		_ = saveManifest(r.sessionDir, r.state)
	}
	r.mu.Unlock()
	if persistErr != nil {
		return fmt.Errorf("persist published receiver state")
	}
	return nil
}

// CheckFinalize returns the error Finalize(ctx, allowPartial) would refuse
// the session with once RemoveScansIfUnchanged(removing) removed those scans,
// or the error that removal would fail with, and changes nothing. Like the
// removal, it refuses a receiver that is not open. A seal that removes scans
// first checks it before the removal: a removed scan's spool is discarded, so
// a seal refused after the removal could not bring it back.
//
// The check does not stop receipt. A sender that connects, or a record that
// arrives, after the check can still make Finalize refuse after the removal,
// unless receipt is paused (PauseReceipt) from before the check to Finalize.
func (r *Receiver) CheckFinalize(allowPartial bool, removing []ScanRemoval) error {
	if r.cfg.Finalize == nil {
		return ErrNoFinalizer
	}
	r.processMu.RLock()
	defer r.processMu.RUnlock()
	// A record written and not counted yet would make its spool look changed.
	r.appendsMu.Lock()
	defer r.appendsMu.Unlock()
	r.mu.RLock()
	defer r.mu.RUnlock()
	keys, _, err := r.unchangedScanRemovalsLocked(removing)
	if err != nil {
		return err
	}
	if err := r.activeConnectionsErrorLocked(time.Now()); err != nil {
		return err
	}
	remaining := manifestWithoutScans(r.state, keys)
	summary := summaryFromManifest(remaining, r.deniedConnections.Load(), r.transportErrors.Load())
	if err := finalizeRefusal(summary, allowPartial); err != nil {
		return err
	}
	return r.validateCommittedSpoolsLocked()
}

// finalizeRefusal is the error Finalize refuses a session with this summary
// with: one without records, or one that is not complete unless allowPartial.
func finalizeRefusal(summary Summary, allowPartial bool) error {
	if summary.Records == 0 && summary.Diagnostics == 0 {
		return ErrNoRecords
	}
	if !allowPartial && (summary.Completeness != CompletenessReportedComplete ||
		summary.Coverage != CoverageConsistent || summary.Health != HealthHealthy ||
		summary.IdentifiedScans == 0 || summary.PopulationEligibleScans != summary.IdentifiedScans) {
		return ErrIncomplete
	}
	return nil
}

func (r *Receiver) setFinalizationFailure(message string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state.Lifecycle = LifecycleFinalizationFailed
	r.state.Error = message
	_ = saveManifest(r.sessionDir, r.state)
}

func (r *Receiver) validateCommittedSpoolsLocked() error {
	validate := func(source *manifestSource) error {
		if source == nil || source.Bytes == 0 {
			return nil
		}
		path, err := r.sourcePath(source.RelativePath)
		if err != nil {
			return fmt.Errorf("invalid committed source")
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() != source.Bytes {
			return fmt.Errorf("committed source does not match durable manifest")
		}
		return nil
	}
	for _, source := range r.state.Sources {
		if err := validate(source); err != nil {
			return err
		}
	}
	return validate(r.state.Diagnostic)
}
