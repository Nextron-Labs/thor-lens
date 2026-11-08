package server

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

func createSelection(t *testing.T, routes http.Handler, name string) int64 {
	t.Helper()
	var created struct {
		ID int64 `json:"id"`
	}
	requireRouteOK(t, routes, http.MethodPost, "/api/selections", `{"name":"`+name+`"}`, &created)
	if created.ID <= 0 {
		t.Fatalf("create selection %q: id = %d, want a positive id", name, created.ID)
	}
	return created.ID
}

// requireSelectionEvents expects the selection to hold exactly want, in any
// order.
func requireSelectionEvents(t *testing.T, routes http.Handler, selectionID int64, want ...string) {
	t.Helper()
	var got []string
	requireRouteOK(t, routes, http.MethodGet, "/api/selections/"+strconv.FormatInt(selectionID, 10)+"/events", "", &got)
	slices.Sort(got)
	want = slices.Clone(want)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("selection %d events = %q, want %q", selectionID, got, want)
	}
}

func TestSelectionRoutesCreateListAndChangeSelections(t *testing.T) {
	_, routes, ids := newRouteTestServer(t)

	var listed []storage.Selection
	requireRouteOK(t, routes, http.MethodGet, "/api/selections", "", &listed)
	if len(listed) != 0 {
		t.Fatalf("selections of a new case = %#v, want none", listed)
	}

	first := createSelection(t, routes, " triage ")
	second := createSelection(t, routes, "persistence")
	if first == second {
		t.Fatalf("both selections got id %d", first)
	}
	requireRouteOK(t, routes, http.MethodGet, "/api/selections", "", &listed)
	names := map[int64]string{}
	for _, selection := range listed {
		if selection.CreatedAt.IsZero() {
			t.Fatalf("selection %#v has no creation time", selection)
		}
		names[selection.ID] = selection.Name
	}
	if len(listed) != 2 || names[first] != "triage" || names[second] != "persistence" {
		t.Fatalf("selections = %#v, want triage (trimmed) and persistence", listed)
	}

	requireSelectionEvents(t, routes, first)
	firstEvents := "/api/selections/" + strconv.FormatInt(first, 10) + "/events"
	var status map[string]string
	requireRouteOK(t, routes, http.MethodPost, firstEvents, `{"event_id":"`+ids[0]+`"}`, &status)
	if status["status"] != "ok" {
		t.Fatalf("add = %v, want status ok", status)
	}
	requireRouteOK(t, routes, http.MethodPost, firstEvents, `{"event_id":"`+ids[1]+`"}`, nil)
	// Adding an event twice keeps one entry.
	requireRouteOK(t, routes, http.MethodPost, firstEvents, `{"event_id":"`+ids[0]+`"}`, nil)
	requireSelectionEvents(t, routes, first, ids[0], ids[1])
	requireSelectionEvents(t, routes, second)

	requireRouteOK(t, routes, http.MethodDelete, firstEvents+"/"+ids[0], "", &status)
	if status["status"] != "ok" {
		t.Fatalf("remove = %v, want status ok", status)
	}
	requireSelectionEvents(t, routes, first, ids[1])
	// Removing an event the selection does not hold succeeds and changes nothing.
	requireRouteOK(t, routes, http.MethodDelete, firstEvents+"/"+ids[2], "", nil)
	requireSelectionEvents(t, routes, first, ids[1])
}

func TestCreateSelectionValidatesTheName(t *testing.T) {
	_, routes, _ := newRouteTestServer(t)
	createSelection(t, routes, strings.Repeat("n", 128))
	for _, test := range []struct{ name, body, message string }{
		{"missing name", `{}`, "Selection name must be between 1 and 128 characters"},
		{"blank name", `{"name":"   "}`, "Selection name must be between 1 and 128 characters"},
		{"129 characters", `{"name":"` + strings.Repeat("n", 129) + `"}`, "Selection name must be between 1 and 128 characters"},
		{"unknown field", `{"name":"x","color":"red"}`, "Invalid request body"},
		{"malformed JSON", `{"name":`, "Invalid request body"},
	} {
		t.Run(test.name, func(t *testing.T) {
			requireRouteError(t, routes, http.MethodPost, "/api/selections", test.body, http.StatusBadRequest, test.message)
		})
	}
	var listed []storage.Selection
	requireRouteOK(t, routes, http.MethodGet, "/api/selections", "", &listed)
	if len(listed) != 1 {
		t.Fatalf("selections = %#v, want only the valid one", listed)
	}
}

// A name that is taken, also before it is trimmed, is a conflict that names the
// selection holding it, and creates nothing. A store that fails is not a
// conflict.
func TestCreateSelectionAnswersATakenNameWithAConflict(t *testing.T) {
	handler, routes, _ := newRouteTestServer(t)
	first := createSelection(t, routes, "focus")
	message := fmt.Sprintf("A selection named 'focus' already exists with ID %d; add events to it or choose another name", first)
	for _, body := range []string{`{"name":"focus"}`, `{"name":"  focus  "}`} {
		requireRouteError(t, routes, http.MethodPost, "/api/selections", body, http.StatusConflict, message)
	}
	var listed []storage.Selection
	requireRouteOK(t, routes, http.MethodGet, "/api/selections", "", &listed)
	if len(listed) != 1 || listed[0].ID != first {
		t.Fatalf("selections = %#v, want only selection %d", listed, first)
	}

	if err := handler.annotations.Close(); err != nil {
		t.Fatal(err)
	}
	if failed := routeResponse(t, routes, http.MethodPost, "/api/selections", `{"name":"other"}`); failed.Code != http.StatusInternalServerError {
		t.Fatalf("closed store: status = %d, want 500: %s", failed.Code, failed.Body.String())
	}
}

// A selection ID that is not a positive integer is a bad request and an
// unknown one is not found, checked before the event. The event must exist.
func TestSelectionEventRoutesRejectInvalidAndUnknownIDs(t *testing.T) {
	_, routes, ids := newRouteTestServer(t)
	selectionID := createSelection(t, routes, "triage")
	events := "/api/selections/" + strconv.FormatInt(selectionID, 10) + "/events"
	add := `{"event_id":"` + ids[0] + `"}`
	for _, test := range []struct {
		name, method, target, body string
		status                     int
		message                    string
	}{
		{"list with a word as ID", http.MethodGet, "/api/selections/first/events", "", http.StatusBadRequest, "invalid selection ID"},
		{"list with zero ID", http.MethodGet, "/api/selections/0/events", "", http.StatusBadRequest, "invalid selection ID"},
		{"list unknown selection", http.MethodGet, "/api/selections/999/events", "", http.StatusNotFound, "selection not found"},
		{"add with negative ID", http.MethodPost, "/api/selections/-1/events", add, http.StatusBadRequest, "invalid selection ID"},
		{"add to unknown selection", http.MethodPost, "/api/selections/999/events", add, http.StatusNotFound, "selection not found"},
		{"add without event", http.MethodPost, events, `{}`, http.StatusBadRequest, "invalid event ID"},
		{"add invalid event", http.MethodPost, events, `{"event_id":"nope"}`, http.StatusBadRequest, "invalid event ID"},
		{"add unknown event", http.MethodPost, events, `{"event_id":"` + unknownEventID + `"}`, http.StatusNotFound, "event not found"},
		{"add unknown field", http.MethodPost, events, `{"event":"` + ids[0] + `"}`, http.StatusBadRequest, "Invalid request body"},
		{"remove with a word as ID", http.MethodDelete, "/api/selections/first/events/" + ids[0], "", http.StatusBadRequest, "invalid selection ID"},
		{"remove from unknown selection", http.MethodDelete, "/api/selections/999/events/" + ids[0], "", http.StatusNotFound, "selection not found"},
		{"remove invalid event", http.MethodDelete, events + "/nope", "", http.StatusBadRequest, "invalid event ID"},
		{"remove unknown event", http.MethodDelete, events + "/" + unknownEventID, "", http.StatusNotFound, "event not found"},
	} {
		t.Run(test.name, func(t *testing.T) {
			requireRouteError(t, routes, test.method, test.target, test.body, test.status, test.message)
		})
	}
	requireSelectionEvents(t, routes, selectionID)
}

// Both export routes are registered but not implemented: they answer 501
// without looking at the request.
func TestExportRoutesAreNotImplemented(t *testing.T) {
	_, routes, _ := newRouteTestServer(t)
	selection := strconv.FormatInt(createSelection(t, routes, "triage"), 10)
	for _, target := range []string{"/api/export/selection/" + selection, "/api/export/selection/999", "/api/export/query"} {
		t.Run(target, func(t *testing.T) {
			requireRouteError(t, routes, http.MethodPost, target, `{}`, http.StatusNotImplemented, "Export not yet implemented")
		})
	}
}
