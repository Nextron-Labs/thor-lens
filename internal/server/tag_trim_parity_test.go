package server

import (
	"net/http"
	"net/url"
	"slices"
	"testing"
)

// The web API and MCP store a tag without the blanks around it. Removing a tag
// and finding events by tag must trim it the same way, through either path;
// otherwise a client that adds " x " cannot remove or find what it just added
// with the same spelling.
func TestTagRemovalAndLookupTrimTheTagLikeAdding(t *testing.T) {
	service, agent := newExclusionParityService(t)
	events := visibleEventIDs(t, service)
	agentEvent, analystEvent := events[0], events[1]
	const agentSpelling, analystSpelling = " \tagent-spaced\n", "  analyst-spaced  "

	if !mcpToolSucceeds(t, agent, "add_tag", map[string]any{"event_id": agentEvent, "tag": agentSpelling}) {
		t.Fatalf("add_tag %q failed", agentSpelling)
	}
	if response := webRequest(t, service.Config.Handler, http.MethodPost, "/api/event/"+analystEvent+"/tags",
		map[string]string{"tag": analystSpelling}); response.Code != http.StatusOK {
		t.Fatalf("POST tag %q = %d: %s", analystSpelling, response.Code, response.Body)
	}
	if got := eventTags(t, service, agentEvent, "agent"); !slices.Equal(got, []string{"agent-spaced"}) {
		t.Fatalf("agent tags after add_tag = %q, want [agent-spaced]", got)
	}
	if got := eventTags(t, service, analystEvent, "human"); !slices.Equal(got, []string{"analyst-spaced"}) {
		t.Fatalf("analyst tags after POST = %q, want [analyst-spaced]", got)
	}

	for _, added := range []struct{ by, spelling, eventID string }{
		{"add_tag", agentSpelling, agentEvent},
		{"POST /api/event/{id}/tags", analystSpelling, analystEvent},
	} {
		want := []string{added.eventID}
		var mcpPage, webPage eventPageIDs
		callMCPTool(t, agent, "get_events_by_tags", map[string]any{"tags": []any{added.spelling}}, &mcpPage)
		if !slices.Equal(mcpPage.ids(), want) {
			t.Errorf("get_events_by_tags %q after %s = %v, want %v", added.spelling, added.by, mcpPage.ids(), want)
		}
		getWebJSON(t, service, "/api/events?limit=100&tag="+url.QueryEscape(added.spelling), &webPage)
		if !slices.Equal(webPage.ids(), want) {
			t.Errorf("GET /api/events?tag=%q after %s = %v, want %v", added.spelling, added.by, webPage.ids(), want)
		}
	}

	var removal struct {
		Removed bool   `json:"removed"`
		Status  string `json:"status"`
		Tag     string `json:"tag"`
	}
	callMCPTool(t, agent, "remove_tag", map[string]any{"event_id": agentEvent, "tag": agentSpelling}, &removal)
	if !removal.Removed || removal.Status != "removed" || removal.Tag != "agent-spaced" {
		t.Errorf("remove_tag %q = removed %v, status %q, tag %q; want removed true, status removed, tag agent-spaced",
			agentSpelling, removal.Removed, removal.Status, removal.Tag)
	}
	if got := eventTags(t, service, agentEvent, "agent"); len(got) != 0 {
		t.Errorf("agent tags after remove_tag %q = %q, want none", agentSpelling, got)
	}

	path := "/api/event/" + analystEvent + "/tags/" + url.PathEscape(analystSpelling)
	if response := routeResponse(t, service.Config.Handler, http.MethodDelete, path, ""); response.Code != http.StatusOK {
		t.Errorf("DELETE %s = %d: %s", path, response.Code, response.Body)
	}
	if got := eventTags(t, service, analystEvent, "human"); len(got) != 0 {
		t.Errorf("analyst tags after DELETE %q = %q, want none", analystSpelling, got)
	}
}
