package mcp

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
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

// TestBuiltInClientReportsAnUnknownEventAsErrEventNotFound sends the real
// client's calls to the real handler, so the client's match cannot drift from
// the replies. An unknown event is ErrEventNotFound from the read tools and from
// the tools that check the ID first, whose longer reply says how to get a valid
// one. Any other refusal says nothing about the event.
func TestBuiltInClientReportsAnUnknownEventAsErrEventNotFound(t *testing.T) {
	fixture := newArgumentFixture(t)
	endpoint := httptest.NewServer(fixture.handler.ServeHTTP())
	defer endpoint.Close()
	client := mcpclient.NewClient(endpoint.URL)
	ctx := t.Context()
	selection, err := fixture.handler.annotations.CreateSelection("focus")
	if err != nil {
		t.Fatal(err)
	}
	const missingID = "0000000000000000" // well-formed, matches no event
	callTool := func(tool string, arguments map[string]any) error {
		_, err := client.CallTool(ctx, tool, arguments)
		return err
	}
	bundle := func(eventID string, evidence ...string) error {
		return client.ApplyAgentAnnotationBundle(ctx, eventID, []string{"linked"}, "Same source log.", false, "", mcpclient.AnnotationProvenance{
			RunID: "run-1", ScenarioID: "scenario-1", SeedEventID: fixture.backdoor, ParentEventID: fixture.backdoor,
			Relationship: "same directory", RelationType: "same_entity", EvidenceEventIDs: evidence,
			CandidateFamily: "payload", Severity: "high", Disposition: "suspicious", GateVersion: "score-shadow-v1", Reason: "verified",
		})
	}

	tests := []struct {
		name string
		call func() error
		want bool
	}{
		{name: "get_event", call: func() error { _, err := client.GetEvent(ctx, missingID); return err }, want: true},
		{name: "get_events_around_time", call: func() error { _, err := client.GetEventsAroundTime(ctx, missingID, 30); return err }, want: true},
		{name: "add_tag", call: func() error { return client.AddTag(ctx, missingID, "reviewed", "") }, want: true},
		{name: "add_comment", call: func() error { return client.AddComment(ctx, missingID, "Checked.") }, want: true},
		{name: "set_bookmark", call: func() error { return client.SetBookmark(ctx, missingID, true) }, want: true},
		{name: "apply_agent_annotation_bundle", call: func() error { return bundle(missingID, fixture.evil, fixture.backdoor) }, want: true},
		{name: "add_to_selection", call: func() error {
			return callTool("add_to_selection", map[string]any{"selection_id": selection, "event_id": missingID})
		}, want: true},
		{name: "get_event_statistics pivot", call: func() error {
			return callTool("get_event_statistics", map[string]any{"event_id": missingID})
		}, want: true},
		{name: "malformed event ID", call: func() error { return client.AddTag(ctx, "bogus", "reviewed", "") }},
		{name: "unknown evidence event", call: func() error { return bundle(fixture.evil, fixture.backdoor, missingID) }},
		{name: "unknown selection", call: func() error {
			return callTool("add_to_selection", map[string]any{"selection_id": selection + 1, "event_id": fixture.evil})
		}},
	}
	for _, test := range tests {
		err := test.call()
		if err == nil {
			t.Errorf("%s: the call succeeded, want a refusal", test.name)
			continue
		}
		if got := errors.Is(err, mcpclient.ErrEventNotFound); got != test.want {
			t.Errorf("%s: errors.Is(%v, ErrEventNotFound) = %t, want %t", test.name, err, got, test.want)
		}
	}

	// A check that failed says nothing about the event either.
	if err := fixture.handler.query.Close(); err != nil {
		t.Fatal(err)
	}
	if err := client.AddTag(ctx, missingID, "reviewed", ""); err == nil || errors.Is(err, mcpclient.ErrEventNotFound) {
		t.Errorf("add_tag on a closed evidence store: err = %v, want a failure that is not ErrEventNotFound", err)
	}
}
