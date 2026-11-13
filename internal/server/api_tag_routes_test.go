package server

import (
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// These tests cover the tag management routes. The tag filter parameters of
// the event list belong to the filter contract tests.

func addTestTags(t *testing.T, handler *APIHandler, eventID, category string, tags ...string) {
	t.Helper()
	for _, tag := range tags {
		if err := handler.annotations.AddTag(eventID, tag, category); err != nil {
			t.Fatalf("AddTag(%s, %q, %s) error = %v", eventID, tag, category, err)
		}
	}
}

// requireEventTags expects GET /api/event/{id}/tags to list exactly want, as
// "category:name" entries in any order.
func requireEventTags(t *testing.T, routes http.Handler, eventID string, want ...string) {
	t.Helper()
	var tags []storage.Tag
	requireRouteOK(t, routes, http.MethodGet, "/api/event/"+eventID+"/tags", "", &tags)
	got := make([]string, 0, len(tags))
	for _, tag := range tags {
		got = append(got, tag.Category+":"+tag.Name)
	}
	slices.Sort(got)
	want = slices.Clone(want)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("tags of %s = %q, want %q", eventID, got, want)
	}
}

// DELETE /api/event/{id}/tags/{tag} removes the analyst's tag only. The tag is
// one path segment, so a client escapes it.
func TestEventTagRoutesListAndRemoveAnalystTags(t *testing.T) {
	handler, routes, ids := newRouteTestServer(t)
	requireEventTags(t, routes, ids[0])
	addTestTags(t, handler, ids[0], storage.AnnotationCategoryHuman, "beta", "C2 / beacon", "shared")
	addTestTags(t, handler, ids[0], storage.AnnotationCategoryAgent, "alpha", "shared")
	requireEventTags(t, routes, ids[0], "human:C2 / beacon", "agent:alpha", "human:beta", "agent:shared", "human:shared")

	tagsPath := "/api/event/" + ids[0] + "/tags/"
	var status map[string]string
	requireRouteOK(t, routes, http.MethodDelete, tagsPath+"shared", "", &status)
	if status["status"] != "ok" {
		t.Fatalf("DELETE = %v, want status ok", status)
	}
	requireRouteOK(t, routes, http.MethodDelete, tagsPath+url.PathEscape("C2 / beacon"), "", nil)
	requireEventTags(t, routes, ids[0], "agent:alpha", "human:beta", "agent:shared")

	// An agent's tag and a tag the event does not have are left alone.
	requireRouteOK(t, routes, http.MethodDelete, tagsPath+"alpha", "", nil)
	requireRouteOK(t, routes, http.MethodDelete, tagsPath+"missing", "", nil)
	requireEventTags(t, routes, ids[0], "agent:alpha", "human:beta", "agent:shared")

	requireRouteError(t, routes, http.MethodDelete, tagsPath+"%20", "", http.StatusBadRequest, "Tag is required")
}

func TestEventTagRoutesRejectInvalidAndUnknownEvents(t *testing.T) {
	_, routes, _ := newRouteTestServer(t)
	for _, test := range []struct{ method, suffix string }{
		{http.MethodGet, "/tags"},
		{http.MethodDelete, "/tags/alpha"},
	} {
		t.Run(test.method, func(t *testing.T) {
			requireRouteError(t, routes, test.method, "/api/event/not-an-event"+test.suffix, "", http.StatusBadRequest, "invalid event ID")
			requireRouteError(t, routes, test.method, "/api/event/"+unknownEventID+test.suffix, "", http.StatusNotFound, "event not found")
		})
	}
}

// GET /api/tags counts the events that carry each tag, whoever applied it.
// DELETE /api/tags removes every analyst tag but keeps agent tags and the tag
// that marks an event dismissed from the case.
func TestAllTagsRoutesCountAndClearAnalystTags(t *testing.T) {
	handler, routes, ids := newRouteTestServer(t)
	var counts map[string]int64
	requireRouteOK(t, routes, http.MethodGet, "/api/tags", "", &counts)
	if len(counts) != 0 {
		t.Fatalf("tags of a new case = %v, want none", counts)
	}

	addTestTags(t, handler, ids[0], storage.AnnotationCategoryHuman, "alpha", "beta")
	addTestTags(t, handler, ids[0], storage.AnnotationCategoryAgent, "alpha")
	addTestTags(t, handler, ids[1], storage.AnnotationCategoryHuman, "alpha")
	addTestTags(t, handler, ids[2], storage.AnnotationCategoryAgent, "gamma")
	if _, err := handler.annotations.DismissCaseEvent(ids[2], storage.CaseDispositionReasonFalsePositive, ""); err != nil {
		t.Fatalf("DismissCaseEvent() error = %v", err)
	}
	requireRouteOK(t, routes, http.MethodGet, "/api/tags", "", &counts)
	if len(counts) != 4 || counts["alpha"] != 2 || counts["beta"] != 1 || counts["gamma"] != 1 || counts[storage.ReservedCaseDispositionTag] != 1 {
		t.Fatalf("tag counts = %v, want alpha 2, beta 1, gamma 1 and %s 1", counts, storage.ReservedCaseDispositionTag)
	}

	var status map[string]string
	requireRouteOK(t, routes, http.MethodDelete, "/api/tags", "", &status)
	if status["status"] != "ok" {
		t.Fatalf("DELETE /api/tags = %v, want status ok", status)
	}
	requireEventTags(t, routes, ids[0], "agent:alpha")
	requireEventTags(t, routes, ids[1])
	requireEventTags(t, routes, ids[2], "human:"+storage.ReservedCaseDispositionTag, "agent:gamma")
}

// The dismissal tag changes only with the case disposition.
func TestDeleteTagRejectsTheDismissalTagOfADismissedEvent(t *testing.T) {
	handler, routes, ids := newRouteTestServer(t)
	if _, err := handler.annotations.DismissCaseEvent(ids[0], storage.CaseDispositionReasonFalsePositive, ""); err != nil {
		t.Fatalf("DismissCaseEvent() error = %v", err)
	}
	requireRouteError(t, routes, http.MethodDelete, "/api/event/"+ids[0]+"/tags/"+url.PathEscape(storage.ReservedCaseDispositionTag), "",
		http.StatusBadRequest, storage.ErrReservedCaseDispositionTag.Error())
	requireEventTags(t, routes, ids[0], "human:"+storage.ReservedCaseDispositionTag)
}

// GET /api/event/{id}/tags answers an empty list, not null, for an event
// without tags, also after its last tag was removed.
func TestEventTagRouteListsNoTagsAsAnEmptyList(t *testing.T) {
	handler, routes, ids := newRouteTestServer(t)
	requireEmptyList := func(when string) {
		t.Helper()
		recorder := routeResponse(t, routes, http.MethodGet, "/api/event/"+ids[0]+"/tags", "")
		if recorder.Code != http.StatusOK || strings.TrimSpace(recorder.Body.String()) != "[]" {
			t.Fatalf("tags %s: status = %d, body = %s; want 200 and []", when, recorder.Code, recorder.Body.String())
		}
	}
	requireEmptyList("of an event never tagged")
	addTestTags(t, handler, ids[0], storage.AnnotationCategoryHuman, "alpha")
	requireRouteOK(t, routes, http.MethodDelete, "/api/event/"+ids[0]+"/tags/alpha", "", nil)
	requireEmptyList("after the last tag was removed")
}

// GET /api/tags?include=origin answers, per tag, the events that carry it and
// how many of them an analyst and an agent tagged, so that the Tags filter can
// show where a tag came from. Without include the answer keeps its shape.
func TestAllTagsRouteCountsEachTagByOrigin(t *testing.T) {
	handler, routes, ids := newRouteTestServer(t)
	addTestTags(t, handler, ids[0], storage.AnnotationCategoryHuman, "alpha", "beta")
	addTestTags(t, handler, ids[0], storage.AnnotationCategoryAgent, "alpha", "gamma")
	addTestTags(t, handler, ids[1], storage.AnnotationCategoryAgent, "alpha", "gamma")
	addTestTags(t, handler, ids[2], storage.AnnotationCategoryHuman, "gamma")

	type origins struct {
		Count int64 `json:"count"`
		Human int64 `json:"human"`
		Agent int64 `json:"agent"`
	}
	for _, target := range []string{"/api/tags?include=origin", "/api/tags?include=%20origin%20"} {
		var got map[string]origins
		requireRouteOK(t, routes, http.MethodGet, target, "", &got)
		want := map[string]origins{
			"alpha": {Count: 2, Human: 1, Agent: 2},
			"beta":  {Count: 1, Human: 1},
			"gamma": {Count: 3, Human: 1, Agent: 2},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("GET %s = %+v, want %+v", target, got, want)
		}
	}

	var counts map[string]int64
	requireRouteOK(t, routes, http.MethodGet, "/api/tags", "", &counts)
	if want := map[string]int64{"alpha": 2, "beta": 1, "gamma": 3}; !reflect.DeepEqual(counts, want) {
		t.Errorf("GET /api/tags = %v, want %v", counts, want)
	}
	requireRouteError(t, routes, http.MethodGet, "/api/tags?include=hosts", "", http.StatusBadRequest, "include must contain only origin")
}

// A tag made of dots only cannot be removed from one event: a browser and the
// server's router resolve the path segment . or .. before the route sees it.
// Adding one is refused, through the web API as through MCP (see
// TestTextLimitErrorsNameTheArgument), so that no tag needs that route.
func TestAddTagRefusesDotOnlyTags(t *testing.T) {
	_, routes, ids := newRouteTestServer(t)
	for _, tag := range []string{".", "..", "...", " .. "} {
		requireRouteError(t, routes, http.MethodPost, "/api/event/"+ids[0]+"/tags", `{"tag":"`+tag+`"}`,
			http.StatusBadRequest, "Tag must not consist only of dots")
	}
	requireRouteOK(t, routes, http.MethodPost, "/api/event/"+ids[0]+"/tags", `{"tag":".hidden-dll"}`, nil)
	requireEventTags(t, routes, ids[0], "human:.hidden-dll")
}
