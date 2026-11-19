package engine

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// populationCase is a case of several hosts: its high-score rows, the hosts
// that show each finding, by fingerprint key, and its denominators.
type populationCase struct {
	emptyCaseClient
	rows          []mcpclient.Event
	hosts         map[string]int64 // hosts of the whole case that show a finding
	eligible      map[string]int64 // of them, hosts with a completed eligible scan; hosts when absent
	eligibleHosts int64
	observedHosts int
	hasMore       bool
	countErr      error

	searches []mcpclient.SearchParams
	counted  [][]mcpclient.PopulationCondition
}

// SearchEventsPage answers the seed read: the rows from the offset on, as one
// case snapshot.
func (c *populationCase) SearchEventsPage(_ context.Context, params mcpclient.SearchParams) (*mcpclient.SearchEventsPage, error) {
	c.searches = append(c.searches, params)
	page := &mcpclient.SearchEventsPage{DataVersion: 1, ExclusionVersion: "filters-1"}
	end := min(len(c.rows), params.Offset+params.Limit)
	if params.Offset < end {
		page.Events = append(page.Events, c.rows[params.Offset:end]...)
	}
	page.NextOffset = end
	page.HasMore = end < len(c.rows) || c.hasMore
	return page, nil
}

func (c *populationCase) GetEvent(_ context.Context, eventID string) (*mcpclient.Event, error) {
	for _, row := range c.rows {
		if row.EventID == eventID {
			event := row
			return &event, nil
		}
	}
	return nil, mcpclient.ErrEventNotFound
}

func (c *populationCase) CountConditions(_ context.Context, conditions []mcpclient.PopulationCondition) (*mcpclient.ConditionCounts, error) {
	c.counted = append(c.counted, conditions)
	if c.countErr != nil {
		return nil, c.countErr
	}
	counts := &mcpclient.ConditionCounts{}
	counts.Denominator.CompletedEligibleHosts = c.eligibleHosts
	counts.PopulationContext.ObservedHosts = c.observedHosts
	for index, condition := range conditions {
		key := populationFingerprint{objectType: condition.Exact["object_type"], entity: condition.Exact["entity"]}.key()
		count := mcpclient.ConditionCount{Index: index}
		count.Matches.AffectedHosts, count.Matches.SourceRecords = c.hosts[key], c.hosts[key]*2
		count.CompletedEligible.MatchingHosts = c.hosts[key]
		if eligible, set := c.eligible[key]; set {
			count.CompletedEligible.MatchingHosts = eligible
		}
		counts.Conditions = append(counts.Conditions, count)
	}
	return counts, nil
}

const (
	usualService = `C:\Program Files\TeamViewer\TeamViewer_Service.exe`
	tempService  = `C:\Windows\Temp\TeamViewer_Service.exe`
	adminTool    = `C:\Tools\PsExec.exe`
	genericTitle = "Suspicious journal log entry found"
)

func fileKey(path string) string {
	return populationFingerprint{objectType: "file", entity: path}.key()
}

// newPopulationCase is six workstations that all run a remote-access service
// from its usual path. One has a copy in a temporary folder, three have an
// admin tool, and two have a log entry whose entity only repeats its title.
func newPopulationCase() *populationCase {
	client := &populationCase{
		hosts:         map[string]int64{fileKey(usualService): 6, fileKey(tempService): 1, fileKey(adminTool): 3},
		eligibleHosts: 6, observedHosts: 6,
	}
	row := func(id, host, objectType, title, entity string, score float64) {
		client.rows = append(client.rows, mcpclient.Event{
			EventID: id, ObjectID: objectType + ":" + entity, ObjectType: objectType, Title: title, Entity: entity,
			Hostname: host, ScanID: "scan-1", Score: score, TimeKind: "UNTIMED", TsPrecision: "none",
		})
	}
	for index := 1; index <= 6; index++ {
		row(fmt.Sprintf("usual-%d", index), fmt.Sprintf("WS-%03d", index), "file", "TeamViewer_Service.exe", usualService, 70)
	}
	row("temp-4", "WS-004", "file", "TeamViewer_Service.exe", tempService, 65)
	for index := 1; index <= 3; index++ {
		row(fmt.Sprintf("tool-%d", index), fmt.Sprintf("WS-%03d", index), "File", "PsExec.exe", strings.ToUpper(adminTool[:1])+adminTool[1:], 90)
	}
	row("journal-1", "WS-001", "journal log entry", genericTitle, genericTitle, 80)
	row("journal-2", "WS-002", "journal log entry", genericTitle, genericTitle, 85)
	return client
}

func newPopulationTriageEngine(client forensicClient, model llm.Client, policy *scenario.PopulationTriageConfig) *Engine {
	engine := &Engine{
		mcpClient:      client,
		llmClient:      model,
		state:          NewInvestigationState("run", "hosts", "Triage the hosts", nil),
		patternTracker: NewPatternTracker(5),
		thinkingLog:    NewThinkingLog(false),
		runState:       newRunState(),
		scenario:       &scenario.Scenario{ID: "hosts", Mission: "Triage the hosts", PopulationTriage: policy},
	}
	engine.limits.maxTodos = 100
	engine.limits.maxDepth = 4
	engine.limits.maxLLMCalls = 20
	engine.limits.maxActions = 20
	return engine
}

// runPopulationSeedStage plans the run and executes its seed stage, and
// returns the queued todos in the order the run would process them.
func runPopulationSeedStage(t *testing.T, engine *Engine) []TodoItem {
	t.Helper()
	if err := engine.parseMission(context.Background()); err != nil {
		t.Fatalf("parseMission() error = %v", err)
	}
	todo := engine.state.PopTodo()
	if todo == nil || todo.Type != "population_triage" {
		t.Fatalf("initial todo = %#v, want population_triage", todo)
	}
	if err := engine.processTodo(context.Background(), todo); err != nil {
		t.Fatalf("processTodo() error = %v", err)
	}
	var queued []TodoItem
	for next := engine.state.PopTodo(); next != nil; next = engine.state.PopTodo() {
		queued = append(queued, *next)
	}
	return queued
}

// The seed stage queues the findings few hosts show first, then the ones
// neither rare nor common, then those it cannot count, and the common ones
// last with one representative, and never asks the model for a plan.
func TestPopulationTriageQueuesFindingsByPrevalence(t *testing.T) {
	client := newPopulationCase()
	model := &lineageRecordingLLM{plan: &llm.MissionPlan{InitialTodos: []llm.TodoData{{Type: "query", Query: "get_high_score_events(min_score=70, limit=20)"}}}}
	engine := newPopulationTriageEngine(client, model, &scenario.PopulationTriageConfig{SeedMinScore: 60, CommonMinShare: 0.75})

	queued := runPopulationSeedStage(t, engine)
	if model.parseCalls != 0 || engine.state.GetStats().LLMCalls != 0 {
		t.Errorf("the seed stage called the model: %d plans, %d calls", model.parseCalls, engine.state.GetStats().LLMCalls)
	}
	if len(client.searches) != 1 {
		t.Fatalf("seed reads = %+v, want one page", client.searches)
	}
	if read := client.searches[0]; read.MinScore != 60 || read.Query != "" || !read.IncludeUntimed || read.SortBy != "discovery" || read.Limit != populationSeedPageSize {
		t.Errorf("seed read = %+v, want every finding from the seed score on in the host-diverse discovery order", read)
	}
	type seed struct{ event, source, relationship string }
	var got []seed
	for _, todo := range queued {
		if todo.Type != "investigate" || todo.SeedEventID != todo.EventID || todo.Depth != 0 {
			t.Errorf("todo %+v is not a root seed", todo)
		}
		got = append(got, seed{todo.EventID, todo.Source, todo.Relationship})
	}
	want := []seed{
		{"temp-4", "population_triage:rare", "rare finding: on 1 of 6 comparable hosts"},
		{"tool-1", "population_triage:partial", "partial finding: on 3 of 6 comparable hosts"},
		{"tool-2", "population_triage:partial", "partial finding: on 3 of 6 comparable hosts"},
		{"journal-2", "population_triage:unknown", "finding selected by score; its prevalence across hosts is unknown"},
		{"journal-1", "population_triage:unknown", "finding selected by score; its prevalence across hosts is unknown"},
		{"usual-1", "population_triage:common", "common finding: on 6 of 6 comparable hosts"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("queued seeds =\n%+v\nwant\n%+v", got, want)
	}

	// One call counts the three findings that have an identity, the highest
	// score first; the log entries whose entity repeats their title are not
	// counted.
	if len(client.counted) != 1 || len(client.counted[0]) != 3 {
		t.Fatalf("count_conditions calls = %+v, want one with three conditions", client.counted)
	}
	if first := client.counted[0][0].Exact; first["object_type"] != "File" || !strings.EqualFold(first["entity"], adminTool) {
		t.Errorf("first counted condition = %v, want the highest-scoring finding as the events spell it", first)
	}
}

func TestPopulationTriageLimitsFindingsAndEventsPerFinding(t *testing.T) {
	client := newPopulationCase()
	engine := newPopulationTriageEngine(client, &lineageRecordingLLM{}, &scenario.PopulationTriageConfig{
		SeedMinScore: 60, CommonMinShare: 0.75, MaxFindings: 2, MaxEventsPerFinding: 3,
	})
	var got []string
	for _, todo := range runPopulationSeedStage(t, engine) {
		got = append(got, todo.EventID)
	}
	if want := []string{"temp-4", "tool-1", "tool-2", "tool-3"}; !reflect.DeepEqual(got, want) {
		t.Errorf("queued events = %v, want %v: two findings, three hosts of the second", got, want)
	}

	// Without any common finding to spare, none is queued.
	client = newPopulationCase()
	engine = newPopulationTriageEngine(client, &lineageRecordingLLM{}, &scenario.PopulationTriageConfig{SeedMinScore: 60, RareMaxHosts: 1})
	sources := map[string]int{}
	for _, todo := range runPopulationSeedStage(t, engine) {
		sources[todo.Source]++
	}
	// The default share of 0.5 makes the admin tool on 3 of 6 hosts common.
	if want := map[string]int{"population_triage:rare": 1, "population_triage:unknown": 2, "population_triage:common": 2}; !reflect.DeepEqual(sources, want) {
		t.Errorf("queued sources = %v, want %v", sources, want)
	}
}

func TestClassifyPopulation(t *testing.T) {
	settings := populationSettings(&scenario.PopulationTriageConfig{SeedMinScore: 60})
	count := func(affected, eligible int64) mcpclient.ConditionCount {
		var count mcpclient.ConditionCount
		count.Matches.AffectedHosts, count.Matches.SourceRecords, count.CompletedEligible.MatchingHosts = affected, affected*3, eligible
		return count
	}
	for _, test := range []struct {
		name                    string
		count                   mcpclient.ConditionCount
		eligibleHosts, observed int64
		want                    llm.PopulationContext
	}{
		{"rare among completed scans", count(1, 1), 40, 40,
			llm.PopulationContext{Class: "rare", MatchingHosts: 1, ComparableHosts: 40, Basis: "completed_scans"}},
		{"common among completed scans", count(38, 38), 40, 40,
			llm.PopulationContext{Class: "common", MatchingHosts: 38, ComparableHosts: 40, Basis: "completed_scans"}},
		{"exactly the common share", count(20, 20), 40, 40,
			llm.PopulationContext{Class: "common", MatchingHosts: 20, ComparableHosts: 40, Basis: "completed_scans"}},
		{"neither", count(10, 10), 40, 40,
			llm.PopulationContext{Class: "partial", MatchingHosts: 10, ComparableHosts: 40, Basis: "completed_scans"}},
		{"two of three is common, not rare", count(2, 2), 3, 3,
			llm.PopulationContext{Class: "common", MatchingHosts: 2, ComparableHosts: 3, Basis: "completed_scans"}},
		{"a host still receiving shows it too", count(2, 1), 10, 12,
			llm.PopulationContext{Class: "rare", MatchingHosts: 1, ComparableHosts: 10, Basis: "completed_scans", MatchingHostsOutside: 1}},
		{"only hosts outside the completed scans", count(5, 0), 10, 20,
			llm.PopulationContext{Class: "partial", MatchingHosts: 0, ComparableHosts: 10, Basis: "completed_scans", MatchingHostsOutside: 5}},
		{"imported case without scan lifecycle", count(1, 0), 0, 8,
			llm.PopulationContext{Class: "rare", MatchingHosts: 1, ComparableHosts: 8, Basis: "observed_hosts"}},
		{"too few completed scans falls back to observed hosts", count(7, 2), 2, 8,
			llm.PopulationContext{Class: "common", MatchingHosts: 7, ComparableHosts: 8, Basis: "observed_hosts"}},
		{"two hosts are no population", count(1, 1), 2, 2,
			llm.PopulationContext{Class: "unknown", MatchingHosts: 1, ComparableHosts: 2}},
		{"single host", count(1, 0), 0, 1,
			llm.PopulationContext{Class: "unknown", MatchingHosts: 1, ComparableHosts: 1}},
	} {
		test.want.Identity, test.want.SourceRecords = populationIdentity, test.count.Matches.SourceRecords
		if got := classifyPopulation(settings, test.count, test.eligibleHosts, test.observed); *got != test.want {
			t.Errorf("%s: classifyPopulation() = %+v, want %+v", test.name, *got, test.want)
		}
	}
}

// Every assessed event reaches the model with the prevalence of its finding:
// a seed with the count of the seed stage, and an event the investigation
// reached later with a count made for it, once per finding.
func TestPopulationContextReachesTheModel(t *testing.T) {
	client := newPopulationCase()
	later := mcpclient.Event{
		EventID: "later", ObjectType: "file", Title: "drop.exe", Entity: `C:\Users\Public\drop.exe`,
		Hostname: "WS-004", ScanID: "scan-1", TimeKind: "UNTIMED", TsPrecision: "none",
	}
	again := later
	again.EventID, again.Hostname = "later-again", "WS-005"
	client.rows = append(client.rows, later, again)
	client.hosts[fileKey(later.Entity)] = 2
	model := &lineageRecordingLLM{}
	engine := newPopulationTriageEngine(client, model, &scenario.PopulationTriageConfig{SeedMinScore: 60})
	// The two rows above are not findings of the seed stage.
	client.rows = client.rows[:len(client.rows)-2]
	queued := runPopulationSeedStage(t, engine)
	client.rows = append(client.rows, later, again)

	investigate := func(todo TodoItem) *llm.InvestigationContext {
		t.Helper()
		if err := engine.investigateEvent(context.Background(), &todo); err != nil {
			t.Fatalf("investigateEvent(%s) error = %v", todo.EventID, err)
		}
		if model.event.EventID != todo.EventID || model.event.Investigation == nil {
			t.Fatalf("the model received %#v for %s", model.event, todo.EventID)
		}
		return model.event.Investigation
	}
	rare := investigate(queued[0])
	if want := (llm.PopulationContext{Class: "rare", MatchingHosts: 1, ComparableHosts: 6, Basis: "completed_scans", SourceRecords: 2, Identity: populationIdentity}); rare.Population == nil || *rare.Population != want {
		t.Errorf("population of the rare seed = %+v, want %+v", rare.Population, want)
	}
	if rare.Relationship != "rare finding: on 1 of 6 comparable hosts" || rare.SeedEventID != "temp-4" {
		t.Errorf("lineage of the rare seed = %q from %q", rare.Relationship, rare.SeedEventID)
	}
	if calls := len(client.counted); calls != 1 {
		t.Fatalf("a seed was counted again: %d count_conditions calls", calls)
	}

	reached := investigate(TodoItem{ID: "later", Type: "investigate", EventID: "later", Depth: 1, Lineage: Lineage{SeedEventID: "temp-4", ParentEventID: "temp-4"}})
	if reached.Population == nil || reached.Population.Class != "rare" || reached.Population.MatchingHosts != 2 {
		t.Errorf("population of an event reached later = %+v, want rare on 2 hosts", reached.Population)
	}
	if calls := len(client.counted); calls != 2 || len(client.counted[1]) != 1 || client.counted[1][0].Exact["entity"] != later.Entity {
		t.Fatalf("count_conditions calls = %+v, want one more for the later event", client.counted)
	}
	investigate(TodoItem{ID: "later-again", Type: "investigate", EventID: "later-again", Depth: 1, Lineage: Lineage{SeedEventID: "temp-4"}})
	if calls := len(client.counted); calls != 2 {
		t.Errorf("the same finding on another host was counted again: %d calls", calls)
	}

	// An event without an identity carries no population context, and a
	// failed count is an evidence gap, not an unknown population.
	generic := investigate(TodoItem{ID: "journal", Type: "investigate", EventID: "journal-1"})
	if generic.Population != nil || len(generic.EvidenceGaps) != 0 {
		t.Errorf("an event without identity got population %+v and gaps %v", generic.Population, generic.EvidenceGaps)
	}
	failing := mcpclient.Event{EventID: "failing", ObjectType: "file", Title: "x.exe", Entity: `C:\x.exe`, TimeKind: "UNTIMED", TsPrecision: "none"}
	client.rows = append(client.rows, failing)
	client.countErr = errors.New("tool call exceeded 60s")
	gap := investigate(TodoItem{ID: "failing", Type: "investigate", EventID: "failing"})
	if gap.Population != nil || len(gap.EvidenceGaps) != 1 || !strings.Contains(gap.EvidenceGaps[0], "count_conditions failed") {
		t.Errorf("a failed count gave population %+v and gaps %v", gap.Population, gap.EvidenceGaps)
	}
}

// A finding the model judged benign is not followed up: neither its context
// events nor the model's follow-up requests are queued. Any other verdict
// expands the branch, and so does a benign verdict without the policy.
func TestPopulationTriageEndsTheBranchOfABenignFinding(t *testing.T) {
	tests := []struct {
		name       string
		policy     *scenario.PopulationTriageConfig
		verdict    string
		wantQueued int
	}{
		{name: "benign", policy: &scenario.PopulationTriageConfig{SeedMinScore: 60}, verdict: "benign"},
		{name: "suspicious", policy: &scenario.PopulationTriageConfig{SeedMinScore: 60}, verdict: "suspicious", wantQueued: 2},
		{name: "unknown", policy: &scenario.PopulationTriageConfig{SeedMinScore: 60}, verdict: "unknown", wantQueued: 2},
		{name: "benign without the policy", verdict: "benign", wantQueued: 2},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			engine := newPopulationTriageEngine(newPopulationCase(), &lineageRecordingLLM{}, test.policy)
			todo := &TodoItem{ID: "todo", EventID: "rule-1", Lineage: Lineage{SeedEventID: "rule-1"}}
			event := &mcpclient.Event{EventID: "rule-1", ObjectType: "file", Entity: "/opt/rules/webshells.yar", Hostname: "WS-001", Score: 94}
			engine.expandBranch(todo, event, &eventAnalysis{
				contextEvents: []mcpclient.Event{{EventID: "rule-2", ObjectType: "file", Entity: "/opt/rules/exploits.yar", Hostname: "WS-001", Score: 93}},
				contextData:   []llm.EventData{{EventID: "rule-2"}},
				analysis: &llm.Analysis{
					Summary: "A rule file of a signature repository.", Severity: "low", Disposition: test.verdict, Confidence: 0.9,
					FollowUpRequests: []llm.ToolRequest{{
						Tool: "search_events", Arguments: map[string]interface{}{"query": "/opt/rules"},
					}},
				},
				actionPlan: &llm.ActionPlan{},
			})
			queued := 0
			for next := engine.state.PopTodo(); next != nil; next = engine.state.PopTodo() {
				queued++
			}
			if queued != test.wantQueued {
				t.Errorf("verdict %q queued %d follow-ups, want %d", test.verdict, queued, test.wantQueued)
			}
			stopped := false
			for _, entry := range engine.thinkingLog.GetAll() {
				stopped = stopped || entry.Summary == "Branch expansion stopped"
			}
			if stopped != (test.wantQueued == 0) {
				t.Errorf("verdict %q: the trace says the branch stopped = %v", test.verdict, stopped)
			}
		})
	}
}

// A scenario without the policy sends no population context and counts
// nothing, whatever the client can do.
func TestOtherScenariosCountNoPopulation(t *testing.T) {
	client := newPopulationCase()
	model := &lineageRecordingLLM{}
	engine := newPopulationTriageEngine(client, model, nil)
	if err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: "temp-4"}); err != nil {
		t.Fatalf("investigateEvent() error = %v", err)
	}
	if model.event.Investigation == nil || model.event.Investigation.Population != nil || len(client.counted) != 0 {
		t.Errorf("population = %+v after %d counts, want none", model.event.Investigation.Population, len(client.counted))
	}
}

func TestPopulationTriageWithTooFewHostsAssessesByScore(t *testing.T) {
	client := newPopulationCase()
	client.eligibleHosts, client.observedHosts = 1, 2
	engine := newPopulationTriageEngine(client, &lineageRecordingLLM{}, &scenario.PopulationTriageConfig{SeedMinScore: 60, MaxEventsPerFinding: 1})
	var got []string
	for _, todo := range runPopulationSeedStage(t, engine) {
		if todo.Source != "population_triage:unknown" {
			t.Errorf("todo %s has source %s, want unknown prevalence", todo.EventID, todo.Source)
		}
		got = append(got, todo.EventID)
	}
	// The hosts take turns: WS-001 gives its best finding, then WS-002 and
	// WS-004 give theirs, before WS-001 gives its second.
	if want := []string{"tool-1", "journal-2", "temp-4", "usual-1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("queued events = %v, want %v: every finding once, the hosts taking turns", got, want)
	}
	entries := engine.thinkingLog.GetAll()
	if last := entries[len(entries)-1]; last.Kind != "population_triage" || !strings.Contains(last.Details, "too few to tell common from rare") {
		t.Errorf("trace entry = %+v, want the note about too few hosts", last)
	}
}

func TestPopulationTriageFailsWithoutACountingClientOrCount(t *testing.T) {
	engine := newPopulationTriageEngine(emptyCaseClient{}, &lineageRecordingLLM{}, &scenario.PopulationTriageConfig{SeedMinScore: 60})
	if err := engine.executePopulationTriage(context.Background(), &TodoItem{ID: "todo"}); err == nil || !strings.Contains(err.Error(), "count_conditions") {
		t.Errorf("a client that cannot count answered %v, want an error that names count_conditions", err)
	}

	client := newPopulationCase()
	client.countErr = errors.New("unknown tool count_conditions")
	engine = newPopulationTriageEngine(client, &lineageRecordingLLM{}, &scenario.PopulationTriageConfig{SeedMinScore: 60})
	err := engine.executePopulationTriage(context.Background(), &TodoItem{ID: "todo"})
	if err == nil || !strings.Contains(err.Error(), "count findings across hosts") || engine.state.HasPendingTodos() {
		t.Errorf("a failed count answered %v with pending todos %t, want an error and nothing queued", err, engine.state.HasPendingTodos())
	}

	empty := &populationCase{eligibleHosts: 5, observedHosts: 5}
	engine = newPopulationTriageEngine(empty, &lineageRecordingLLM{}, &scenario.PopulationTriageConfig{SeedMinScore: 60})
	if queued := runPopulationSeedStage(t, engine); len(queued) != 0 || len(empty.counted) != 0 {
		t.Errorf("a case without findings queued %d todos after %d counts", len(queued), len(empty.counted))
	}
}

func TestPopulationFingerprint(t *testing.T) {
	for _, test := range []struct {
		name    string
		event   mcpclient.Event
		counted bool
	}{
		{"file path", mcpclient.Event{ObjectType: "file", Title: "a.exe", Entity: `C:\a.exe`}, true},
		{"rule of a log line", mcpclient.Event{ObjectType: "log line", Title: "Malicious log line found", Entity: "Sigma rule Malicious PowerShell Commandlets"}, true},
		{"entity repeats the title", mcpclient.Event{ObjectType: "journal log entry", Title: genericTitle, Entity: " " + strings.ToUpper(genericTitle)}, false},
		{"no entity", mcpclient.Event{ObjectType: "file", Title: "a.exe"}, false},
		{"no object type", mcpclient.Event{Title: "a.exe", Entity: `C:\a.exe`}, false},
		{"entity too long to count", mcpclient.Event{ObjectType: "process", Title: "cmd", Entity: strings.Repeat("x", maxPopulationEntityBytes+1)}, false},
	} {
		if _, counted := populationFingerprintOf(test.event); counted != test.counted {
			t.Errorf("%s: counted = %t, want %t", test.name, counted, test.counted)
		}
	}
	upper, _ := populationFingerprintOf(mcpclient.Event{ObjectType: "File", Title: "a", Entity: ` C:\Tools\PsExec.exe `})
	lower, _ := populationFingerprintOf(mcpclient.Event{ObjectType: "file", Title: "b", Entity: `c:\tools\psexec.exe`})
	if upper.key() != lower.key() || upper.entity != `C:\Tools\PsExec.exe` {
		t.Errorf("fingerprints %+v and %+v: want one key and the event's own spelling for the condition", upper, lower)
	}
}
