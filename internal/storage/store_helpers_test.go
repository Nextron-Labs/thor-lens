package storage

import "fmt"

// Test-only readers and shorthands for AnnotationsStore. Production code uses
// UpsertAIAssessmentWithOutcome and GetEventAnnotations and never reads the
// case disposition audit log.

// UpsertAIAssessment persists one structured conclusion and drops the write
// outcome that most tests do not need.
func (s *AnnotationsStore) UpsertAIAssessment(assessment AIAssessment) (*AIAssessment, error) {
	stored, _, err := s.UpsertAIAssessmentWithOutcome(assessment)
	return stored, err
}

// GetBookmarks returns the bookmarks of an event as GetEventAnnotations does.
func (s *AnnotationsStore) GetBookmarks(eventID string) ([]Bookmark, error) {
	annotations, err := s.GetEventAnnotations(eventID)
	if err != nil {
		return nil, err
	}
	return annotations.Bookmarks, nil
}

// GetCaseDispositionHistory returns the immutable decision log for an event.
func (s *AnnotationsStore) GetCaseDispositionHistory(eventID string) ([]CaseDispositionHistory, error) {
	rows, err := s.db.Query(`
		SELECT id, event_id, status, reason, note, category, created_at
		FROM case_disposition_history WHERE event_id = ? ORDER BY id`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var history []CaseDispositionHistory
	for rows.Next() {
		var entry CaseDispositionHistory
		var createdAt string
		if err := rows.Scan(
			&entry.ID, &entry.EventID, &entry.Status, &entry.Reason,
			&entry.Note, &entry.Category, &createdAt,
		); err != nil {
			return nil, err
		}
		entry.CreatedAt, err = parseSQLiteTimestamp(createdAt)
		if err != nil {
			return nil, fmt.Errorf("parse case disposition history timestamp: %w", err)
		}
		history = append(history, entry)
	}
	return history, rows.Err()
}
