package server

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

func listExclusionFilters(t *testing.T, routes http.Handler) []storage.ExclusionFilter {
	t.Helper()
	var filters []storage.ExclusionFilter
	requireRouteOK(t, routes, http.MethodGet, "/api/exclusion-filters", "", &filters)
	return filters
}

func addExclusionFilter(t *testing.T, routes http.Handler, body string) int64 {
	t.Helper()
	var added struct {
		ID      int64 `json:"id"`
		Created bool  `json:"created"`
	}
	requireRouteOK(t, routes, http.MethodPost, "/api/exclusion-filters", body, &added)
	if added.ID <= 0 || !added.Created {
		t.Fatalf("POST %s = %+v, want a new filter", body, added)
	}
	return added.ID
}

// listedEventIDs returns the IDs /api/events lists and the total it reports.
func listedEventIDs(t *testing.T, routes http.Handler) ([]string, int64) {
	t.Helper()
	var page struct {
		Total  int64 `json:"total"`
		Events []struct {
			EventID string `json:"event_id"`
		} `json:"events"`
	}
	requireRouteOK(t, routes, http.MethodGet, "/api/events?limit=100", "", &page)
	ids := make([]string, 0, len(page.Events))
	for _, event := range page.Events {
		ids = append(ids, event.EventID)
	}
	return ids, page.Total
}

// A saved filter hides the events it matches from /api/events until it is
// removed again.
func TestExclusionFilterRoutesAddListAndRemoveFilters(t *testing.T) {
	_, routes, ids := newRouteTestServer(t)
	recorder := routeResponse(t, routes, http.MethodGet, "/api/exclusion-filters", "")
	if body := strings.TrimSpace(recorder.Body.String()); recorder.Code != http.StatusOK || body != "[]" {
		t.Fatalf("GET /api/exclusion-filters of a new case = %d %s, want 200 []", recorder.Code, body)
	}

	// file-1.exe is the second event in timeline order.
	hidden := addExclusionFilter(t, routes, `{"pattern":" file-1.exe ","filter_type":" path "}`)
	other := addExclusionFilter(t, routes, `{"pattern":"no-such-file"}`)
	filters := listExclusionFilters(t, routes)
	byID := map[int64]storage.ExclusionFilter{}
	for _, filter := range filters {
		byID[filter.ID] = filter
	}
	if len(filters) != 2 || byID[hidden].Pattern != "file-1.exe" || byID[hidden].FilterType != "path" ||
		byID[other].Pattern != "no-such-file" || byID[other].FilterType != "entity" || byID[hidden].CreatedAt.IsZero() {
		t.Fatalf("filters = %#v, want the trimmed path filter and an entity filter by default", filters)
	}
	listed, total := listedEventIDs(t, routes)
	if total != 2 || slices.Contains(listed, ids[1]) {
		t.Fatalf("events with the filter = %q (total %d), want all but %s", listed, total, ids[1])
	}

	var status map[string]string
	requireRouteOK(t, routes, http.MethodDelete, "/api/exclusion-filters/"+strconv.FormatInt(hidden, 10), "", &status)
	if status["status"] != "ok" {
		t.Fatalf("DELETE = %v, want status ok", status)
	}
	if filters := listExclusionFilters(t, routes); len(filters) != 1 || filters[0].ID != other {
		t.Fatalf("filters after removal = %#v, want only %d", filters, other)
	}
	if listed, total := listedEventIDs(t, routes); total != 3 || len(listed) != 3 {
		t.Fatalf("events after removal = %q (total %d), want all three", listed, total)
	}

	// Removing an ID that names no filter succeeds and changes nothing.
	requireRouteOK(t, routes, http.MethodDelete, "/api/exclusion-filters/"+strconv.FormatInt(hidden, 10), "", nil)
	requireRouteOK(t, routes, http.MethodDelete, "/api/exclusion-filters/999", "", nil)
	if filters := listExclusionFilters(t, routes); len(filters) != 1 {
		t.Fatalf("filters = %#v, want %d to remain", filters, other)
	}
}

// The pattern is trimmed and must have 1 to 1000 bytes; the message for a
// pattern that is too long is the one for a missing pattern.
func TestAddExclusionFilterValidatesTheRequest(t *testing.T) {
	_, routes, _ := newRouteTestServer(t)
	addExclusionFilter(t, routes, `{"pattern":"`+strings.Repeat("p", 1000)+`"}`)
	for _, test := range []struct{ name, body, message string }{
		{"missing pattern", `{}`, "Pattern is required"},
		{"blank pattern", `{"pattern":"   "}`, "Pattern is required"},
		{"1001 characters", `{"pattern":"` + strings.Repeat("q", 1001) + `"}`, "Pattern is required"},
		{"unknown filter type", `{"pattern":"x","filter_type":"regex"}`, "Filter type must be entity or path"},
		{"unknown field", `{"pattern":"x","scope":"all"}`, "Invalid request body"},
		{"malformed JSON", `{"pattern":`, "Invalid request body"},
	} {
		t.Run(test.name, func(t *testing.T) {
			requireRouteError(t, routes, http.MethodPost, "/api/exclusion-filters", test.body, http.StatusBadRequest, test.message)
		})
	}
	if filters := listExclusionFilters(t, routes); len(filters) != 1 {
		t.Fatalf("filters = %#v, want only the valid one", filters)
	}
}

func TestRemoveExclusionFilterRejectsANonNumericID(t *testing.T) {
	_, routes, _ := newRouteTestServer(t)
	requireRouteError(t, routes, http.MethodDelete, "/api/exclusion-filters/first", "", http.StatusBadRequest, "Invalid ID")
}
