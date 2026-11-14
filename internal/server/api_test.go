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
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// newMetaTestHandler returns a handler for a case directory that holds only meta.json.
func newMetaTestHandler(t *testing.T, meta *timeline.CaseMeta) *APIHandler {
	t.Helper()
	caseDir := t.TempDir()
	if err := meta.Save(caseDir); err != nil {
		t.Fatalf("save case metadata: %v", err)
	}
	return &APIHandler{caseDir: caseDir}
}

func TestHandleMetaExposesSourceAndSemanticTimeCounts(t *testing.T) {
	handler := newMetaTestHandler(t, &timeline.CaseMeta{
		CaseName: "semantic-case", InputLines: 10, TimelineRows: 14, UntimedRows: 4,
		SourceRecords: 10, TimelineTimedRows: 10, ObservationOnlyRows: 2, FullyUntimedRows: 2,
		AssessmentSourceRecords: 8, TimedAssessmentRecords: 6, DetectionBearingSourceRecords: 4,
		ObjectTypeCounts:       map[string]int64{"file": 12},
		SourceObjectTypeCounts: map[string]int64{"file": 8},
		TimeBasisCounts:        map[string]int64{"artifact": 10, "none": 4},
		RecordKindCounts:       map[string]int64{"assessment": 12, "message": 2},
	})
	recorder := httptest.NewRecorder()
	handler.HandleMeta(recorder, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		SourceRecords                 int64            `json:"source_records"`
		ExpandedEventRows             int64            `json:"expanded_event_rows"`
		TimelineTimedRows             int64            `json:"timeline_timed_rows"`
		ObservationOnlyRows           int64            `json:"observation_only_rows"`
		FullyUntimedRows              int64            `json:"fully_untimed_rows"`
		AssessmentSourceRecords       int64            `json:"assessment_source_records"`
		TimedAssessmentRecords        int64            `json:"timed_assessment_records"`
		DetectionBearingSourceRecords int64            `json:"detection_bearing_source_records"`
		SourceObjectTypeCounts        map[string]int64 `json:"source_object_type_counts"`
		TimeBasisCounts               map[string]int64 `json:"time_basis_counts"`
		RecordKindCounts              map[string]int64 `json:"record_kind_counts"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.SourceRecords != 10 || response.ExpandedEventRows != 14 || response.TimelineTimedRows != 10 ||
		response.ObservationOnlyRows != 2 || response.FullyUntimedRows != 2 || response.SourceObjectTypeCounts["file"] != 8 ||
		response.TimeBasisCounts["artifact"] != 10 || response.RecordKindCounts["message"] != 2 ||
		response.AssessmentSourceRecords != 8 || response.TimedAssessmentRecords != 6 || response.DetectionBearingSourceRecords != 4 {
		t.Fatalf("semantic meta response = %#v", response)
	}
}

func TestHandleMetaDoesNotMislabelExpandedLegacyCountsAsSourceCounts(t *testing.T) {
	handler := newMetaTestHandler(t, &timeline.CaseMeta{
		CaseName: "legacy-case", InputLines: 2, TimelineRows: 5,
		ObjectTypeCounts: map[string]int64{"file": 5},
	})
	recorder := httptest.NewRecorder()
	handler.HandleMeta(recorder, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		ObjectTypeCounts       map[string]int64 `json:"object_type_counts"`
		SourceObjectTypeCounts map[string]int64 `json:"source_object_type_counts"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.ObjectTypeCounts["file"] != 5 {
		t.Fatalf("expanded counts = %#v, want preserved legacy count", response.ObjectTypeCounts)
	}
	if response.SourceObjectTypeCounts != nil {
		t.Fatalf("source counts = %#v, want null/unavailable for legacy case", response.SourceObjectTypeCounts)
	}
}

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
		"time_basis_mode=invalid",
		"record_kind_mode=invalid",
		"detection_bearing=yes",
		"detection_bearing=true&has_reasons=true",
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

func TestHandleEventsAcceptsObservationSort(t *testing.T) {
	handler := newAPIContractHandler(t)
	recorder := httptest.NewRecorder()
	handler.HandleEvents(recorder, httptest.NewRequest(
		http.MethodGet,
		"/api/events?sort_by=observation&sort_direction=desc&limit=3",
		nil,
	))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
}

func TestEventAPIsApplyPluralSemanticAndSharedScopeFilters(t *testing.T) {
	handler := newAPIContractHandler(t)
	for _, query := range []string{
		"time_bases=does-not-exist", "record_kinds=does-not-exist",
		"time_basis=does-not-exist", "record_kind=does-not-exist",
	} {
		recorder := httptest.NewRecorder()
		handler.HandleEvents(recorder, httptest.NewRequest(http.MethodGet, "/api/events?"+query, nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s status = %d: %s", query, recorder.Code, recorder.Body.String())
		}
		var response struct {
			Total int64 `json:"total"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("decode %s response: %v", query, err)
		}
		if response.Total != 0 {
			t.Fatalf("%s total = %d, want 0", query, response.Total)
		}
	}

	events, err := handler.query.GetEvents(storage.EventsFilter{MinScore: 90, Limit: 10})
	if err != nil || len(events.Events) != 1 {
		t.Fatalf("load score-90 fixture event: result=%#v err=%v", events, err)
	}
	if err := handler.annotations.AddTag(events.Events[0].EventID, "scope-tag", storage.AnnotationCategoryHuman); err != nil {
		t.Fatalf("AddTag() error = %v", err)
	}
	filterQuery := "object_types=file&q=file-2&min_score=90&tags=scope-tag"
	countsRecorder := httptest.NewRecorder()
	handler.HandleFilteredCounts(countsRecorder, httptest.NewRequest(http.MethodGet, "/api/filtered-counts?"+filterQuery, nil))
	if countsRecorder.Code != http.StatusOK {
		t.Fatalf("filtered counts status = %d: %s", countsRecorder.Code, countsRecorder.Body.String())
	}
	var counts storage.FilteredCountsResult
	if err := json.Unmarshal(countsRecorder.Body.Bytes(), &counts); err != nil {
		t.Fatalf("decode filtered counts: %v", err)
	}
	if counts.ObjectTypes["file"] != 1 {
		t.Fatalf("filtered object counts = %#v, want one file", counts.ObjectTypes)
	}

	bucketRecorder := httptest.NewRecorder()
	handler.HandleBuckets(bucketRecorder, httptest.NewRequest(http.MethodGet, "/api/buckets?bucket=hour&"+filterQuery, nil))
	if bucketRecorder.Code != http.StatusOK {
		t.Fatalf("buckets status = %d: %s", bucketRecorder.Code, bucketRecorder.Body.String())
	}
	var buckets []storage.Bucket
	if err := json.Unmarshal(bucketRecorder.Body.Bytes(), &buckets); err != nil {
		t.Fatalf("decode buckets: %v", err)
	}
	if len(buckets) != 1 || buckets[0].Count != 1 {
		t.Fatalf("filtered buckets = %#v, want one event", buckets)
	}
}

func TestHandleFilteredCountsKeepsAlternativesForSelectedFacet(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := storage.NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	baseTime := time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC)
	fixtures := []struct {
		objectType string
		hostname   string
	}{
		{objectType: "file", hostname: "host-a"},
		{objectType: "registry key", hostname: "host-a"},
		{objectType: "file", hostname: "host-b"},
	}
	for index, fixture := range fixtures {
		eventID := fmt.Sprintf("facet-event-%d", index)
		if err := writer.Write(timeline.Event{
			EventID: eventID, ObjectID: eventID, Ts: baseTime.Add(time.Duration(index) * time.Second),
			TsPrecision: "second", TimeKind: "MODIFIED", TimeBasis: timeline.TimeBasisArtifact,
			ObjectType: fixture.objectType, Title: "facet-scope", Entity: "facet-scope", RawObject: `{}`,
			RecordKind: "assessment", Score: 70, Hostname: fixture.hostname,
		}); err != nil {
			t.Fatalf("Write(%s) error = %v", eventID, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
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
	handler := NewAPIHandler(query, annotations, caseDir, nil)

	recorder := httptest.NewRecorder()
	handler.HandleFilteredCounts(recorder, httptest.NewRequest(
		http.MethodGet,
		"/api/filtered-counts?object_types=file&time_kinds=MODIFIED&time_bases=artifact&record_kinds=assessment&q=facet-scope&min_score=50&hostnames=host-a",
		nil,
	))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	var counts storage.FilteredCountsResult
	if err := json.Unmarshal(recorder.Body.Bytes(), &counts); err != nil {
		t.Fatalf("decode filtered counts: %v", err)
	}
	if len(counts.ObjectTypes) != 2 || counts.ObjectTypes["file"] != 1 || counts.ObjectTypes["registry key"] != 1 {
		t.Fatalf("object type counts = %#v, want selected value and alternative", counts.ObjectTypes)
	}
	if len(counts.Hostnames) != 2 || counts.Hostnames["host-a"] != 1 || counts.Hostnames["host-b"] != 1 {
		t.Fatalf("hostname counts = %#v, want selected value and alternative", counts.Hostnames)
	}
}

func TestEventAPIsFilterDetectionBearingReasons(t *testing.T) {
	handler := newAPIContractHandler(t)
	for _, parameter := range []string{"detection_bearing", "has_reasons"} {
		recorder := httptest.NewRecorder()
		handler.HandleEvents(recorder, httptest.NewRequest(http.MethodGet, "/api/events?"+parameter+"=true&limit=10", nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s status = %d: %s", parameter, recorder.Code, recorder.Body.String())
		}
		var response struct {
			Total int64 `json:"total"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("decode %s response: %v", parameter, err)
		}
		if response.Total != 3 {
			t.Fatalf("%s total = %d, want three detection-bearing events", parameter, response.Total)
		}
	}

	countsRecorder := httptest.NewRecorder()
	handler.HandleFilteredCounts(countsRecorder, httptest.NewRequest(
		http.MethodGet, "/api/filtered-counts?detection_bearing=false", nil,
	))
	if countsRecorder.Code != http.StatusOK {
		t.Fatalf("filtered counts status = %d: %s", countsRecorder.Code, countsRecorder.Body.String())
	}
	var counts storage.FilteredCountsResult
	if err := json.Unmarshal(countsRecorder.Body.Bytes(), &counts); err != nil {
		t.Fatalf("decode filtered counts: %v", err)
	}
	if len(counts.ObjectTypes) != 0 || len(counts.Hostnames) != 0 {
		t.Fatalf("non-detection-bearing counts = %#v, want empty", counts)
	}

	bucketRecorder := httptest.NewRecorder()
	handler.HandleBuckets(bucketRecorder, httptest.NewRequest(
		http.MethodGet, "/api/buckets?bucket=hour&has_reasons=true", nil,
	))
	if bucketRecorder.Code != http.StatusOK {
		t.Fatalf("buckets status = %d: %s", bucketRecorder.Code, bucketRecorder.Body.String())
	}
	var buckets []storage.Bucket
	if err := json.Unmarshal(bucketRecorder.Body.Bytes(), &buckets); err != nil {
		t.Fatalf("decode buckets: %v", err)
	}
	if len(buckets) != 1 || buckets[0].Count != 3 {
		t.Fatalf("detection-bearing buckets = %#v, want three events", buckets)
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

func TestHandleEventDetailKeepsEffectiveAIAssessmentsAndCommentsSeparate(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 1})
	if err != nil || len(result.Events) != 1 {
		t.Fatalf("get fixture event: result=%#v err=%v", result, err)
	}
	eventID := result.Events[0].EventID
	for _, assessment := range []storage.AIAssessment{
		{
			EventID: eventID, RunID: "run-benign", ScenarioID: "scenario-benign",
			Verdict: storage.AIAssessmentVerdictBenign, Confidence: 0.9,
			Summary: "Known Windows system process.", EvidenceEventIDs: []string{eventID},
		},
		{
			EventID: eventID, RunID: "run-suspicious", ScenarioID: "scenario-suspicious",
			Verdict: storage.AIAssessmentVerdictSuspicious, Confidence: 0.6,
			Summary: "Low-confidence heuristic concern.", EvidenceEventIDs: []string{eventID},
		},
	} {
		if _, _, err := handler.annotations.UpsertAIAssessmentWithOutcome(assessment); err != nil {
			t.Fatalf("UpsertAIAssessmentWithOutcome() error = %v", err)
		}
	}
	if err := handler.annotations.AddCommentWithCategory(
		eventID,
		"One supporting narrative for the malicious assessment.",
		storage.AnnotationCategoryAgent,
	); err != nil {
		t.Fatalf("AddCommentWithCategory() error = %v", err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/event/"+eventID, nil)
	request.SetPathValue("id", eventID)
	response := httptest.NewRecorder()
	handler.HandleEventDetail(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", response.Code, response.Body.String())
	}
	var detail storage.EventRow
	if err := json.Unmarshal(response.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode event detail: %v", err)
	}
	if len(detail.AIAssessments) != 2 {
		t.Fatalf("ai_assessments = %#v, want two effective assessments", detail.AIAssessments)
	}
	if len(detail.Comments) != 1 || detail.Comments[0].Category != storage.AnnotationCategoryAgent {
		t.Fatalf("comments = %#v, want one separate agent comment", detail.Comments)
	}
	for _, assessment := range detail.AIAssessments {
		if len(assessment.EvidenceEventIDs) != 1 || assessment.EvidenceEventIDs[0] != eventID {
			t.Fatalf("assessment evidence = %#v, want %s", assessment.EvidenceEventIDs, eventID)
		}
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
	return newScoredAPIContractHandler(t, 70, 80, 90)
}

// newScoredAPIContractHandler imports one file event per score, at most ten.
func newScoredAPIContractHandler(t *testing.T, scores ...int) *APIHandler {
	t.Helper()
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "audit.jsonl")
	file, err := os.Create(logPath)
	if err != nil {
		t.Fatalf("create fixture: %v", err)
	}
	for i, score := range scores {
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
