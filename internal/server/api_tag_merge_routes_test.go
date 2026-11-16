package server

import (
	"fmt"
	"maps"
	"net/http"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// POST /api/tags/merge gives the chosen tags one name, the analysts' and the
// agents' alike, and POST /api/tags/merge/{id}/undo reverts it.

func requireTagCounts(t *testing.T, routes http.Handler, what string, want map[string]int64) {
	t.Helper()
	var counts map[string]int64
	requireRouteOK(t, routes, http.MethodGet, "/api/tags", "", &counts)
	if !maps.Equal(counts, want) {
		t.Fatalf("%s: GET /api/tags = %v, want %v", what, counts, want)
	}
}

func TestTagMergeRoutesMergeAndUndo(t *testing.T) {
	handler, routes, ids := newRouteTestServer(t)
	addTestTags(t, handler, ids[0], storage.AnnotationCategoryHuman, "Persistence", "persistence")
	addTestTags(t, handler, ids[1], storage.AnnotationCategoryHuman, "persistence-mechanism")
	addTestTags(t, handler, ids[1], storage.AnnotationCategoryAgent, "persistence")
	addTestTags(t, handler, ids[2], storage.AnnotationCategoryAgent, "Persistence")
	before := map[string]int64{"Persistence": 2, "persistence": 2, "persistence-mechanism": 1}
	requireTagCounts(t, routes, "before the merge", before)

	var merge struct {
		ID        int64    `json:"merge_id"`
		Target    string   `json:"target"`
		Sources   []string `json:"sources"`
		Human     int      `json:"human"`
		Agent     int      `json:"agent"`
		Collapsed int      `json:"collapsed"`
	}
	requireRouteOK(t, routes, http.MethodPost, "/api/tags/merge",
		`{"sources":["Persistence","persistence-mechanism"],"target":" persistence "}`, &merge)
	if merge.ID <= 0 || merge.Target != "persistence" || fmt.Sprint(merge.Sources) != "[Persistence persistence-mechanism]" ||
		merge.Human != 2 || merge.Agent != 1 || merge.Collapsed != 1 {
		t.Fatalf("POST /api/tags/merge = %+v, want an ID, target persistence, both sources, 2 human and 1 agent tags, 1 collapsed", merge)
	}
	requireTagCounts(t, routes, "after the merge", map[string]int64{"persistence": 3})
	requireEventTags(t, routes, ids[0], "human:persistence")
	requireEventTags(t, routes, ids[1], "agent:persistence", "human:persistence")
	requireEventTags(t, routes, ids[2], "agent:persistence")

	undo := fmt.Sprintf("/api/tags/merge/%d/undo", merge.ID)
	var status map[string]string
	requireRouteOK(t, routes, http.MethodPost, undo, "", &status)
	if status["status"] != "ok" {
		t.Fatalf("POST %s = %v, want status ok", undo, status)
	}
	requireTagCounts(t, routes, "after Undo", before)
	requireEventTags(t, routes, ids[0], "human:Persistence", "human:persistence")
	requireRouteError(t, routes, http.MethodPost, undo, "", http.StatusNotFound, "Tag merge not found or already undone")
}

func TestTagMergeRoutesRefuseInvalidRequests(t *testing.T) {
	handler, routes, ids := newRouteTestServer(t)
	addTestTags(t, handler, ids[0], storage.AnnotationCategoryHuman, "alpha")
	for _, test := range []struct {
		body    string
		status  int
		message string
	}{
		{`{"sources":["alpha"],"target":"  "}`, http.StatusBadRequest, fmt.Sprintf("Tag must be between 1 and %d characters", storage.MaxTagBytes)},
		{`{"sources":["alpha"],"target":".."}`, http.StatusBadRequest, "Tag must not consist only of dots"},
		{`{"sources":[],"target":"beta"}`, http.StatusBadRequest, "Choose at least one tag other than the target"},
		{`{"sources":["alpha"],"target":"alpha"}`, http.StatusBadRequest, "Choose at least one tag other than the target"},
		{`{"sources":["alpha"],"target":"case:not-relevant"}`, http.StatusBadRequest, storage.ErrReservedCaseDispositionTag.Error()},
		{`{"sources":["alpha","missing"],"target":"beta"}`, http.StatusNotFound, "Tag not found: missing"},
		{`{"sources":"alpha","target":"beta"}`, http.StatusBadRequest, "Invalid request body"},
	} {
		requireRouteError(t, routes, http.MethodPost, "/api/tags/merge", test.body, test.status, test.message)
	}
	requireEventTags(t, routes, ids[0], "human:alpha")

	requireRouteError(t, routes, http.MethodPost, "/api/tags/merge/abc/undo", "", http.StatusBadRequest, "invalid merge ID")
	requireRouteError(t, routes, http.MethodPost, "/api/tags/merge/0/undo", "", http.StatusBadRequest, "invalid merge ID")
	requireRouteError(t, routes, http.MethodPost, "/api/tags/merge/99/undo", "", http.StatusNotFound, "Tag merge not found or already undone")
}

// The merge and its Undo change the case, so the request guard asks for the
// web UI's header and, with a body, JSON.
func TestTagMergeRoutesRequireTheRequestHeaderAndJSON(t *testing.T) {
	service := startGuardTestService(t, 0, nil)
	merge := service.webURL + "/api/tags/merge"
	body := `{"sources":["missing"],"target":"beta"}`

	refused := sendGuardRequest(t, http.MethodPost, merge, body, func(request *http.Request) {
		request.Header.Set("Content-Type", "application/json")
	})
	requireJSONError(t, "POST /api/tags/merge without the header", refused, http.StatusForbidden)
	text := sendGuardRequest(t, http.MethodPost, merge, body, func(request *http.Request) {
		request.Header.Set("Content-Type", "text/plain")
		request.Header.Set(setupRequestHeader, "1")
	})
	requireJSONError(t, "POST /api/tags/merge with a text body", text, http.StatusUnsupportedMediaType)
	undo := sendGuardRequest(t, http.MethodPost, merge+"/1/undo", "", nil)
	requireJSONError(t, "POST /api/tags/merge/1/undo without the header", undo, http.StatusForbidden)

	accepted := sendGuardRequest(t, http.MethodPost, merge, body, func(request *http.Request) {
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set(setupRequestHeader, "1")
	})
	if accepted.status != http.StatusNotFound || accepted.body != `{"error":"Tag not found: missing"}`+"\n" {
		t.Fatalf("POST /api/tags/merge with the header and JSON = %d %q, want 404 for the unknown tag", accepted.status, accepted.body)
	}
}
