package server

import (
	"strings"
	"testing"
)

// A filter saved in the web UI is the analyst's: it records origin analyst
// and client web, and an MCP client cannot remove it. A filter saved over MCP
// records origin agent. /api/app-state, which every open tab
// polls, carries a version of the saved set that changes with every add and
// removal, from either side.
func TestExclusionFilterOriginsAcrossTheWebUIAndMCP(t *testing.T) {
	service, client := newExclusionParityService(t)
	version := func() string {
		t.Helper()
		var state map[string]any
		getWebJSON(t, service, "/api/app-state", &state)
		version, _ := state["exclusion_filters_version"].(string)
		if version == "" {
			t.Fatalf("app-state = %v, want an exclusion_filters_version", state)
		}
		return version
	}
	filters := func() map[string]map[string]any {
		t.Helper()
		var listed []map[string]any
		getWebJSON(t, service, "/api/exclusion-filters", &listed)
		byPattern := make(map[string]map[string]any, len(listed))
		for _, filter := range listed {
			pattern, _ := filter["pattern"].(string)
			delete(filter, "created_at")
			byPattern[pattern] = filter
		}
		return byPattern
	}
	requireFilter := func(pattern string, want map[string]any) {
		t.Helper()
		got := filters()[pattern]
		for key, value := range want {
			if got[key] != value {
				t.Fatalf("filter %q = %v, want %s %v", pattern, got, key, value)
			}
		}
		for _, absent := range []string{"client", "run_id", "scenario_id"} {
			if _, wanted := want[absent]; !wanted && got[absent] != nil {
				t.Fatalf("filter %q = %v, want no %s", pattern, got, absent)
			}
		}
	}

	initial := version()
	requireFilter("System32", map[string]any{"origin": "analyst", "client": "web"})
	analystID := filters()["System32"]["id"]
	_, err := client.CallTool(t.Context(), "remove_exclusion_filter", map[string]any{"id": analystID})
	if err == nil || !strings.Contains(err.Error(), "saved by the analyst") {
		t.Fatalf("remove_exclusion_filter of the analyst's filter error = %v, want a refusal", err)
	}
	if _, kept := filters()["System32"]; !kept || version() != initial {
		t.Fatalf("the analyst's filter changed after a refused removal: %v", filters())
	}

	var added struct {
		ID int64 `json:"id"`
	}
	// The MCP tests cover the run provenance a filter records.
	callMCPTool(t, client, "add_exclusion_filter", map[string]any{"pattern": "evil.exe -run", "confirm": true}, &added)
	afterAdd := version()
	if afterAdd == initial {
		t.Fatalf("exclusion_filters_version stayed %q after an MCP client added a filter", afterAdd)
	}
	// A Streamable HTTP session remembers the client name its initialize
	// gave, so the filter records it although mcp-go runs stateless.
	requireFilter("evil.exe -run", map[string]any{"origin": "agent", "client": "thor-lens-agents"})

	var removed map[string]any
	callMCPTool(t, client, "remove_exclusion_filter", map[string]any{"id": added.ID}, &removed)
	if removed["removed"] != true {
		t.Fatalf("remove_exclusion_filter of the agent's filter = %v", removed)
	}
	// The version names the saved set: the same set has the same version.
	if afterRemove := version(); afterRemove == afterAdd || afterRemove != initial {
		t.Fatalf("exclusion_filters_version = %q after the removal, want %q again, not %q", afterRemove, initial, afterAdd)
	}
}
