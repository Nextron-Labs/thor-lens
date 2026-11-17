package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/engine"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/NextronSystems/thor-lens/internal/agents/status"
)

// tracePage is the part of a thinking answer these tests read.
type tracePage struct {
	Entries []struct {
		Sequence *int64 `json:"sequence"`
		Phase    string `json:"phase"`
		Kind     string `json:"kind"`
		Summary  string `json:"summary"`
	} `json:"entries"`
	Count          int   `json:"count"`
	Total          int   `json:"total"`
	MoreBefore     bool  `json:"more_before"`
	MoreAfter      bool  `json:"more_after"`
	TrimmedEntries int64 `json:"trimmed_entries"`
}

func (p tracePage) sequences() []int64 {
	sequences := make([]int64, 0, len(p.Entries))
	for _, entry := range p.Entries {
		if entry.Sequence == nil {
			sequences = append(sequences, 0)
			continue
		}
		sequences = append(sequences, *entry.Sequence)
	}
	return sequences
}

// traceTestPhases are the phases and kinds of the entries of
// newTracePagingHandler's run, in turn.
var traceTestPhases = []struct{ phase, kind string }{
	{"planning", "plan"},
	{"querying", "retrieval"},
	{"analyzing", "analysis"},
	{"deciding", "decision"},
}

// newTracePagingHandler stores a finished run, "run-long", whose trace has
// entries entries: entry n has sequence n, the phase and kind
// traceTestPhases[(n-1)%4] and the summary "Entry n".
func newTracePagingHandler(t *testing.T, entries int) (*APIHandler, *status.StatusStore, string) {
	t.Helper()
	caseDir := t.TempDir()
	store, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.CreateRunWithScenarioID("run-long", "scenario-1", "Long run", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	trace := make([]status.InvestigationTraceEntry, entries)
	started := time.Date(2026, time.August, 5, 10, 0, 0, 0, time.UTC)
	for i := range trace {
		phase := traceTestPhases[i%len(traceTestPhases)]
		trace[i] = status.InvestigationTraceEntry{
			Timestamp: started.Add(time.Duration(i) * time.Second),
			Phase:     phase.phase,
			Kind:      phase.kind,
			Summary:   fmt.Sprintf("Entry %d", i+1),
		}
	}
	if err := store.SaveInvestigationTrace("run-long", trace); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateRunStatus("run-long", "completed", ""); err != nil {
		t.Fatal(err)
	}
	handler := &APIHandler{agentService: &AgentService{statusStore: store, workers: make(map[string]*AgentWorker)}}
	return handler, store, caseDir
}

func getThinking(handler *APIHandler, runID, query string) *httptest.ResponseRecorder {
	return serveAgentRequest(handler.HandleGetAgentThinking, http.MethodGet,
		"/api/agents/runs/"+runID+"/thinking"+query, runID, "")
}

func readTracePage(t *testing.T, handler *APIHandler, runID, query string) tracePage {
	t.Helper()
	response := getThinking(handler, runID, query)
	if response.Code != http.StatusOK {
		t.Fatalf("thinking%s: status = %d, body = %s", query, response.Code, response.Body.String())
	}
	var page tracePage
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatalf("thinking%s: decode %s: %v", query, response.Body.String(), err)
	}
	return page
}

// The default answer is the newest page. before pages back from it and after
// pages forward, each page in sequence order, until more_before or
// more_after says nothing is left: both directions read every entry once.
func TestAgentThinkingPagesThroughTheWholeTrace(t *testing.T) {
	const entries = 130
	handler, _, _ := newTracePagingHandler(t, entries)

	page := readTracePage(t, handler, "run-long", "?limit=50")
	if got := page.sequences(); len(got) != 50 || got[0] != 81 || got[49] != 130 {
		t.Fatalf("newest page = %v, want 81..130", got)
	}
	if page.Total != entries || !page.MoreBefore || page.MoreAfter {
		t.Fatalf("newest page: total %d, more_before %t, more_after %t; want %d, true, false",
			page.Total, page.MoreBefore, page.MoreAfter, entries)
	}

	var backward []int64
	backward = append(page.sequences(), backward...)
	for pages := 0; page.MoreBefore && pages < 10; pages++ {
		page = readTracePage(t, handler, "run-long", fmt.Sprintf("?limit=50&before=%d", backward[0]))
		backward = append(page.sequences(), backward...)
	}
	if len(backward) != entries || backward[0] != 1 || backward[entries-1] != entries {
		t.Fatalf("paging back read %d entries from %d, want all %d from the first", len(backward), backward[0], entries)
	}
	for i, sequence := range backward {
		if sequence != int64(i+1) {
			t.Fatalf("paging back: entry %d has sequence %d", i, sequence)
		}
	}

	page = readTracePage(t, handler, "run-long", "?limit=50&after=0")
	if got := page.sequences(); len(got) != 50 || got[0] != 1 || page.MoreBefore || !page.MoreAfter {
		t.Fatalf("first page = %v, more_before %t, more_after %t; want 1..50, false, true",
			got, page.MoreBefore, page.MoreAfter)
	}
	forward := page.sequences()
	for pages := 0; page.MoreAfter && pages < 10; pages++ {
		page = readTracePage(t, handler, "run-long", fmt.Sprintf("?limit=50&after=%d", forward[len(forward)-1]))
		forward = append(forward, page.sequences()...)
	}
	if len(forward) != entries || forward[entries-1] != entries {
		t.Fatalf("paging forward read %d entries, want all %d", len(forward), entries)
	}

	// A page between two cursors starts after the first one.
	page = readTracePage(t, handler, "run-long", "?limit=5&after=10&before=13")
	if got := fmt.Sprint(page.sequences()); got != "[11 12]" || !page.MoreBefore || !page.MoreAfter {
		t.Fatalf("page between 10 and 13 = %s, more_before %t, more_after %t", got, page.MoreBefore, page.MoreAfter)
	}
}

// phase, kind and q narrow the trace; total, the page and more_before and
// more_after count the matching entries only.
func TestAgentThinkingFiltersTheTrace(t *testing.T) {
	handler, _, _ := newTracePagingHandler(t, 40)

	page := readTracePage(t, handler, "run-long", "?phase=deciding&limit=5")
	if got := fmt.Sprint(page.sequences()); got != "[24 28 32 36 40]" {
		t.Fatalf("deciding entries = %s, want the newest five", got)
	}
	if page.Total != 10 || !page.MoreBefore || page.MoreAfter {
		t.Fatalf("deciding: total %d, more_before %t, more_after %t; want 10, true, false",
			page.Total, page.MoreBefore, page.MoreAfter)
	}
	for _, entry := range page.Entries {
		if entry.Phase != "deciding" {
			t.Fatalf("phase filter answered %#v", entry)
		}
	}

	// Several values, repeated or separated by commas.
	page = readTracePage(t, handler, "run-long", "?kind=plan,decision&after=0&limit=4")
	if got := fmt.Sprint(page.sequences()); got != "[1 4 5 8]" || page.Total != 20 {
		t.Fatalf("plan and decision entries = %s (total %d), want [1 4 5 8] of 20", got, page.Total)
	}
	page = readTracePage(t, handler, "run-long", "?phase=planning&phase=querying&after=0&limit=4")
	if got := fmt.Sprint(page.sequences()); got != "[1 2 5 6]" {
		t.Fatalf("planning and querying entries = %s, want [1 2 5 6]", got)
	}

	// Text matches anywhere in the entry, ignoring case; % and _ are text.
	page = readTracePage(t, handler, "run-long", "?q=ENTRY+3&after=0")
	if got := fmt.Sprint(page.sequences()); got != "[3 30 31 32 33 34 35 36 37 38 39]" {
		t.Fatalf("q=ENTRY 3 = %s", got)
	}
	page = readTracePage(t, handler, "run-long", "?q=%25")
	if page.Total != 0 || len(page.Entries) != 0 {
		t.Fatalf("q=%% matched %d entries, want none", page.Total)
	}
	page = readTracePage(t, handler, "run-long", "?q=entry+3&phase=analyzing&after=0")
	if got := fmt.Sprint(page.sequences()); got != "[3 31 35 39]" {
		t.Fatalf("q=entry 3 among analyses = %s, want [3 31 35 39]", got)
	}
}

// A cursor that is not a sequence number and a search text that is too long
// are refused.
func TestAgentThinkingRejectsInvalidPaging(t *testing.T) {
	handler, _, _ := newTracePagingHandler(t, 3)
	for _, query := range []string{
		"?after=-1", "?after=x", "?before=-5", "?before=1.5",
		"?q=" + strings.Repeat("a", 257),
	} {
		requireAgentError(t, "thinking"+query, getThinking(handler, "run-long", query), http.StatusBadRequest)
	}
	requireAgentError(t, "unknown run with a cursor", getThinking(handler, "run-unknown", "?after=0"), http.StatusNotFound)
}

// A page is at most 5,000 entries, whatever limit asks for.
func TestAgentThinkingCapsThePage(t *testing.T) {
	handler, _, _ := newTracePagingHandler(t, 5003)
	page := readTracePage(t, handler, "run-long", "?after=0&limit=100000")
	if len(page.Entries) != 5000 || page.Total != 5003 || !page.MoreAfter {
		t.Fatalf("page of limit 100000: %d entries of %d, more_after %t; want 5000 of 5003, true",
			len(page.Entries), page.Total, page.MoreAfter)
	}
}

// A paging or filter parameter reads the stored trace of a run whose worker is
// still active, with each entry's sequence, so a client can page through all
// of it while the run goes on. Without one, the answer is the live log.
func TestAgentThinkingOfALiveRunPagesTheStoredTrace(t *testing.T) {
	store, err := status.NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.CreateRunWithScenarioID("run-live", "scenario-1", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateRunStatus("run-live", "running", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveInvestigationTrace("run-live", []status.InvestigationTraceEntry{
		{Phase: "planning", Kind: "plan", Summary: "Stored first"},
		{Phase: "querying", Kind: "retrieval", Summary: "Stored second"},
	}); err != nil {
		t.Fatal(err)
	}
	worker := NewAgentWorker("run-live", &scenario.Scenario{}, "scenario.yaml", nil, store, false, 0)
	eng := newIdleTestEngine(t)
	if !worker.publishEngine(eng) {
		t.Fatal("engine was not published")
	}
	eng.GetThinkingLog().AddStructured(engine.ThinkingEntry{Phase: engine.PhaseDeciding, Summary: "Only in memory"})
	handler := &APIHandler{agentService: &AgentService{statusStore: store, workers: map[string]*AgentWorker{"run-live": worker}}}

	page := readTracePage(t, handler, "run-live", "?after=0")
	if got := fmt.Sprint(page.sequences()); got != "[1 2]" || page.Entries[0].Summary != "Stored first" || page.Total != 2 {
		t.Fatalf("live run from the start = %s (total %d), want the two stored entries", got, page.Total)
	}
	live := readTracePage(t, handler, "run-live", "")
	if len(live.Entries) != 1 || live.Entries[0].Summary != "Only in memory" {
		t.Fatalf("live run without paging = %#v, want the live log", live.Entries)
	}
}

// A run's stored trace keeps at most 20,000 entries. Retention removes the
// oldest retrieval steps first, keeps the first entries and the newest ones,
// and counts what it removed on the run.
func TestStoredTraceIsTrimmedToItsBound(t *testing.T) {
	const entries = 20_050
	handler, _, _ := newTracePagingHandler(t, entries)

	page := readTracePage(t, handler, "run-long", "?after=0&limit=1")
	if page.Total != 20_000 || page.TrimmedEntries != 50 {
		t.Fatalf("trimmed trace: total %d, trimmed_entries %d; want 20000 and 50", page.Total, page.TrimmedEntries)
	}
	if got := page.sequences(); len(got) != 1 || got[0] != 1 {
		t.Fatalf("first stored entry = %v, want sequence 1", got)
	}
	// The first 100 entries hold 25 retrieval steps (2, 6, ..., 98); the 50
	// oldest after them (102, 106, ..., 298) are gone, nothing else.
	retrieval := readTracePage(t, handler, "run-long", "?kind=retrieval&after=0&limit=26")
	if got := retrieval.sequences(); got[24] != 98 || got[25] != 302 {
		t.Fatalf("retrieval steps 25 and 26 = %d and %d, want 98 and 302", got[24], got[25])
	}
	others := readTracePage(t, handler, "run-long", "?phase=planning,analyzing,deciding&after=0&limit=1")
	if others.Total != entries/4*3+1 {
		t.Fatalf("entries other than retrieval steps = %d, want all %d", others.Total, entries/4*3+1)
	}

	response := serveAgentRequest(handler.HandleGetAgentRun, http.MethodGet, "/api/agents/runs/run-long", "run-long", "")
	var run map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &run); err != nil || response.Code != http.StatusOK {
		t.Fatalf("run: status %d, body %s, error %v", response.Code, response.Body.String(), err)
	}
	if run["trace_entries_trimmed"] != float64(50) {
		t.Fatalf("run trace_entries_trimmed = %v, want 50", run["trace_entries_trimmed"])
	}
}
