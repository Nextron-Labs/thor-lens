package storage

import (
	"database/sql"
	"slices"
	"sort"
)

// ReferenceKind names a kind of saved work that keeps the events it refers to
// in the case: a received scan that holds one of them is not removed. The
// analyst releases each kind in its own way, which the scan-removal guard
// names.
type ReferenceKind string

const (
	// ReferenceComments are the live comments the analyst can delete: the
	// analyst's own and the agent comments that no run claims. A comment that
	// records a case decision belongs to that decision.
	ReferenceComments ReferenceKind = "comments"
	// ReferenceAnalystMarks are the analyst's tags and bookmarks. The tag that
	// mirrors a dismissal belongs to the dismissal while it stands.
	ReferenceAnalystMarks ReferenceKind = "analyst_marks"
	// ReferenceSelections are the events in saved selections.
	ReferenceSelections ReferenceKind = "selections"
	// ReferenceVerdicts are the analyst's current dismissals and
	// confirmations.
	ReferenceVerdicts ReferenceKind = "verdicts"
	// ReferenceAgentResults are what undoing an agent run withdraws: agent
	// tags and bookmarks, the agent comments a run claims, the assessments
	// outside dry runs that were not reverted with their evidence, and the
	// annotated, seed, parent and evidence events of open provenance.
	ReferenceAgentResults ReferenceKind = "agent_results"
)

// EventReferences lists, by kind, the IDs of the events that saved work
// refers to.
type EventReferences map[ReferenceKind][]string

// ReferencedEventIDsByKind returns, for each kind, the distinct IDs of the
// events that live saved work refers to, sorted, so that removing evidence
// cannot leave a current conclusion pointing at nothing. History refers to
// nothing here: deleted comments, the comments that record case decisions,
// verdicts the analyst withdrew, reverted and dry-run assessments with their
// evidence, and closed provenance.
func (s *AnnotationsStore) ReferencedEventIDsByKind() (EventReferences, error) {
	// The parent and evidence IDs are stored in the provenance metadata JSON.
	// json_valid keeps rows with absent or malformed metadata from failing the
	// whole query; the loop below skips the NULL and blank values the JSON
	// functions can produce.
	rows, err := s.db.Query(`
		SELECT CASE WHEN category = ? AND EXISTS (
				SELECT 1 FROM annotation_provenance p
				WHERE p.annotation_type = 'comment' AND p.annotation_row_id = comments.id
				  AND p.reverted_at IS NULL
			) THEN ? ELSE ? END, event_id
			FROM comments WHERE `+s.liveComment("")+` AND NOT (`+caseDecisionComment+`)
		UNION SELECT CASE WHEN category = ? THEN ? ELSE ? END, event_id
			FROM tags
			WHERE NOT (category = ? AND tag = ? COLLATE NOCASE AND EXISTS (
				SELECT 1 FROM case_dispositions d WHERE d.event_id = tags.event_id AND d.status = ?
			))
		UNION SELECT CASE WHEN category = ? THEN ? ELSE ? END, event_id FROM bookmarks
		UNION SELECT ?, event_id FROM selection_events
		UNION SELECT ?, event_id FROM case_dispositions WHERE status <> ?
		UNION SELECT ?, event_id FROM ai_assessments WHERE reverted_at IS NULL AND dry_run = 0
		UNION SELECT ?, evidence.event_id
			FROM ai_assessment_evidence evidence
			JOIN ai_assessments a ON a.id = evidence.assessment_id
			WHERE a.reverted_at IS NULL AND a.dry_run = 0
		UNION SELECT ?, event_id FROM annotation_provenance WHERE reverted_at IS NULL
		UNION SELECT ?, seed_event_id FROM annotation_provenance WHERE reverted_at IS NULL
		UNION SELECT ?, json_extract(metadata_json, '$.`+provenanceMetadataParentEventID+`')
			FROM annotation_provenance WHERE reverted_at IS NULL AND json_valid(metadata_json)
		UNION SELECT ?, evidence.value
			FROM annotation_provenance p,
			     json_each(p.metadata_json, '$.`+provenanceMetadataEvidenceEventIDs+`') evidence
			WHERE p.reverted_at IS NULL AND json_valid(p.metadata_json)
	`,
		AnnotationCategoryAgent, ReferenceAgentResults, ReferenceComments,
		AnnotationCategoryAgent, ReferenceAgentResults, ReferenceAnalystMarks,
		AnnotationCategoryHuman, ReservedCaseDispositionTag, CaseDispositionDismissed,
		AnnotationCategoryAgent, ReferenceAgentResults, ReferenceAnalystMarks,
		ReferenceSelections,
		ReferenceVerdicts, CaseDispositionActive,
		ReferenceAgentResults, ReferenceAgentResults, ReferenceAgentResults,
		ReferenceAgentResults, ReferenceAgentResults, ReferenceAgentResults,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	references := make(EventReferences)
	for rows.Next() {
		var kind ReferenceKind
		var eventID sql.NullString
		if err := rows.Scan(&kind, &eventID); err != nil {
			return nil, err
		}
		if eventID.Valid && eventID.String != "" {
			references[kind] = append(references[kind], eventID.String)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for kind, eventIDs := range references {
		sort.Strings(eventIDs)
		references[kind] = slices.Compact(eventIDs)
	}
	return references, nil
}

// ReferencedEventIDs returns the distinct IDs, sorted, of the events that
// ReferencedEventIDsByKind returns for any kind.
func (s *AnnotationsStore) ReferencedEventIDs() ([]string, error) {
	references, err := s.ReferencedEventIDsByKind()
	if err != nil {
		return nil, err
	}
	result := make([]string, 0)
	for _, eventIDs := range references {
		result = append(result, eventIDs...)
	}
	sort.Strings(result)
	return slices.Compact(result), nil
}
