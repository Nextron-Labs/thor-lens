package storage

import (
	"context"
	"fmt"
	"strings"
)

// ScanEventReferenceStats summarizes the evidence rows owned by one exact
// (hostname, scan_id) identity and how many of its events caller-supplied
// references point to. Scan IDs are deliberately never treated as globally
// unique.
type ScanEventReferenceStats struct {
	Events int64
	// ReferencedEventIDs counts the scan's events that any reference points
	// to, and ReferencesByKind those that the references of each kind point
	// to: an event that several kinds refer to counts once in each of them.
	ReferencedEventIDs int64
	ReferencesByKind   map[ReferenceKind]int64
}

// ScanEventReferenceStatsContext evaluates an exact received-scan identity, and
// every event of its source file sourceFile unless that is empty, in one
// query generation. references should contain the comparatively small
// set of event IDs stored by the mutable annotations sidecar; this avoids
// loading every event ID from a potentially large scan into application memory.
func (e *DuckDBEngine) ScanEventReferenceStatsContext(
	ctx context.Context,
	identity ScanIdentity,
	sourceFile string,
	references EventReferences,
) (ScanEventReferenceStats, error) {
	lease, err := e.AcquireQueryGeneration(0)
	if err != nil {
		return ScanEventReferenceStats{}, err
	}
	defer lease.Release()
	return e.ScanEventReferenceStatsWithLeaseContext(ctx, lease, identity, sourceFile, references)
}

// ScanEventReferenceStatsWithLeaseContext reuses the caller's read or exclusive
// publication lease so validation cannot race with an evidence-set mutation.
func (e *DuckDBEngine) ScanEventReferenceStatsWithLeaseContext(
	ctx context.Context,
	lease *QueryGenerationLease,
	identity ScanIdentity,
	sourceFile string,
	references EventReferences,
) (ScanEventReferenceStats, error) {
	if lease == nil || lease.gate != &e.gate {
		return ScanEventReferenceStats{}, fmt.Errorf("scan reference validation requires a query generation lease from this engine")
	}
	hostname := strings.ToLower(strings.TrimSpace(identity.Hostname))
	scanID := strings.TrimSpace(identity.ScanID)
	if hostname == "" || scanID == "" {
		return ScanEventReferenceStats{}, fmt.Errorf("hostname and scan_id are required")
	}

	// Removing a received scan removes every event of its source file, also the
	// unparsed records, which carry no scan identity.
	scope := `((` + scanIdentityHostnameSQL + ` = $1
		AND ` + scanIdentityScanIDSQL + ` = $2) OR ($3 <> '' AND source_file = $3))`
	var result ScanEventReferenceStats
	if err := e.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE `+scope, hostname, scanID, sourceFile).Scan(&result.Events); err != nil {
		return ScanEventReferenceStats{}, err
	}

	unique := make([]string, 0)
	seen := make(map[string]struct{})
	for _, eventIDs := range references {
		for _, eventID := range eventIDs {
			eventID = strings.TrimSpace(eventID)
			if eventID == "" {
				continue
			}
			if _, exists := seen[eventID]; exists {
				continue
			}
			seen[eventID] = struct{}{}
			unique = append(unique, eventID)
		}
	}

	// Keep parameter counts comfortably below DuckDB and driver limits. The
	// event IDs are already deduplicated, so each chunk finds other events.
	inScan := make(map[string]struct{})
	const chunkSize = 500
	for start := 0; start < len(unique); start += chunkSize {
		end := min(start+chunkSize, len(unique))
		chunk := unique[start:end]
		args := make([]any, 0, len(chunk)+3)
		args = append(args, hostname, scanID, sourceFile)
		placeholders := make([]string, 0, len(chunk))
		for _, eventID := range chunk {
			args = append(args, eventID)
			placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)))
		}
		query := `SELECT DISTINCT event_id FROM events WHERE ` + scope + ` AND event_id IN (` + strings.Join(placeholders, ",") + `)`
		if err := e.collectEventIDs(ctx, inScan, query, args...); err != nil {
			return ScanEventReferenceStats{}, err
		}
	}
	result.ReferencedEventIDs = int64(len(inScan))
	result.ReferencesByKind = make(map[ReferenceKind]int64)
	for kind, eventIDs := range references {
		counted := make(map[string]struct{})
		for _, eventID := range eventIDs {
			eventID = strings.TrimSpace(eventID)
			if _, inThisScan := inScan[eventID]; inThisScan {
				counted[eventID] = struct{}{}
			}
		}
		if len(counted) > 0 {
			result.ReferencesByKind[kind] = int64(len(counted))
		}
	}
	return result, nil
}

// collectEventIDs adds the event IDs that query selects to eventIDs.
func (e *DuckDBEngine) collectEventIDs(ctx context.Context, eventIDs map[string]struct{}, query string, args ...any) error {
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var eventID string
		if err := rows.Scan(&eventID); err != nil {
			return err
		}
		eventIDs[eventID] = struct{}{}
	}
	return rows.Err()
}
