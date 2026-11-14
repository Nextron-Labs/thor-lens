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
	// ExclusionFiltersRemoved counts the exclusion filters the run saved,
	// which the revert withdrew.
	ExclusionFiltersRemoved int `json:"exclusion_filters_removed"`
}

// RevertAgentAnnotations removes the current case annotations attributable to
// one run and marks that run's assessments reverted while retaining audit
// history. Tags shared with another active run remain visible, and bookmarks
// fall back to the latest non-reverted agent value. Removing an agent tag or
// bookmark directly ends every run's claim on it, so no revert restores it.
// A tag or bookmark whose records cannot tell whether a run created it is
// counted as skipped and left as it is, together with the run's claim on it.
// The revert is all or nothing: on error nothing changed and the result is
// zero.
func (s *AnnotationsStore) RevertAgentAnnotations(runID string) (AgentAnnotationRevertResult, error) {
	return s.revertAgentAnnotations(runID, true)
}

// PreviewAgentAnnotationRevert returns what RevertAgentAnnotations would do
// now and changes nothing: it runs the same steps in a transaction that it
// rolls back.
func (s *AnnotationsStore) PreviewAgentAnnotationRevert(runID string) (AgentAnnotationRevertResult, error) {
	return s.revertAgentAnnotations(runID, false)
}

func (s *AnnotationsStore) revertAgentAnnotations(runID string, commit bool) (AgentAnnotationRevertResult, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return AgentAnnotationRevertResult{}, fmt.Errorf("run_id is required")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return AgentAnnotationRevertResult{}, err
	}
	defer tx.Rollback()

	// Every step decides from the provenance as the run left it: the records a
	// step dealt with end only after the last step.
	result := AgentAnnotationRevertResult{RunID: runID}
	revertedAt := time.Now().UTC().Format(time.RFC3339)
	var handled []int64
	for _, step := range []agentRevertStep{
		revertRunTags, revertRunComments, revertRunBookmarks, revertRunAssessments, revertRunExclusionFilters,
	} {
		ids, err := step(tx, runID, revertedAt, &result)
		if err != nil {
			return AgentAnnotationRevertResult{}, err
		}
		handled = append(handled, ids...)
	}
	if !commit {
		return result, nil
	}
	if _, err := execForProvenanceRecords(tx, `
		UPDATE annotation_provenance SET reverted_at = ?
		WHERE reverted_at IS NULL AND id IN (SELECT value FROM json_each(?))`,
		handled, revertedAt,
	); err != nil {
		return AgentAnnotationRevertResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return AgentAnnotationRevertResult{}, err
	}
	return result, nil
}

// agentRevertStep undoes one kind of change of the run, adds what it did to
// result and returns the IDs of the run's open provenance records it dealt
// with. RevertAgentAnnotations ends those records; a record a step leaves out
// keeps the run's claim on its annotation.
type agentRevertStep func(tx *sql.Tx, runID, revertedAt string, result *AgentAnnotationRevertResult) ([]int64, error)

// revertRunExclusionFilters withdraws the exclusion filters the run saved. A
// filter names its run itself and has no provenance records, so it returns
// none.
func revertRunExclusionFilters(tx *sql.Tx, runID, _ string, result *AgentAnnotationRevertResult) ([]int64, error) {
	deleted, err := tx.Exec("DELETE FROM exclusion_filters WHERE origin = ? AND run_id = ?", ExclusionOriginAgent, runID)
	if err != nil {
		return nil, fmt.Errorf("withdraw the run's exclusion filters: %w", err)
	}
	removed, err := deleted.RowsAffected()
	if err != nil {
		return nil, err
	}
	result.ExclusionFiltersRemoved = int(removed)
	return nil, nil
}

// execForProvenanceRecords runs statement with args followed by the IDs of
// the given provenance records as one JSON array, for json_each, so that one
// statement covers any number of records. It returns the number of rows the
// statement changed.
func execForProvenanceRecords(tx *sql.Tx, statement string, ids []int64, args ...any) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return 0, err
	}
	execResult, err := tx.Exec(statement, append(args, string(encoded))...)
	if err != nil {
		return 0, err
	}
	changed, err := execResult.RowsAffected()
	return int(changed), err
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

// runTagRecord is an open tag record of the run with the facts about its tag.
type runTagRecord struct {
	id    int64
	key   tagKey
	facts tagRevertFacts
}

// runTagRecordsTx lists the run's open tag records in the order they were
// written, each with what the provenance says about its tag.
func runTagRecordsTx(tx *sql.Tx, runID string) ([]runTagRecord, error) {
	rows, err := tx.Query(`
		SELECT p.id, p.event_id, p.value, p.category,
		       EXISTS (
				SELECT 1 FROM annotation_provenance o
				WHERE o.annotation_type = 'tag' AND o.event_id = p.event_id AND o.value = p.value
				  AND o.category = p.category AND o.run_id <> p.run_id AND o.reverted_at IS NULL
		       ),
		       EXISTS (
				SELECT 1 FROM annotation_provenance o
				WHERE o.annotation_type = 'tag' AND o.event_id = p.event_id AND o.value = p.value
				  AND o.category = p.category AND o.mutation_recorded = 1 AND o.mutation_created = 1
		       ),
		       EXISTS (
				SELECT 1 FROM annotation_provenance o
				WHERE o.annotation_type = 'tag' AND o.event_id = p.event_id AND o.value = p.value
				  AND o.category = p.category AND o.mutation_recorded = 1
		       )
		FROM annotation_provenance p
		WHERE p.run_id = ? AND p.annotation_type = 'tag' AND p.reverted_at IS NULL
		ORDER BY p.id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := make([]runTagRecord, 0)
	for rows.Next() {
		var record runTagRecord
		if err := rows.Scan(
			&record.id, &record.key.eventID, &record.key.value, &record.key.category,
			&record.facts.otherRunClaims, &record.facts.created, &record.facts.recorded,
		); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

// revertRunTags removes the agent tags the run claims unless another run
// claims them too or no run created them. A human tag with the same text is a
// different row and never changes.
func revertRunTags(tx *sql.Tx, runID, _ string, result *AgentAnnotationRevertResult) ([]int64, error) {
	records, err := runTagRecordsTx(tx, runID)
	if err != nil {
		return nil, err
	}
	handled := make([]int64, 0, len(records))
	// One record of each tag to remove names its row.
	remove := make([]int64, 0)
	decided := make(map[tagKey]tagRevertAction)
	for _, record := range records {
		action, seen := decided[record.key]
		if !seen {
			action = decideTagRevert(record.facts)
			decided[record.key] = action
			switch action {
			case tagSkip:
				result.TagsPreserved++
				result.Skipped++
			case tagPreserve:
				result.TagsPreserved++
			case tagRemove:
				remove = append(remove, record.id)
			}
		}
		if action != tagSkip {
			handled = append(handled, record.id)
		}
	}
	removed, err := execForProvenanceRecords(tx, `
		DELETE FROM tags WHERE (event_id, tag, category) IN (
			SELECT event_id, value, category FROM annotation_provenance
			WHERE id IN (SELECT value FROM json_each(?))
		)`, remove)
	if err != nil {
		return nil, err
	}
	result.TagsRemoved += removed
	return handled, nil
}

// revertRunComments removes the agent comments the run wrote. Each comment
// belongs to exactly one record, so no other run can claim it.
func revertRunComments(tx *sql.Tx, runID, _ string, result *AgentAnnotationRevertResult) ([]int64, error) {
	rows, err := tx.Query(`
		SELECT id FROM annotation_provenance
		WHERE run_id = ? AND annotation_type = 'comment' AND reverted_at IS NULL
		ORDER BY id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	handled := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		handled = append(handled, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	removed, err := execForProvenanceRecords(tx, `
		DELETE FROM comments WHERE category = ? AND id IN (
			SELECT annotation_row_id FROM annotation_provenance
			WHERE id IN (SELECT value FROM json_each(?))
		)`, handled, AnnotationCategoryAgent)
	if err != nil {
		return nil, err
	}
	result.CommentsRemoved += removed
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

// runBookmarkRecord is an open bookmark record of the run with the facts about
// its bookmark.
type runBookmarkRecord struct {
	id    int64
	key   bookmarkKey
	facts bookmarkRevertFacts
}

// runBookmarkRecordsTx lists the run's open bookmark records in the order
// they were written, each with the state of its bookmark and what the
// provenance says about it.
func runBookmarkRecordsTx(tx *sql.Tx, runID string) ([]runBookmarkRecord, error) {
	rows, err := tx.Query(`
		SELECT p.id, p.event_id, p.category,
		       b.event_id IS NOT NULL, COALESCE(b.label, ''),
		       COALESCE(latest.run_id, ''), COALESCE(latest.value, ''),
		       other.value,
		       baseline.id IS NOT NULL, COALESCE(baseline.previous_exists, 0), baseline.previous_value
		FROM annotation_provenance p
		LEFT JOIN bookmarks b ON b.event_id = p.event_id AND b.category = p.category
		LEFT JOIN annotation_provenance latest ON latest.id = (
			SELECT MAX(l.id) FROM annotation_provenance l
			WHERE l.annotation_type = 'bookmark' AND l.event_id = p.event_id AND l.category = p.category
			  AND l.reverted_at IS NULL
		)
		LEFT JOIN annotation_provenance other ON other.id = (
			SELECT MAX(o.id) FROM annotation_provenance o
			WHERE o.annotation_type = 'bookmark' AND o.event_id = p.event_id AND o.category = p.category
			  AND o.run_id <> p.run_id AND o.reverted_at IS NULL
		)
		LEFT JOIN annotation_provenance baseline ON baseline.id = (
			SELECT MIN(f.id) FROM annotation_provenance f
			WHERE f.annotation_type = 'bookmark' AND f.event_id = p.event_id AND f.category = p.category
			  AND f.mutation_recorded = 1
			  AND f.id >= COALESCE((
				SELECT MAX(c.id) FROM annotation_provenance c
				WHERE c.annotation_type = 'bookmark' AND c.event_id = p.event_id AND c.category = p.category
				  AND c.mutation_recorded = 1 AND c.mutation_created = 1
			  ), 0)
		)
		WHERE p.run_id = ? AND p.annotation_type = 'bookmark' AND p.reverted_at IS NULL
		ORDER BY p.id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := make([]runBookmarkRecord, 0)
	for rows.Next() {
		var record runBookmarkRecord
		var otherRunLabel, previousValue sql.NullString
		var hasBaseline bool
		var baseline bookmarkBaseline
		if err := rows.Scan(
			&record.id, &record.key.eventID, &record.key.category,
			&record.facts.exists, &record.facts.label,
			&record.facts.latestRunID, &record.facts.latestValue,
			&otherRunLabel,
			&hasBaseline, &baseline.exists, &previousValue,
		); err != nil {
			return nil, err
		}
		if otherRunLabel.Valid {
			record.facts.otherRunLabel = &otherRunLabel.String
		}
		if hasBaseline {
			baseline.label = previousValue.String
			record.facts.baseline = &baseline
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

// revertRunBookmarks returns the agent bookmarks the run set to the label of
// the newest other run that still claims them, else to the label from before
// the run's changes, or removes them when there was none.
func revertRunBookmarks(tx *sql.Tx, runID, _ string, result *AgentAnnotationRevertResult) ([]int64, error) {
	records, err := runBookmarkRecordsTx(tx, runID)
	if err != nil {
		return nil, err
	}
	handled := make([]int64, 0, len(records))
	// One record of each bookmark to remove names its row.
	remove := make([]int64, 0)
	decided := make(map[bookmarkKey]bookmarkRevertAction)
	for _, record := range records {
		action, seen := decided[record.key]
		if !seen {
			decision := decideBookmarkRevert(runID, record.facts)
			action = decision.action
			decided[record.key] = action
			switch action {
			case bookmarkPassOver:
			case bookmarkPreserve:
				result.BookmarksPreserved++
			case bookmarkSkip:
				result.BookmarksPreserved++
				result.Skipped++
			case bookmarkRestore:
				if _, err := tx.Exec(
					"UPDATE bookmarks SET label = ? WHERE event_id = ? AND category = ?",
					decision.label, record.key.eventID, record.key.category,
				); err != nil {
					return nil, err
				}
				result.BookmarksRestored++
			case bookmarkRemove:
				remove = append(remove, record.id)
			}
		}
		if action != bookmarkSkip {
			handled = append(handled, record.id)
		}
	}
	removed, err := execForProvenanceRecords(tx, `
		DELETE FROM bookmarks WHERE (event_id, category) IN (
			SELECT event_id, category FROM annotation_provenance
			WHERE id IN (SELECT value FROM json_each(?))
		)`, remove)
	if err != nil {
		return nil, err
	}
	result.BookmarksRemoved += removed
	return handled, nil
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
