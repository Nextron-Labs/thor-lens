package mcp

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
	mcpserver "github.com/mark3labs/mcp-go/server"
)

// agentExclusionOrigin saves a filter as an MCP client does, so that
// remove_exclusion_filter may remove it.
var agentExclusionOrigin = storage.ExclusionFilterOrigin{Origin: storage.ExclusionOriginAgent}

// listedExclusionFilters returns the saved filters by pattern, as
// list_exclusion_filters lists them.
func listedExclusionFilters(t *testing.T, handler *Handler) map[string]map[string]any {
	t.Helper()
	result := dispatchTool(t, handler, "list_exclusion_filters", nil)
	if result.IsError || result.RPCError != "" {
		t.Fatalf("list_exclusion_filters failed: %#v", result)
	}
	listed := decodeJSONObject(t, result.Text)
	filters, _ := listed["filters"].([]any)
	byPattern := make(map[string]map[string]any, len(filters))
	for _, filter := range filters {
		fields, _ := filter.(map[string]any)
		pattern, _ := fields["pattern"].(string)
		byPattern[pattern] = fields
	}
	return byPattern
}

func listedPatterns(t *testing.T, handler *Handler) []string {
	t.Helper()
	var patterns []string
	for pattern := range listedExclusionFilters(t, handler) {
		patterns = append(patterns, pattern)
	}
	sort.Strings(patterns)
	return patterns
}

// A pattern that hides a row with score 60 or more (the Warning band and
// above), or more than 1,000 rows, is saved only with confirm: true. Without
// it the reply is a tool error that previews what the pattern hides and says
// how to confirm, and nothing is saved. Below both thresholds a pattern is
// saved at once, as before.
func TestAddExclusionFilterNeedsConfirmAboveTheThreshold(t *testing.T) {
	lines := []string{
		`{"id":"backdoor","object":{"type":"file","path":"C:\\Windows\\System32\\backdoor.dll"},"timestamps":{"MODIFIED":"2026-01-08T14:00:00Z"},"reasons":[{"signature":{"score":90}}],"references":null}`,
		`{"id":"notepad","object":{"type":"file","path":"C:\\Windows\\notepad.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:01:00Z"},"reasons":[{"signature":{"score":20}}],"references":null}`,
	}
	// 1,000 low-score rows under burst\a and one more under burst\b.
	for index := range 1001 {
		folder := "a"
		if index == 1000 {
			folder = "b"
		}
		lines = append(lines, fmt.Sprintf(
			`{"id":"burst-%d","object":{"type":"file","path":"C:\\Temp\\burst\\%s\\file-%d.tmp"},"timestamps":{"MODIFIED":"2026-01-08T15:%02d:%02dZ"},"reasons":[{"signature":{"score":5}}],"references":null}`,
			index, folder, index, index/60%60, index%60))
	}
	handler := newContractHandlerFromContent(t, strings.Join(lines, "\n")+"\n", "")
	const total = 1003.0

	refused := func(t *testing.T, pattern string, want map[string]any) {
		t.Helper()
		result := dispatchTool(t, handler, "add_exclusion_filter", map[string]any{"pattern": pattern})
		if !result.IsError || result.RPCError != "" {
			t.Fatalf("add_exclusion_filter %q without confirm = %#v, want a tool error", pattern, result)
		}
		reply := decodeJSONObject(t, result.Text)
		assertJSONSubset(t, "add_exclusion_filter", reply, want)
		message, _ := reply["error"].(string)
		if !strings.Contains(message, "confirm: true") {
			t.Errorf("error %q does not say how to confirm", message)
		}
		if patterns := listedPatterns(t, handler); len(patterns) != 0 {
			t.Fatalf("saved filters after a refused add = %v, want none", patterns)
		}
	}
	saved := func(t *testing.T, arguments map[string]any, want map[string]any) {
		t.Helper()
		result := dispatchTool(t, handler, "add_exclusion_filter", arguments)
		if result.IsError || result.RPCError != "" {
			t.Fatalf("add_exclusion_filter %v = %#v, want it saved", arguments, result)
		}
		reply := decodeJSONObject(t, result.Text)
		assertJSONSubset(t, "add_exclusion_filter", reply, want)
		t.Cleanup(func() {
			removed := dispatchTool(t, handler, "remove_exclusion_filter", map[string]any{"id": reply["id"]})
			if removed.IsError || removed.RPCError != "" {
				t.Fatalf("remove_exclusion_filter failed: %#v", removed)
			}
		})
	}

	t.Run("a row with score 60 or more", func(t *testing.T) {
		refused(t, "System32", map[string]any{
			"confirm_required": true, "pattern": "System32",
			"hidden_events": 1.0, "total_events": total, "hidden_max_score": 90.0, "count_basis": "timeline_rows",
		})
		saved(t, map[string]any{"pattern": "System32", "confirm": true}, map[string]any{
			"created": true, "hidden_events": 1.0, "hidden_max_score": 90.0,
		})
	})
	t.Run("more than 1,000 rows", func(t *testing.T) {
		refused(t, `C:\Temp\burst\`, map[string]any{
			"confirm_required": true, "hidden_events": 1001.0, "total_events": total, "hidden_max_score": 5.0,
		})
		saved(t, map[string]any{"pattern": `C:\Temp\burst\`, "confirm": true}, map[string]any{"created": true, "hidden_events": 1001.0})
	})
	t.Run("below both thresholds", func(t *testing.T) {
		saved(t, map[string]any{"pattern": `C:\Temp\burst\a\`}, map[string]any{"created": true, "hidden_events": 1000.0})
		saved(t, map[string]any{"pattern": "notepad"}, map[string]any{"created": true, "hidden_events": 1.0, "hidden_max_score": 20.0})
	})
}

// A filter saved over MCP records origin agent, the name the client gave in
// initialize, and the run and scenario IDs of its provenance. Undoing that run
// withdraws it. A transport that keeps no session for the call gives no name.
func TestAddExclusionFilterRecordsTheAgentsOrigin(t *testing.T) {
	handler := newContractHandler(t)
	session := mcpserver.NewInProcessSession("exclusion-origin", nil)
	ctx := handler.server.WithContext(context.Background(), session)
	initialized := dispatchRPC(t, ctx, handler, "initialize", map[string]any{
		"protocolVersion": "2025-03-26", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": " audit-client\u200b ", "version": "1.0"},
	})
	if initialized.RPCError != "" {
		t.Fatalf("initialize failed: %#v", initialized)
	}
	for _, arguments := range []map[string]any{
		{"pattern": "run noise", "run_id": "run-1", "scenario_id": "scenario-1"},
		{"pattern": "session noise"},
	} {
		if result := dispatchToolContext(t, ctx, handler, "add_exclusion_filter", arguments); result.IsError || result.RPCError != "" {
			t.Fatalf("add_exclusion_filter %v = %#v", arguments, result)
		}
	}
	if result := dispatchTool(t, handler, "add_exclusion_filter", map[string]any{"pattern": "anonymous noise"}); result.IsError || result.RPCError != "" {
		t.Fatalf("add_exclusion_filter without a session = %#v", result)
	}

	listed := listedExclusionFilters(t, handler)
	for pattern, want := range map[string]map[string]any{
		"run noise":       {"origin": "agent", "client": "audit-client", "run_id": "run-1", "scenario_id": "scenario-1"},
		"session noise":   {"origin": "agent", "client": "audit-client"},
		"anonymous noise": {"origin": "agent"},
	} {
		assertJSONSubset(t, pattern, listed[pattern], want)
	}
	for _, field := range []string{"run_id", "scenario_id"} {
		if _, present := listed["session noise"][field]; present {
			t.Errorf("session noise has %s %v, want none", field, listed["session noise"][field])
		}
	}
	if _, present := listed["anonymous noise"]["client"]; present {
		t.Errorf("anonymous noise has client %v, want none", listed["anonymous noise"]["client"])
	}

	if _, err := handler.annotations.RevertAgentAnnotations("run-1"); err != nil {
		t.Fatalf("RevertAgentAnnotations() error = %v", err)
	}
	if got := strings.Join(listedPatterns(t, handler), ", "); got != "anonymous noise, session noise" {
		t.Fatalf("filters after undoing run-1 = %s, want the filters without run-1", got)
	}
}

// remove_exclusion_filter removes an agent's filter, but refuses with a tool
// error one the analyst saved or one whose origin was not recorded, which
// counts as the analyst's: hiding evidence is the analyst's call.
func TestRemoveExclusionFilterRefusesTheAnalystsFilters(t *testing.T) {
	handler := newContractHandler(t)
	analystID, _, err := handler.annotations.AddExclusionFilter("analyst noise", "entity")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(handler.caseDir, "annotations.sqlite")+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	inserted, err := db.Exec("INSERT INTO exclusion_filters (pattern, filter_type) VALUES ('legacy noise', 'entity')")
	if err != nil {
		t.Fatalf("save a filter without an origin: %v", err)
	}
	legacyID, err := inserted.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	added := dispatchTool(t, handler, "add_exclusion_filter", map[string]any{"pattern": "agent noise"})
	if added.IsError || added.RPCError != "" {
		t.Fatalf("add_exclusion_filter failed: %#v", added)
	}
	agentID := decodeJSONObject(t, added.Text)["id"]

	for _, refusal := range []struct {
		id     int64
		origin string
		says   string
	}{
		{analystID, "analyst", "saved by the analyst"},
		{legacyID, "unknown", "origin was not recorded"},
	} {
		result := dispatchTool(t, handler, "remove_exclusion_filter", map[string]any{"id": refusal.id})
		if !result.IsError || result.RPCError != "" {
			t.Fatalf("remove_exclusion_filter of the %s filter = %#v, want a tool error", refusal.origin, result)
		}
		reply := decodeJSONObject(t, result.Text)
		assertJSONSubset(t, "remove_exclusion_filter", reply, map[string]any{"id": float64(refusal.id), "origin": refusal.origin})
		if message, _ := reply["error"].(string); !strings.Contains(message, refusal.says) {
			t.Errorf("refusal of the %s filter = %q, want it to say %q", refusal.origin, message, refusal.says)
		}
	}
	removeTool(t, handler, "remove_exclusion_filter", map[string]any{"id": agentID}, removedReply)
	if got := strings.Join(listedPatterns(t, handler), ", "); got != "analyst noise, legacy noise" {
		t.Fatalf("filters = %s, want the analyst's and the legacy filter kept", got)
	}
}
