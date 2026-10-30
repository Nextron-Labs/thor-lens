package server

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// A JSON body larger than maxRequestBodyBytes is refused with 413 on every
// route that reads one. It may be well formed, so the 400 of a malformed body
// would send the client looking for a mistake that is not there.
func TestOversizedRequestBodiesAnswer413(t *testing.T) {
	const message = "Request body must not exceed 1048576 bytes"
	oversized := `{"label":"` + strings.Repeat("a", maxRequestBodyBytes) + `"}`

	t.Run("case routes", func(t *testing.T) {
		_, routes, ids := newRouteTestServer(t)
		event := "/api/event/" + ids[0]
		selection := "/api/selections/" + strconv.FormatInt(createSelection(t, routes, "triage"), 10)
		for _, route := range []struct{ method, target string }{
			{http.MethodPost, event + "/tags"},
			{http.MethodPut, event + "/case-disposition"},
			{http.MethodPost, event + "/comments"},
			{http.MethodPut, event + "/bookmark"},
			{http.MethodPost, "/api/selections"},
			{http.MethodPost, selection + "/events"},
			{http.MethodPost, "/api/config"},
			{http.MethodPost, "/api/exclusion-filters"},
		} {
			t.Run(route.method+" "+route.target, func(t *testing.T) {
				// Not requireRouteError: its failure message would quote the
				// megabyte body.
				response := routeResponse(t, routes, route.method, route.target, oversized)
				requireAgentError(t, route.target, response, http.StatusRequestEntityTooLarge)
				if !strings.Contains(response.Body.String(), message) {
					t.Errorf("%s: body = %s, want %q", route.target, response.Body.String(), message)
				}
			})
		}
	})

	t.Run("agent routes", func(t *testing.T) {
		handler := &APIHandler{agentService: &AgentService{}}
		for _, route := range []struct {
			name           string
			handle         http.HandlerFunc
			method, target string
		}{
			{"start a run", handler.HandleStartAgentRun, http.MethodPost, "/api/agents/runs"},
			{"start a batch", handler.HandleStartBatchAgentRuns, http.MethodPost, "/api/agents/runs/batch"},
			{"save the configuration", handler.HandleSaveAgentConfig, http.MethodPost, "/api/agents/config"},
			{"save a scenario", handler.HandleSaveScenario, http.MethodPut, "/api/agents/scenarios/content?path=mission.yaml"},
		} {
			t.Run(route.name, func(t *testing.T) {
				response := serveAgentRequest(route.handle, route.method, route.target, "", oversized)
				requireAgentError(t, route.name, response, http.StatusRequestEntityTooLarge)
				if !strings.Contains(response.Body.String(), message) {
					t.Errorf("%s: body = %s, want %q", route.name, response.Body.String(), message)
				}
			})
		}
	})
}
