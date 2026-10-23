package mcp

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

// otherFixtureEvent returns the contract fixture's second event, the THOR log
// line next to the audit-trail file event.
func otherFixtureEvent(t *testing.T, handler *Handler, fileID string) string {
	t.Helper()
	events, err := handler.query.GetEvents(storage.EventsFilter{IncludeUntimed: true, Limit: 10})
	if err != nil || len(events.Events) != 2 {
		t.Fatalf("fixture events = %#v, err = %v; want two", events, err)
	}
	if events.Events[0].EventID != fileID {
		return events.Events[0].EventID
	}
	return events.Events[1].EventID
}

// resultError returns the error a bulk tool reported for one event ID.
func resultError(t *testing.T, decoded map[string]any, eventID string) string {
	t.Helper()
	results, _ := decoded["results"].([]any)
	for _, item := range results {
		result, _ := item.(map[string]any)
		if result["event_id"] == eventID {
			text, _ := result["error"].(string)
			return text
		}
	}
	t.Errorf("results = %#v, want an entry for %s", decoded["results"], eventID)
	return ""
}

// TestBulkAddTagReportsReasonPerID pins that bulk_add_tag says what happened to
// every event ID and why, as add_tag does for one: a reserved tag and an event
// an analyst dismissed are refused with the store's reason, a repeated ID is
// tagged and counted once, and a call that tagged nothing is an error.
func TestBulkAddTagReportsReasonPerID(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	dismissedID := otherFixtureEvent(t, handler, fileID)
	if _, err := handler.annotations.DismissCaseEvent(dismissedID, storage.CaseDispositionReasonFalsePositive, ""); err != nil {
		t.Fatal(err)
	}
	const missingID = "0000000000000000" // well-formed, matches no event

	bulk := func(tag string, ids ...any) (rpcResult, map[string]any) {
		t.Helper()
		result := dispatchTool(t, handler, "bulk_add_tag", map[string]any{"event_ids": ids, "tag": tag})
		if result.RPCError != "" {
			t.Fatalf("bulk_add_tag %v: %s", ids, result.RPCError)
		}
		return result, decodeJSONObject(t, result.Text)
	}

	result, decoded := bulk("triaged", fileID, dismissedID, missingID, "bogus", fileID)
	if result.IsError {
		t.Fatalf("a call that tagged one event is an error: %s", result.Text)
	}
	assertJSONSubset(t, "mixed call", decoded, map[string]any{
		"tag":             "triaged",
		"total":           4.0,
		"success_count":   1.0,
		"applied_count":   1.0,
		"unchanged_count": 0.0,
		"results": []any{
			map[string]any{"event_id": fileID, "status": "applied"},
			map[string]any{"event_id": dismissedID, "status": "failed"},
			map[string]any{"event_id": missingID, "status": "not_found"},
			map[string]any{"event_id": "bogus", "status": "invalid"},
		},
		"failed_ids":    []any{dismissedID},
		"not_found_ids": []any{missingID},
		"invalid_ids":   []any{"bogus"},
		"duplicate_ids": []any{fileID},
	})
	if reason := resultError(t, decoded, dismissedID); !strings.Contains(reason, storage.ErrHumanDispositionBlocksAgent.Error()) {
		t.Errorf("dismissed event reason = %q, want the store's %q", reason, storage.ErrHumanDispositionBlocksAgent)
	}

	result, decoded = bulk("triaged", fileID)
	if result.IsError {
		t.Fatalf("repeating a call is an error: %s", result.Text)
	}
	assertJSONSubset(t, "repeated call", decoded, map[string]any{
		"success_count": 1.0, "applied_count": 0.0, "unchanged_count": 1.0,
		"results": []any{map[string]any{"event_id": fileID, "status": "unchanged"}},
	})

	result, decoded = bulk("case:not-relevant", fileID)
	if !result.IsError {
		t.Errorf("a reserved tag that was added to no event is not an error: %s", result.Text)
	}
	assertJSONSubset(t, "reserved tag", decoded, map[string]any{
		"success_count": 0.0,
		"results":       []any{map[string]any{"event_id": fileID, "status": "failed"}},
	})
	if reason := resultError(t, decoded, fileID); !strings.Contains(reason, storage.ErrReservedCaseDispositionTag.Error()) {
		t.Errorf("reserved tag reason = %q, want the store's %q", reason, storage.ErrReservedCaseDispositionTag)
	}

	result, decoded = bulk("unknown", missingID, "bogus")
	if !result.IsError {
		t.Errorf("a call naming no stored event is not an error: %s", result.Text)
	}
	assertJSONSubset(t, "no stored event", decoded, map[string]any{
		"success_count": 0.0,
		"results": []any{
			map[string]any{"event_id": missingID, "status": "not_found"},
			map[string]any{"event_id": "bogus", "status": "invalid"},
		},
	})

	tags, err := handler.annotations.GetTags(fileID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 1 || tags[0].Name != "triaged" {
		t.Fatalf("tags of %s = %#v, want only triaged", fileID, tags)
	}
}

// doneCountingContext counts how often a call asks for its Done channel.
// database/sql asks once when it hands out a connection and go-duckdb once when
// it runs a statement, so the count grows with the number of DuckDB
// statements. Done returns nil, as for a context that can never be cancelled,
// so neither starts a watcher goroutine that would ask at an unpredictable
// time.
type doneCountingContext struct {
	context.Context
	calls atomic.Int64
}

func (c *doneCountingContext) Done() <-chan struct{} {
	c.calls.Add(1)
	return nil
}

// TestBulkAddTagChecksAllIDsWithOneLookup pins that bulk_add_tag checks its
// event IDs with one query instead of one query per ID: each of those scanned
// the event_id column of the whole case (51 ms per ID on two million events).
func TestBulkAddTagChecksAllIDsWithOneLookup(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)

	contextChecks := func(ids []any) int64 {
		t.Helper()
		ctx := &doneCountingContext{Context: context.Background()}
		result, err := handler.handleBulkAddTag(ctx, callArgs(map[string]any{"event_ids": ids, "tag": "lookup-count"}))
		if mustCall(t, result, err).IsError {
			t.Fatalf("bulk_add_tag %v failed: %#v", ids, result.Content)
		}
		return ctx.calls.Load()
	}

	single := contextChecks([]any{fileID})
	if single == 0 {
		t.Fatal("bulk_add_tag ran no DuckDB statement for one event ID")
	}
	ids := []any{fileID}
	for i := 1; i < MaxBulkItems; i++ {
		ids = append(ids, fmt.Sprintf("%016x", i)) // well-formed, matches no event
	}
	if full := contextChecks(ids); full != single {
		t.Fatalf("bulk_add_tag with %d event IDs ran %d context checks, with one ID %d: it queries DuckDB once per ID", len(ids), full, single)
	}
}

// TestAnnotationBundleChecksEvidenceIDsWithOneLookup pins that
// apply_agent_annotation_bundle checks its evidence_event_ids with one query,
// however many it names, and still rejects an ID that matches no event.
func TestAnnotationBundleChecksEvidenceIDsWithOneLookup(t *testing.T) {
	handler := newContractHandler(t)
	childID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	seedID := otherFixtureEvent(t, handler, childID)

	bundle := func(ctx context.Context, runID string, evidence []any) *mcpgo.CallToolResult {
		t.Helper()
		result, err := handler.handleApplyAgentAnnotationBundle(ctx, callArgs(map[string]any{
			"event_id": childID, "tags": []any{"correlated"}, "comment": "Same source log as the seed.",
			"run_id": runID, "scenario_id": "score-shadow-correlation", "seed_event_id": seedID,
			"parent_event_id": seedID, "relationship": "same source log", "relation_type": "same_source_log",
			"evidence_event_ids": evidence, "candidate_family": "probe", "severity": "high",
			"disposition": "suspicious", "gate_version": storage.AnnotationGateScoreShadowV1, "reason": "probe",
		}))
		return mustCall(t, result, err)
	}
	contextChecks := func(runID string, evidence []any) int64 {
		t.Helper()
		ctx := &doneCountingContext{Context: context.Background()}
		if result := bundle(ctx, runID, evidence); result.IsError {
			t.Fatalf("bundle with evidence %v failed: %#v", evidence, result.Content)
		}
		return ctx.calls.Load()
	}

	short := contextChecks("run-1", []any{childID, seedID})
	long := []any{childID}
	for len(long) < 50 {
		long = append(long, seedID)
	}
	if checks := contextChecks("run-2", long); checks != short {
		t.Fatalf("bundle with %d evidence IDs ran %d context checks, with two IDs %d: it queries DuckDB once per evidence ID", len(long), checks, short)
	}

	const missingID = "0000000000000000"
	result := bundle(context.Background(), "run-3", []any{childID, seedID, missingID})
	if text := result.Content[0].(mcpgo.TextContent).Text; !result.IsError || !strings.Contains(text, missingID) {
		t.Fatalf("bundle with an unknown evidence ID = %s, want an error naming %s", text, missingID)
	}
}
