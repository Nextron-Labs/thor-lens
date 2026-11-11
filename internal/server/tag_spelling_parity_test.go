package server

import (
	"net/http"
	"slices"
	"testing"
)

// An analyst's tag keeps the spelling typed in the web UI, so the inspector's
// Undo removes it by that name. An agent's tag, written through the MCP tools,
// is stored in its canonical form, so that the spellings agents produce for
// one finding are one tag.
func TestAnalystTagsKeepTheirSpellingAndAgentTagsAreCanonical(t *testing.T) {
	service, agent := newExclusionParityService(t)
	eventID := visibleEventIDs(t, service)[0]

	if response := webRequest(t, service.Config.Handler, http.MethodPost, "/api/event/"+eventID+"/tags", map[string]string{"tag": " Cobalt Strike "}); response.Code != http.StatusOK {
		t.Fatalf("POST tag: status %d: %s", response.Code, response.Body.String())
	}
	if !mcpToolSucceeds(t, agent, "add_tag", map[string]any{"event_id": eventID, "tag": " Cobalt Strike "}) {
		t.Fatal("add_tag failed")
	}
	if got := eventTags(t, service, eventID, "human"); !slices.Equal(got, []string{"Cobalt Strike"}) {
		t.Errorf("analyst tags = %q, want the typed Cobalt Strike", got)
	}
	if got := eventTags(t, service, eventID, "agent"); !slices.Equal(got, []string{"cobalt-strike"}) {
		t.Errorf("agent tags = %q, want cobalt-strike", got)
	}
}
