package mcp

import "testing"

// Adding a pattern that is already saved changes nothing. The reply names the
// saved filter's ID and says that this call did not create it, so a client
// does not remove the existing filter to undo its own no-op.
func TestAddExclusionFilterReportsAnExistingFilter(t *testing.T) {
	handler := newContractHandler(t)
	add := func(arguments map[string]any, want map[string]any) map[string]any {
		t.Helper()
		result := dispatchTool(t, handler, "add_exclusion_filter", arguments)
		if result.IsError || result.RPCError != "" {
			t.Fatalf("add_exclusion_filter %v failed: %#v", arguments, result)
		}
		decoded := decodeJSONObject(t, result.Text)
		assertJSONSubset(t, "add_exclusion_filter", decoded, want)
		return decoded
	}

	first := add(map[string]any{"pattern": "*.tmp"}, map[string]any{
		"success": true, "pattern": "*.tmp", "filter_type": "entity", "created": true,
	})
	add(map[string]any{"pattern": "*.log", "filter_type": "path"}, map[string]any{"created": true})
	add(map[string]any{"pattern": "*.tmp", "filter_type": "path"}, map[string]any{
		"success": true, "id": first["id"], "pattern": "*.tmp", "created": false,
	})

	listed := decodeJSONObject(t, dispatchTool(t, handler, "list_exclusion_filters", nil).Text)
	assertJSONSubset(t, "list_exclusion_filters", listed, map[string]any{"count": 2.0})
}
