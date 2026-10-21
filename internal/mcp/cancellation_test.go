package mcp

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// TestToolsObserveRequestCancellationAtTheStorageLayer sends every tool that
// reads or validates against DuckDB a request whose context is already
// cancelled. BeginClose reaches in-flight handlers the same way: through the
// request context. A handler that still calls a context-free storage method
// would run its query to completion regardless, which is what let a slow
// find_related_events or get_events_by_ids hold up a case switch for seconds.
func TestToolsObserveRequestCancellationAtTheStorageLayer(t *testing.T) {
	// The default fixture has no log-line events, which get_log_line_neighborhood
	// needs as its pivot.
	origin := `[{"target_id":"File:C:\\logs\\app.log","relation_name":"origin"}]`
	auditLines := []string{
		contractAuditTrailLine,
		`{"id":"line-1","object":{"type":"log line","line_index":1,"line":"first"},"timestamps":{},"reasons":null,"references":` + origin + `}`,
		`{"id":"line-2","object":{"type":"log line","line_index":2,"line":"second"},"timestamps":{},"reasons":null,"references":` + origin + `}`,
	}
	handler := newContractHandlerFromContent(t, strings.Join(auditLines, "\n")+"\n", contractThorLogLine+"\n")
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	lineID := eventIDForObject(t, handler, "line-1")
	otherID := eventIDForObject(t, handler, "line-2")
	// Saved annotations make the tag and bookmark list tools reach DuckDB.
	if err := handler.annotations.AddTag(fileID, "cancel-probe", storage.AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.SetBookmarkWithCategory(fileID, "", storage.AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}

	const from, to = "2026-01-08T00:00:00Z", "2026-01-09T00:00:00Z"
	tests := []struct {
		tool string
		args map[string]any
	}{
		{"search_events", map[string]any{}}, // already context-aware: proves the harness
		{"get_event", map[string]any{"event_id": fileID}},
		{"get_events_by_ids", map[string]any{"event_ids": []any{fileID}}},
		{"get_events_around_time", map[string]any{"event_id": fileID}},
		{"get_events_around_time", map[string]any{"timestamp": "2026-01-08T14:05:07Z"}},
		{"get_hostname_counts", map[string]any{}},
		{"get_high_score_events", map[string]any{"min_score": 1}},
		{"get_schema", map[string]any{}},
		{"get_top_entities", map[string]any{}},
		{"find_related_events", map[string]any{"event_id": fileID}},
		{"get_log_line_neighborhood", map[string]any{"event_id": lineID}},
		{"summarize_time_range", map[string]any{"from": from, "to": to}},
		{"get_file_activity", map[string]any{}},
		{"get_process_activity", map[string]any{}},
		{"get_registry_activity", map[string]any{}},
		{"get_object_type_counts", map[string]any{}},
		{"get_time_kind_counts", map[string]any{}},
		{"get_time_buckets", map[string]any{"object_type": "file"}},
		{"get_buckets_by_type", map[string]any{}},
		{"get_buckets_by_score", map[string]any{}},
		{"get_filtered_counts", map[string]any{"from": from, "to": to}},
		{"get_events_by_tags", map[string]any{"tags": []any{"cancel-probe"}}},
		{"get_bookmarked_events", map[string]any{}},
		{"get_event_statistics", map[string]any{"event_id": fileID}},
		{"add_tag", map[string]any{"event_id": fileID, "tag": "cancel-probe-2"}},
		{"bulk_add_tag", map[string]any{"event_ids": []any{fileID}, "tag": "cancel-probe-3"}},
		{"add_comment", map[string]any{"event_id": fileID, "comment": "cancel probe"}},
		{"set_bookmark", map[string]any{"event_id": fileID}},
		{"apply_agent_annotation_bundle", map[string]any{
			"event_id": fileID, "tags": []any{"cancel-probe-4"}, "comment": "cancel probe bundle",
			"run_id": "run-1", "scenario_id": "score-shadow-correlation", "seed_event_id": otherID,
			"parent_event_id": otherID, "relationship": "same source", "relation_type": "same_source_log",
			"evidence_event_ids": []any{fileID, otherID}, "candidate_family": "probe", "severity": "high",
			"disposition": "suspicious", "gate_version": storage.AnnotationGateScoreShadowV1, "reason": "probe",
		}},
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	for _, test := range tests {
		t.Run(test.tool, func(t *testing.T) {
			// A live context must succeed, so the arguments are known to be valid
			// and the cancelled run cannot fail for an unrelated reason.
			if live := dispatchTool(t, handler, test.tool, test.args); live.IsError || live.RPCError != "" {
				t.Fatalf("%s %v failed with a live context: %#v", test.tool, test.args, live)
			}

			// The storage call must observe the cancelled context and the tool must
			// report that, not an empty or partial answer such as "not found".
			result := dispatchToolContext(t, cancelled, handler, test.tool, test.args)
			if !result.IsError && result.RPCError == "" {
				t.Fatalf("%s %v ignored its cancelled context and returned: %s", test.tool, test.args, result.Text)
			}
		})
	}
}

// TestHandlersCallOnlyContextAwareStorageMethods keeps the cancellation
// contract from regressing at call sites the test above cannot reach, such as
// the second and later storage calls of a handler. The documented behavior is
// that deactivating a case interrupts in-flight requests; one storage call that
// uses context.Background() through a context-free wrapper breaks that for the
// whole tool.
func TestHandlersCallOnlyContextAwareStorageMethods(t *testing.T) {
	// These take no context because they only touch the generation gate.
	exempt := map[string]bool{
		"AcquireQueryGeneration":    true,
		"CurrentQueryGeneration":    true,
		"GetEventsAroundTimeInScan": true, // takes ctx as its first parameter
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(".", name), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			method, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			field, ok := method.X.(*ast.SelectorExpr)
			if !ok || field.Sel.Name != "query" {
				return true
			}
			if receiver, ok := field.X.(*ast.Ident); !ok || receiver.Name != "h" {
				return true
			}
			if !exempt[method.Sel.Name] && !strings.HasSuffix(method.Sel.Name, "Context") {
				t.Errorf("%s: h.query.%s ignores request cancellation; call its Context variant", fset.Position(call.Pos()), method.Sel.Name)
			}
			return true
		})
	}
}
