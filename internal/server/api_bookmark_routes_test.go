package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// requireBookmarks expects the event's bookmarks as "category:label" entries,
// ordered by category.
func requireBookmarks(t *testing.T, handler *APIHandler, eventID string, want ...string) {
	t.Helper()
	annotations, err := handler.annotations.GetEventAnnotations(eventID)
	if err != nil {
		t.Fatalf("GetEventAnnotations(%s) error = %v", eventID, err)
	}
	got := make([]string, 0, len(annotations.Bookmarks))
	for _, bookmark := range annotations.Bookmarks {
		got = append(got, bookmark.Category+":"+bookmark.Label)
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("bookmarks of %s = %q, want %q", eventID, got, want)
	}
}

// PUT sets the analyst bookmark and replaces its label; DELETE removes only
// the analyst bookmark. Neither touches an agent's bookmark on the same event.
func TestBookmarkRoutesSetAndRemoveTheAnalystBookmark(t *testing.T) {
	handler, routes, ids := newRouteTestServer(t)
	target := "/api/event/" + ids[0] + "/bookmark"
	if err := handler.annotations.SetBookmarkWithCategory(ids[0], "agent label", storage.AnnotationCategoryAgent); err != nil {
		t.Fatalf("SetBookmarkWithCategory() error = %v", err)
	}

	var status map[string]string
	// The web UI sends {} when it toggles a bookmark without a label.
	requireRouteOK(t, routes, http.MethodPut, target, `{}`, &status)
	if status["status"] != "ok" {
		t.Fatalf("PUT {} = %v, want status ok", status)
	}
	requireBookmarks(t, handler, ids[0], "agent:agent label", "human:")

	requireRouteOK(t, routes, http.MethodPut, target, `{"label":"  reviewed  "}`, nil)
	requireBookmarks(t, handler, ids[0], "agent:agent label", "human:reviewed")

	// A request without a body is a bookmark without a label.
	requireRouteOK(t, routes, http.MethodPut, "/api/event/"+ids[1]+"/bookmark", "", nil)
	requireBookmarks(t, handler, ids[1], "human:")

	requireRouteOK(t, routes, http.MethodDelete, target, "", &status)
	if status["status"] != "ok" {
		t.Fatalf("DELETE = %v, want status ok", status)
	}
	requireBookmarks(t, handler, ids[0], "agent:agent label")

	// Removing a bookmark the event does not have succeeds and changes nothing.
	requireRouteOK(t, routes, http.MethodDelete, target, "", nil)
	requireRouteOK(t, routes, http.MethodDelete, "/api/event/"+ids[2]+"/bookmark", "", nil)
	requireBookmarks(t, handler, ids[0], "agent:agent label")
	requireBookmarks(t, handler, ids[2])
}

// The label is trimmed and may have at most 256 bytes; a rejected request
// leaves the bookmark as it was.
func TestSetBookmarkValidatesTheLabel(t *testing.T) {
	handler, routes, ids := newRouteTestServer(t)
	target := "/api/event/" + ids[0] + "/bookmark"
	longest := strings.Repeat("a", 256)

	requireRouteOK(t, routes, http.MethodPut, target, `{"label":" `+longest+` "}`, nil)
	requireBookmarks(t, handler, ids[0], "human:"+longest)

	for _, test := range []struct{ name, body, message string }{
		{"257 characters", `{"label":"` + longest + `b"}`, "Bookmark label must not exceed 256 characters"},
		{"unknown field", `{"name":"reviewed"}`, "Invalid request body"},
		{"label not a string", `{"label":7}`, "Invalid request body"},
		{"malformed JSON", `{"label":`, "Invalid request body"},
		{"second JSON value", `{"label":"a"}{"label":"b"}`, "Invalid request body"},
	} {
		t.Run(test.name, func(t *testing.T) {
			requireRouteError(t, routes, http.MethodPut, target, test.body, http.StatusBadRequest, test.message)
			requireBookmarks(t, handler, ids[0], "human:"+longest)
		})
	}
}

func TestBookmarkRoutesRejectInvalidAndUnknownEvents(t *testing.T) {
	_, routes, _ := newRouteTestServer(t)
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			requireRouteError(t, routes, method, "/api/event/not-an-event/bookmark", `{}`, http.StatusBadRequest, "invalid event ID")
			requireRouteError(t, routes, method, "/api/event/"+unknownEventID+"/bookmark", `{}`, http.StatusNotFound, "event not found")
		})
	}
}
