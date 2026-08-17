package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

func TestHandleEventsRejectsInvalidFilters(t *testing.T) {
	handler := newAPIContractHandler(t)
	tests := []string{
		"limit=0",
		"offset=-1",
		"min_score=NaN",
		"bookmarked=yes",
		"commented=yes",
		"include_untimed=yes",
		"bookmarked_by=robot",
		"tagged_by=human,robot",
		"object_type_mode=invalid",
		"sort_by=invalid",
		"sort_direction=sideways",
		"selected_event_id=not-an-event-id",
		"selected_event_ts=2026-01-08T00%3A00%3A00Z",
		"selected_event_id=event-1&selected_event_ts=not-a-time",
		"from=not-a-time",
		"from=2026-01-09T00%3A00%3A00Z&to=2026-01-08T00%3A00%3A00Z",
	}
	for _, query := range tests {
		t.Run(query, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/events?"+query, nil)
			res := httptest.NewRecorder()
			handler.HandleEvents(res, req)
			if res.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", res.Code, res.Body.String())
			}
		})
	}
}

func TestHandleEventsReportsWhetherSelectedEventMatchesFilters(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 3})
	if err != nil || len(result.Events) != 3 {
		t.Fatalf("get fixture events: result=%#v err=%v", result, err)
	}
	selectedEventID := result.Events[1].EventID

	tests := []struct {
		name       string
		minScore   int
		wantMatch  bool
		wantOffset int
	}{
		{name: "selected event anchors its result page", minScore: 70, wantMatch: true, wantOffset: 1},
		{name: "selected event is filtered out", minScore: 90, wantMatch: false, wantOffset: 0},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			url := fmt.Sprintf(
				"/api/events?limit=1&min_score=%d&selected_event_id=%s",
				test.minScore,
				selectedEventID,
			)
			res := httptest.NewRecorder()
			handler.HandleEvents(res, httptest.NewRequest(http.MethodGet, url, nil))
			if res.Code != http.StatusOK {
				t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
			}

			var response struct {
				Events               []storage.EventRow `json:"events"`
				SelectedEventMatches *bool              `json:"selected_event_matches"`
				Offset               int                `json:"offset"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if len(response.Events) != 1 {
				t.Fatalf("events = %#v, want one paged event", response.Events)
			}
			if response.SelectedEventMatches == nil || *response.SelectedEventMatches != test.wantMatch {
				t.Fatalf(
					"selected_event_matches = %v, want %t",
					response.SelectedEventMatches,
					test.wantMatch,
				)
			}
			if response.Offset != test.wantOffset {
				t.Fatalf("offset = %d, want %d", response.Offset, test.wantOffset)
			}
			if test.wantMatch && response.Events[0].EventID != selectedEventID {
				t.Fatalf(
					"anchored event = %q, want selected event %q",
					response.Events[0].EventID,
					selectedEventID,
				)
			}
		})
	}
}

func TestHandleEventsFiltersCommented(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 1})
	if err != nil || len(result.Events) != 1 {
		t.Fatalf("get fixture event: result=%#v err=%v", result, err)
	}
	eventID := result.Events[0].EventID
	if err := handler.annotations.AddComment(eventID, "needs review"); err != nil {
		t.Fatalf("AddComment() error = %v", err)
	}

	res := httptest.NewRecorder()
	handler.HandleEvents(res, httptest.NewRequest(http.MethodGet, "/api/events?commented=true&limit=10", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
	}
	var filtered storage.EventsResult
	if err := json.Unmarshal(res.Body.Bytes(), &filtered); err != nil {
		t.Fatalf("decode commented result: %v", err)
	}
	if len(filtered.Events) != 1 || filtered.Events[0].EventID != eventID {
		t.Fatalf("commented result = %#v, want only %s", filtered.Events, eventID)
	}
	if filtered.Events[0].CommentCount != 1 {
		t.Fatalf("comment count = %d, want 1", filtered.Events[0].CommentCount)
	}
}

func TestHandleEventsFiltersAnnotationOrigins(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 3})
	if err != nil || len(result.Events) != 3 {
		t.Fatalf("get fixture events: result=%#v err=%v", result, err)
	}
	humanID := result.Events[0].EventID
	agentID := result.Events[1].EventID
	bothID := result.Events[2].EventID

	if err := handler.annotations.AddTag(humanID, "human-tag", storage.AnnotationCategoryHuman); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.AddTag(agentID, "agent-tag", storage.AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.AddComment(humanID, "human comment"); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.AddCommentWithCategory(agentID, "agent comment", storage.AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.SetBookmark(humanID, "human bookmark"); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.SetBookmarkWithCategory(agentID, "agent bookmark", storage.AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.SetBookmark(bothID, "human bookmark"); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.SetBookmarkWithCategory(bothID, "agent bookmark", storage.AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		query string
		want  map[string]bool
	}{
		{"bookmarked_by=human", map[string]bool{humanID: true, bothID: true}},
		{"bookmarked_by=agent", map[string]bool{agentID: true, bothID: true}},
		{"bookmarked_by=human,agent", map[string]bool{humanID: true, agentID: true, bothID: true}},
		{"tagged_by=human", map[string]bool{humanID: true}},
		{"tagged_by=agent", map[string]bool{agentID: true}},
		{"commented_by=human", map[string]bool{humanID: true}},
		{"commented_by=agent", map[string]bool{agentID: true}},
		{"bookmarked_by=agent&tagged_by=agent&commented_by=agent", map[string]bool{agentID: true}},
	}
	for _, test := range tests {
		t.Run(test.query, func(t *testing.T) {
			res := httptest.NewRecorder()
			handler.HandleEvents(res, httptest.NewRequest(http.MethodGet, "/api/events?"+test.query+"&limit=10", nil))
			if res.Code != http.StatusOK {
				t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
			}
			var filtered storage.EventsResult
			if err := json.Unmarshal(res.Body.Bytes(), &filtered); err != nil {
				t.Fatalf("decode result: %v", err)
			}
			if len(filtered.Events) != len(test.want) {
				t.Fatalf("events = %#v, want %#v", filtered.Events, test.want)
			}
			for _, event := range filtered.Events {
				if !test.want[event.EventID] {
					t.Fatalf("unexpected event %q in %#v", event.EventID, filtered.Events)
				}
			}
		})
	}
}

func TestHandleCaseEventsReturnsAnnotationUnionAndContent(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 3})
	if err != nil || len(result.Events) != 3 {
		t.Fatalf("get fixture events: result=%#v err=%v", result, err)
	}
	taggedID := result.Events[0].EventID
	commentedID := result.Events[1].EventID
	bookmarkedID := result.Events[2].EventID

	if err := handler.annotations.AddTag(taggedID, "persistence", storage.AnnotationCategoryHuman); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.AddCommentWithCategory(
		commentedID,
		"agent correlation",
		storage.AnnotationCategoryAgent,
	); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.SetBookmark(bookmarkedID, "reviewed evidence"); err != nil {
		t.Fatal(err)
	}

	res := httptest.NewRecorder()
	handler.HandleCaseEvents(res, httptest.NewRequest(http.MethodGet, "/api/case-events?limit=10", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
	}
	var caseResult storage.EventsResult
	if err := json.Unmarshal(res.Body.Bytes(), &caseResult); err != nil {
		t.Fatalf("decode case result: %v", err)
	}
	if caseResult.Total != 3 || len(caseResult.Events) != 3 {
		t.Fatalf("case result = %#v, want three annotated events", caseResult)
	}
	eventsByID := make(map[string]storage.EventRow, len(caseResult.Events))
	for _, event := range caseResult.Events {
		eventsByID[event.EventID] = event
	}
	if tags := eventsByID[taggedID].TagDetails; len(tags) != 1 || tags[0].Name != "persistence" || tags[0].Category != storage.AnnotationCategoryHuman {
		t.Fatalf("tag details = %#v", tags)
	}
	if comments := eventsByID[commentedID].Comments; len(comments) != 1 || comments[0].Comment != "agent correlation" || comments[0].Category != storage.AnnotationCategoryAgent {
		t.Fatalf("comments = %#v", comments)
	}
	if bookmarks := eventsByID[bookmarkedID].Bookmarks; len(bookmarks) != 1 || bookmarks[0].Label != "reviewed evidence" || bookmarks[0].Category != storage.AnnotationCategoryHuman {
		t.Fatalf("bookmarks = %#v", bookmarks)
	}

	res = httptest.NewRecorder()
	handler.HandleCaseEvents(res, httptest.NewRequest(
		http.MethodGet,
		"/api/case-events?types=comment&categories=agent&limit=10",
		nil,
	))
	if res.Code != http.StatusOK {
		t.Fatalf("filtered status = %d body=%s", res.Code, res.Body.String())
	}
	caseResult = storage.EventsResult{}
	if err := json.Unmarshal(res.Body.Bytes(), &caseResult); err != nil {
		t.Fatalf("decode filtered case result: %v", err)
	}
	if len(caseResult.Events) != 1 || caseResult.Events[0].EventID != commentedID {
		t.Fatalf("filtered case events = %#v, want %s", caseResult.Events, commentedID)
	}
}

func TestHandleCaseEventsSortsBeforePagination(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{
		SortBy: "timestamp",
		Limit:  3,
	})
	if err != nil || len(result.Events) != 3 {
		t.Fatalf("get fixture events: result=%#v err=%v", result, err)
	}
	ascendingIDs := make([]string, 0, len(result.Events))
	for _, event := range result.Events {
		ascendingIDs = append(ascendingIDs, event.EventID)
		if err := handler.annotations.AddTag(
			event.EventID,
			"case-sort",
			storage.AnnotationCategoryHuman,
		); err != nil {
			t.Fatal(err)
		}
	}

	requestPage := func(target string) storage.EventsResult {
		t.Helper()
		res := httptest.NewRecorder()
		handler.HandleCaseEvents(res, httptest.NewRequest(http.MethodGet, target, nil))
		if res.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
		}
		var page storage.EventsResult
		if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil {
			t.Fatalf("decode case result: %v", err)
		}
		return page
	}

	tests := []struct {
		name      string
		query     string
		wantOrder []string
	}{
		{name: "oldest first", query: "sort_direction=asc", wantOrder: ascendingIDs},
		{name: "newest first", query: "sort_direction=desc", wantOrder: []string{ascendingIDs[2], ascendingIDs[1], ascendingIDs[0]}},
		{name: "newest first by default", query: "", wantOrder: []string{ascendingIDs[2], ascendingIDs[1], ascendingIDs[0]}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gotOrder := make([]string, 0, 3)
			for _, offset := range []int{0, 2} {
				query := fmt.Sprintf("limit=2&offset=%d", offset)
				if test.query != "" {
					query = test.query + "&" + query
				}
				page := requestPage("/api/case-events?" + query)
				for _, event := range page.Events {
					gotOrder = append(gotOrder, event.EventID)
				}
			}
			if fmt.Sprint(gotOrder) != fmt.Sprint(test.wantOrder) {
				t.Fatalf("event order = %v, want %v", gotOrder, test.wantOrder)
			}
		})
	}
}

func TestHandleCaseEventsRejectsInvalidFilters(t *testing.T) {
	handler := newAPIContractHandler(t)
	for _, query := range []string{
		"types=selection", "categories=robot", "sort_direction=sideways", "limit=0", "offset=-1",
	} {
		t.Run(query, func(t *testing.T) {
			res := httptest.NewRecorder()
			handler.HandleCaseEvents(res, httptest.NewRequest(http.MethodGet, "/api/case-events?"+query, nil))
			if res.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", res.Code, res.Body.String())
			}
		})
	}
}

func TestHandleFilteredCountsFiltersAnnotationOrigins(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 3})
	if err != nil || len(result.Events) != 3 {
		t.Fatalf("get fixture events: result=%#v err=%v", result, err)
	}
	if err := handler.annotations.AddCommentWithCategory(
		result.Events[0].EventID,
		"agent comment",
		storage.AnnotationCategoryAgent,
	); err != nil {
		t.Fatal(err)
	}

	res := httptest.NewRecorder()
	handler.HandleFilteredCounts(res, httptest.NewRequest(
		http.MethodGet,
		"/api/filtered-counts?commented_by=agent",
		nil,
	))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
	}
	var counts storage.FilteredCountsResult
	if err := json.Unmarshal(res.Body.Bytes(), &counts); err != nil {
		t.Fatalf("decode filtered counts: %v", err)
	}
	if counts.ObjectTypes["file"] != 1 {
		t.Fatalf("file count = %d, want 1", counts.ObjectTypes["file"])
	}
	if counts.TimeKinds["MODIFIED"] != 1 {
		t.Fatalf("modified count = %d, want 1", counts.TimeKinds["MODIFIED"])
	}

	res = httptest.NewRecorder()
	handler.HandleFilteredCounts(res, httptest.NewRequest(
		http.MethodGet,
		"/api/filtered-counts?commented_by=human",
		nil,
	))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
	}
	counts = storage.FilteredCountsResult{}
	if err := json.Unmarshal(res.Body.Bytes(), &counts); err != nil {
		t.Fatalf("decode empty filtered counts: %v", err)
	}
	if len(counts.ObjectTypes) != 0 || len(counts.TimeKinds) != 0 {
		t.Fatalf("human counts = %#v, want empty", counts)
	}
}

func TestHandleEventsReturnsExactHasMore(t *testing.T) {
	handler := newAPIContractHandler(t)

	res := httptest.NewRecorder()
	handler.HandleEvents(res, httptest.NewRequest(http.MethodGet, "/api/events?limit=2", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("first page status = %d body=%s", res.Code, res.Body.String())
	}
	var first storage.EventsResult
	if err := json.Unmarshal(res.Body.Bytes(), &first); err != nil {
		t.Fatalf("decode first page: %v", err)
	}
	if len(first.Events) != 2 || !first.HasMore || first.Total != 3 {
		t.Fatalf("first page = %#v, want 2 of 3 events and has_more", first)
	}

	res = httptest.NewRecorder()
	handler.HandleEvents(res, httptest.NewRequest(http.MethodGet, "/api/events?limit=2&offset=2", nil))
	var second storage.EventsResult
	if err := json.Unmarshal(res.Body.Bytes(), &second); err != nil {
		t.Fatalf("decode second page: %v", err)
	}
	if len(second.Events) != 1 || second.HasMore || second.Total != 3 {
		t.Fatalf("second page = %#v, want final event from total of 3", second)
	}
}

func TestHandleEventsSortsByScore(t *testing.T) {
	handler := newAPIContractHandler(t)
	res := httptest.NewRecorder()
	handler.HandleEvents(
		res,
		httptest.NewRequest(
			http.MethodGet,
			"/api/events?limit=3&sort_by=score&sort_direction=desc",
			nil,
		),
	)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
	}
	var result storage.EventsResult
	if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode sorted result: %v", err)
	}
	if len(result.Events) != 3 {
		t.Fatalf("events = %d, want 3", len(result.Events))
	}
	for i, wantScore := range []float64{90, 80, 70} {
		if result.Events[i].Score != wantScore {
			t.Fatalf("event %d score = %.0f, want %.0f", i, result.Events[i].Score, wantScore)
		}
	}
}

func TestAnnotationWritesValidateBodyAndEvent(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 1})
	if err != nil || len(result.Events) != 1 {
		t.Fatalf("get fixture event: result=%#v err=%v", result, err)
	}
	eventID := result.Events[0].EventID

	request := httptest.NewRequest(http.MethodPost, "/api/event/"+eventID+"/tags", bytes.NewBufferString(`{"tag":"suspicious","unknown":true}`))
	request.SetPathValue("id", eventID)
	res := httptest.NewRecorder()
	handler.HandleAddTag(res, request)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d, want 400", res.Code)
	}

	request = httptest.NewRequest(http.MethodPost, "/api/event/not-an-id/comments", bytes.NewBufferString(`{"comment":"test"}`))
	request.SetPathValue("id", "not-an-id")
	res = httptest.NewRecorder()
	handler.HandleAddComment(res, request)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("invalid event ID status = %d, want 400", res.Code)
	}
}

func TestSelectionEndpointsRejectMissingSelectionAndEvent(t *testing.T) {
	handler := newAPIContractHandler(t)
	request := httptest.NewRequest(http.MethodPost, "/api/selections/999/events", bytes.NewBufferString(`{"event_id":"0000000000000000"}`))
	request.SetPathValue("id", "999")
	res := httptest.NewRecorder()
	handler.HandleAddToSelection(res, request)
	if res.Code != http.StatusNotFound {
		t.Fatalf("missing selection status = %d, want 404; body=%s", res.Code, res.Body.String())
	}
}

func newAPIContractHandler(t *testing.T) *APIHandler {
	t.Helper()
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "audit.jsonl")
	file, err := os.Create(logPath)
	if err != nil {
		t.Fatalf("create fixture: %v", err)
	}
	for i, score := range []int{70, 80, 90} {
		line := fmt.Sprintf(`{"id":"file:C:\\Temp\\file-%d.exe","object":{"type":"file","path":"C:\\Temp\\file-%d.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:0%d:07Z"},"reasons":[{"signature":{"score":%d}}]}`+"\n", i, i, i, score)
		if _, err := file.WriteString(line); err != nil {
			file.Close()
			t.Fatalf("write fixture: %v", err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}
	_, err = importer.Run(importer.Config{
		LogPaths:  []string{logPath},
		CaseName:  "api-contract",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
	})
	if err != nil {
		t.Fatalf("import fixture: %v", err)
	}
	query, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	t.Cleanup(func() { _ = query.Close() })
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = annotations.Close() })
	return NewAPIHandler(query, annotations, caseDir, nil)
}
