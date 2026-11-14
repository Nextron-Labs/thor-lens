package server

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

// agentRunFixture is the three-event contract case with a run history: the
// events score 90, 80 and 70, highest first.
type agentRunFixture struct {
	handler *APIHandler
	mux     *http.ServeMux
	events  []string
}

func newAgentRunFixture(t *testing.T, runIDs ...string) agentRunFixture {
	t.Helper()
	handler := newScoredAPIContractHandler(t, 90, 80, 40)
	store, err := status.NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, runID := range runIDs {
		if err := store.CreateRunWithScenarioID(runID, "scenario-"+runID, "Scenario "+runID, "scenario.yaml", false); err != nil {
			t.Fatal(err)
		}
	}
	handler.agentService = &AgentService{statusStore: store, workers: make(map[string]*AgentWorker)}
	result, err := handler.query.GetEvents(storage.EventsFilter{SortBy: "score", SortDescending: true, Limit: 10})
	if err != nil || len(result.Events) != 3 {
		t.Fatalf("fixture events: %#v, %v", result, err)
	}
	events := make([]string, len(result.Events))
	for i, event := range result.Events {
		events[i] = event.EventID
	}
	mux := http.NewServeMux()
	registerCaseAPIRoutes(mux, handler, true)
	return agentRunFixture{handler: handler, mux: mux, events: events}
}

func (f agentRunFixture) assess(t *testing.T, runID, eventID, verdict string, confidence float64) {
	t.Helper()
	upsertCaseLaneAssessment(t, f.handler, storage.AIAssessment{
		EventID:    eventID,
		RunID:      runID,
		ScenarioID: "scenario-" + runID,
		Verdict:    verdict,
		Confidence: confidence,
		Summary:    verdict + " by " + runID,
	})
}

func (f agentRunFixture) tag(t *testing.T, runID, eventID, tag string) {
	t.Helper()
	provenance := storage.AnnotationProvenance{RunID: runID, ScenarioID: "scenario-" + runID}
	if err := f.handler.annotations.AddTagWithProvenance(eventID, tag, provenance); err != nil {
		t.Fatalf("tag %s by %s: %v", eventID, runID, err)
	}
}

func (f agentRunFixture) get(target string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	f.mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, target, nil))
	return response
}

type outcomeAnswer struct {
	RunID           string         `json:"run_id"`
	Verdicts        map[string]int `json:"verdicts"`
	AnnotatedEvents int            `json:"annotated_events"`
	CaseEvents      int            `json:"case_events"`
	Decisions       map[string]int `json:"decisions"`
	Top             []struct {
		EventID   string  `json:"event_id"`
		Title     string  `json:"title"`
		Score     float64 `json:"score"`
		Verdict   string  `json:"verdict"`
		Confirmed bool    `json:"confirmed"`
	} `json:"top"`
}

func (f agentRunFixture) outcome(t *testing.T, runID string) outcomeAnswer {
	t.Helper()
	response := f.get("/api/agents/runs/" + runID + "/outcome")
	if response.Code != http.StatusOK {
		t.Fatalf("outcome of %s: status = %d body = %s", runID, response.Code, response.Body.String())
	}
	var answer outcomeAnswer
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode outcome %s: %v", response.Body.String(), err)
	}
	return answer
}

// topOf lists the event and verdict of each top item, with a mark for a
// confirmed one.
func topOf(answer outcomeAnswer) []string {
	top := make([]string, 0, len(answer.Top))
	for _, item := range answer.Top {
		entry := item.EventID + ":" + item.Verdict
		if item.Confirmed {
			entry += ":confirmed"
		}
		top = append(top, entry)
	}
	return top
}

func TestAgentRunOutcomeSummarizesTheRunsAssessments(t *testing.T) {
	f := newAgentRunFixture(t, "run-a", "run-b")
	high, mid, low := f.events[0], f.events[1], f.events[2]
	f.assess(t, "run-a", high, storage.AIAssessmentVerdictMalicious, 0.9)
	f.assess(t, "run-a", mid, storage.AIAssessmentVerdictSuspicious, 0.8)
	f.assess(t, "run-a", low, storage.AIAssessmentVerdictBenign, 0.95)
	// An event that is no longer in the timeline counts as an assessment, not
	// as a Case item.
	f.assess(t, "run-a", "removed-event", storage.AIAssessmentVerdictMalicious, 0.9)
	f.tag(t, "run-a", mid, "cobalt-strike")
	// Another run's conclusion on the same event is not run-a's.
	f.assess(t, "run-b", low, storage.AIAssessmentVerdictMalicious, 0.9)

	answer := f.outcome(t, "run-a")
	if answer.RunID != "run-a" {
		t.Errorf("run_id = %q", answer.RunID)
	}
	wantVerdicts := map[string]int{"malicious": 2, "suspicious": 1, "benign": 1, "unknown": 0}
	if !reflect.DeepEqual(answer.Verdicts, wantVerdicts) {
		t.Errorf("verdicts = %v, want %v", answer.Verdicts, wantVerdicts)
	}
	if answer.AnnotatedEvents != 1 || answer.CaseEvents != 3 {
		t.Errorf("annotated_events = %d, case_events = %d, want 1 and 3", answer.AnnotatedEvents, answer.CaseEvents)
	}
	if want := map[string]int{"open": 3, "confirmed": 0, "dismissed": 0}; !reflect.DeepEqual(answer.Decisions, want) {
		t.Errorf("decisions = %v, want %v", answer.Decisions, want)
	}
	// The most severe verdict leads; a benign conclusion is not a top item.
	if got, want := topOf(answer), []string{high + ":malicious", mid + ":suspicious"}; !reflect.DeepEqual(got, want) {
		t.Errorf("top = %v, want %v", got, want)
	}
	if answer.Top[0].Score != 90 || answer.Top[0].Title == "" {
		t.Errorf("top item = %+v, want the score-90 event with its title", answer.Top[0])
	}

	// An analyst's decisions: a confirmed item stays on top and says so, a
	// dismissed one leaves the top list.
	setCaseVerdict(t, f.handler, high, `{"disposition":"confirmed","reason":"malicious"}`)
	setCaseVerdict(t, f.handler, mid, `{"disposition":"dismissed","reason":"false_positive"}`)
	answer = f.outcome(t, "run-a")
	if want := map[string]int{"open": 1, "confirmed": 1, "dismissed": 1}; !reflect.DeepEqual(answer.Decisions, want) {
		t.Errorf("decisions after the analyst = %v, want %v", answer.Decisions, want)
	}
	if got, want := topOf(answer), []string{high + ":malicious:confirmed"}; !reflect.DeepEqual(got, want) {
		t.Errorf("top after the analyst = %v, want %v", got, want)
	}

	// Undoing the run's changes leaves nothing of it in the case.
	if _, err := f.handler.annotations.RevertAgentAnnotations("run-a"); err != nil {
		t.Fatal(err)
	}
	answer = f.outcome(t, "run-a")
	if want := map[string]int{"malicious": 0, "suspicious": 0, "benign": 0, "unknown": 0}; !reflect.DeepEqual(answer.Verdicts, want) {
		t.Errorf("verdicts after undo = %v, want none", answer.Verdicts)
	}
	if answer.AnnotatedEvents != 0 || answer.CaseEvents != 0 || len(answer.Top) != 0 {
		t.Errorf("after undo: annotated %d, case events %d, top %v; want nothing", answer.AnnotatedEvents, answer.CaseEvents, topOf(answer))
	}
}

// A run that only tagged events (older scenarios, or one whose assessments
// were not stored) has items without a verdict, ranked by score.
func TestAgentRunOutcomeOfARunWithoutAssessments(t *testing.T) {
	f := newAgentRunFixture(t, "run-tags", "run-empty")
	f.tag(t, "run-tags", f.events[2], "persistence")
	f.tag(t, "run-tags", f.events[1], "persistence")

	answer := f.outcome(t, "run-tags")
	if want := map[string]int{"malicious": 0, "suspicious": 0, "benign": 0, "unknown": 0}; !reflect.DeepEqual(answer.Verdicts, want) {
		t.Errorf("verdicts = %v, want none", answer.Verdicts)
	}
	if answer.AnnotatedEvents != 2 || answer.CaseEvents != 2 {
		t.Errorf("annotated_events = %d, case_events = %d, want 2 and 2", answer.AnnotatedEvents, answer.CaseEvents)
	}
	if got, want := topOf(answer), []string{f.events[1] + ":", f.events[2] + ":"}; !reflect.DeepEqual(got, want) {
		t.Errorf("top = %v, want %v", got, want)
	}

	empty := f.outcome(t, "run-empty")
	if empty.CaseEvents != 0 || empty.Top == nil || len(empty.Top) != 0 {
		t.Errorf("run without results: case events %d, top %#v; want 0 and []", empty.CaseEvents, empty.Top)
	}
	if response := f.get("/api/agents/runs/run-unknown/outcome"); response.Code != http.StatusNotFound {
		t.Errorf("unknown run: status = %d body = %s, want 404", response.Code, response.Body.String())
	}
}

// View in Case opens the Case view on one run's items: run_id narrows the
// lanes, their totals, the pages and the export to the events the run
// assessed or annotated.
func TestCaseEventsFilterByAgentRun(t *testing.T) {
	f := newAgentRunFixture(t, "run-1", "run-2", "run-3")
	high, mid, low := f.events[0], f.events[1], f.events[2]
	f.assess(t, "run-1", high, storage.AIAssessmentVerdictMalicious, 0.9)
	f.assess(t, "run-1", low, storage.AIAssessmentVerdictBenign, 0.95)
	f.assess(t, "run-2", mid, storage.AIAssessmentVerdictSuspicious, 0.8)
	f.assess(t, "run-2", high, storage.AIAssessmentVerdictMalicious, 0.9)
	f.tag(t, "run-3", low, "persistence")

	eventIDs := func(response caseLaneResponse) []string {
		ids := make([]string, 0, len(response.Events))
		for _, event := range response.Events {
			ids = append(ids, event.EventID)
		}
		return ids
	}
	tests := []struct {
		name   string
		query  string
		events []string
		totals map[string]int
	}{
		{"no filter", "lane=actionable", []string{high, mid},
			map[string]int{"actionable": 2, "needs_review": 0, "ai_cleared": 1, "dismissed": 0}},
		{"run-1", "lane=actionable&run_id=run-1", []string{high},
			map[string]int{"actionable": 1, "needs_review": 0, "ai_cleared": 1, "dismissed": 0}},
		{"run-1 cleared", "lane=ai_cleared&run_id=run-1", []string{low},
			map[string]int{"actionable": 1, "needs_review": 0, "ai_cleared": 1, "dismissed": 0}},
		{"run-2", "lane=actionable&run_id=run-2", []string{high, mid},
			map[string]int{"actionable": 2, "needs_review": 0, "ai_cleared": 0, "dismissed": 0}},
		// A tag-only run: the lane comes from every run's assessments.
		{"run-3", "lane=ai_cleared&run_id=run-3", []string{low},
			map[string]int{"actionable": 0, "needs_review": 0, "ai_cleared": 1, "dismissed": 0}},
		{"run-3 human tags", "lane=ai_cleared&run_id=run-3&types=tag&categories=human", []string{},
			map[string]int{"actionable": 0, "needs_review": 0, "ai_cleared": 0, "dismissed": 0}},
		{"unknown run", "lane=actionable&run_id=run-unknown", []string{},
			map[string]int{"actionable": 0, "needs_review": 0, "ai_cleared": 0, "dismissed": 0}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := requestCaseLane(t, f.handler, "/api/case-events?"+test.query+"&sort_direction=desc&limit=10")
			if got := eventIDs(response); !sameStrings(got, test.events) {
				t.Errorf("events = %v, want %v", got, test.events)
			}
			if !reflect.DeepEqual(response.LaneTotals, test.totals) {
				t.Errorf("lane_totals = %v, want %v", response.LaneTotals, test.totals)
			}
			if response.Total != int64(len(test.events)) {
				t.Errorf("total = %d, want %d", response.Total, len(test.events))
			}
		})
	}

	// Pages of a filtered lane add up to its total.
	first := requestCaseLane(t, f.handler, "/api/case-events?lane=actionable&run_id=run-2&limit=1")
	second := requestCaseLane(t, f.handler, "/api/case-events?lane=actionable&run_id=run-2&limit=1&offset=1")
	if first.Total != 2 || !first.HasMore || second.HasMore ||
		!sameStrings(append(eventIDs(first), eventIDs(second)...), []string{high, mid}) {
		t.Errorf("pages = %v (total %d, more %t) and %v (more %t), want both run-2 events",
			eventIDs(first), first.Total, first.HasMore, eventIDs(second), second.HasMore)
	}

	// The export of the filtered lane holds the run's items only.
	export := httptest.NewRecorder()
	f.handler.HandleCaseEventsExport(export, httptest.NewRequest(http.MethodGet,
		"/api/case-events/export?format=csv&lane=actionable&run_id=run-1", nil))
	if export.Code != http.StatusOK {
		t.Fatalf("export status = %d body = %s", export.Code, export.Body.String())
	}
	rows, err := csv.NewReader(strings.NewReader(export.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("read export: %v", err)
	}
	if len(rows) != 2 || !strings.Contains(strings.Join(rows[1], ","), high) {
		t.Errorf("export rows = %v, want the header and run-1's actionable event %s", rows, high)
	}
}

func sameStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	seen := make(map[string]int, len(got))
	for _, value := range got {
		seen[value]++
	}
	for _, value := range want {
		if seen[value] == 0 {
			return false
		}
		seen[value]--
	}
	return true
}
