package status

import (
	"database/sql"
	"fmt"
)

// TraceRetention bounds the stored investigation trace of one run. Once a
// run has more than MaxEntries entries, the store removes the oldest
// retrieval steps (phase "querying": searches and context expansion, whose
// results the analyses and decisions that follow them describe), then the
// oldest entries of any kind. It never removes the KeepFirst oldest entries,
// which hold the run's plan and first decisions, the entries among the
// KeepLast highest sequences, nor a marker of entries lost while the run was
// active. Each run counts the entries retention removed.
type TraceRetention struct {
	// MaxEntries is the most entries a run keeps; 0 keeps every entry.
	MaxEntries int
	// KeepFirst is how many of the oldest entries retention never removes.
	KeepFirst int
	// KeepLast is how many of the highest sequences retention never
	// removes. It covers the engine's in-memory window (1,000 entries),
	// which the worker writes again when the run ends, so that an entry
	// retention removed is never stored a second time.
	KeepLast int
}

// DefaultTraceRetention keeps 20,000 entries a run. The largest run of the
// Windows service case stored 6,246 entries (about 1.2 MB) in 1,080 LLM
// calls, close to six entries a call; at that rate the highest built-in
// limit, 2,700 calls, writes about 15,700 entries, which stay whole.
var DefaultTraceRetention = TraceRetention{MaxEntries: 20_000, KeepFirst: 100, KeepLast: 1_000}

// trimInvestigationTrace removes what the retention bound does not keep of
// the run's stored trace and adds the number removed to the run.
func trimInvestigationTrace(tx *sql.Tx, runID string, retention TraceRetention) error {
	if retention.MaxEntries <= 0 {
		return nil
	}
	var count int
	var lastSequence int64
	if err := tx.QueryRow(
		"SELECT COUNT(*), COALESCE(MAX(sequence), 0) FROM agent_investigation_trace WHERE run_id = ?", runID,
	).Scan(&count, &lastSequence); err != nil {
		return fmt.Errorf("count investigation trace: %w", err)
	}
	excess := count - retention.MaxEntries
	if excess <= 0 {
		return nil
	}
	// The sequences retention may remove: after the first KeepFirst entries
	// and outside the newest KeepLast sequences.
	var afterHead int64
	if retention.KeepFirst > 0 {
		err := tx.QueryRow(
			"SELECT sequence FROM agent_investigation_trace WHERE run_id = ? ORDER BY sequence LIMIT 1 OFFSET ?",
			runID, retention.KeepFirst-1,
		).Scan(&afterHead)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return fmt.Errorf("find the head of the investigation trace: %w", err)
		}
	}
	beforeTail := lastSequence - int64(retention.KeepLast)

	var trimmed int64
	for _, tier := range []string{"phase = 'querying'", "1 = 1"} {
		result, err := tx.Exec(`
			DELETE FROM agent_investigation_trace WHERE id IN (
				SELECT id FROM agent_investigation_trace
				WHERE run_id = ? AND sequence > ? AND sequence <= ?
				  AND kind <> 'trace_entries_dropped' AND `+tier+`
				ORDER BY sequence
				LIMIT ?
			)`, runID, afterHead, beforeTail, excess)
		if err != nil {
			return fmt.Errorf("trim investigation trace: %w", err)
		}
		removed, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("trim investigation trace: %w", err)
		}
		trimmed += removed
		excess -= int(removed)
		if excess <= 0 {
			break
		}
	}
	if trimmed == 0 {
		return nil
	}
	if _, err := tx.Exec(
		"UPDATE agent_runs SET trace_entries_trimmed = trace_entries_trimmed + ? WHERE run_id = ?", trimmed, runID,
	); err != nil {
		return fmt.Errorf("count trimmed investigation trace entries: %w", err)
	}
	return nil
}
