package storage

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// AgentAnnotationRevertResult summarizes the agent-authored state changes made
// while undoing one run. Shared annotations are retained until the last
// contributing run is reverted, while assessments retain their audit rows.
type AgentAnnotationRevertResult struct {
	RunID               string `json:"run_id"`
	AssessmentsReverted int    `json:"assessments_reverted"`
	TagsRemoved         int    `json:"tags_removed"`
	TagsPreserved       int    `json:"tags_preserved"`
	CommentsRemoved     int    `json:"comments_removed"`
	BookmarksRemoved    int    `json:"bookmarks_removed"`
	BookmarksRestored   int    `json:"bookmarks_restored"`
	BookmarksPreserved  int    `json:"bookmarks_preserved"`
	Skipped             int    `json:"skipped"`
}

// RevertAgentAnnotations removes the current case annotations attributable to
// one run and marks that run's assessments reverted while retaining audit
// history. Tags shared with another active run remain visible, and bookmarks
// fall back to the latest non-reverted agent value. Removing an agent tag or
// bookmark directly ends every run's claim on it, so no revert restores it.
// A tag or bookmark whose records cannot tell whether a run created it is
// counted as skipped and left as it is, together with the run's claim on it.
func (s *AnnotationsStore) RevertAgentAnnotations(runID string) (AgentAnnotationRevertResult, error) {
	runID = strings.TrimSpace(runID)
	result := AgentAnnotationRevertResult{RunID: runID}
	if runID == "" {
		return result, fmt.Errorf("run_id is required")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	// Every step decides from the provenance as the run left it: the records a
	// step dealt with end only after the last step.
	revertedAt := time.Now().UTC().Format(time.RFC3339)
	var handled []int64
	for _, step := range []agentRevertStep{revertRunTags, revertRunComments, revertRunBookmarks, revertRunAssessments} {
		ids, err := step(tx, runID, revertedAt, &result)
		if err != nil {
			return result, err
		}
		handled = append(handled, ids...)
	}
	if err := endProvenanceRecords(tx, revertedAt, handled); err != nil {
		return result, err
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	return result, nil
}

// agentRevertStep undoes one kind of change of the run, adds what it did to
// result and returns the IDs of the run's open provenance records it dealt
// with. RevertAgentAnnotations ends those records; a record a step leaves out
// keeps the run's claim on its annotation.
type agentRevertStep func(tx *sql.Tx, runID, revertedAt string, result *AgentAnnotationRevertResult) ([]int64, error)

// runProvenanceRecord is an open provenance record of the run being reverted.
type runProvenanceRecord struct {
	id       int64
	eventID  string
	value    string
	category string
	rowID    sql.NullInt64
}

// openRunProvenanceTx lists the run's open provenance records of one
// annotation type in the order they were written.
func openRunProvenanceTx(tx *sql.Tx, runID, annotationType string) ([]runProvenanceRecord, error) {
	rows, err := tx.Query(`
		SELECT id, event_id, value, category, annotation_row_id
		FROM annotation_provenance
		WHERE run_id = ? AND annotation_type = ? AND reverted_at IS NULL
		ORDER BY id`, runID, annotationType)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := make([]runProvenanceRecord, 0)
	for rows.Next() {
		var record runProvenanceRecord
		if err := rows.Scan(&record.id, &record.eventID, &record.value, &record.category, &record.rowID); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

// groupRunProvenance groups records by the annotation they name, in the order
// each annotation first appears.
func groupRunProvenance[K comparable](records []runProvenanceRecord, keyOf func(runProvenanceRecord) K) ([]K, map[K][]int64) {
	keys := make([]K, 0)
	ids := make(map[K][]int64)
	for _, record := range records {
		key := keyOf(record)
		if _, seen := ids[key]; !seen {
			keys = append(keys, key)
		}
		ids[key] = append(ids[key], record.id)
	}
	return keys, ids
}

// endProvenanceRecords marks the given provenance records reverted: their
// runs no longer claim the annotations they name.
func endProvenanceRecords(tx *sql.Tx, revertedAt string, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`
		UPDATE annotation_provenance SET reverted_at = ?
		WHERE reverted_at IS NULL AND id IN (SELECT value FROM json_each(?))`,
		revertedAt, string(encoded))
	return err
}

// tagKey names one tag row.
type tagKey struct {
	eventID  string
	value    string
	category string
}

// tagRevertFacts is what the provenance of a tag the run claims says.
type tagRevertFacts struct {
	// otherRunClaims: another run's record of the tag is open.
	otherRunClaims bool
	// created: a recorded change, of any run and reverted or not, created the
	// tag.
	created bool
	// recorded: some record of the tag says what its change did. Records
	// written before the store recorded that do not.
	recorded bool
}

type tagRevertAction int

const (
	// tagRemove deletes the tag: a run created it and no other run claims it.
	tagRemove tagRevertAction = iota
	// tagPreserve keeps the tag: another run claims it, or it existed before
	// any run claimed it.
	tagPreserve
	// tagSkip keeps the tag and the run's claim on it: no record says whether
	// a run created it.
	tagSkip
)

// decideTagRevert decides what undoing the run does to one tag it claims.
func decideTagRevert(facts tagRevertFacts) tagRevertAction {
	switch {
	case facts.otherRunClaims:
		return tagPreserve
	case facts.created:
		return tagRemove
	case facts.recorded:
		return tagPreserve
	default:
		return tagSkip
	}
}

// revertRunTags removes the agent tags the run claims unless another run
// claims them too or no run created them. A human tag with the same text is a
// different row and never changes.
func revertRunTags(tx *sql.Tx, runID, _ string, result *AgentAnnotationRevertResult) ([]int64, error) {
	records, err := openRunProvenanceTx(tx, runID, "tag")
	if err != nil {
		return nil, err
	}
	keys, recordIDs := groupRunProvenance(records, func(record runProvenanceRecord) tagKey {
		return tagKey{eventID: record.eventID, value: record.value, category: record.category}
	})
	handled := make([]int64, 0, len(records))
	for _, key := range keys {
		facts, err := tagRevertFactsTx(tx, runID, key)
		if err != nil {
			return nil, err
		}
		switch decideTagRevert(facts) {
		case tagSkip:
			result.TagsPreserved++
			result.Skipped++
			continue
		case tagPreserve:
			result.TagsPreserved++
		case tagRemove:
			deleteResult, err := tx.Exec(
				"DELETE FROM tags WHERE event_id = ? AND tag = ? AND category = ?",
				key.eventID, key.value, key.category,
			)
			if err != nil {
				return nil, err
			}
			removed, err := deleteResult.RowsAffected()
			if err != nil {
				return nil, err
			}
			result.TagsRemoved += int(removed)
		}
		handled = append(handled, recordIDs[key]...)
	}
	return handled, nil
}

func tagRevertFactsTx(tx *sql.Tx, runID string, key tagKey) (tagRevertFacts, error) {
	var facts tagRevertFacts
	if err := tx.QueryRow(`
		SELECT EXISTS(
			SELECT 1 FROM annotation_provenance
			WHERE annotation_type = 'tag' AND event_id = ? AND value = ? AND category = ?
			  AND run_id <> ? AND reverted_at IS NULL
		)`, key.eventID, key.value, key.category, runID).Scan(&facts.otherRunClaims); err != nil {
		return facts, err
	}
	if err := tx.QueryRow(`
		SELECT COALESCE(MAX(mutation_recorded), 0),
		       COALESCE(MAX(CASE WHEN mutation_recorded = 1 AND mutation_created = 1 THEN 1 ELSE 0 END), 0)
		FROM annotation_provenance
		WHERE annotation_type = 'tag' AND event_id = ? AND value = ? AND category = ?`,
		key.eventID, key.value, key.category,
	).Scan(&facts.recorded, &facts.created); err != nil {
		return facts, err
	}
	return facts, nil
}

// revertRunComments removes the agent comments the run wrote. Each comment
// belongs to exactly one record, so no other run can claim it.
func revertRunComments(tx *sql.Tx, runID, _ string, result *AgentAnnotationRevertResult) ([]int64, error) {
	records, err := openRunProvenanceTx(tx, runID, "comment")
	if err != nil {
		return nil, err
	}
	handled := make([]int64, 0, len(records))
	removedRows := make(map[int64]bool)
	for _, record := range records {
		handled = append(handled, record.id)
		if !record.rowID.Valid || removedRows[record.rowID.Int64] {
			continue
		}
		removedRows[record.rowID.Int64] = true
		deleteResult, err := tx.Exec(
			"DELETE FROM comments WHERE id = ? AND category = ?",
			record.rowID.Int64, AnnotationCategoryAgent,
		)
		if err != nil {
			return nil, err
		}
		removed, err := deleteResult.RowsAffected()
		if err != nil {
			return nil, err
		}
		result.CommentsRemoved += int(removed)
	}
	return handled, nil
}

// bookmarkKey names one bookmark row.
type bookmarkKey struct {
	eventID  string
	category string
}

// bookmarkRevertFacts is the state of a bookmark the run claims and what its
// provenance says.
type bookmarkRevertFacts struct {
	// exists and label describe the bookmark row.
	exists bool
	label  string
	// latestRunID and latestValue come from the newest open record of any
	// run; latestRunID is empty when no record is open.
	latestRunID string
	latestValue string
	// otherRunLabel is the value of the newest open record of another run.
	otherRunLabel *string
	// baseline is the state before the first recorded change since a record
	// last created the bookmark (older records describe a bookmark that was
	// removed before it was created again); nil when no change was recorded.
	baseline *bookmarkBaseline
}

type bookmarkBaseline struct {
	exists bool
	label  string
}

type bookmarkRevertAction int

const (
	// bookmarkPassOver leaves a bookmark that no longer exists alone.
	bookmarkPassOver bookmarkRevertAction = iota
	// bookmarkPreserve keeps the current label: it is not the run's, because
	// another run relabelled the bookmark later or it was relabelled without
	// attribution.
	bookmarkPreserve
	// bookmarkRestore puts back another run's label or the label from before
	// the run's changes.
	bookmarkRestore
	// bookmarkRemove deletes the bookmark: it did not exist before the changes.
	bookmarkRemove
	// bookmarkSkip keeps the bookmark and the run's claim on it: no record
	// says what existed before.
	bookmarkSkip
)

type bookmarkRevert struct {
	action bookmarkRevertAction
	label  string // the label bookmarkRestore puts back
}

// decideBookmarkRevert decides what undoing the run does to one bookmark it
// claims.
func decideBookmarkRevert(runID string, facts bookmarkRevertFacts) bookmarkRevert {
	switch {
	case !facts.exists:
		return bookmarkRevert{action: bookmarkPassOver}
	case facts.latestRunID != runID || facts.label != facts.latestValue:
		return bookmarkRevert{action: bookmarkPreserve}
	case facts.otherRunLabel != nil:
		return bookmarkRevert{action: bookmarkRestore, label: *facts.otherRunLabel}
	case facts.baseline == nil:
		return bookmarkRevert{action: bookmarkSkip}
	case facts.baseline.exists:
		return bookmarkRevert{action: bookmarkRestore, label: facts.baseline.label}
	default:
		return bookmarkRevert{action: bookmarkRemove}
	}
}

// revertRunBookmarks returns the agent bookmarks the run set to the label of
// the newest other run that still claims them, else to the label from before
// the run's changes, or removes them when there was none.
func revertRunBookmarks(tx *sql.Tx, runID, _ string, result *AgentAnnotationRevertResult) ([]int64, error) {
	records, err := openRunProvenanceTx(tx, runID, "bookmark")
	if err != nil {
		return nil, err
	}
	keys, recordIDs := groupRunProvenance(records, func(record runProvenanceRecord) bookmarkKey {
		return bookmarkKey{eventID: record.eventID, category: record.category}
	})
	handled := make([]int64, 0, len(records))
	for _, key := range keys {
		facts, err := bookmarkRevertFactsTx(tx, runID, key)
		if err != nil {
			return nil, err
		}
		decision := decideBookmarkRevert(runID, facts)
		switch decision.action {
		case bookmarkPassOver:
		case bookmarkPreserve:
			result.BookmarksPreserved++
		case bookmarkSkip:
			result.BookmarksPreserved++
			result.Skipped++
			continue
		case bookmarkRestore:
			if _, err := tx.Exec(
				"UPDATE bookmarks SET label = ? WHERE event_id = ? AND category = ?",
				decision.label, key.eventID, key.category,
			); err != nil {
				return nil, err
			}
			result.BookmarksRestored++
		case bookmarkRemove:
			deleteResult, err := tx.Exec(
				"DELETE FROM bookmarks WHERE event_id = ? AND category = ?",
				key.eventID, key.category,
			)
			if err != nil {
				return nil, err
			}
			removed, err := deleteResult.RowsAffected()
			if err != nil {
				return nil, err
			}
			result.BookmarksRemoved += int(removed)
		}
		handled = append(handled, recordIDs[key]...)
	}
	return handled, nil
}

func bookmarkRevertFactsTx(tx *sql.Tx, runID string, key bookmarkKey) (bookmarkRevertFacts, error) {
	var facts bookmarkRevertFacts
	err := tx.QueryRow(
		"SELECT COALESCE(label, '') FROM bookmarks WHERE event_id = ? AND category = ?",
		key.eventID, key.category,
	).Scan(&facts.label)
	switch {
	case err == sql.ErrNoRows:
		return facts, nil
	case err != nil:
		return facts, err
	}
	facts.exists = true

	err = tx.QueryRow(`
		SELECT run_id, value FROM annotation_provenance
		WHERE annotation_type = 'bookmark' AND event_id = ? AND category = ?
		  AND reverted_at IS NULL
		ORDER BY id DESC LIMIT 1`, key.eventID, key.category,
	).Scan(&facts.latestRunID, &facts.latestValue)
	if err != nil && err != sql.ErrNoRows {
		return facts, err
	}

	var otherRunLabel string
	err = tx.QueryRow(`
		SELECT value FROM annotation_provenance
		WHERE annotation_type = 'bookmark' AND event_id = ? AND category = ?
		  AND run_id <> ? AND reverted_at IS NULL
		ORDER BY id DESC LIMIT 1`, key.eventID, key.category, runID,
	).Scan(&otherRunLabel)
	switch {
	case err == nil:
		facts.otherRunLabel = &otherRunLabel
	case err != sql.ErrNoRows:
		return facts, err
	}

	var baseline bookmarkBaseline
	var previousValue sql.NullString
	err = tx.QueryRow(`
		SELECT previous_exists, previous_value
		FROM annotation_provenance
		WHERE annotation_type = 'bookmark' AND event_id = ? AND category = ?
		  AND mutation_recorded = 1
		  AND id >= COALESCE((
			SELECT MAX(id) FROM annotation_provenance
			WHERE annotation_type = 'bookmark' AND event_id = ? AND category = ?
			  AND mutation_recorded = 1 AND mutation_created = 1
		  ), 0)
		ORDER BY id ASC LIMIT 1`, key.eventID, key.category, key.eventID, key.category,
	).Scan(&baseline.exists, &previousValue)
	switch {
	case err == nil:
		baseline.label = previousValue.String
		facts.baseline = &baseline
	case err != sql.ErrNoRows:
		return facts, err
	}
	return facts, nil
}

// revertRunAssessments marks the run's AI assessments reverted. They keep
// their rows for audit.
func revertRunAssessments(tx *sql.Tx, runID, revertedAt string, result *AgentAnnotationRevertResult) ([]int64, error) {
	updateResult, err := tx.Exec(
		"UPDATE ai_assessments SET reverted_at = ? WHERE run_id = ? AND reverted_at IS NULL",
		revertedAt, runID,
	)
	if err != nil {
		return nil, err
	}
	reverted, err := updateResult.RowsAffected()
	if err != nil {
		return nil, err
	}
	result.AssessmentsReverted = int(reverted)
	return nil, nil
}
