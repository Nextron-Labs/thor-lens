package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// TagMerge is what MergeTags did: the merge that UndoTagMerge reverts, and
// the tags it rewrote by origin. Collapsed counts those of them that it
// dropped because their event already carried the target in that origin.
type TagMerge struct {
	ID        int64    `json:"merge_id"`
	Target    string   `json:"target"`
	Sources   []string `json:"sources"`
	Human     int      `json:"human"`
	Agent     int      `json:"agent"`
	Collapsed int      `json:"collapsed"`
}

// ErrNoTagsToMerge refuses a merge without a tag other than its target.
var ErrNoTagsToMerge = errors.New("choose at least one tag other than the target")

// ErrTagMergeNotFound is the Undo of a merge that does not exist or was
// already undone.
var ErrTagMergeNotFound = errors.New("tag merge not found or already undone")

// ErrTagMergeChanged refuses the Undo of a merge whose tags changed since:
// a tag it wrote was removed, or a run whose tag it moved was undone.
var ErrTagMergeChanged = errors.New("the merged tags changed after the merge, so it can no longer be undone exactly")

// TagNotFoundError refuses a merge of a tag that no event carries.
type TagNotFoundError struct{ Tag string }

func (e *TagNotFoundError) Error() string { return "tag not found: " + e.Tag }

// tagMergeRow is one tag row as a merge found or wrote it.
type tagMergeRow struct {
	EventID   string  `json:"event_id"`
	Tag       string  `json:"tag"`
	Category  string  `json:"category"`
	CreatedAt *string `json:"created_at,omitempty"`
}

// tagMergeChanges is what a merge changed, stored with it so that its Undo
// reverts exactly that: the source rows as they were, the target rows it
// created, the provenance records of agent tags it closed, and the copies
// it wrote in their place.
type tagMergeChanges struct {
	Removed []tagMergeRow `json:"removed"`
	Added   []tagMergeRow `json:"added"`
	Closed  []int64       `json:"closed"`
	Opened  []int64       `json:"opened"`
}

// MergeTags gives every tag named in sources, compared as TrimTag leaves
// them, the name target instead, in one transaction, and records the merge
// for UndoTagMerge. An analyst's tag stays the analyst's and an agent's the
// agent's; a tag whose event already carries the target in its origin is
// dropped. Renaming a tag is a merge of one source into a new name.
//
// An agent tag stays with the runs that claim it: each open provenance
// record of the source moves to a copy for the target, written after every
// earlier record so that closeStaleAgentProvenance keeps it. A renamed tag
// keeps whether a run created it; a dropped one gives its runs a claim on
// the target, which they did not create.
func (s *AnnotationsStore) MergeTags(sources []string, target string) (TagMerge, error) {
	target, err := NormalizeTag(target)
	if err != nil {
		return TagMerge{}, err
	}
	names := slices.DeleteFunc(distinctNonBlankTags(sources), func(name string) bool { return name == target })
	if len(names) == 0 {
		return TagMerge{}, ErrNoTagsToMerge
	}
	if isReservedCaseDispositionTag(target) || slices.ContainsFunc(names, isReservedCaseDispositionTag) {
		return TagMerge{}, ErrReservedCaseDispositionTag
	}
	merge := TagMerge{Target: target, Sources: names}
	err = s.withWrite(func(tx *sql.Tx) error {
		var changes tagMergeChanges
		closedAt := time.Now().UTC().Format(time.RFC3339)
		for _, name := range names {
			rows, err := tagRowsNamedTx(tx, name)
			if err != nil {
				return err
			}
			if len(rows) == 0 {
				return &TagNotFoundError{Tag: name}
			}
			for _, row := range rows {
				if err := mergeTagRowTx(tx, row, target, closedAt, &changes, &merge); err != nil {
					return err
				}
			}
		}
		sourcesJSON, err := json.Marshal(names)
		if err != nil {
			return err
		}
		changesJSON, err := json.Marshal(changes)
		if err != nil {
			return err
		}
		result, err := tx.Exec("INSERT INTO tag_merges (target, sources, changes) VALUES (?, ?, ?)", target, string(sourcesJSON), string(changesJSON))
		if err != nil {
			return fmt.Errorf("record the tag merge: %w", err)
		}
		merge.ID, err = result.LastInsertId()
		return err
	})
	if err != nil {
		return TagMerge{}, err
	}
	return merge, nil
}

// tagRowsNamedTx returns the tag rows whose trimmed name is name.
func tagRowsNamedTx(tx *sql.Tx, name string) ([]tagMergeRow, error) {
	rows, err := tx.Query(`
		SELECT event_id, tag, category, created_at FROM tags
		WHERE trim(tag, ?) = ? ORDER BY event_id, category, tag`, blanks, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found []tagMergeRow
	for rows.Next() {
		var row tagMergeRow
		if err := rows.Scan(&row.EventID, &row.Tag, &row.Category, &row.CreatedAt); err != nil {
			return nil, err
		}
		found = append(found, row)
	}
	return found, rows.Err()
}

// mergeTagRowTx gives one tag row the target name, or drops it when its event
// already carries the target in its category, and moves the claims of the
// runs on an agent tag to the target.
func mergeTagRowTx(tx *sql.Tx, row tagMergeRow, target, closedAt string, changes *tagMergeChanges, merge *TagMerge) error {
	var collapse bool
	if err := tx.QueryRow(
		"SELECT EXISTS(SELECT 1 FROM tags WHERE event_id = ? AND tag = ? AND category = ?)",
		row.EventID, target, row.Category,
	).Scan(&collapse); err != nil {
		return err
	}
	statement := "UPDATE tags SET tag = ? WHERE event_id = ? AND tag = ? AND category = ?"
	args := []any{target, row.EventID, row.Tag, row.Category}
	if collapse {
		statement, args = "DELETE FROM tags WHERE event_id = ? AND tag = ? AND category = ?", args[1:]
		merge.Collapsed++
	} else {
		changes.Added = append(changes.Added, tagMergeRow{EventID: row.EventID, Tag: target, Category: row.Category})
	}
	if _, err := tx.Exec(statement, args...); err != nil {
		return fmt.Errorf("merge tag %q of event %s: %w", row.Tag, row.EventID, err)
	}
	changes.Removed = append(changes.Removed, row)
	if row.Category != AnnotationCategoryAgent {
		merge.Human++
		return nil
	}
	merge.Agent++
	return moveTagProvenanceTx(tx, row, target, collapse, closedAt, changes)
}

// moveTagProvenanceTx closes the open provenance records of a merged agent
// tag and writes a copy of each for the target. Only the first copy of a
// renamed tag says that a run created it, when any record of the source
// said so, so that no copy looks like a claim on a tag removed since.
func moveTagProvenanceTx(tx *sql.Tx, row tagMergeRow, target string, collapse bool, closedAt string, changes *tagMergeChanges) error {
	match := []any{row.EventID, row.Tag, row.Category}
	ids, err := queryInt64s(tx, `
		SELECT id FROM annotation_provenance
		WHERE annotation_type = 'tag' AND event_id = ? AND value = ? AND category = ? AND reverted_at IS NULL
		ORDER BY id`, match...)
	if err != nil {
		return err
	}
	created := false
	if !collapse {
		if err := tx.QueryRow(`
			SELECT EXISTS(SELECT 1 FROM annotation_provenance
				WHERE annotation_type = 'tag' AND event_id = ? AND value = ? AND category = ?
				  AND mutation_recorded = 1 AND mutation_created = 1)`, match...,
		).Scan(&created); err != nil {
			return err
		}
	}
	for i, id := range ids {
		first := created && i == 0
		result, err := tx.Exec(`
			INSERT INTO annotation_provenance (
				annotation_type, annotation_row_id, event_id, value, category,
				run_id, scenario_id, seed_event_id, relationship, reason, metadata_json,
				mutation_recorded, mutation_created, previous_exists, previous_value,
				payload_digest, created_at
			)
			SELECT annotation_type, annotation_row_id, event_id, ?, category,
			       run_id, scenario_id, seed_event_id, relationship, reason, metadata_json,
			       CASE WHEN ? THEN 1 ELSE mutation_recorded END, ?, previous_exists, previous_value,
			       payload_digest, created_at
			FROM annotation_provenance WHERE id = ?`,
			target, first, first, id)
		if err != nil {
			return fmt.Errorf("move the provenance of tag %q of event %s: %w", row.Tag, row.EventID, err)
		}
		copied, err := result.LastInsertId()
		if err != nil {
			return err
		}
		changes.Opened = append(changes.Opened, copied)
	}
	if _, err := execForProvenanceRecords(tx, `
		UPDATE annotation_provenance SET reverted_at = ? WHERE id IN (SELECT value FROM json_each(?))`,
		ids, closedAt,
	); err != nil {
		return err
	}
	changes.Closed = append(changes.Closed, ids...)
	return nil
}

// UndoTagMerge reverts the merge id: it removes the target tags the merge
// created and the provenance copies it wrote, and restores the source tags
// and their runs' claims as they were. It refuses a merge whose tags changed
// since (ErrTagMergeChanged) and one that does not exist or was undone
// (ErrTagMergeNotFound).
func (s *AnnotationsStore) UndoTagMerge(id int64) error {
	return s.withWrite(func(tx *sql.Tx) error {
		var added, opened int64
		err := tx.QueryRow(`
			SELECT COALESCE(json_array_length(changes, '$.added'), 0), COALESCE(json_array_length(changes, '$.opened'), 0)
			FROM tag_merges WHERE id = ? AND undone_at IS NULL`, id,
		).Scan(&added, &opened)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrTagMergeNotFound
		}
		if err != nil {
			return err
		}
		// change runs statement, which reads the list of the merge's changes
		// as j, and returns the number of rows it changed.
		change := func(list, statement string) (int64, error) {
			result, err := tx.Exec(fmt.Sprintf(statement, "FROM tag_merges m, json_each(m.changes, '$."+list+"') j WHERE m.id = ?"), id)
			if err != nil {
				return 0, fmt.Errorf("undo tag merge %d: %w", id, err)
			}
			return result.RowsAffected()
		}
		const row = "json_extract(j.value, '$.event_id'), json_extract(j.value, '$.tag'), json_extract(j.value, '$.category')"
		removed, err := change("added", "DELETE FROM tags WHERE (event_id, tag, category) IN (SELECT "+row+" %s)")
		if err != nil {
			return err
		}
		if removed != added {
			return ErrTagMergeChanged
		}
		removed, err = change("opened", "DELETE FROM annotation_provenance WHERE reverted_at IS NULL AND id IN (SELECT j.value %s)")
		if err != nil {
			return err
		}
		if removed != opened {
			return ErrTagMergeChanged
		}
		// A run that claimed a removed target tag after the merge loses
		// that claim, as on any removal of the tag.
		if err := closeRemovedAnnotationProvenanceTx(tx, "tag", ""); err != nil {
			return err
		}
		if _, err := change("removed", "INSERT INTO tags (event_id, tag, category, created_at) SELECT "+row+", json_extract(j.value, '$.created_at') %s ON CONFLICT DO NOTHING"); err != nil {
			return err
		}
		if _, err := change("closed", "UPDATE annotation_provenance SET reverted_at = NULL WHERE id IN (SELECT j.value %s)"); err != nil {
			return err
		}
		_, err = tx.Exec("UPDATE tag_merges SET undone_at = ? WHERE id = ?", time.Now().UTC().Format(time.RFC3339), id)
		return err
	})
}

func queryInt64s(tx *sql.Tx, query string, args ...any) ([]int64, error) {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []int64
	for rows.Next() {
		var value int64
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}
