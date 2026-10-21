package storage

import (
	"database/sql"
	"sort"
)

// ReferencedEventIDs returns the distinct evidence IDs retained by mutable
// analyst state. It includes current annotations, saved selections,
// dispositions, AI assessment evidence, and the direct, seed, parent, and
// evidence references in agent provenance so a caller can prevent evidence
// removal from leaving dangling analyst conclusions.
func (s *AnnotationsStore) ReferencedEventIDs() ([]string, error) {
	// The parent and evidence IDs are stored in the provenance metadata JSON.
	// json_valid keeps rows with absent or malformed metadata from failing the
	// whole query; the loop below skips the NULL and blank values the JSON
	// functions can produce.
	rows, err := s.db.Query(`
		SELECT event_id FROM tags
		UNION SELECT event_id FROM comments
		UNION SELECT event_id FROM bookmarks
		UNION SELECT event_id FROM selection_events
		UNION SELECT event_id FROM case_dispositions
		UNION SELECT event_id FROM annotation_provenance
		UNION SELECT seed_event_id FROM annotation_provenance
			WHERE seed_event_id IS NOT NULL AND TRIM(seed_event_id) <> ''
		UNION SELECT json_extract(metadata_json, '$.` + provenanceMetadataParentEventID + `')
			FROM annotation_provenance WHERE json_valid(metadata_json)
		UNION SELECT evidence.value
			FROM annotation_provenance p,
			     json_each(p.metadata_json, '$.` + provenanceMetadataEvidenceEventIDs + `') evidence
			WHERE json_valid(p.metadata_json)
		UNION SELECT event_id FROM ai_assessments
		UNION SELECT event_id FROM ai_assessment_evidence
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make([]string, 0)
	for rows.Next() {
		var eventID sql.NullString
		if err := rows.Scan(&eventID); err != nil {
			return nil, err
		}
		if eventID.Valid && eventID.String != "" {
			result = append(result, eventID.String)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(result)
	return result, nil
}
