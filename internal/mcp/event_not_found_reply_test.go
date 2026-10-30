package mcp

import (
	"encoding/json"
	"testing"
)

// TestFollowUpReadToolsReplyEventNotFound pins the reply that the agent
// engine's MCP client maps to mcpclient.ErrEventNotFound: each read tool that
// the engine runs as a model follow-up answers an unknown event with the
// error "Event not found", so the engine skips the follow-up instead of
// retrying it.
func TestFollowUpReadToolsReplyEventNotFound(t *testing.T) {
	handler := newContractHandler(t)
	const missingID = "0000000000000000" // well-formed, matches no event

	for _, tool := range []string{"get_event", "get_events_around_time", "find_related_events", "get_log_line_neighborhood"} {
		result := dispatchTool(t, handler, tool, map[string]any{"event_id": missingID})
		var reply struct {
			Error   string `json:"error"`
			EventID string `json:"event_id"`
		}
		if !result.IsError || json.Unmarshal([]byte(result.Text), &reply) != nil {
			t.Fatalf("%s(missing event) = %#v, want a JSON tool error", tool, result)
		}
		if reply.Error != "Event not found" || reply.EventID != missingID {
			t.Fatalf("%s(missing event) error = %q for %q, want \"Event not found\" for %q", tool, reply.Error, reply.EventID, missingID)
		}
	}
}
