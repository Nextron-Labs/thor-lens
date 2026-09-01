package storage

import "sort"

// ReferencedEventIDs returns the distinct evidence IDs retained by mutable
// analyst state. It includes current annotations, saved selections,
// dispositions, AI assessment evidence, and direct/seed references in agent
// provenance so a caller can prevent evidence removal from leaving dangling
// analyst conclusions.
func (s *AnnotationsStore) ReferencedEventIDs() ([]string, error) {
	rows, err := s.db.Query(`
		SELECT event_id FROM tags
		UNION SELECT event_id FROM comments
		UNION SELECT event_id FROM bookmarks
		UNION SELECT event_id FROM selection_events
		UNION SELECT event_id FROM case_dispositions
		UNION SELECT event_id FROM annotation_provenance
		UNION SELECT seed_event_id FROM annotation_provenance
			WHERE seed_event_id IS NOT NULL AND TRIM(seed_event_id) <> ''
		UNION SELECT event_id FROM ai_assessments
		UNION SELECT event_id FROM ai_assessment_evidence
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make([]string, 0)
	for rows.Next() {
		var eventID string
		if err := rows.Scan(&eventID); err != nil {
			return nil, err
		}
		if eventID != "" {
			result = append(result, eventID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(result)
	return result, nil
}
