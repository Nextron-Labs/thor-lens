package server

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

// newScaledAPIHandler imports count synthetic file events through the real
// importer and returns a handler over the resulting case. The events are 11
// seconds apart and one in five carries a detection score.
func newScaledAPIHandler(tb testing.TB, count int) *APIHandler {
	tb.Helper()
	dir := tb.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "audit.jsonl")
	file, err := os.Create(logPath)
	if err != nil {
		tb.Fatalf("create fixture: %v", err)
	}
	writer := bufio.NewWriterSize(file, 1<<20)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < count; i++ {
		timestamp := base.Add(time.Duration(i) * 11 * time.Second).Format("2006-01-02T15:04:05Z")
		reasons := ""
		if i%5 == 0 {
			reasons = fmt.Sprintf(`,"reasons":[{"signature":{"score":%d}}]`, 30+i%70)
		}
		fmt.Fprintf(writer,
			`{"id":"file:C:\\Users\\u%d\\AppData\\f%d.exe","object":{"type":"file","path":"C:\\Users\\u%d\\AppData\\f%d.exe"},"timestamps":{"MODIFIED":"%s"}%s}`+"\n",
			i%50, i, i%50, i, timestamp, reasons)
	}
	if err := writer.Flush(); err != nil {
		tb.Fatalf("write fixture: %v", err)
	}
	if err := file.Close(); err != nil {
		tb.Fatalf("close fixture: %v", err)
	}
	if _, err := importer.Run(importer.Config{
		LogPaths:  []string{logPath},
		CaseName:  "scaled",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   4,
	}); err != nil {
		tb.Fatalf("import fixture: %v", err)
	}
	query, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		tb.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	tb.Cleanup(func() { _ = query.Close() })
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		tb.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	tb.Cleanup(func() { _ = annotations.Close() })
	return NewAPIHandler(query, annotations, caseDir, nil)
}

// firstEventIDs returns the IDs of the first count events in timeline order.
func firstEventIDs(tb testing.TB, handler *APIHandler, count int) []string {
	tb.Helper()
	ids := make([]string, 0, count)
	for len(ids) < count {
		page, err := handler.query.GetEvents(storage.EventsFilter{
			Limit:  min(1000, count-len(ids)),
			Offset: len(ids),
		})
		if err != nil || len(page.Events) == 0 {
			tb.Fatalf("load event IDs at offset %d: events=%v err=%v", len(ids), page, err)
		}
		for _, event := range page.Events {
			ids = append(ids, event.EventID)
		}
	}
	return ids
}

// fetchJSON runs a handler and decodes its JSON response.
func fetchJSON(tb testing.TB, handle http.HandlerFunc, target string, into any) {
	tb.Helper()
	res := httptest.NewRecorder()
	handle(res, httptest.NewRequest(http.MethodGet, target, nil))
	if res.Code != http.StatusOK {
		tb.Fatalf("GET %s: status = %d body=%.300s", target, res.Code, res.Body.String())
	}
	if err := json.Unmarshal(res.Body.Bytes(), into); err != nil {
		tb.Fatalf("GET %s: decode response: %v", target, err)
	}
}

// Annotating thousands of events turns an annotation filter into an event-ID
// list of that size. The list, the facet counts and every histogram must still
// describe the same events.
func TestAnnotationFilterTotalsAgreeForThousandsOfEvents(t *testing.T) {
	const events, annotated = 4500, 3000
	handler := newScaledAPIHandler(t, events)
	for _, id := range firstEventIDs(t, handler, annotated) {
		if err := handler.annotations.AddTag(id, "ai-reviewed", storage.AnnotationCategoryAgent); err != nil {
			t.Fatalf("AddTag(%s) error = %v", id, err)
		}
	}

	var list storage.EventsResult
	fetchJSON(t, handler.HandleEvents, "/api/events?tagged_by=agent&limit=100", &list)
	if list.Total != annotated || len(list.Events) != 100 || !list.HasMore {
		t.Fatalf("tagged list: total=%d events=%d hasMore=%v, want total=%d", list.Total, len(list.Events), list.HasMore, annotated)
	}

	var counts storage.FilteredCountsResult
	fetchJSON(t, handler.HandleFilteredCounts, "/api/filtered-counts?tagged_by=agent", &counts)
	var objectTotal, timeKindTotal int64
	for _, count := range counts.ObjectTypes {
		objectTotal += count
	}
	for _, count := range counts.TimeKinds {
		timeKindTotal += count
	}
	if objectTotal != list.Total || timeKindTotal != list.Total {
		t.Fatalf("filtered counts: object types=%d time kinds=%d, want list total %d", objectTotal, timeKindTotal, list.Total)
	}

	var byType []storage.BucketByType
	fetchJSON(t, handler.HandleBucketsByType, "/api/buckets-by-type?bucket=hour&tagged_by=agent", &byType)
	var plain []storage.Bucket
	fetchJSON(t, handler.HandleBuckets, "/api/buckets?bucket=hour&tagged_by=agent", &plain)
	var byScore []storage.ScoreBucket
	fetchJSON(t, handler.HandleBucketsByScore, "/api/buckets-by-score?bucket=hour&tagged_by=agent", &byScore)
	var byTypeTotal, plainTotal, byScoreTotal int64
	for _, bucket := range byType {
		byTypeTotal += bucket.Total
	}
	for _, bucket := range plain {
		plainTotal += bucket.Count
	}
	for _, bucket := range byScore {
		byScoreTotal += bucket.Count
	}
	if len(byType) < 2 || byTypeTotal != list.Total || plainTotal != list.Total || byScoreTotal != list.Total {
		t.Fatalf("histograms: %d buckets, totals by type=%d plain=%d by score=%d, want list total %d",
			len(byType), byTypeTotal, plainTotal, byScoreTotal, list.Total)
	}

	// The unfiltered case is bigger, so the agreement above is not trivial.
	var all storage.EventsResult
	fetchJSON(t, handler.HandleEvents, "/api/events?limit=10", &all)
	if all.Total != events {
		t.Fatalf("unfiltered total = %d, want %d", all.Total, events)
	}
}

// Every lane total, every lane page and the export must agree when each lane
// holds hundreds of events. Annotations that point at events which no longer
// exist have to be left out of every count.
func TestCaseLaneTotalsAndPagesAgreeForHundredsOfEventsPerLane(t *testing.T) {
	const perLane, orphans = 300, 25
	handler := newScaledAPIHandler(t, 5*perLane+100)
	ids := firstEventIDs(t, handler, 5*perLane)
	chunk := func(lane int) []string { return ids[lane*perLane : (lane+1)*perLane] }
	orphanIDs := make([]string, orphans)
	for i := range orphanIDs {
		orphanIDs[i] = fmt.Sprintf("%016x", 0xdead000000000000+uint64(i))
	}

	assess := func(id string, verdict string) {
		t.Helper()
		if _, _, err := handler.annotations.UpsertAIAssessmentWithOutcome(storage.AIAssessment{
			EventID: id, RunID: "run-1", ScenarioID: "scenario", Verdict: verdict, Confidence: 0.9, Summary: "assessed",
		}); err != nil {
			t.Fatalf("UpsertAIAssessmentWithOutcome(%s) error = %v", id, err)
		}
	}
	tag := func(id string) {
		t.Helper()
		if err := handler.annotations.AddTag(id, "ai-reviewed", storage.AnnotationCategoryAgent); err != nil {
			t.Fatalf("AddTag(%s) error = %v", id, err)
		}
	}
	comment := func(id string) {
		t.Helper()
		if err := handler.annotations.AddComment(id, "analyst note"); err != nil {
			t.Fatalf("AddComment(%s) error = %v", id, err)
		}
	}
	dismiss := func(id string) {
		t.Helper()
		if _, err := handler.annotations.DismissCaseEvent(id, storage.CaseDispositionReasonNotRelevant, ""); err != nil {
			t.Fatalf("DismissCaseEvent(%s) error = %v", id, err)
		}
	}

	// Lane 0 is actionable through a human comment, lane 1 is AI-cleared, lane 2
	// is actionable through a malicious assessment, lane 3 needs review and lane 4
	// is dismissed. Orphan IDs are added to four of the lanes.
	for _, id := range chunk(0) {
		comment(id)
	}
	for _, id := range chunk(1) {
		tag(id)
		assess(id, storage.AIAssessmentVerdictBenign)
	}
	for _, id := range chunk(2) {
		tag(id)
		assess(id, storage.AIAssessmentVerdictMalicious)
	}
	for _, id := range chunk(3) {
		tag(id)
	}
	for _, id := range chunk(4) {
		comment(id)
		dismiss(id)
	}
	for i, id := range orphanIDs {
		switch i % 4 {
		case 0:
			comment(id)
		case 1:
			tag(id)
			assess(id, storage.AIAssessmentVerdictBenign)
		case 2:
			tag(id)
		case 3:
			comment(id)
			dismiss(id)
		}
	}

	wantTotals := map[string]int{
		caseLaneActionable:  2 * perLane,
		caseLaneAICleared:   perLane,
		caseLaneNeedsReview: perLane,
		caseLaneDismissed:   perLane,
	}
	wantIDs := map[string]map[string]bool{
		caseLaneActionable:  {},
		caseLaneAICleared:   {},
		caseLaneNeedsReview: {},
		caseLaneDismissed:   {},
	}
	for _, id := range chunk(0) {
		wantIDs[caseLaneActionable][id] = true
	}
	// A benign verdict clears only an event scored below THOR's Warning band;
	// the others wait in Needs review.
	benign, err := handler.query.GetEvents(storage.EventsFilter{EventIDs: chunk(1), Limit: perLane})
	if err != nil || len(benign.Events) != perLane {
		t.Fatalf("load benign lane events: %d events, err=%v", len(benign.Events), err)
	}
	for _, event := range benign.Events {
		if event.Score >= 60 {
			wantIDs[caseLaneNeedsReview][event.EventID] = true
			wantTotals[caseLaneNeedsReview]++
			wantTotals[caseLaneAICleared]--
		} else {
			wantIDs[caseLaneAICleared][event.EventID] = true
		}
	}
	for _, id := range chunk(2) {
		wantIDs[caseLaneActionable][id] = true
	}
	for _, id := range chunk(3) {
		wantIDs[caseLaneNeedsReview][id] = true
	}
	for _, id := range chunk(4) {
		wantIDs[caseLaneDismissed][id] = true
	}

	for lane, want := range wantTotals {
		t.Run(lane, func(t *testing.T) {
			response := requestCaseLane(t, handler, "/api/case-events?lane="+lane+"&limit=50")
			if len(response.LaneTotals) != len(wantTotals) {
				t.Fatalf("lane_totals = %#v, want %#v", response.LaneTotals, wantTotals)
			}
			for name, total := range wantTotals {
				if response.LaneTotals[name] != total {
					t.Fatalf("lane_totals = %#v, want %#v", response.LaneTotals, wantTotals)
				}
			}
			if response.DismissedTotal != perLane {
				t.Fatalf("dismissed_total = %d, want %d", response.DismissedTotal, perLane)
			}
			if response.Total != int64(want) || len(response.Events) != 50 || !response.HasMore {
				t.Fatalf("%s page: total=%d events=%d hasMore=%v, want total=%d", lane, response.Total, len(response.Events), response.HasMore, want)
			}

			// The export holds the whole lane and nothing else.
			res := httptest.NewRecorder()
			handler.HandleCaseEventsExport(res, httptest.NewRequest(http.MethodGet, "/api/case-events/export?format=csv&lane="+lane, nil))
			if res.Code != http.StatusOK {
				t.Fatalf("export status = %d body=%.300s", res.Code, res.Body.String())
			}
			rows, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(res.Body.Bytes(), []byte("\xEF\xBB\xBF")))).ReadAll()
			if err != nil {
				t.Fatalf("parse export: %v", err)
			}
			if len(rows) != want+1 {
				t.Fatalf("%s export has %d rows, want header + %d", lane, len(rows), want)
			}
			eventIDColumn := -1
			for i, name := range rows[0] {
				if name == "Event ID" {
					eventIDColumn = i
				}
			}
			if eventIDColumn < 0 {
				t.Fatalf("export header = %v has no Event ID column", rows[0])
			}
			for _, row := range rows[1:] {
				if !wantIDs[lane][row[eventIDColumn]] {
					t.Fatalf("%s export contains %s, which does not belong to the lane", lane, row[eventIDColumn])
				}
			}
		})
	}

	// Without a lane the legacy "open" view returns actionable and needs-review.
	open := requestCaseLane(t, handler, "/api/case-events?limit=10")
	if open.Total != int64(wantTotals[caseLaneActionable]+wantTotals[caseLaneNeedsReview]) {
		t.Fatalf("open total = %d, want %d", open.Total, wantTotals[caseLaneActionable]+wantTotals[caseLaneNeedsReview])
	}
}

// benchSize reads a positive integer benchmark knob from the environment.
func benchSize(tb testing.TB, name string, fallback int) int {
	tb.Helper()
	raw := os.Getenv(name)
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		tb.Fatalf("%s=%q is not a positive integer", name, raw)
	}
	return value
}

// BenchmarkAnnotationFilterRequests times the requests the web UI repeats on
// every filter change, and on every data-revision change of a live case, when a
// large share of the case is annotated: the event list, the facet counts and the
// histogram for an annotation filter, one Case View page, and a Case View export.
// The setup (import and annotation writes) is not timed. The defaults finish in
// seconds; the numbers in the change that introduced this benchmark used:
//
//	THOR_LENS_BENCH_EVENTS=200000 THOR_LENS_BENCH_ANNOTATED=60000 \
//	  go test ./internal/server -run '^$' -bench AnnotationFilterRequests -benchtime=1x -count=3
func BenchmarkAnnotationFilterRequests(b *testing.B) {
	events := benchSize(b, "THOR_LENS_BENCH_EVENTS", 100_000)
	annotated := benchSize(b, "THOR_LENS_BENCH_ANNOTATED", 10_000)
	if annotated > events {
		b.Fatalf("THOR_LENS_BENCH_ANNOTATED=%d exceeds THOR_LENS_BENCH_EVENTS=%d", annotated, events)
	}
	handler := newScaledAPIHandler(b, events)
	for i, id := range firstEventIDs(b, handler, annotated) {
		verdict := storage.AIAssessmentVerdictBenign
		if i%7 == 0 {
			verdict = storage.AIAssessmentVerdictMalicious
		}
		if _, _, err := handler.annotations.UpsertAIAssessmentWithOutcome(storage.AIAssessment{
			EventID: id, RunID: "run-1", ScenarioID: "scenario", Verdict: verdict, Confidence: 0.9, Summary: "assessed",
		}); err != nil {
			b.Fatalf("UpsertAIAssessmentWithOutcome(%s) error = %v", id, err)
		}
		if err := handler.annotations.AddTag(id, "ai-reviewed", storage.AnnotationCategoryAgent); err != nil {
			b.Fatalf("AddTag(%s) error = %v", id, err)
		}
	}

	for _, request := range []struct {
		name   string
		handle http.HandlerFunc
		target string
	}{
		{"events_tagged_by_agent", handler.HandleEvents, "/api/events?tagged_by=agent&limit=100"},
		{"filtered_counts_tagged_by_agent", handler.HandleFilteredCounts, "/api/filtered-counts?tagged_by=agent"},
		{"buckets_by_type_tagged_by_agent", handler.HandleBucketsByType, "/api/buckets-by-type?bucket=day&tagged_by=agent"},
		{"case_events_actionable", handler.HandleCaseEvents, "/api/case-events?lane=actionable&limit=50"},
		{"case_events_export_csv", handler.HandleCaseEventsExport, "/api/case-events/export?format=csv&lane=ai_cleared"},
	} {
		b.Run(request.name, func(b *testing.B) {
			for b.Loop() {
				res := httptest.NewRecorder()
				request.handle(res, httptest.NewRequest(http.MethodGet, request.target, nil))
				if res.Code != http.StatusOK {
					b.Fatalf("GET %s: status = %d body=%.300s", request.target, res.Code, res.Body.String())
				}
			}
		})
	}
}
