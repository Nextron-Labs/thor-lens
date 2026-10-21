package storage

import (
	"slices"
	"testing"
)

func TestReferencedEventIDsIncludesProvenanceParentAndEvidence(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// The parent and the evidence IDs live in the provenance metadata, not in
	// event_id or seed_event_id. The UI renders them as links to events, so
	// removing the scan that holds one of them must be blocked like any other
	// reference.
	provenance := validScoreShadowBundleProvenance("child", "seed", "parent")
	provenance.EvidenceEventIDs = append(provenance.EvidenceEventIDs, "evidence-extra")
	if err := store.ApplyAgentAnnotationBundle(
		"child", []string{"correlated"}, "[AI agent] relationship", false, "", provenance,
	); err != nil {
		t.Fatalf("ApplyAgentAnnotationBundle() error = %v", err)
	}

	got, err := store.ReferencedEventIDs()
	if err != nil {
		t.Fatalf("ReferencedEventIDs() error = %v", err)
	}
	want := []string{"child", "evidence-extra", "parent", "seed"}
	if !slices.Equal(got, want) {
		t.Fatalf("ReferencedEventIDs() = %v, want %v", got, want)
	}
}

func TestReferencedEventIDsIgnoresUnusableProvenanceMetadata(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// Rows written by older versions or other tools: no metadata, text that is
	// not JSON, JSON without the reference keys, and blank references. Each row
	// still reports its own event_id; none may fail the query or add an ID.
	for _, row := range []struct {
		eventID  string
		metadata any
	}{
		{"no-metadata", nil},
		{"malformed", "{not json"},
		{"no-keys", `{"custom":"value"}`},
		{"blank", `{"parent_event_id":"","evidence_event_ids":["","kept-evidence"]}`},
	} {
		if _, err := store.db.Exec(`
			INSERT INTO annotation_provenance
				(annotation_type, event_id, value, run_id, scenario_id, metadata_json)
			VALUES ('tag', ?, 'x', 'run', 'scenario', ?)`, row.eventID, row.metadata,
		); err != nil {
			t.Fatalf("insert provenance for %s: %v", row.eventID, err)
		}
	}

	got, err := store.ReferencedEventIDs()
	if err != nil {
		t.Fatalf("ReferencedEventIDs() error = %v", err)
	}
	want := []string{"blank", "kept-evidence", "malformed", "no-keys", "no-metadata"}
	if !slices.Equal(got, want) {
		t.Fatalf("ReferencedEventIDs() = %v, want %v", got, want)
	}
}
