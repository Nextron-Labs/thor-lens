package storage

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// exclusionFiltersJSON lists the saved filters as the web API and MCP encode
// them, without their IDs and times.
func exclusionFiltersJSON(t *testing.T, store *AnnotationsStore) []string {
	t.Helper()
	filters, err := store.GetExclusionFilters()
	if err != nil {
		t.Fatalf("GetExclusionFilters() error = %v", err)
	}
	var encoded []string
	for _, filter := range filters {
		data, err := json.Marshal(filter)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		delete(fields, "id")
		delete(fields, "created_at")
		data, err = json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		encoded = append(encoded, string(data))
	}
	slices.Sort(encoded)
	return encoded
}

func requireExclusionFiltersJSON(t *testing.T, store *AnnotationsStore, want ...string) {
	t.Helper()
	if got := exclusionFiltersJSON(t, store); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("exclusion filters =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// Nothing recorded who saved a filter before migration 3. Such a filter is
// listed with origin "unknown" and counts as the analyst's.
func TestExclusionFiltersSavedBeforeMigration3HaveAnUnknownOrigin(t *testing.T) {
	dir := t.TempDir()
	createAnnotationDatabaseAtVersion(t, dir, 2, `INSERT INTO exclusion_filters (pattern, filter_type) VALUES ('noise', 'entity')`)
	store, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	requireExclusionFiltersJSON(t, store, `{"filter_type":"entity","origin":"unknown","pattern":"noise"}`)
}

// Undoing a run withdraws the exclusion filters it saved, and only those: an
// analyst's filter, another run's and one without a recorded origin stay.
func TestRevertAgentAnnotationsWithdrawsTheRunsExclusionFilters(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.db.Exec(`INSERT INTO exclusion_filters (pattern, filter_type, origin, client, run_id, scenario_id) VALUES
		('run noise', 'entity', 'agent', 'thor-lens-agents', 'run-1', 'scenario-1'),
		('other run noise', 'path', 'agent', 'thor-lens-agents', 'run-2', 'scenario-1'),
		('client noise', 'entity', 'agent', 'claude-code', NULL, NULL),
		('analyst noise', 'entity', 'analyst', 'web', NULL, NULL),
		('legacy noise', 'entity', NULL, NULL, NULL, NULL)`); err != nil {
		t.Fatalf("save filters: %v", err)
	}

	result, err := store.RevertAgentAnnotations("run-1")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations() error = %v", err)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"exclusion_filters_removed":1`) {
		t.Fatalf("revert result = %s, want exclusion_filters_removed 1", encoded)
	}
	requireExclusionFiltersJSON(t, store,
		`{"client":"claude-code","filter_type":"entity","origin":"agent","pattern":"client noise"}`,
		`{"client":"thor-lens-agents","filter_type":"path","origin":"agent","pattern":"other run noise","run_id":"run-2","scenario_id":"scenario-1"}`,
		`{"client":"web","filter_type":"entity","origin":"analyst","pattern":"analyst noise"}`,
		`{"filter_type":"entity","origin":"unknown","pattern":"legacy noise"}`,
	)
}
