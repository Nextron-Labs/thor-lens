package storage

import (
	"database/sql"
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

	type annotationKey struct {
		eventID  string
		value    string
		category string
	}

	tagRows, err := tx.Query(`
		SELECT DISTINCT event_id, value, category
		FROM annotation_provenance
		WHERE run_id = ? AND annotation_type = 'tag' AND reverted_at IS NULL`, runID)
	if err != nil {
		return result, err
	}
	tagKeys := make([]annotationKey, 0)
	for tagRows.Next() {
		var key annotationKey
		if err := tagRows.Scan(&key.eventID, &key.value, &key.category); err != nil {
			tagRows.Close()
			return result, err
		}
		tagKeys = append(tagKeys, key)
	}
	if err := tagRows.Err(); err != nil {
		tagRows.Close()
		return result, err
	}
	if err := tagRows.Close(); err != nil {
		return result, err
	}

	skippedTagKeys := make([]annotationKey, 0)
	for _, key := range tagKeys {
		var otherActive bool
		if err := tx.QueryRow(`
			SELECT EXISTS(
				SELECT 1 FROM annotation_provenance
				WHERE annotation_type = 'tag' AND event_id = ? AND value = ? AND category = ?
				  AND run_id <> ? AND reverted_at IS NULL
			)`, key.eventID, key.value, key.category, runID).Scan(&otherActive); err != nil {
			return result, err
		}
		if otherActive {
			result.TagsPreserved++
			continue
		}

		var mutationRecorded, provenanceCreated bool
		if err := tx.QueryRow(`
			SELECT COALESCE(MAX(mutation_recorded), 0),
			       COALESCE(MAX(CASE WHEN mutation_recorded = 1 AND mutation_created = 1 THEN 1 ELSE 0 END), 0)
			FROM annotation_provenance
			WHERE annotation_type = 'tag' AND event_id = ? AND value = ? AND category = ?`,
			key.eventID, key.value, key.category,
		).Scan(&mutationRecorded, &provenanceCreated); err != nil {
			return result, err
		}
		if !provenanceCreated {
			result.TagsPreserved++
			if !mutationRecorded {
				result.Skipped++
				skippedTagKeys = append(skippedTagKeys, key)
			}
			continue
		}
		deleteResult, err := tx.Exec(
			"DELETE FROM tags WHERE event_id = ? AND tag = ? AND category = ?",
			key.eventID, key.value, key.category,
		)
		if err != nil {
			return result, err
		}
		removed, err := deleteResult.RowsAffected()
		if err != nil {
			return result, err
		}
		result.TagsRemoved += int(removed)
	}

	commentRows, err := tx.Query(`
		SELECT DISTINCT annotation_row_id
		FROM annotation_provenance
		WHERE run_id = ? AND annotation_type = 'comment'
		  AND annotation_row_id IS NOT NULL AND reverted_at IS NULL`, runID)
	if err != nil {
		return result, err
	}
	commentIDs := make([]int64, 0)
	for commentRows.Next() {
		var commentID int64
		if err := commentRows.Scan(&commentID); err != nil {
			commentRows.Close()
			return result, err
		}
		commentIDs = append(commentIDs, commentID)
	}
	if err := commentRows.Err(); err != nil {
		commentRows.Close()
		return result, err
	}
	if err := commentRows.Close(); err != nil {
		return result, err
	}
	for _, commentID := range commentIDs {
		deleteResult, err := tx.Exec(
			"DELETE FROM comments WHERE id = ? AND category = ?",
			commentID, AnnotationCategoryAgent,
		)
		if err != nil {
			return result, err
		}
		removed, err := deleteResult.RowsAffected()
		if err != nil {
			return result, err
		}
		result.CommentsRemoved += int(removed)
	}

	bookmarkRows, err := tx.Query(`
		SELECT DISTINCT event_id, category
		FROM annotation_provenance
		WHERE run_id = ? AND annotation_type = 'bookmark' AND reverted_at IS NULL`, runID)
	if err != nil {
		return result, err
	}
	bookmarkKeys := make([]annotationKey, 0)
	skippedBookmarkKeys := make([]annotationKey, 0)
	for bookmarkRows.Next() {
		var key annotationKey
		if err := bookmarkRows.Scan(&key.eventID, &key.category); err != nil {
			bookmarkRows.Close()
			return result, err
		}
		bookmarkKeys = append(bookmarkKeys, key)
	}
	if err := bookmarkRows.Err(); err != nil {
		bookmarkRows.Close()
		return result, err
	}
	if err := bookmarkRows.Close(); err != nil {
		return result, err
	}

	for _, key := range bookmarkKeys {
		var currentValue string
		if err := tx.QueryRow(
			"SELECT COALESCE(label, '') FROM bookmarks WHERE event_id = ? AND category = ?",
			key.eventID, key.category,
		).Scan(&currentValue); err != nil {
			if err == sql.ErrNoRows {
				continue
			}
			return result, err
		}

		var latestRunID, latestValue string
		if err := tx.QueryRow(`
			SELECT run_id, value FROM annotation_provenance
			WHERE annotation_type = 'bookmark' AND event_id = ? AND category = ?
			  AND reverted_at IS NULL
			ORDER BY id DESC LIMIT 1`, key.eventID, key.category,
		).Scan(&latestRunID, &latestValue); err != nil {
			if err == sql.ErrNoRows {
				result.BookmarksPreserved++
				continue
			}
			return result, err
		}
		if latestRunID != runID || currentValue != latestValue {
			result.BookmarksPreserved++
			continue
		}

		var fallbackValue string
		fallbackErr := tx.QueryRow(`
			SELECT value FROM annotation_provenance
			WHERE annotation_type = 'bookmark' AND event_id = ? AND category = ?
			  AND run_id <> ? AND reverted_at IS NULL
			ORDER BY id DESC LIMIT 1`, key.eventID, key.category, runID,
		).Scan(&fallbackValue)
		if fallbackErr == nil {
			if _, err := tx.Exec(
				"UPDATE bookmarks SET label = ? WHERE event_id = ? AND category = ?",
				fallbackValue, key.eventID, key.category,
			); err != nil {
				return result, err
			}
			result.BookmarksRestored++
			continue
		}
		if fallbackErr != sql.ErrNoRows {
			return result, fallbackErr
		}

		// The baseline is the state before the first recorded change since a
		// record last created the bookmark. Older records describe a bookmark
		// that was removed before it was created again.
		var previousExists bool
		var previousValue sql.NullString
		baselineErr := tx.QueryRow(`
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
		).Scan(&previousExists, &previousValue)
		if baselineErr == sql.ErrNoRows {
			result.BookmarksPreserved++
			result.Skipped++
			skippedBookmarkKeys = append(skippedBookmarkKeys, key)
			continue
		}
		if baselineErr != nil {
			return result, baselineErr
		}
		if previousExists {
			if _, err := tx.Exec(
				"UPDATE bookmarks SET label = ? WHERE event_id = ? AND category = ?",
				previousValue.String, key.eventID, key.category,
			); err != nil {
				return result, err
			}
			result.BookmarksRestored++
		} else {
			deleteResult, err := tx.Exec(
				"DELETE FROM bookmarks WHERE event_id = ? AND category = ?",
				key.eventID, key.category,
			)
			if err != nil {
				return result, err
			}
			removed, err := deleteResult.RowsAffected()
			if err != nil {
				return result, err
			}
			result.BookmarksRemoved += int(removed)
		}
	}

	revertedAt := time.Now().UTC().Format(time.RFC3339)
	assessmentResult, err := tx.Exec(
		"UPDATE ai_assessments SET reverted_at = ? WHERE run_id = ? AND reverted_at IS NULL",
		revertedAt, runID,
	)
	if err != nil {
		return result, err
	}
	assessmentsReverted, err := assessmentResult.RowsAffected()
	if err != nil {
		return result, err
	}
	result.AssessmentsReverted = int(assessmentsReverted)

	if _, err := tx.Exec(
		"UPDATE annotation_provenance SET reverted_at = ? WHERE run_id = ? AND reverted_at IS NULL",
		revertedAt, runID,
	); err != nil {
		return result, err
	}
	// A skipped tag or bookmark is left as it is, including the run's claim.
	for _, key := range skippedTagKeys {
		if _, err := tx.Exec(`
			UPDATE annotation_provenance SET reverted_at = NULL
			WHERE run_id = ? AND annotation_type = 'tag' AND event_id = ? AND value = ? AND category = ?`,
			runID, key.eventID, key.value, key.category,
		); err != nil {
			return result, err
		}
	}
	for _, key := range skippedBookmarkKeys {
		if _, err := tx.Exec(`
			UPDATE annotation_provenance SET reverted_at = NULL
			WHERE run_id = ? AND annotation_type = 'bookmark' AND event_id = ? AND category = ?`,
			runID, key.eventID, key.category,
		); err != nil {
			return result, err
		}
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	return result, nil
}
