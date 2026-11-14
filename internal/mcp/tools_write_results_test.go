package mcp

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"

	mcpprotocol "github.com/NextronSystems/thor-lens/internal/mcp/protocol"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

// These tests pin what every write tool answers through HandleMessage, the
// dispatcher every transport uses: a call that writes, the same call
// repeated, a call the tool or the store refuses, and a call whose store
// fails. The annotation store is read back after each call, so a reply cannot
// claim more, or less, than the call wrote.

// writeFixture is the contract case with the annotations the remove tools
// remove and the selections the selection tools fill.
type writeFixture struct {
	handler *Handler
	// fileID is the audit-trail file event, otherID the THOR log line.
	fileID, otherID string
	// single is a selection with otherID as its member, bulk an empty one.
	single, bulk int64
	// filterID is a saved exclusion filter that hides nothing.
	filterID int64
}

func newWriteFixture(t *testing.T) writeFixture {
	t.Helper()
	handler := newContractHandler(t)
	f := writeFixture{handler: handler, fileID: eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)}
	f.otherID = otherFixtureEvent(t, handler, f.fileID)

	store := handler.annotations
	if err := store.AddTag(f.fileID, "stale", storage.AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}
	if err := store.SetBookmarkWithCategory(f.otherID, "", storage.AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}
	var err error
	if f.single, err = store.CreateSelection("single"); err != nil {
		t.Fatal(err)
	}
	if err := store.AddToSelection(f.single, f.otherID); err != nil {
		t.Fatal(err)
	}
	if f.bulk, err = store.CreateSelection("bulk"); err != nil {
		t.Fatal(err)
	}
	if f.filterID, _, err = store.AddExclusionFilterWithOrigin("stale-pattern", "entity", agentExclusionOrigin); err != nil {
		t.Fatal(err)
	}
	return f
}

// state returns, as JSON, everything a write tool can change: the
// annotations of both events with their comments and provenance, the
// selections and their members, the exclusion filters, and the attribution
// records. Two equal states mean that nothing was written in between.
func (f writeFixture) state(t *testing.T) string {
	t.Helper()
	store := f.handler.annotations
	events, err := store.GetEventAnnotationsFullBatch([]string{f.fileID, f.otherID})
	if err != nil {
		t.Fatal(err)
	}
	selections, err := store.ListSelections()
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(selections, func(i, j int) bool { return selections[i].ID < selections[j].ID })
	members := make(map[string][]string, len(selections))
	for _, selection := range selections {
		eventIDs, err := store.GetSelectionEvents(selection.ID)
		if err != nil {
			t.Fatal(err)
		}
		sort.Strings(eventIDs)
		members[fmt.Sprint(selection.ID)] = eventIDs
	}
	filters, err := store.GetExclusionFilters()
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(filters, func(i, j int) bool { return filters[i].ID < filters[j].ID })
	provenance, err := store.GetAnnotationProvenance(storage.AnnotationProvenanceFilter{})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(map[string]any{
		"events": events, "selections": selections, "members": members,
		"filters": filters, "provenance": provenance,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// bundleArguments is a complete apply_agent_annotation_bundle call that
// annotates child as reached from seed.
func bundleArguments(child, seed, runID string) map[string]any {
	return map[string]any{
		"event_id": child, "tags": []any{"correlated"}, "comment": "Same source log as the seed.",
		"bookmark": true, "bookmark_label": "lineage",
		"run_id": runID, "scenario_id": "score-shadow-correlation", "seed_event_id": seed,
		"parent_event_id": seed, "relationship": "same source log", "relation_type": "same_source_log",
		"evidence_event_ids": []any{child, seed}, "candidate_family": "probe", "severity": "high",
		"disposition": "suspicious", "gate_version": storage.AnnotationGateScoreShadowV1, "reason": "probe",
	}
}

// withArguments returns a copy of base with extra added or replaced.
func withArguments(base map[string]any, extra map[string]any) map[string]any {
	merged := make(map[string]any, len(base)+len(extra))
	for name, value := range base {
		merged[name] = value
	}
	for name, value := range extra {
		merged[name] = value
	}
	return merged
}

// writeCase is one write tool call that writes on a fresh fixture, and what
// the tool answers for it and for the same call repeated.
type writeCase struct {
	name string
	tool string
	args map[string]any
	// first and repeat are subsets of the replies to the first and the
	// repeated call.
	first, repeat map[string]any
	// repeatRefused: the repeated call is a tool error.
	repeatRefused bool
	// repeatWrites: the repeated call writes again.
	repeatWrites bool
}

// writeCases holds at least one case for every write tool, in an order in
// which each first call writes.
func (f writeFixture) writeCases() []writeCase {
	both := []any{f.fileID, f.otherID}
	return []writeCase{
		{
			name: "add_tag", tool: "add_tag", args: map[string]any{"event_id": f.fileID, "tag": "reviewed"},
			first:  map[string]any{"success": true, "event_id": f.fileID, "tag": "reviewed", "category": "agent", "added": true, "status": "applied"},
			repeat: map[string]any{"success": true, "added": false, "status": "unchanged"},
		},
		{
			name: "bulk_add_tag", tool: "bulk_add_tag", args: map[string]any{"event_ids": both, "tag": "batch"},
			first:  map[string]any{"total": 2.0, "success_count": 2.0, "applied_count": 2.0, "unchanged_count": 0.0},
			repeat: map[string]any{"total": 2.0, "success_count": 2.0, "applied_count": 0.0, "unchanged_count": 2.0},
		},
		{
			name: "add_comment with run provenance", tool: "add_comment",
			args:   map[string]any{"event_id": f.fileID, "comment": "Checked by the agent.", "run_id": "run-1", "scenario_id": "case-review"},
			first:  map[string]any{"success": true, "comment_added": true, "status": "applied"},
			repeat: map[string]any{"success": true, "comment_added": false, "status": "already_applied"},
		},
		{
			// Without run provenance every call adds a comment, which is
			// why the annotate tools do not publish idempotentHint.
			name: "add_comment without run provenance", tool: "add_comment",
			args:         map[string]any{"event_id": f.otherID, "comment": "Unattributed note."},
			first:        map[string]any{"success": true, "comment_added": true, "status": "applied"},
			repeat:       map[string]any{"success": true, "comment_added": true, "status": "applied"},
			repeatWrites: true,
		},
		{
			name: "set_bookmark", tool: "set_bookmark", args: map[string]any{"event_id": f.fileID, "label": "watch"},
			first:  map[string]any{"success": true, "event_id": f.fileID, "added": true, "status": "applied"},
			repeat: map[string]any{"success": true, "added": false, "status": "unchanged"},
		},
		{
			// Selection names are unique, so a repeat is refused.
			name: "create_selection", tool: "create_selection", args: map[string]any{"name": "third"},
			first:         map[string]any{"success": true, "name": "third"},
			repeat:        map[string]any{"error": "Failed to create selection", "hint": "Selection names must be unique"},
			repeatRefused: true,
		},
		{
			name: "add_to_selection", tool: "add_to_selection", args: map[string]any{"selection_id": f.single, "event_id": f.fileID},
			first:  map[string]any{"success": true, "added": true, "status": "applied"},
			repeat: map[string]any{"success": true, "added": false, "status": "unchanged"},
		},
		{
			name: "bulk_add_to_selection", tool: "bulk_add_to_selection", args: map[string]any{"selection_id": f.bulk, "event_ids": both},
			first:  map[string]any{"total": 2.0, "success_count": 2.0, "applied_count": 2.0, "unchanged_count": 0.0},
			repeat: map[string]any{"total": 2.0, "success_count": 2.0, "applied_count": 0.0, "unchanged_count": 2.0},
		},
		{
			name: "remove_from_selection", tool: "remove_from_selection", args: map[string]any{"selection_id": f.single, "event_id": f.otherID},
			first: removedReply, repeat: unchangedReply,
		},
		{
			name: "add_exclusion_filter", tool: "add_exclusion_filter", args: map[string]any{"pattern": "no event mentions this"},
			first:  map[string]any{"success": true, "created": true, "hidden_events": 0.0, "total_events": 2.0},
			repeat: map[string]any{"success": true, "created": false, "hidden_events": 0.0},
		},
		{
			name: "remove_exclusion_filter", tool: "remove_exclusion_filter", args: map[string]any{"id": f.filterID},
			first: removedReply, repeat: unchangedReply,
		},
		{
			name: "remove_tag", tool: "remove_tag", args: map[string]any{"event_id": f.fileID, "tag": "stale"},
			first: removedReply, repeat: unchangedReply,
		},
		{
			name: "remove_bookmark", tool: "remove_bookmark", args: map[string]any{"event_id": f.otherID},
			first: removedReply, repeat: unchangedReply,
		},
		{
			name: "apply_agent_annotation_bundle", tool: "apply_agent_annotation_bundle", args: bundleArguments(f.fileID, f.otherID, "run-2"),
			first:  map[string]any{"success": true, "comment_added": true, "bookmarked": true, "status": "applied"},
			repeat: map[string]any{"success": true, "comment_added": false, "status": "already_applied"},
		},
	}
}

// requireCaseActivation fails unless a tool result carries the case
// activation ID in _meta, as every result must.
func requireCaseActivation(t *testing.T, call string, handler *Handler, result rpcResult) {
	t.Helper()
	if got := result.Meta[mcpprotocol.CaseActivationIDMetaField]; got != handler.caseActivationID {
		t.Errorf("%s: _meta %s = %v, want %q", call, mcpprotocol.CaseActivationIDMetaField, got, handler.caseActivationID)
	}
}

// TestWriteToolsReportWhatTheyWrote calls every write tool twice with the
// same arguments. The first call writes and says so. The repeat writes
// nothing and, where the reply has a status, says that nothing changed; only
// add_comment without run provenance adds again, and create_selection refuses
// a name that is taken.
func TestWriteToolsReportWhatTheyWrote(t *testing.T) {
	f := newWriteFixture(t)
	cases := f.writeCases()
	covered := map[string]bool{}
	for _, test := range cases {
		covered[test.tool] = true
	}
	for name, class := range toolClassByName {
		// The run registration tools change no case data; the service's
		// registry tests cover them.
		if class != readClass && !covered[name] && name != "begin_agent_run" && name != "end_agent_run" {
			t.Errorf("write tool %s has no case in writeCases", name)
		}
	}

	for _, test := range cases {
		before := f.state(t)
		first := dispatchTool(t, f.handler, test.tool, test.args)
		if first.IsError || first.RPCError != "" {
			t.Fatalf("%s: first call failed: %#v", test.name, first)
		}
		requireCaseActivation(t, test.name+" (first call)", f.handler, first)
		assertJSONSubset(t, test.name+" (first call)", decodeJSONObject(t, first.Text), test.first)
		afterFirst := f.state(t)
		if afterFirst == before {
			t.Errorf("%s: the first call reported success but wrote nothing", test.name)
		}

		repeat := dispatchTool(t, f.handler, test.tool, test.args)
		if test.repeatRefused {
			if problem := jsonToolErrorProblem(f.handler, repeat); problem != "" {
				t.Errorf("%s (repeat): %s", test.name, problem)
			}
		} else {
			if repeat.IsError || repeat.RPCError != "" {
				t.Fatalf("%s: repeated call failed: %#v", test.name, repeat)
			}
			requireCaseActivation(t, test.name+" (repeat)", f.handler, repeat)
		}
		assertJSONSubset(t, test.name+" (repeat)", decodeJSONObject(t, repeat.Text), test.repeat)
		switch afterRepeat := f.state(t); {
		case test.repeatWrites && afterRepeat == afterFirst:
			t.Errorf("%s: the repeated call wrote nothing", test.name)
		case !test.repeatWrites && afterRepeat != afterFirst:
			t.Errorf("%s: the repeated call wrote again:\nbefore %s\nafter  %s", test.name, afterFirst, afterRepeat)
		}
	}
}

// TestWriteToolRefusalsWriteNothing pins the calls the write tools refuse
// after the argument gate let them through: an unknown event, an event an
// analyst dismissed, a reserved tag, incomplete or misplaced provenance, too
// many IDs, a text over its limit, a taken selection name. Each is a JSON tool
// error that names the reason, and nothing is written.
func TestWriteToolRefusalsWriteNothing(t *testing.T) {
	f := newWriteFixture(t)
	if _, err := f.handler.annotations.DismissCaseEvent(f.otherID, storage.CaseDispositionReasonFalsePositive, ""); err != nil {
		t.Fatal(err)
	}
	const missingID = "0000000000000000" // well-formed, matches no event
	tooManyIDs := make([]any, MaxBulkItems+1)
	for i := range tooManyIDs {
		tooManyIDs[i] = fmt.Sprintf("%016x", i)
	}
	run := map[string]any{"run_id": "run-1", "scenario_id": "case-review"}
	scoreShadowGate := withArguments(run, map[string]any{"gate_version": storage.AnnotationGateScoreShadowV1})
	overLabel := strings.Repeat("l", 257)
	dismissed := storage.ErrHumanDispositionBlocksAgent.Error()

	tests := []struct {
		name string
		tool string
		args map[string]any
		want []string
	}{
		{"add_tag of an unknown event", "add_tag", map[string]any{"event_id": missingID, "tag": "x"}, []string{"not found", missingID}},
		{"add_tag on a dismissed event", "add_tag", map[string]any{"event_id": f.otherID, "tag": "x"}, []string{"Failed to add tag", dismissed}},
		{"add_tag of the reserved disposition tag", "add_tag", map[string]any{"event_id": f.fileID, "tag": storage.ReservedCaseDispositionTag}, []string{"Failed to add tag", storage.ErrReservedCaseDispositionTag.Error()}},
		{"add_tag with run_id alone", "add_tag", map[string]any{"event_id": f.fileID, "tag": "x", "run_id": "run-1"}, []string{"run_id and scenario_id are both required"}},
		{"add_tag through the score-shadow gate", "add_tag", withArguments(scoreShadowGate, map[string]any{"event_id": f.fileID, "tag": "x"}), []string{"Failed to add tag", "atomic agent annotation bundle"}},
		{"bulk_add_tag of too many events", "bulk_add_tag", map[string]any{"event_ids": tooManyIDs, "tag": "x"}, []string{fmt.Sprintf("Maximum %d event IDs", MaxBulkItems)}},
		{"add_comment of an unknown event", "add_comment", map[string]any{"event_id": missingID, "comment": "c"}, []string{"not found", missingID}},
		{"add_comment on a dismissed event", "add_comment", map[string]any{"event_id": f.otherID, "comment": "c"}, []string{"Failed to add comment", dismissed}},
		{"add_comment with scenario_id alone", "add_comment", map[string]any{"event_id": f.fileID, "comment": "c", "scenario_id": "case-review"}, []string{"run_id and scenario_id are both required"}},
		{"add_comment through the score-shadow gate", "add_comment", withArguments(scoreShadowGate, map[string]any{"event_id": f.fileID, "comment": "c"}), []string{"Failed to add comment", "atomic agent annotation bundle"}},
		{"set_bookmark of an unknown event", "set_bookmark", map[string]any{"event_id": missingID}, []string{"not found", missingID}},
		{"set_bookmark on a dismissed event", "set_bookmark", map[string]any{"event_id": f.otherID}, []string{"Failed to set bookmark", dismissed}},
		{"set_bookmark with a label over its limit", "set_bookmark", map[string]any{"event_id": f.fileID, "label": overLabel}, []string{"label must be at most 256 bytes", `"bytes":257`}},
		{"set_bookmark with run_id alone", "set_bookmark", map[string]any{"event_id": f.fileID, "run_id": "run-1"}, []string{"run_id and scenario_id are both required"}},
		{"create_selection with a taken name", "create_selection", map[string]any{"name": " single "}, []string{"Failed to create selection", "must be unique"}},
		{"bulk_add_to_selection of too many events", "bulk_add_to_selection", map[string]any{"selection_id": f.bulk, "event_ids": tooManyIDs}, []string{fmt.Sprintf("Maximum %d event IDs", MaxBulkItems)}},
		{"add_exclusion_filter of a blank pattern", "add_exclusion_filter", map[string]any{"pattern": "   "}, []string{"pattern is required"}},
		{"remove_tag of a blank tag", "remove_tag", map[string]any{"event_id": f.fileID, "tag": "   "}, []string{"tag is required"}},
		{"bundle without provenance", "apply_agent_annotation_bundle", map[string]any{"event_id": f.fileID, "tags": []any{"t"}, "comment": "c"}, []string{"complete score-shadow-v1 provenance is required"}},
		{"bundle without scenario_id", "apply_agent_annotation_bundle", withArguments(bundleArguments(f.fileID, f.otherID, "run-3"), map[string]any{"scenario_id": nil}), []string{"run_id and scenario_id are both required"}},
		{"bundle for an unknown child", "apply_agent_annotation_bundle", bundleArguments(missingID, f.fileID, "run-3"), []string{"not found", missingID}},
		{"bundle for a dismissed child", "apply_agent_annotation_bundle", bundleArguments(f.otherID, f.fileID, "run-3"), []string{"Failed to apply agent annotation bundle", dismissed}},
		{"bundle with a malformed evidence ID", "apply_agent_annotation_bundle", withArguments(bundleArguments(f.fileID, f.otherID, "run-3"), map[string]any{"evidence_event_ids": []any{f.fileID, f.otherID, "bogus"}}), []string{"evidence_event_ids contains invalid event IDs", `"invalid_ids":["bogus"]`}},
		{"bundle with a relation that is not mutation-safe", "apply_agent_annotation_bundle", withArguments(bundleArguments(f.fileID, f.otherID, "run-3"), map[string]any{"relation_type": "temporal"}), []string{"Failed to apply agent annotation bundle", "not mutation-safe"}},
		{"bundle with a bookmark label over its limit", "apply_agent_annotation_bundle", withArguments(bundleArguments(f.fileID, f.otherID, "run-3"), map[string]any{"bookmark_label": overLabel}), []string{"bookmark_label must be at most 256 bytes"}},
	}
	for _, test := range tests {
		before := f.state(t)
		result := dispatchTool(t, f.handler, test.tool, test.args)
		if problem := jsonToolErrorProblem(f.handler, result); problem != "" {
			t.Errorf("%s: %s", test.name, problem)
		}
		for _, fragment := range test.want {
			if !strings.Contains(result.Text, fragment) {
				t.Errorf("%s: answer %s does not mention %q", test.name, result.Text, fragment)
			}
		}
		if after := f.state(t); after != before {
			t.Errorf("%s: the refused call wrote:\nbefore %s\nafter  %s", test.name, before, after)
		}
	}
}

// TestWriteToolsReportStoreFailures pins what the write tools answer when a
// store fails under them: a JSON tool error that names the cause, never a
// success, and never "not found" for an event that exists. A tool that checks
// event IDs or counts rows in the evidence store writes nothing when that
// check fails.
func TestWriteToolsReportStoreFailures(t *testing.T) {
	const cause = "database is closed"

	t.Run("evidence store", func(t *testing.T) {
		f := newWriteFixture(t)
		annotationOnly := map[string]bool{}
		for _, name := range annotationOnlyToolNames {
			annotationOnly[name] = true
		}
		if err := f.handler.query.Close(); err != nil {
			t.Fatal(err)
		}
		checked := 0
		for _, test := range f.writeCases() {
			if annotationOnly[test.tool] {
				continue // it never reads the evidence store
			}
			checked++
			before := f.state(t)
			result := dispatchTool(t, f.handler, test.tool, test.args)
			if problem := jsonToolErrorProblem(f.handler, result); problem != "" {
				t.Errorf("%s: %s", test.name, problem)
			}
			if reportsMissingEvent(result) {
				t.Errorf("%s: a failed check is reported as a missing event: %s", test.name, result.Text)
			}
			if !strings.Contains(result.Text, cause) {
				t.Errorf("%s: answer does not name the failure %q: %s", test.name, cause, result.Text)
			}
			if after := f.state(t); after != before {
				t.Errorf("%s: wrote although its check of the evidence store failed:\nbefore %s\nafter  %s", test.name, before, after)
			}
		}
		if checked < 8 {
			t.Fatalf("only %d write tools read the evidence store; annotationOnlyToolNames lost track of them", checked)
		}
	})

	t.Run("annotation store", func(t *testing.T) {
		f := newWriteFixture(t)
		cases := f.writeCases()
		if err := f.handler.annotations.Close(); err != nil {
			t.Fatal(err)
		}
		for _, test := range cases {
			result := dispatchTool(t, f.handler, test.tool, test.args)
			if problem := jsonToolErrorProblem(f.handler, result); problem != "" {
				t.Errorf("%s: %s", test.name, problem)
			}
			var decoded map[string]any
			if json.Unmarshal([]byte(result.Text), &decoded) == nil && decoded["success"] == true {
				t.Errorf("%s: a failed write reports success: %s", test.name, result.Text)
			}
			if !strings.Contains(result.Text, cause) {
				t.Errorf("%s: answer does not name the failure %q: %s", test.name, cause, result.Text)
			}
		}
	})
}
