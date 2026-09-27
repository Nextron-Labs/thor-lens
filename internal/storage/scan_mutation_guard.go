package storage

import (
	"context"
	"fmt"
	"strings"
)

// ScanEventReferenceStats summarizes the evidence rows owned by one exact
// (hostname, scan_id) identity and how many caller-supplied event references
// point into that scan. Scan IDs are deliberately never treated as globally
// unique.
type ScanEventReferenceStats struct {
	Events             int64
	ReferencedEventIDs int64
}

// ScanEventReferenceStatsContext evaluates an exact received-scan identity in
// one query generation. referencedEventIDs should contain the comparatively
// small set of event IDs stored by the mutable annotations sidecar; this avoids
// loading every event ID from a potentially large scan into application memory.
func (e *DuckDBEngine) ScanEventReferenceStatsContext(
	ctx context.Context,
	identity ScanIdentity,
	referencedEventIDs []string,
) (ScanEventReferenceStats, error) {
	lease, err := e.AcquireQueryGeneration(0)
	if err != nil {
		return ScanEventReferenceStats{}, err
	}
	defer lease.Release()
	return e.ScanEventReferenceStatsWithLeaseContext(ctx, lease, identity, referencedEventIDs)
}

// ScanEventReferenceStatsWithLeaseContext reuses the caller's read or exclusive
// publication lease so validation cannot race with an evidence-set mutation.
func (e *DuckDBEngine) ScanEventReferenceStatsWithLeaseContext(
	ctx context.Context,
	lease *QueryGenerationLease,
	identity ScanIdentity,
	referencedEventIDs []string,
) (ScanEventReferenceStats, error) {
	if lease == nil || lease.gate != &e.gate {
		return ScanEventReferenceStats{}, fmt.Errorf("scan reference validation requires a query generation lease from this engine")
	}
	hostname := strings.ToLower(strings.TrimSpace(identity.Hostname))
	scanID := strings.TrimSpace(identity.ScanID)
	if hostname == "" || scanID == "" {
		return ScanEventReferenceStats{}, fmt.Errorf("hostname and scan_id are required")
	}

	const scope = `LOWER(TRIM(COALESCE(hostname, ''))) = $1
		AND TRIM(COALESCE(scan_id, '')) = $2`
	var result ScanEventReferenceStats
	if err := e.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE `+scope, hostname, scanID).Scan(&result.Events); err != nil {
		return ScanEventReferenceStats{}, err
	}

	unique := make([]string, 0, len(referencedEventIDs))
	seen := make(map[string]struct{}, len(referencedEventIDs))
	for _, eventID := range referencedEventIDs {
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

	// Keep parameter counts comfortably below DuckDB and driver limits. The
	// event IDs are already deduplicated, so summing chunk counts is exact.
	const chunkSize = 500
	for start := 0; start < len(unique); start += chunkSize {
		end := min(start+chunkSize, len(unique))
		chunk := unique[start:end]
		args := make([]any, 0, len(chunk)+2)
		args = append(args, hostname, scanID)
		placeholders := make([]string, 0, len(chunk))
		for _, eventID := range chunk {
			args = append(args, eventID)
			placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)))
		}
		query := `SELECT COUNT(*) FROM events WHERE ` + scope + ` AND event_id IN (` + strings.Join(placeholders, ",") + `)`
		var count int64
		if err := e.db.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
			return ScanEventReferenceStats{}, err
		}
		result.ReferencedEventIDs += count
	}
	return result, nil
}
