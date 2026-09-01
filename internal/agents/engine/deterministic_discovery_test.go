package engine

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

func TestBuiltInPersistenceDiscoveryMatchesAuditTrailEventsWithoutModule(t *testing.T) {
	path := filepath.Join("..", "..", "..", "scenarios", "built-in", "persistence-sweep.yaml")
	configured, err := scenario.LoadScenario(path)
	if err != nil {
		t.Fatalf("LoadScenario() error = %v", err)
	}

	testCases := []mcpclient.Event{
		{ObjectType: "scheduled task", RawObject: `{"type":"scheduled task","name":"AikCertEnrollTask"}`},
		{ObjectType: "Windows service", RawObject: `{"type":"Windows service","name":"Example"}`},
		{ObjectType: "file", Entity: "/etc/systemd/system/example.service", RawObject: `{"path":"/etc/systemd/system/example.service"}`},
	}
	for _, event := range testCases {
		matched := false
		for _, family := range configured.DeterministicDiscovery.Families {
			if matchesDeterministicDiscoveryFamily(event, family) {
				matched = true
				break
			}
		}
		if !matched {
			t.Errorf("event type %q with empty module did not match any built-in persistence family", event.ObjectType)
		}
	}
}

type deterministicDiscoveryForensicClient struct {
	searchResults     map[string][]mcpclient.Event
	searchErrors      map[string]error
	events            map[string]mcpclient.Event
	getEventErrors    map[string]error
	searchParams      []mcpclient.SearchParams
	getEventCalls     map[string]int
	highScoreCalls    int
	pageVersions      []uint64
	exclusionVersions []string
	versionedCalls    int
}

func (c *deterministicDiscoveryForensicClient) SearchEvents(_ context.Context, params mcpclient.SearchParams) ([]mcpclient.Event, error) {
	c.searchParams = append(c.searchParams, params)
	if err := c.searchErrors[params.Query]; err != nil {
		return nil, err
	}
	results := c.searchResults[params.Query]
	if params.Offset >= len(results) {
		return nil, nil
	}
	end := len(results)
	if params.Limit > 0 && params.Offset+params.Limit < end {
		end = params.Offset + params.Limit
	}
	return append([]mcpclient.Event(nil), results[params.Offset:end]...), nil
}

func (c *deterministicDiscoveryForensicClient) SearchEventsPage(ctx context.Context, params mcpclient.SearchParams) (*mcpclient.SearchEventsPage, error) {
	events, err := c.SearchEvents(ctx, params)
	if err != nil {
		return nil, err
	}
	version := uint64(1)
	exclusionVersion := "filters-1"
	if c.versionedCalls < len(c.pageVersions) {
		version = c.pageVersions[c.versionedCalls]
	} else if len(c.pageVersions) > 0 {
		version = c.pageVersions[len(c.pageVersions)-1]
	}
	if c.versionedCalls < len(c.exclusionVersions) {
		exclusionVersion = c.exclusionVersions[c.versionedCalls]
	} else if len(c.exclusionVersions) > 0 {
		exclusionVersion = c.exclusionVersions[len(c.exclusionVersions)-1]
	}
	c.versionedCalls++
	if params.DataVersion > 0 && params.DataVersion != version {
		return nil, errors.New("case data changed; restart pagination")
	}
	if params.ExclusionVersion != "" && params.ExclusionVersion != exclusionVersion {
		return nil, errors.New("exclusion filters changed; restart pagination")
	}
	nextOffset := params.Offset + len(events)
	return &mcpclient.SearchEventsPage{
		Events: events, HasMore: nextOffset < len(c.searchResults[params.Query]),
		NextOffset: nextOffset, DataVersion: version, ExclusionVersion: exclusionVersion,
	}, nil
}

func TestDeterministicDiscoveryQueuesSurvivorsAndReportsPartialSearchFailure(t *testing.T) {
	good := mcpclient.Event{
		EventID: "good", ObjectID: "registry:good", ObjectType: "registry value",
		Module: "Autoruns", Title: `CurrentVersion\Run persistence`, RawObject: `{"key":"CurrentVersion\\Run"}`,
	}
	client := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{"good-query": {good}},
		searchErrors:  map[string]error{"broken-query": errors.New("temporary receiver snapshot error")},
		events:        map[string]mcpclient.Event{"good": good},
	}
	policy := &scenario.DeterministicDiscoveryConfig{
		PageSize: 10, MaxPagesPerQuery: 1,
		Families: []scenario.DeterministicDiscoveryFamily{{
			ID: "registry", Quota: 2,
			Queries: []scenario.DeterministicDiscoveryQuery{
				{Text: "broken-query", ObjectType: "registry value"},
				{Text: "good-query", ObjectType: "registry value"},
			},
			MatchTerms: []string{`CurrentVersion\Run`}, ObjectTypes: []string{"registry value"}, Modules: []string{"Autoruns"},
		}},
	}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, policy)
	if err := engine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"}); err == nil {
		t.Fatal("executeDeterministicDiscovery() hid a partial search failure")
	}
	queued := engine.state.PopTodo()
	if queued == nil || queued.EventID != good.EventID {
		t.Fatalf("queued todo = %#v, want surviving configured hit", queued)
	}
	if got := engine.state.GetStats().MCPCalls; got != 2 {
		t.Fatalf("MCP calls = %d, want both configured searches counted", got)
	}
}

func TestDeterministicDiscoveryPartialSearchMakesRunIncompleteAfterRetries(t *testing.T) {
	good := mcpclient.Event{
		EventID: "good", ObjectID: "registry:good", ObjectType: "registry value",
		Module: "Autoruns", Title: `CurrentVersion\Run persistence`, RawObject: `{"key":"CurrentVersion\\Run"}`,
	}
	client := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{"good-query": {good}},
		searchErrors:  map[string]error{"broken-query": errors.New("family unavailable")},
		events:        map[string]mcpclient.Event{"good": good},
	}
	policy := &scenario.DeterministicDiscoveryConfig{
		PageSize: 10, MaxPagesPerQuery: 1,
		Families: []scenario.DeterministicDiscoveryFamily{{
			ID: "registry", Quota: 2,
			Queries: []scenario.DeterministicDiscoveryQuery{
				{Text: "broken-query", ObjectType: "registry value"},
				{Text: "good-query", ObjectType: "registry value"},
			},
			MatchTerms: []string{`CurrentVersion\Run`}, ObjectTypes: []string{"registry value"}, Modules: []string{"Autoruns"},
		}},
	}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, policy)
	engine.limits.maxSteps = 100
	if !engine.addTodo(TodoItem{ID: "discovery", Type: "deterministic_discovery", Description: "discover"}) {
		t.Fatal("could not queue deterministic discovery todo")
	}
	if err := engine.investigationLoop(context.Background()); err != nil {
		t.Fatalf("investigationLoop() error = %v", err)
	}
	if !engine.HasIncompleteWork() || engine.state.GetStats().TodosFailed != 1 {
		t.Fatalf("partial discovery status = incomplete %v, stats %#v; want one failed discovery todo", engine.HasIncompleteWork(), engine.state.GetStats())
	}
	if !engine.state.IsEventProcessed(good.EventID) {
		t.Fatal("surviving candidate was not analyzed before the partial run completed")
	}
}

func TestDeterministicDiscoveryFailsWhenEveryConfiguredSearchFails(t *testing.T) {
	client := &deterministicDiscoveryForensicClient{
		searchErrors: map[string]error{"broken-query": errors.New("receiver snapshot unavailable")},
	}
	policy := &scenario.DeterministicDiscoveryConfig{
		PageSize: 10, MaxPagesPerQuery: 1,
		Families: []scenario.DeterministicDiscoveryFamily{deterministicDiscoveryTestFamily()},
	}
	policy.Families[0].Queries = []scenario.DeterministicDiscoveryQuery{{Text: "broken-query", ObjectType: "registry value"}}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, policy)
	if err := engine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"}); err == nil {
		t.Fatal("executeDeterministicDiscovery() accepted total search failure")
	}
	if got := engine.state.GetStats().MCPCalls; got != 1 {
		t.Fatalf("MCP calls = %d, want failed search counted once", got)
	}
}

func deterministicDiscoveryTestFamily() scenario.DeterministicDiscoveryFamily {
	return scenario.DeterministicDiscoveryFamily{
		ID: "registry", Quota: 1,
		Queries:    []scenario.DeterministicDiscoveryQuery{{Text: "placeholder", ObjectType: "registry value"}},
		MatchTerms: []string{"persistence"}, ObjectTypes: []string{"registry value"},
	}
}

func (c *deterministicDiscoveryForensicClient) GetHighScoreEvents(context.Context, int, int) ([]mcpclient.Event, error) {
	c.highScoreCalls++
	return nil, nil
}

func (c *deterministicDiscoveryForensicClient) GetEvent(_ context.Context, eventID string) (*mcpclient.Event, error) {
	if c.getEventCalls == nil {
		c.getEventCalls = make(map[string]int)
	}
	c.getEventCalls[eventID]++
	if err := c.getEventErrors[eventID]; err != nil {
		return nil, err
	}
	event, ok := c.events[eventID]
	if !ok {
		return nil, nil
	}
	return &event, nil
}

func TestDeterministicDiscoveryFailsWhenEveryHydrationFails(t *testing.T) {
	client := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{
			"persistence": {
				{EventID: "one", ObjectType: "registry value"},
				{EventID: "two", ObjectType: "registry value"},
			},
		},
		getEventErrors: map[string]error{
			"one": errors.New("snapshot changed"),
			"two": errors.New("snapshot changed"),
		},
	}
	policy := &scenario.DeterministicDiscoveryConfig{
		PageSize: 10, MaxPagesPerQuery: 1,
		Families: []scenario.DeterministicDiscoveryFamily{{
			ID: "registry", Quota: 2,
			Queries:     []scenario.DeterministicDiscoveryQuery{{Text: "persistence", ObjectType: "registry value"}},
			MatchTerms:  []string{"persistence"},
			ObjectTypes: []string{"registry value"},
		}},
	}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, policy)
	err := engine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"})
	if err == nil || !strings.Contains(err.Error(), "could not hydrate any") {
		t.Fatalf("executeDeterministicDiscovery() error = %v, want fail-closed hydration error", err)
	}
	if engine.state.HasPendingTodos() {
		t.Fatalf("failed hydration queued unexpected work: %#v", engine.state.PopTodo())
	}
}

func (c *deterministicDiscoveryForensicClient) GetEventsAroundTime(context.Context, string, int) ([]mcpclient.Event, error) {
	return nil, nil
}

func (c *deterministicDiscoveryForensicClient) FindRelatedEvents(context.Context, string, string, int) ([]mcpclient.Event, error) {
	return nil, nil
}

func (c *deterministicDiscoveryForensicClient) AddTag(context.Context, string, string, string) error {
	return nil
}

func (c *deterministicDiscoveryForensicClient) AddComment(context.Context, string, string) error {
	return nil
}

func (c *deterministicDiscoveryForensicClient) SetBookmark(context.Context, string, bool) error {
	return nil
}

func newDeterministicDiscoveryTestEngine(
	client forensicClient,
	model llm.Client,
	policy *scenario.DeterministicDiscoveryConfig,
) *Engine {
	engine := &Engine{
		mcpClient:           client,
		llmClient:           model,
		state:               NewInvestigationState("run", "persistence", "Find persistence", nil),
		patternTracker:      NewPatternTracker(5),
		thinkingLog:         NewThinkingLog(false),
		eventCache:          make(map[string]mcpclient.Event),
		queuedFollowUps:     make(map[string]struct{}),
		shadowChildren:      make(map[string]map[string]struct{}),
		shadowFollowUps:     make(map[string]int),
		discoveryAdmissions: make(map[string]discoveryAdmission),
		scenario: &scenario.Scenario{
			ID: "persistence", Mission: "Find persistence",
			DeterministicDiscovery: policy,
		},
	}
	engine.limits.maxTodos = 100
	engine.limits.maxDepth = 4
	engine.limits.maxLLMCalls = 20
	engine.limits.maxActions = 20
	return engine
}

func TestDeterministicDiscoveryBypassesMissionPlannerAndHighScoreFallbackOnZeroHits(t *testing.T) {
	client := &deterministicDiscoveryForensicClient{searchResults: map[string][]mcpclient.Event{}}
	model := &lineageRecordingLLM{plan: &llm.MissionPlan{InitialTodos: []llm.TodoData{{
		Type: "query", Query: "get_high_score_events(min_score=70, limit=20)",
	}}}}
	engine := newDeterministicDiscoveryTestEngine(client, model, &scenario.DeterministicDiscoveryConfig{
		PageSize: 2, MaxPagesPerQuery: 2,
		Families: []scenario.DeterministicDiscoveryFamily{{
			ID: "registry", Quota: 2,
			Queries:    []scenario.DeterministicDiscoveryQuery{{Text: `CurrentVersion\Run`, ObjectType: "registry value"}},
			MatchTerms: []string{`CurrentVersion\Run`},
		}},
	})

	if err := engine.parseMission(context.Background()); err != nil {
		t.Fatalf("parseMission() error = %v", err)
	}
	if model.parseCalls != 0 {
		t.Fatalf("ParseMission calls = %d, want zero", model.parseCalls)
	}
	todo := engine.state.PopTodo()
	if todo == nil || todo.Type != "deterministic_discovery" {
		t.Fatalf("initial todo = %#v, want deterministic discovery", todo)
	}
	if err := engine.processTodo(context.Background(), todo); err != nil {
		t.Fatalf("processTodo() error = %v", err)
	}
	if engine.state.HasPendingTodos() {
		t.Fatalf("zero-hit discovery queued unexpected work: %#v", engine.state.PopTodo())
	}
	if client.highScoreCalls != 0 {
		t.Fatalf("high-score calls = %d, want zero", client.highScoreCalls)
	}
	if len(client.searchParams) != 1 {
		t.Fatalf("search calls = %d, want one terminating page", len(client.searchParams))
	}
	params := client.searchParams[0]
	if params.Query != `CurrentVersion\Run` || params.ObjectType != "registry value" || !params.IncludeUntimed ||
		params.SortBy != "discovery" || !params.SortDescending {
		t.Fatalf("search params = %#v, want exact literal, object type, IncludeUntimed, and discovery order", params)
	}
	if got := engine.state.GetStats().LLMCalls; got != 0 {
		t.Fatalf("LLM calls = %d, want zero", got)
	}
}

func TestDeterministicDiscoveryRestartsAfterLiveDataChangesBetweenPages(t *testing.T) {
	client := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{
			"persistence": {
				{EventID: "one"}, {EventID: "two"}, {EventID: "three"},
			},
		},
		pageVersions: []uint64{1, 2, 2, 2},
	}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, &scenario.DeterministicDiscoveryConfig{
		Families: []scenario.DeterministicDiscoveryFamily{deterministicDiscoveryTestFamily()},
	})
	query := scenario.DeterministicDiscoveryQuery{Text: "persistence"}

	if _, err := engine.searchDeterministicDiscoveryPages(context.Background(), query, 2, 2); err == nil {
		t.Fatal("pagination accepted pages from two live-data versions")
	}
	if len(client.searchParams) != 2 || client.searchParams[0].DataVersion != 0 || client.searchParams[1].DataVersion != 1 {
		t.Fatalf("first pagination versions = %#v, want unpinned first page then version 1", client.searchParams)
	}

	result, err := engine.searchDeterministicDiscoveryPages(context.Background(), query, 2, 2)
	if err != nil {
		t.Fatalf("stable retry error = %v", err)
	}
	if len(result.events) != 3 {
		t.Fatalf("stable retry events = %d, want all 3", len(result.events))
	}
	if len(client.searchParams) != 4 || client.searchParams[2].DataVersion != 0 || client.searchParams[3].DataVersion != 2 {
		t.Fatalf("retry pagination versions = %#v, want fresh version 2 pin", client.searchParams)
	}
}

func TestDeterministicDiscoveryRestartsAfterExclusionFiltersChangeBetweenPages(t *testing.T) {
	client := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{
			"persistence": {{EventID: "one"}, {EventID: "two"}, {EventID: "three"}},
		},
		pageVersions:      []uint64{1, 1, 1, 1},
		exclusionVersions: []string{"filters-1", "filters-2", "filters-2", "filters-2"},
	}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, &scenario.DeterministicDiscoveryConfig{
		Families: []scenario.DeterministicDiscoveryFamily{deterministicDiscoveryTestFamily()},
	})
	query := scenario.DeterministicDiscoveryQuery{Text: "persistence"}

	if _, err := engine.searchDeterministicDiscoveryPages(context.Background(), query, 2, 2); err == nil {
		t.Fatal("pagination accepted pages from two exclusion-filter versions")
	}
	if len(client.searchParams) != 2 || client.searchParams[0].ExclusionVersion != "" || client.searchParams[1].ExclusionVersion != "filters-1" {
		t.Fatalf("first pagination exclusion versions = %#v, want unpinned then filters-1", client.searchParams)
	}

	result, err := engine.searchDeterministicDiscoveryPages(context.Background(), query, 2, 2)
	if err != nil {
		t.Fatalf("stable retry error = %v", err)
	}
	if len(result.events) != 3 {
		t.Fatalf("stable retry events = %d, want all 3", len(result.events))
	}
	if len(client.searchParams) != 4 || client.searchParams[2].ExclusionVersion != "" || client.searchParams[3].ExclusionVersion != "filters-2" {
		t.Fatalf("retry exclusion versions = %#v, want fresh filters-2 pin", client.searchParams)
	}
}

func TestDeterministicDiscoveryInterleavesFamiliesAndQueriesWithExactEventDedupe(t *testing.T) {
	compact := func(eventID, objectID, host string) mcpclient.Event {
		return mcpclient.Event{EventID: eventID, ObjectID: objectID, Hostname: host, ObjectType: "registry value"}
	}
	detailed := func(eventID, objectID, host, raw string) mcpclient.Event {
		score := 0.0
		if eventID == "shared" {
			score = 90
		}
		return mcpclient.Event{
			EventID: eventID, ObjectID: objectID, Hostname: host, ObjectType: "registry value",
			Module: "Autoruns", RawObject: raw, Title: raw, Score: score,
		}
	}
	client := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{
			"persist-common": {compact("shared", "shared-object", "HOST-A"), compact("a-later", "a-later-object", "HOST-A")},
			"persist-second": {compact("a-second", "a-second-object", "HOST-A")},
			"service": {
				compact("shared", "shared-object", "HOST-A"),
				compact("service-host-a", "same-service-artifact", "HOST-A"),
				compact("service-host-a-duplicate", "same-service-artifact", "HOST-A"),
				compact("service-host-b", "same-service-artifact", "HOST-B"),
			},
		},
		events: map[string]mcpclient.Event{
			"shared":                   detailed("shared", "shared-object", "HOST-A", "persist service"),
			"a-later":                  detailed("a-later", "a-later-object", "HOST-A", "persist later"),
			"a-second":                 detailed("a-second", "a-second-object", "HOST-A", "persist second"),
			"service-host-a":           detailed("service-host-a", "same-service-artifact", "HOST-A", "service image path"),
			"service-host-a-duplicate": detailed("service-host-a-duplicate", "same-service-artifact", "HOST-A", "service image path"),
			"service-host-b":           detailed("service-host-b", "same-service-artifact", "HOST-B", "service image path"),
		},
	}
	policy := &scenario.DeterministicDiscoveryConfig{
		PageSize: 2, MaxPagesPerQuery: 2,
		Families: []scenario.DeterministicDiscoveryFamily{
			{
				ID: "registry", Quota: 2,
				Queries: []scenario.DeterministicDiscoveryQuery{
					{Text: "persist-common", ObjectType: "registry value"},
					{Text: "persist-second", ObjectType: "registry value"},
				},
				MatchTerms: []string{"persist"}, ObjectTypes: []string{"registry value"}, Modules: []string{"Autoruns"},
			},
			{
				ID: "services", Quota: 2,
				Queries:    []scenario.DeterministicDiscoveryQuery{{Text: "service", ObjectType: "registry value"}},
				MatchTerms: []string{"service"}, ObjectTypes: []string{"registry value"}, Modules: []string{"Autoruns"},
			},
		},
	}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, policy)
	todo := &TodoItem{ID: "discovery", Type: "deterministic_discovery"}
	if err := engine.executeDeterministicDiscovery(context.Background(), todo); err != nil {
		t.Fatalf("executeDeterministicDiscovery() error = %v", err)
	}

	var gotIDs, gotFamilies []string
	for engine.state.HasPendingTodos() {
		queued := engine.state.PopTodo()
		gotIDs = append(gotIDs, queued.EventID)
		gotFamilies = append(gotFamilies, queued.DiscoveryFamily)
	}
	wantIDs := []string{"shared", "service-host-a", "a-second", "service-host-b"}
	wantFamilies := []string{"registry", "services", "registry", "services"}
	if len(gotIDs) != len(wantIDs) {
		t.Fatalf("queued IDs = %#v, want %#v", gotIDs, wantIDs)
	}
	for index := range wantIDs {
		if gotIDs[index] != wantIDs[index] || gotFamilies[index] != wantFamilies[index] {
			t.Fatalf("queued order = IDs %#v families %#v, want IDs %#v families %#v", gotIDs, gotFamilies, wantIDs, wantFamilies)
		}
	}
	// Equivalent rows on HOST-A collapse, while the same service artifact on a
	// second host remains an independently investigable occurrence.
	if gotIDs[1] != "service-host-a" || gotIDs[3] != "service-host-b" {
		t.Fatalf("cross-host artifact occurrences were collapsed: %#v", gotIDs)
	}
	for eventID, calls := range client.getEventCalls {
		if calls != 1 {
			t.Fatalf("GetEvent(%s) calls = %d, want one cached hydration", eventID, calls)
		}
	}
	for _, params := range client.searchParams {
		if !params.IncludeUntimed || params.Limit != 2 || params.Offset < 0 || params.Offset > 2 {
			t.Fatalf("unexpected bounded search params: %#v", params)
		}
	}
	if got := engine.state.GetStats().MCPCalls; got != 10 {
		t.Fatalf("MCP calls = %d, want 10 (4 versioned search pages + 6 hydrations)", got)
	}
}

func TestDeterministicDiscoverySelectionRepresentsHostsBeforeRepeatingOne(t *testing.T) {
	family := scenario.DeterministicDiscoveryFamily{ID: "services", Quota: 3}
	candidate := func(eventID, hostname string, score float64) deterministicDiscoveryCandidate {
		return deterministicDiscoveryCandidate{
			event: mcpclient.Event{
				EventID: eventID, ObjectID: "object-" + eventID,
				ObjectType: "Windows service", Hostname: hostname, Score: score,
			},
			family: family,
		}
	}
	pools := [][][]deterministicDiscoveryCandidate{{{
		candidate("host-a-first", "HOST-A", 100),
		candidate("host-a-second", "HOST-A", 99),
		candidate("host-b", "HOST-B", 10),
		candidate("host-c", "HOST-C", 5),
	}}}

	selected := interleaveDeterministicDiscoveryCandidates([]scenario.DeterministicDiscoveryFamily{family}, pools)
	if len(selected) != 3 {
		t.Fatalf("selected %d candidates, want 3", len(selected))
	}
	got := []string{selected[0].event.EventID, selected[1].event.EventID, selected[2].event.EventID}
	want := []string{"host-a-first", "host-b", "host-c"}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("host-stratified order = %#v, want %#v", got, want)
		}
	}
}

func TestDeterministicDiscoveryEvidenceKeyUsesSourceFileWhenScanIDIsMissing(t *testing.T) {
	base := mcpclient.Event{
		Hostname: "HOST-A",
		ObjectID: "File:/etc/systemd/system/example.service",
	}
	first := base
	first.SourceFile = "host-a-scan-one.jsonl"
	second := base
	second.SourceFile = "Host-A-Scan-One.jsonl"
	duplicate := first
	duplicate.EventID = "another-timestamp-row"

	if deterministicDiscoveryEvidenceKey(first) == deterministicDiscoveryEvidenceKey(second) {
		t.Fatal("same artifact from separate source files was collapsed without a scan ID")
	}
	if deterministicDiscoveryEvidenceKey(first) != deterministicDiscoveryEvidenceKey(duplicate) {
		t.Fatal("equivalent timestamp rows from one source file were not deduplicated")
	}

	first.ScanID = "scan-1"
	second.ScanID = "scan-1"
	if deterministicDiscoveryEvidenceKey(first) != deterministicDiscoveryEvidenceKey(second) {
		t.Fatal("source file overrode an available shared scan ID")
	}
	second.ScanID = "SCAN-1"
	if deterministicDiscoveryEvidenceKey(first) == deterministicDiscoveryEvidenceKey(second) {
		t.Fatal("mixed-case THOR scan IDs were incorrectly collapsed")
	}

	upperPath := base
	upperPath.SourceFile = "host-a.jsonl"
	upperPath.ObjectID = "File:/etc/systemd/system/Updater.service"
	lowerPath := upperPath
	lowerPath.ObjectID = "File:/etc/systemd/system/updater.service"
	if deterministicDiscoveryEvidenceKey(upperPath) == deterministicDiscoveryEvidenceKey(lowerPath) {
		t.Fatal("case-distinct Linux persistence paths were incorrectly collapsed")
	}
}

func TestDeterministicDiscoveryEqualScoreOrderingUsesTimelineTimeNotObservationTime(t *testing.T) {
	older := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	newer := older.Add(24 * time.Hour)
	if !deterministicDiscoveryEventLess(
		mcpclient.Event{EventID: "newer", Score: 40, Timestamp: newer, TimeKind: "MODIFIED"},
		mcpclient.Event{EventID: "older", Score: 40, Timestamp: older, TimeKind: "MODIFIED"},
	) {
		t.Fatal("equal-score event ordering did not prefer the newer forensic timeline timestamp")
	}
	if deterministicDiscoveryEventLess(
		mcpclient.Event{EventID: "lower", Score: 39, Timestamp: newer, TimeKind: "MODIFIED"},
		mcpclient.Event{EventID: "higher", Score: 40, Timestamp: older, TimeKind: "MODIFIED"},
	) {
		t.Fatal("timeline recency overrode the primary score ordering")
	}
	if !deterministicDiscoveryEventLess(
		mcpclient.Event{EventID: "a", Score: 0, TimeKind: "UNTIMED", ObservedAt: &older},
		mcpclient.Event{EventID: "b", Score: 0, TimeKind: "UNTIMED", ObservedAt: &newer},
	) {
		t.Fatal("observation timestamp was incorrectly used as forensic recency")
	}
}

func TestDeterministicDiscoveryPrefersMutationTimeForSamePersistenceFile(t *testing.T) {
	family := scenario.DeterministicDiscoveryFamily{ID: "systemd", Quota: 1}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	path := "/etc/systemd/system/example.service"
	pool := []deterministicDiscoveryCandidate{
		{
			event: mcpclient.Event{
				EventID: "accessed", ObjectID: "File:" + path, ObjectType: "file",
				Entity: path, Hostname: "HOST-A", Score: 0,
				Timestamp: base.Add(30 * 24 * time.Hour), TimeKind: "ACCESSED",
			},
			family: family,
		},
		{
			event: mcpclient.Event{
				EventID: "modified", ObjectID: "File:" + path, ObjectType: "file",
				Entity: path, Hostname: "HOST-A", Score: 0,
				Timestamp: base, TimeKind: "MODIFIED",
			},
			family: family,
		},
	}
	sort.SliceStable(pool, func(left, right int) bool {
		return deterministicDiscoveryEventLess(pool[left].event, pool[right].event)
	})
	selected := interleaveDeterministicDiscoveryCandidates(
		[]scenario.DeterministicDiscoveryFamily{family},
		[][][]deterministicDiscoveryCandidate{{pool}},
	)
	if len(selected) != 1 || selected[0].event.EventID != "modified" {
		t.Fatalf("selected = %#v, want MODIFIED row rather than newer ACCESS observation", selected)
	}
}
