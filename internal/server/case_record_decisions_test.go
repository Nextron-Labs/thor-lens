package server

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

// The source records of the fixture: the path of each, its score and the
// time kinds of its timeline points.
var sourceRecordFixture = []struct {
	path       string
	score      int
	timestamps string
}{
	{`C:\Temp\record-a.exe`, 80, `"MODIFIED":"2026-01-08T14:05:07Z","CREATED":"2026-01-08T14:01:07Z","ACCESSED":"2026-01-08T14:09:07Z"`},
	{`C:\Temp\record-b.exe`, 70, `"MODIFIED":"2026-01-08T14:03:07Z"`},
	{`C:\Temp\record-c.exe`, 75, `"MODIFIED":"2026-01-08T14:04:07Z","CREATED":"2026-01-08T14:02:07Z"`},
}

// newSourceRecordAPIHandler imports the records of sourceRecordFixture, each
// line one source record with a timeline point per timestamp, tags every
// point as an analyst would, so that all of them are Actionable, and returns
// the routes with the event IDs of each record's points, keyed by its path.
func newSourceRecordAPIHandler(t *testing.T) (*APIHandler, http.Handler, map[string][]string) {
	t.Helper()
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "audit.jsonl")
	var log strings.Builder
	for _, record := range sourceRecordFixture {
		path, err := json.Marshal(record.path)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&log, `{"id":"file:%s","object":{"type":"file","path":%s},"timestamps":{%s},"reasons":[{"signature":{"score":%d}}]}`+"\n",
			strings.Trim(string(path), `"`), path, record.timestamps, record.score)
	}
	if err := os.WriteFile(logPath, []byte(log.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Run(importer.Config{
		LogPaths:  []string{logPath},
		CaseName:  "source-records",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
	}); err != nil {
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
	handler := NewAPIHandler(query, annotations, caseDir, nil)

	result, err := query.GetEvents(storage.EventsFilter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	records := make(map[string][]string)
	for _, event := range result.Events {
		records[event.Entity] = append(records[event.Entity], event.EventID)
		if err := annotations.AddTag(event.EventID, "triage", storage.AnnotationCategoryHuman); err != nil {
			t.Fatal(err)
		}
	}
	for _, record := range sourceRecordFixture {
		points := records[record.path]
		if want := strings.Count(record.timestamps, ":") / 3; len(points) != want {
			t.Fatalf("record %s has %d points %v, want %d", record.path, len(points), points, want)
		}
		slices.Sort(points)
	}
	mux := http.NewServeMux()
	registerCaseAPIRoutes(mux, handler, false)
	return handler, mux, records
}

// serveCaseRoute sends a request with an optional JSON body to routes.
func serveCaseRoute(routes http.Handler, method, target, body string) *httptest.ResponseRecorder {
	var request *http.Request
	if body == "" {
		request = httptest.NewRequest(method, target, nil)
	} else {
		request = httptest.NewRequest(method, target, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	routes.ServeHTTP(response, request)
	return response
}

// caseLaneEventIDs returns the IDs of the events GET /api/case-events lists
// for query, in its order, and the lane totals.
func caseLaneEventIDs(t *testing.T, routes http.Handler, query string) ([]string, map[string]int) {
	t.Helper()
	response := serveCaseRoute(routes, http.MethodGet, "/api/case-events?limit=200&"+query, "")
	if response.Code != http.StatusOK {
		t.Fatalf("case events %s: status = %d body=%s", query, response.Code, response.Body.String())
	}
	var lane caseLaneResponse
	if err := json.Unmarshal(response.Body.Bytes(), &lane); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(lane.Events))
	for i, event := range lane.Events {
		ids[i] = event.EventID
	}
	return ids, lane.LaneTotals
}

// caseExportEventIDs returns the Event ID column of the lane's CSV export.
func caseExportEventIDs(t *testing.T, routes http.Handler, query string) []string {
	t.Helper()
	response := serveCaseRoute(routes, http.MethodGet, "/api/case-events/export?format=csv&"+query, "")
	if response.Code != http.StatusOK {
		t.Fatalf("case export %s: status = %d body=%s", query, response.Code, response.Body.String())
	}
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(response.Body.String(), "\ufeff"))).ReadAll()
	if err != nil || len(rows) == 0 {
		t.Fatalf("parse case export: %v", err)
	}
	column := slices.Index(rows[0], "Event ID")
	ids := make([]string, 0, len(rows)-1)
	for _, row := range rows[1:] {
		ids = append(ids, row[column])
	}
	return ids
}

func sortedIDs(ids []string) []string {
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	return sorted
}

// A verdict on one timeline point covers every point of its source record:
// the Case view sends it for the points it has loaded, and the record's other
// points must not come back further down the lane or in its export.
func TestCaseVerdictCoversEveryPointOfItsSourceRecord(t *testing.T) {
	handler, routes, records := newSourceRecordAPIHandler(t)
	recordA := records[`C:\Temp\record-a.exe`]
	others := sortedIDs(append(slices.Clone(records[`C:\Temp\record-b.exe`]), records[`C:\Temp\record-c.exe`]...))

	response := serveCaseRoute(routes, http.MethodPut, "/api/event/"+recordA[0]+"/case-disposition",
		`{"disposition":"dismissed","reason":"duplicate"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("dismiss: status = %d body=%s", response.Code, response.Body.String())
	}
	actionable, totals := caseLaneEventIDs(t, routes, "lane=actionable")
	if got := sortedIDs(actionable); !slices.Equal(got, others) {
		t.Fatalf("Actionable after dismissing one point of record A = %v, want only the other records %v", got, others)
	}
	if totals[caseLaneActionable] != 3 || totals[caseLaneDismissed] != 3 {
		t.Fatalf("lane totals = %v, want 3 Actionable and the 3 points of record A Dismissed", totals)
	}
	if exported := sortedIDs(caseExportEventIDs(t, routes, "lane=actionable")); !slices.Equal(exported, others) {
		t.Fatalf("Actionable export = %v, want only the other records %v", exported, others)
	}
	dismissed, _ := caseLaneEventIDs(t, routes, "lane=dismissed")
	if got := sortedIDs(dismissed); !slices.Equal(got, recordA) {
		t.Fatalf("Dismissed = %v, want every point of record A %v", got, recordA)
	}
	for _, eventID := range recordA {
		disposition, err := handler.annotations.GetCaseDisposition(eventID)
		if err != nil || disposition == nil || disposition.Status != storage.CaseDispositionDismissed ||
			disposition.Reason != storage.CaseDispositionReasonDuplicate {
			t.Fatalf("disposition of point %s = %+v, %v; want dismissed as duplicate", eventID, disposition, err)
		}
	}
	// A worker cannot annotate a point of the record either.
	if err := handler.annotations.AddCommentWithCategory(recordA[2], "AI note", storage.AnnotationCategoryAgent); !errors.Is(err, storage.ErrHumanDispositionBlocksAgent) {
		t.Fatalf("agent comment on another point of the dismissed record: error = %v, want the human-disposition guard", err)
	}

	// Restoring through another point restores the record.
	response = serveCaseRoute(routes, http.MethodDelete, "/api/event/"+recordA[1]+"/case-disposition", "")
	if response.Code != http.StatusOK {
		t.Fatalf("restore: status = %d body=%s", response.Code, response.Body.String())
	}
	actionable, totals = caseLaneEventIDs(t, routes, "lane=actionable")
	if len(actionable) != 6 || totals[caseLaneDismissed] != 0 {
		t.Fatalf("after restoring record A: Actionable = %v, totals = %v; want all 6 points back", actionable, totals)
	}
}

type caseDispositionsTestResponse struct {
	Results []struct {
		EventID string `json:"event_id"`
		Points  []struct {
			EventID  string                   `json:"event_id"`
			Previous *storage.CaseDisposition `json:"previous"`
			Changed  bool                     `json:"changed"`
		} `json:"points"`
	} `json:"results"`
	Changed int `json:"changed"`
}

// POST /api/case-dispositions decides several items in one request: the bulk
// verdict of the Case view, and its Undo, which returns each point to the
// decision it had before.
func TestCaseDispositionsRouteDecidesSeveralRecords(t *testing.T) {
	handler, routes, records := newSourceRecordAPIHandler(t)
	recordA, recordB, recordC := records[`C:\Temp\record-a.exe`], records[`C:\Temp\record-b.exe`], records[`C:\Temp\record-c.exe`]
	if _, err := handler.annotations.ConfirmCaseEvent(recordC[0], storage.CaseConfirmationSuspicious, ""); err != nil {
		t.Fatal(err)
	}

	response := serveCaseRoute(routes, http.MethodPost, "/api/case-dispositions", fmt.Sprintf(
		`{"decisions":[{"disposition":"dismissed","reason":"benign_expected","note":"Patch run","event_ids":[%q,%q]}]}`,
		recordA[1], recordC[0]))
	if response.Code != http.StatusOK {
		t.Fatalf("batch dismissal: status = %d body=%s", response.Code, response.Body.String())
	}
	var batch caseDispositionsTestResponse
	if err := json.Unmarshal(response.Body.Bytes(), &batch); err != nil {
		t.Fatalf("decode %s: %v", response.Body.String(), err)
	}
	if len(batch.Results) != 2 || batch.Results[0].EventID != recordA[1] || batch.Results[1].EventID != recordC[0] {
		t.Fatalf("results = %+v, want one per requested event, in request order", batch.Results)
	}
	for i, record := range [][]string{recordA, recordC} {
		var points []string
		for _, point := range batch.Results[i].Points {
			points = append(points, point.EventID)
			if !point.Changed {
				t.Fatalf("point %s did not change", point.EventID)
			}
			// Point C0 was confirmed; the others had no decision.
			if wantConfirmed := point.EventID == recordC[0]; wantConfirmed != (point.Previous != nil) ||
				(wantConfirmed && point.Previous.Status != storage.CaseDispositionConfirmed) {
				t.Fatalf("previous decision of %s = %+v", point.EventID, point.Previous)
			}
		}
		if !slices.Equal(points, record) {
			t.Fatalf("points of result %d = %v, want every point of its record %v", i, points, record)
		}
	}
	if batch.Changed != 5 {
		t.Fatalf("changed = %d, want 5", batch.Changed)
	}
	dismissed, totals := caseLaneEventIDs(t, routes, "lane=dismissed")
	if want := sortedIDs(append(slices.Clone(recordA), recordC...)); !slices.Equal(sortedIDs(dismissed), want) ||
		totals[caseLaneActionable] != len(recordB) {
		t.Fatalf("Dismissed = %v, totals = %v; want records A and C %v", dismissed, totals, want)
	}
	disposition, err := handler.annotations.GetCaseDisposition(recordC[1])
	if err != nil || disposition == nil || disposition.Reason != storage.CaseDispositionReasonBenignExpected || disposition.Note != "Patch run" {
		t.Fatalf("disposition of %s = %+v, %v; want the batch's reason and note", recordC[1], disposition, err)
	}

	// Undo names each point: the point that was confirmed is confirmed again,
	// and only the points it names change.
	undo := fmt.Sprintf(`{"scope":"event","decisions":[`+
		`{"disposition":"confirmed","reason":"suspicious","event_ids":[%q]},`+
		`{"disposition":"active","event_ids":[%q,%q,%q,%q]}]}`,
		recordC[0], recordA[0], recordA[1], recordA[2], recordC[1])
	response = serveCaseRoute(routes, http.MethodPost, "/api/case-dispositions", undo)
	if response.Code != http.StatusOK {
		t.Fatalf("undo: status = %d body=%s", response.Code, response.Body.String())
	}
	for eventID, want := range map[string]string{
		recordA[0]: storage.CaseDispositionActive,
		recordC[0]: storage.CaseDispositionConfirmed,
		recordC[1]: storage.CaseDispositionActive,
	} {
		disposition, err := handler.annotations.GetCaseDisposition(eventID)
		if err != nil || disposition == nil || disposition.Status != want {
			t.Fatalf("after Undo, disposition of %s = %+v, %v; want %s", eventID, disposition, err, want)
		}
	}
	if dismissed, _ := caseLaneEventIDs(t, routes, "lane=dismissed"); len(dismissed) != 0 {
		t.Fatalf("Dismissed after Undo = %v, want none", dismissed)
	}

	response = serveCaseRoute(routes, http.MethodPost, "/api/case-dispositions", fmt.Sprintf(
		`{"scope":"event","decisions":[{"disposition":"dismissed","reason":"not_relevant","event_ids":[%q]}]}`, recordA[2]))
	if response.Code != http.StatusOK {
		t.Fatalf("one point: status = %d body=%s", response.Code, response.Body.String())
	}
	if dismissed, _ := caseLaneEventIDs(t, routes, "lane=dismissed"); !slices.Equal(dismissed, []string{recordA[2]}) {
		t.Fatalf("Dismissed after deciding one point = %v, want only %s", dismissed, recordA[2])
	}
}

// A batch is decided whole or not at all: an invalid decision answers 400 and
// an event the timeline does not have answers 404, and neither writes any of
// the batch.
func TestCaseDispositionsRouteRefusesAnInvalidBatchWhole(t *testing.T) {
	handler, routes, records := newSourceRecordAPIHandler(t)
	recordA, recordB := records[`C:\Temp\record-a.exe`], records[`C:\Temp\record-b.exe`]
	ids := func(count int) string {
		quoted := make([]string, count)
		for i := range quoted {
			quoted[i] = fmt.Sprintf("%q", fmt.Sprintf("%016x", i+1))
		}
		return strings.Join(quoted, ",")
	}
	dismiss := func(eventIDs string) string {
		return `{"decisions":[{"disposition":"dismissed","reason":"duplicate","event_ids":[` + eventIDs + `]}]}`
	}
	valid := fmt.Sprintf("%q", recordB[0])
	for _, test := range []struct {
		name    string
		body    string
		status  int
		message string
	}{
		{"no decisions", `{"decisions":[]}`, http.StatusBadRequest, "between 1 and 5000 events"},
		{"no events", dismiss(""), http.StatusBadRequest, "between 1 and 5000 events"},
		{"more than 5,000 events", dismiss(ids(5001)), http.StatusBadRequest, "between 1 and 5000 events"},
		{"unknown disposition", `{"decisions":[{"disposition":"deleted","event_ids":[` + valid + `]}]}`,
			http.StatusBadRequest, "disposition must be dismissed, confirmed or active"},
		{"invalid reason", `{"decisions":[{"disposition":"dismissed","reason":"maybe","event_ids":[` + valid + `]}]}`,
			http.StatusBadRequest, "invalid case disposition reason"},
		{"reason for active", `{"decisions":[{"disposition":"active","reason":"duplicate","event_ids":[` + valid + `]}]}`,
			http.StatusBadRequest, "takes no reason or note"},
		{"note too long", `{"decisions":[{"disposition":"dismissed","reason":"other","note":"` + strings.Repeat("x", 2001) + `","event_ids":[` + valid + `]}]}`,
			http.StatusBadRequest, "must not exceed 2000 characters"},
		{"malformed event ID", dismiss(valid + `,"not-an-event"`), http.StatusBadRequest, "invalid event ID"},
		{"two decisions for one record", fmt.Sprintf(
			`{"decisions":[{"disposition":"dismissed","reason":"duplicate","event_ids":[%q]},{"disposition":"confirmed","reason":"malicious","event_ids":[%q]}]}`,
			recordA[0], recordA[2]), http.StatusBadRequest, "two decisions"},
		{"unknown scope", `{"scope":"host","decisions":[{"disposition":"dismissed","reason":"duplicate","event_ids":[` + valid + `]}]}`,
			http.StatusBadRequest, "scope must be record or event"},
		{"unknown field", `{"items":[]}`, http.StatusBadRequest, "Invalid request body"},
		{"an event the timeline does not have", dismiss(valid + `,"deadbeefdeadbeef"`), http.StatusNotFound, `"missing_event_ids":["deadbeefdeadbeef"]`},
		// 5,000 events pass the size check; these are not in the timeline.
		{"5,000 unknown events", dismiss(ids(5000)), http.StatusNotFound, "5000 of 5000 events are not in the timeline"},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := serveCaseRoute(routes, http.MethodPost, "/api/case-dispositions", test.body)
			if response.Code != test.status || !strings.Contains(response.Body.String(), test.message) {
				t.Fatalf("status = %d body=%s; want %d with %q", response.Code, response.Body.String(), test.status, test.message)
			}
			dispositions, err := handler.annotations.GetCaseDispositions()
			if err != nil || len(dispositions) != 0 {
				t.Fatalf("dispositions after a refused batch = %v, %v; want none", dispositions, err)
			}
		})
	}
}

// The Case view searches, filters and sorts within the lane; the lane totals
// still count the whole lanes, and the export follows the search.
func TestCaseEventsSearchFilterAndScoreSortWithinTheLane(t *testing.T) {
	_, routes, records := newSourceRecordAPIHandler(t)
	recordA, recordB, recordC := records[`C:\Temp\record-a.exe`], records[`C:\Temp\record-b.exe`], records[`C:\Temp\record-c.exe`]

	found, totals := caseLaneEventIDs(t, routes, "lane=actionable&q=record-b")
	if !slices.Equal(found, recordB) || totals[caseLaneActionable] != 6 {
		t.Fatalf("search record-b = %v, totals = %v; want %v and the whole lane counted", found, totals, recordB)
	}
	found, _ = caseLaneEventIDs(t, routes, "lane=actionable&min_score=75")
	if want := sortedIDs(append(slices.Clone(recordA), recordC...)); !slices.Equal(sortedIDs(found), want) {
		t.Fatalf("min_score=75 = %v, want records A and C %v", found, want)
	}
	byScore := func(direction string) []string {
		found, _ := caseLaneEventIDs(t, routes, "lane=actionable&sort_by=score&sort_direction="+direction)
		scores := make([]string, len(found))
		for i, eventID := range found {
			switch {
			case slices.Contains(recordA, eventID):
				scores[i] = "80"
			case slices.Contains(recordB, eventID):
				scores[i] = "70"
			default:
				scores[i] = "75"
			}
		}
		return scores
	}
	if got := byScore("desc"); !slices.Equal(got, []string{"80", "80", "80", "75", "75", "70"}) {
		t.Fatalf("scores, highest first = %v", got)
	}
	if got := byScore("asc"); !slices.Equal(got, []string{"70", "75", "75", "80", "80", "80"}) {
		t.Fatalf("scores, lowest first = %v", got)
	}
	if exported := caseExportEventIDs(t, routes, "lane=actionable&q=record-b"); !slices.Equal(exported, recordB) {
		t.Fatalf("export of search record-b = %v, want %v", exported, recordB)
	}
	for _, query := range []string{"sort_by=name", "min_score=high", "min_score=101"} {
		response := serveCaseRoute(routes, http.MethodGet, "/api/case-events?lane=actionable&"+query, "")
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d body=%s, want 400", query, response.Code, response.Body.String())
		}
	}
}
