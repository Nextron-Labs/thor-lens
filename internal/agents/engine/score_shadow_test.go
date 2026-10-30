package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

type scoreShadowForensicClient struct {
	emptyCaseClient
	searchParams         []mcpclient.SearchParams
	searchResults        []mcpclient.Event
	searchResultsByQuery map[string][]mcpclient.Event
	highScoreEvents      []mcpclient.Event
	temporalResults      []mcpclient.Event
	relatedResults       []mcpclient.Event
	relatedWindows       []int
	events               map[string]mcpclient.Event
	eventVersions        map[string][]mcpclient.Event
	getEventCalls        map[string]int
	logNeighborhood      *mcpclient.LogLineNeighborhoodResult
	logCalls             int
	tagsAdded            []string
	commentsAdded        []string
	bookmarksSet         int
	bundleProvenance     []mcpclient.AnnotationProvenance
}

func (c *scoreShadowForensicClient) searchResultsFor(query string) []mcpclient.Event {
	if c.searchResultsByQuery != nil {
		return c.searchResultsByQuery[query]
	}
	return c.searchResults
}
func (c *scoreShadowForensicClient) SearchEvents(_ context.Context, params mcpclient.SearchParams) ([]mcpclient.Event, error) {
	c.searchParams = append(c.searchParams, params)
	results := c.searchResultsFor(params.Query)
	if params.Offset >= len(results) {
		return nil, nil
	}
	end := len(results)
	if params.Limit > 0 && params.Offset+params.Limit < end {
		end = params.Offset + params.Limit
	}
	return append([]mcpclient.Event(nil), results[params.Offset:end]...), nil
}
func (c *scoreShadowForensicClient) SearchEventsPage(ctx context.Context, params mcpclient.SearchParams) (*mcpclient.SearchEventsPage, error) {
	events, _ := c.SearchEvents(ctx, params)
	nextOffset := params.Offset + len(events)
	return &mcpclient.SearchEventsPage{
		Events: events, HasMore: nextOffset < len(c.searchResultsFor(params.Query)),
		NextOffset: nextOffset, DataVersion: 1, ExclusionVersion: "filters-1",
	}, nil
}
func (c *scoreShadowForensicClient) GetHighScoreEventsUpTo(context.Context, int, int, int) (*mcpclient.HighScoreEventsResult, error) {
	return &mcpclient.HighScoreEventsResult{Events: append([]mcpclient.Event(nil), c.highScoreEvents...), Pages: 1}, nil
}
func (c *scoreShadowForensicClient) GetEvent(_ context.Context, eventID string) (*mcpclient.Event, error) {
	if versions := c.eventVersions[eventID]; len(versions) > 0 {
		if c.getEventCalls == nil {
			c.getEventCalls = make(map[string]int)
		}
		index := c.getEventCalls[eventID]
		c.getEventCalls[eventID]++
		if index >= len(versions) {
			index = len(versions) - 1
		}
		event := versions[index]
		return &event, nil
	}
	event, ok := c.events[eventID]
	if !ok {
		return nil, nil
	}
	return &event, nil
}
func (c *scoreShadowForensicClient) GetEventsAroundTimeWithLimit(context.Context, string, int, int) ([]mcpclient.Event, error) {
	return append([]mcpclient.Event(nil), c.temporalResults...), nil
}
func (c *scoreShadowForensicClient) GetEventsAroundTimeResult(context.Context, string, int, int) (*mcpclient.EventsAroundTimeResult, error) {
	return &mcpclient.EventsAroundTimeResult{Events: append([]mcpclient.Event(nil), c.temporalResults...), Total: len(c.temporalResults)}, nil
}
func (c *scoreShadowForensicClient) FindRelatedEventsResult(context.Context, string, int, int, int) (*mcpclient.RelatedEventsResult, error) {
	return &mcpclient.RelatedEventsResult{Events: append([]mcpclient.Event(nil), c.relatedResults...)}, nil
}
func (c *scoreShadowForensicClient) FindRelatedEventsWithWindow(_ context.Context, _ string, windowMinutes, _ int) ([]mcpclient.Event, error) {
	c.relatedWindows = append(c.relatedWindows, windowMinutes)
	return append([]mcpclient.Event(nil), c.relatedResults...), nil
}
func (c *scoreShadowForensicClient) GetLogLineNeighborhood(context.Context, string, int, int) (*mcpclient.LogLineNeighborhoodResult, error) {
	c.logCalls++
	return c.logNeighborhood, nil
}

func (c *scoreShadowForensicClient) AddTag(_ context.Context, _ string, tag string, _ string) error {
	c.tagsAdded = append(c.tagsAdded, tag)
	return nil
}
func (c *scoreShadowForensicClient) AddComment(_ context.Context, _ string, comment string) error {
	c.commentsAdded = append(c.commentsAdded, comment)
	return nil
}
func (c *scoreShadowForensicClient) SetBookmark(context.Context, string, bool) error {
	c.bookmarksSet++
	return nil
}
func (c *scoreShadowForensicClient) ApplyAgentAnnotationBundle(
	_ context.Context,
	_ string,
	tags []string,
	comment string,
	bookmark bool,
	_ string,
	provenance mcpclient.AnnotationProvenance,
) error {
	c.tagsAdded = append(c.tagsAdded, tags...)
	c.commentsAdded = append(c.commentsAdded, comment)
	if bookmark {
		c.bookmarksSet++
	}
	c.bundleProvenance = append(c.bundleProvenance, provenance)
	return nil
}

func newScoreShadowTestEngine(client forensicClient) *Engine {
	state := NewInvestigationState("run", "score-shadow", "Correlate low-score evidence", []Goal{{
		ID: "goal", Description: "Find score shadow", SuccessCriteria: "Linked evidence found",
	}})
	state.RegisterScoreShadowRootSeed("seed")
	engine := &Engine{
		mcpClient:      client,
		state:          state,
		patternTracker: NewPatternTracker(5),
		thinkingLog:    NewThinkingLog(false),
		runState:       newRunState(),
		scenario: &scenario.Scenario{Mission: "Correlate low-score evidence", ScoreShadow: &scenario.ScoreShadowConfig{
			SeedMinScore: 60, ChildMaxScore: 20, MaxChildrenPerSeed: 5,
		}},
	}
	engine.limits.maxTodos = 100
	engine.limits.maxDepth = 4
	engine.limits.maxLLMCalls = 20
	engine.limits.maxActions = 20
	return engine
}

func TestStructuredSearchFollowUpExecutesWithScoreShadowBoundsAndLineage(t *testing.T) {
	client := &scoreShadowForensicClient{searchResults: []mcpclient.Event{
		{EventID: "score-zero", ObjectID: "log:zero", Title: "whoami", Score: 0},
		{EventID: "score-twenty", ObjectID: "process:twenty", Title: "child process", Score: 20},
		{EventID: "score-sixty", ObjectID: "process:sixty", Title: "another finding", Score: 60},
	}}
	engine := newScoreShadowTestEngine(client)
	engine.state.AddTodo(TodoItem{Type: "investigate", EventID: "global-seed", Priority: 0})

	request := llm.ToolRequest{
		Tool:      "search_events",
		Arguments: map[string]interface{}{"query": "Wp2Shell", "limit": 50},
		Rationale: "Find commands sharing the web-shell path",
	}
	err := engine.executeQuery(context.Background(), &TodoItem{
		ID: "follow-up", Type: "query", Source: "follow-up:seed", Depth: 1,
		Lineage:  Lineage{SeedEventID: "seed", ParentEventID: "seed", Relationship: "shared web-shell path"},
		Metadata: map[string]interface{}{"tool_request": request},
	})
	if err != nil {
		t.Fatalf("executeQuery() error = %v", err)
	}
	if len(client.searchParams) != 1 {
		t.Fatalf("search calls = %d, want 1", len(client.searchParams))
	}
	params := client.searchParams[0]
	if params.Query != "Wp2Shell" || params.MaxScore == nil || *params.MaxScore != 20 || !params.IncludeUntimed {
		t.Fatalf("search params = %#v, want exact query with max_score=20 and untimed evidence", params)
	}

	first := engine.state.PopTodo()
	second := engine.state.PopTodo()
	third := engine.state.PopTodo()
	if first == nil || second == nil || first.Priority >= 0 || second.Priority >= 0 {
		t.Fatalf("low-score children were not placed before global backlog: first=%#v second=%#v", first, second)
	}
	if first.SeedEventID != "seed" || first.ParentEventID != "seed" || second.SeedEventID != "seed" {
		t.Fatalf("lineage was not preserved: first=%#v second=%#v", first, second)
	}
	if third == nil || third.EventID != "global-seed" {
		t.Fatalf("third todo = %#v, want global seed after low-score children", third)
	}
	if engine.state.PopTodo() != nil {
		t.Fatal("score > 20 search result was queued despite score-shadow bound")
	}
}

func TestModelStructuredFollowUpIsQueuedOnceAsExecutableQuery(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	todo := &TodoItem{ID: "seed-todo", EventID: "seed", Lineage: Lineage{SeedEventID: "seed"}, Depth: 0}
	event := &mcpclient.Event{EventID: "seed", Score: 84}
	request := llm.ToolRequest{
		Tool: "find_related_events", Arguments: map[string]interface{}{"limit": 50},
		Rationale: "Trace exact references", Relationship: "reference chain",
	}
	engine.queueModelFollowUps(todo, event,
		&llm.Analysis{FollowUpRequests: []llm.ToolRequest{request}},
		&llm.ActionPlan{
			FollowUpRequests: []llm.ToolRequest{{
				Tool: "find_related_events", Arguments: map[string]interface{}{"limit": 50},
				Rationale: "Same operation with different prose",
			}},
			NextSteps: []string{"Review the result carefully"},
		})

	queued := engine.state.PopTodo()
	if queued == nil || queued.Type != "query" || queued.ParentEventID != "seed" || queued.SeedEventID != "seed" {
		t.Fatalf("queued follow-up = %#v, want executable query with lineage", queued)
	}
	requestValue, ok := queued.Metadata["tool_request"].(llm.ToolRequest)
	if !ok || requestValue.Tool != "find_related_events" || requestValue.Arguments["event_id"] != "seed" {
		t.Fatalf("tool request metadata = %#v", queued.Metadata)
	}
	if engine.state.PopTodo() != nil {
		t.Fatal("duplicate structured request or narrative next step was queued")
	}
}

func TestScoreShadowFollowUpDeduplicationUsesMaterializedDefaults(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	todo := &TodoItem{ID: "seed-todo", EventID: "seed", Lineage: Lineage{SeedEventID: "seed"}, Depth: 0}
	event := &mcpclient.Event{EventID: "seed", Score: 84}
	engine.queueModelFollowUps(todo, event, &llm.Analysis{
		Severity: "high",
		FollowUpRequests: []llm.ToolRequest{
			{Tool: "search_events", Arguments: map[string]interface{}{"query": "anydesk.exe"}},
			{Tool: "search_events", Arguments: map[string]interface{}{
				"query": "anydesk.exe", "max_score": 20, "include_untimed": true,
			}},
		},
	}, &llm.ActionPlan{})

	queued := engine.state.PopTodo()
	if queued == nil {
		t.Fatal("canonical score-shadow search was not queued")
	}
	request := queued.Metadata["tool_request"].(llm.ToolRequest)
	if request.Arguments["max_score"] != 20 || request.Arguments["include_untimed"] != true {
		t.Fatalf("materialized request defaults = %#v", request.Arguments)
	}
	if duplicate := engine.state.PopTodo(); duplicate != nil {
		t.Fatalf("semantically duplicate score-shadow search was queued: %#v", duplicate)
	}
}

func TestScoreShadowFocusedFollowUpsRunBeforeBroadExpansions(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	todo := &TodoItem{ID: "seed-todo", EventID: "seed", Lineage: Lineage{SeedEventID: "seed"}, Depth: 0}
	event := &mcpclient.Event{EventID: "seed", Score: 84}
	engine.queueModelFollowUps(todo, event, &llm.Analysis{
		Severity: "high",
		FollowUpRequests: []llm.ToolRequest{
			{Tool: "find_related_events", Arguments: map[string]interface{}{"limit": 50}},
			{Tool: "search_events", Arguments: map[string]interface{}{"query": "wp2shell"}},
			{Tool: "get_events_around_time", Arguments: map[string]interface{}{"window_minutes": 5}},
			{Tool: "get_log_line_neighborhood", Arguments: map[string]interface{}{"radius": 10}},
		},
	}, &llm.ActionPlan{})

	want := []string{"get_log_line_neighborhood", "search_events", "find_related_events", "get_events_around_time"}
	for index, wantTool := range want {
		queued := engine.state.PopTodo()
		if queued == nil {
			t.Fatalf("follow-up %d missing; want %s", index, wantTool)
		}
		request := queued.Metadata["tool_request"].(llm.ToolRequest)
		if request.Tool != wantTool {
			t.Fatalf("follow-up %d = %s, want %s", index, request.Tool, wantTool)
		}
	}
}

func TestHighScoreSeedsAreDeduplicatedByObjectUsingStrongestRepresentative(t *testing.T) {
	client := &scoreShadowForensicClient{highScoreEvents: []mcpclient.Event{
		{EventID: "duplicate-low", ObjectID: "file:test.exe", Title: "test.exe", Score: 70},
		{EventID: "duplicate-high", ObjectID: "file:test.exe", Title: "test.exe", Score: 84},
		{EventID: "distinct", ObjectID: "process:anydesk", Title: "AnyDesk install", Score: 83},
	}}
	engine := newScoreShadowTestEngine(client)
	err := engine.executeQuery(context.Background(), &TodoItem{
		ID: "seeds", Type: "query", Source: "mission",
		Metadata: map[string]interface{}{"query": "get_high_score_events(min_score=60, limit=100)"},
	})
	if err != nil {
		t.Fatalf("executeQuery() error = %v", err)
	}

	got := map[string]bool{}
	for todo := engine.state.PopTodo(); todo != nil; todo = engine.state.PopTodo() {
		got[todo.EventID] = true
		if todo.SeedEventID != todo.EventID {
			t.Fatalf("seed lineage = %#v, want self-rooted seed", todo)
		}
	}
	if len(got) != 2 || !got["duplicate-high"] || !got["distinct"] || got["duplicate-low"] {
		t.Fatalf("queued seeds = %#v, want strongest representative and distinct object", got)
	}
}

func TestScoreShadowSeedCapRunsAfterDedupeAndFairStratification(t *testing.T) {
	client := &scoreShadowForensicClient{highScoreEvents: []mcpclient.Event{
		{EventID: "duplicate-low", ObjectID: "same-file", ObjectType: "file", Score: 60},
		{EventID: "duplicate-high", ObjectID: "same-file", ObjectType: "file", Score: 90},
		{EventID: "threshold-log", ObjectID: "threshold-log", ObjectType: "log line", Score: 60},
		{EventID: "threshold-process", ObjectID: "threshold-process", ObjectType: "process", Score: 60},
		{EventID: "high-eventlog", ObjectID: "high-eventlog", ObjectType: "eventlog entry", Score: 90},
		{EventID: "mid-registry", ObjectID: "mid-registry", ObjectType: "registry value", Score: 75},
	}}
	engine := newScoreShadowTestEngine(client)
	engine.scenario.ScoreShadow.MaxSeedFindings = 3
	if err := engine.executeQuery(context.Background(), &TodoItem{
		ID: "seeds", Type: "query", Source: "mission",
		Metadata: map[string]interface{}{"query": "get_high_score_events(min_score=60, limit=100)"},
	}); err != nil {
		t.Fatalf("executeQuery() error = %v", err)
	}

	queued := make(map[string]bool)
	for todo := engine.state.PopTodo(); todo != nil; todo = engine.state.PopTodo() {
		queued[todo.EventID] = true
	}
	if len(queued) != 3 {
		t.Fatalf("queued seeds = %#v, want configured cap of 3", queued)
	}
	if !queued["threshold-log"] || !queued["threshold-process"] {
		t.Fatalf("fairly stratified threshold evidence was lost before cap: %#v", queued)
	}
	foundTrace := false
	for _, entry := range engine.thinkingLog.GetAll() {
		if entry.Kind == "seed_cap" && entry.Metadata["capped_seed_findings"] == 2 && entry.Metadata["queued_seed_findings"] == 3 {
			foundTrace = true
			break
		}
	}
	if !foundTrace {
		t.Fatalf("seed cap trace did not report two post-dedupe omissions: %#v", engine.thinkingLog.GetAll())
	}
}

func TestScoreShadowSeedStratificationPreventsThresholdLogStarvation(t *testing.T) {
	events := []mcpclient.Event{
		{EventID: "high-file-1", ObjectID: "high-file-1", ObjectType: "file", Score: 84},
		{EventID: "high-file-2", ObjectID: "high-file-2", ObjectType: "file", Score: 83},
		{EventID: "mid-eventlog-1", ObjectID: "mid-eventlog-1", ObjectType: "eventlog entry", Score: 79},
		{EventID: "mid-eventlog-2", ObjectID: "mid-eventlog-2", ObjectType: "eventlog entry", Score: 77},
		{EventID: "threshold-file-1", ObjectID: "threshold-file-1", ObjectType: "file", Score: 65},
		{EventID: "threshold-file-2", ObjectID: "threshold-file-2", ObjectType: "file", Score: 60},
		{EventID: "threshold-log-1", ObjectID: "threshold-log-1", ObjectType: "log line", Score: 60},
		{EventID: "threshold-log-2", ObjectID: "threshold-log-2", ObjectType: "log line", Score: 60},
	}

	stratified := stratifyScoreShadowSeeds(events, 60)
	positions := map[string]int{}
	for index, event := range stratified {
		positions[event.EventID] = index
	}
	if len(stratified) != len(events) {
		t.Fatalf("stratified seeds = %d, want %d", len(stratified), len(events))
	}
	if positions["threshold-log-1"] > 1 || positions["threshold-log-2"] > 6 {
		t.Fatalf("threshold log positions = %#v, want both admitted early", positions)
	}
}

func TestScoreShadowContextStratificationReservesExistingBudgetForLowScores(t *testing.T) {
	ranked := []mcpclient.Event{
		{EventID: "high-1", Score: 90},
		{EventID: "high-2", Score: 80},
		{EventID: "low-1", Score: 0},
		{EventID: "low-2", Score: 20},
		{EventID: "high-3", Score: 70},
	}
	stratified := stratifyScoreShadowContext(ranked, 4, 20)
	if len(stratified) != len(ranked) {
		t.Fatalf("stratification changed candidate count: %d != %d", len(stratified), len(ranked))
	}
	if stratified[0].EventID != "low-1" || stratified[1].EventID != "low-2" {
		t.Fatalf("first reserved candidates = %s, %s; want low-score candidates", stratified[0].EventID, stratified[1].EventID)
	}
}

func TestSharedEvidenceContainerDoesNotBecomeStrongScoreShadowLink(t *testing.T) {
	primary := &mcpclient.Event{
		EventID: "august-seed", Timestamp: time.Date(2026, 8, 3, 18, 53, 0, 0, time.UTC),
		TimeKind: "EVENT_TIME_NATIVE", TsPrecision: "second", Score: 60,
		RawReferences: `[{"target_id":"File:/mnt/Windows/System32/winevt/Logs/Security.evtx"}]`,
	}
	candidate := &mcpclient.Event{
		EventID: "july-maintenance", Timestamp: time.Date(2026, 7, 20, 9, 29, 0, 0, time.UTC),
		TimeKind: "EVENT_TIME_NATIVE", TsPrecision: "second", Score: 0,
		MatchTypes:    []string{"shared_reference_target"},
		RawReferences: `[{"target_id":"File:/mnt/Windows/System32/winevt/Logs/Security.evtx"}]`,
	}
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	if strength := contextLinkStrength(primary, candidate); strength != 0 {
		t.Fatalf("shared container link strength = %d, want 0", strength)
	}
	if engine.isScoreShadowCandidate(primary, candidate) {
		t.Fatal("far-away event sharing only Security.evtx was admitted as a score-shadow child")
	}
	if relationship := describeContextRelationship(primary, candidate); !strings.Contains(relationship, "not sufficient") {
		t.Fatalf("relationship = %q, want explicit weak-container warning", relationship)
	}
}

func TestSharedHostnameEntityDoesNotBecomeVerifiedScoreShadowLink(t *testing.T) {
	primary := &mcpclient.Event{
		EventID: "seed", Entity: "Win-2025-for-th", Hostname: "Win-2025-for-th", Score: 83,
		Timestamp: time.Date(2026, 8, 3, 18, 52, 12, 0, time.UTC), TimeKind: "EVENT_TIME_NATIVE", TsPrecision: "second",
	}
	candidate := &mcpclient.Event{
		EventID: "routine-host-event", Entity: "Win-2025-for-th", Hostname: "Win-2025-for-th", Score: 0,
		Timestamp: time.Date(2026, 8, 3, 18, 51, 59, 0, time.UTC), TimeKind: "EVENT_TIME_NATIVE", TsPrecision: "second",
	}
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	if strength := contextLinkStrength(primary, candidate); strength != 1 {
		t.Fatalf("same-host-only strength = %d, want hostname context strength 1", strength)
	}
	if engine.isScoreShadowCandidate(primary, candidate) {
		t.Fatal("same-host-only EventLog record was admitted as a score-shadow child")
	}
	if relationship := describeContextRelationship(primary, candidate); strings.Contains(relationship, "same entity") {
		t.Fatalf("same-host relationship was mislabeled as verified entity lineage: %q", relationship)
	}
}

func TestTemporalProximityAloneDoesNotPromoteScoreShadowCandidate(t *testing.T) {
	primary := &mcpclient.Event{
		EventID: "seed", Entity: "C:/attack/seed.exe", Score: 84,
		Timestamp: time.Date(2026, 8, 3, 18, 53, 0, 0, time.UTC), TimeKind: "STARTED", TsPrecision: "second",
	}
	candidate := &mcpclient.Event{
		EventID: "nearby", Entity: "C:/Windows/System32/unrelated.exe", Score: 0,
		Timestamp: time.Date(2026, 8, 3, 18, 53, 30, 0, time.UTC), TimeKind: "STARTED", TsPrecision: "second",
	}
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	if engine.isScoreShadowCandidate(primary, candidate) {
		t.Fatal("proximity-only event was admitted as a score-shadow child")
	}
	if relationship := describeContextRelationship(primary, candidate); !strings.Contains(relationship, "temporal candidate") {
		t.Fatalf("relationship = %q, want proximity retained as read-only context metadata", relationship)
	}

	// An exact model request can still promote the same read-only context event.
	engine.promoteContextEvents(
		&TodoItem{ID: "seed-todo", EventID: "seed", Lineage: Lineage{SeedEventID: "seed"}, Depth: 0},
		primary,
		[]mcpclient.Event{*candidate},
		[]llm.EventData{{EventID: candidate.EventID}},
		&llm.Analysis{RelatedFindings: []string{"Inspect exact event nearby"}},
		&llm.ActionPlan{},
	)
	promoted := engine.state.PopTodo()
	if promoted == nil || promoted.EventID != candidate.EventID {
		t.Fatalf("explicitly requested candidate was not promoted: %#v", promoted)
	}
}

func TestStrongAndSourceLineLinksRemainScoreShadowCandidates(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	primary := &mcpclient.Event{EventID: "seed", Entity: "same-entity", Score: 84}
	for name, candidate := range map[string]*mcpclient.Event{
		"same entity": {EventID: "entity-child", Entity: "same-entity", Score: 0},
		"source line": {EventID: "line-child", Entity: "different", Score: 0, LineDistance: 2, SharedOriginIDs: []string{"access.log"}},
		"reference":   {EventID: "ref-child", Entity: "different", Score: 0, Direct: true, MatchTypes: []string{"reverse_reference"}},
	} {
		t.Run(name, func(t *testing.T) {
			if !engine.isScoreShadowCandidate(primary, candidate) {
				t.Fatalf("%s candidate was not admitted", name)
			}
		})
	}
}

func TestScoreShadowRootBranchHasGlobalChildBudget(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	added := 0
	for index := 0; index < 9; index++ {
		if engine.addTodo(TodoItem{
			Type: "investigate", EventID: fmt.Sprintf("child-%d", index),
			Lineage: Lineage{SeedEventID: "seed", ParentEventID: "parent"},
			Depth:   1,
		}) {
			added++
		}
	}
	if added != 5 {
		t.Fatalf("children added = %d, want global per-seed cap 5", added)
	}
	if got := len(engine.shadowChildren["seed"]); got != 5 {
		t.Fatalf("tracked children = %d, want 5", got)
	}
}

func TestScoreShadowFollowUpsAreCappedAcrossEntireRootBranch(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	engine.scenario.ScoreShadow.MaxFollowUpsPerSeed = 2
	requests := make([]llm.ToolRequest, 0, 5)
	for index := 0; index < 5; index++ {
		requests = append(requests, llm.ToolRequest{
			Tool: "search_events", Arguments: map[string]interface{}{"query": fmt.Sprintf("pivot-%d", index)},
			Rationale: "bounded root follow-up",
		})
	}
	engine.queueModelFollowUps(
		&TodoItem{ID: "child", EventID: "child", Lineage: Lineage{SeedEventID: "seed"}, Depth: 1},
		&mcpclient.Event{EventID: "child"},
		&llm.Analysis{FollowUpRequests: requests},
		&llm.ActionPlan{},
	)
	queued := 0
	for todo := engine.state.PopTodo(); todo != nil; todo = engine.state.PopTodo() {
		queued++
	}
	if queued != 2 || engine.shadowFollowUps["seed"] != 2 {
		t.Fatalf("queued follow-ups = %d, tracked = %d, want 2", queued, engine.shadowFollowUps["seed"])
	}
}

func TestLowInfoScoreShadowChildQueuesNoRecursiveFollowUps(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	engine.queueModelFollowUps(
		&TodoItem{ID: "child", EventID: "child", Lineage: Lineage{SeedEventID: "seed", ParentEventID: "seed"}, Depth: 1},
		&mcpclient.Event{EventID: "child", Score: 0},
		&llm.Analysis{Severity: "info", FollowUpRequests: []llm.ToolRequest{{
			Tool: "search_events", Arguments: map[string]interface{}{"query": "specific.exe"},
		}}},
		&llm.ActionPlan{},
	)
	if todo := engine.state.PopTodo(); todo != nil {
		t.Fatalf("low/info child queued recursive work: %#v", todo)
	}
}

func TestLowInfoScoreShadowRootAllowsOneNarrowVerification(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	requests := []llm.ToolRequest{
		{Tool: "get_events_around_time", Arguments: map[string]interface{}{"window_minutes": 5}},
		{Tool: "find_related_events", Arguments: map[string]interface{}{"limit": 50}},
		{Tool: "get_event"},
		{Tool: "get_case_info"},
		{Tool: "search_events", Arguments: map[string]interface{}{"query": "specific.exe", "limit": 100}},
		{Tool: "search_events", Arguments: map[string]interface{}{"query": "second.exe"}},
	}
	engine.queueModelFollowUps(
		&TodoItem{ID: "seed", EventID: "seed", Lineage: Lineage{SeedEventID: "seed"}, Depth: 0},
		&mcpclient.Event{EventID: "seed", Score: 84},
		&llm.Analysis{Severity: "low", FollowUpRequests: requests},
		&llm.ActionPlan{},
	)
	queued := engine.state.PopTodo()
	if queued == nil {
		t.Fatal("narrow root verification was not queued")
	}
	request, ok := queued.Metadata["tool_request"].(llm.ToolRequest)
	if !ok || request.Tool != "search_events" || request.Arguments["limit"] != 20 {
		t.Fatalf("queued request = %#v, want bounded search verification", queued.Metadata)
	}
	if extra := engine.state.PopTodo(); extra != nil {
		t.Fatalf("low/info root queued more than one verification: %#v", extra)
	}
}

func TestRoutineScoreShadowConclusionSuppressesPromotionAndFollowUps(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	todo := &TodoItem{ID: "seed", EventID: "seed", Lineage: Lineage{SeedEventID: "seed"}, Depth: 0}
	primary := &mcpclient.Event{EventID: "seed", Entity: "same.exe", Score: 84}
	analysis := &llm.Analysis{
		Summary:         "Likely benign routine activity and a false positive",
		Severity:        "low",
		RelatedFindings: []string{"Inspect exact event child"},
		FollowUpRequests: []llm.ToolRequest{{
			Tool: "search_events", Arguments: map[string]interface{}{"query": "same.exe"},
		}},
	}
	actionPlan := &llm.ActionPlan{}
	engine.promoteContextEvents(todo, primary,
		[]mcpclient.Event{{EventID: "child", Entity: "same.exe", Score: 0}},
		[]llm.EventData{{EventID: "child"}}, analysis, actionPlan)
	engine.queueModelFollowUps(todo, primary, analysis, actionPlan)
	if queued := engine.state.PopTodo(); queued != nil {
		t.Fatalf("routine conclusion expanded the branch: %#v", queued)
	}
	if scoreShadowHasAffirmativeConclusion("activity is not benign", "benign") {
		t.Fatal("negated benign assessment was treated as a conclusion")
	}
	if scoreShadowHasAffirmativeConclusion("insufficient evidence to conclude the activity is benign", "benign") {
		t.Fatal("uncertain benign assessment was treated as an affirmative conclusion")
	}
	if engine.scoreShadowAnalysisConcludesRoutine(todo, primary, &llm.Analysis{
		Severity: "high",
		Summary:  "Suspicious behavior deviates from routine activity",
	}) {
		t.Fatal("high-severity routine comparison terminated the branch")
	}
}

func TestTemporalAndRelatedFollowUpsApplyMaxScoreCeiling(t *testing.T) {
	results := []mcpclient.Event{
		{EventID: "zero", Score: 0},
		{EventID: "twenty", Score: 20},
		{EventID: "twenty-one", Score: 21},
		{EventID: "high", Score: 84},
	}
	client := &scoreShadowForensicClient{temporalResults: results, relatedResults: results}
	engine := newScoreShadowTestEngine(client)
	todo := &TodoItem{EventID: "child", Lineage: Lineage{SeedEventID: "seed", ParentEventID: "seed"}, Depth: 1}

	around, err := normalizeToolRequest(llm.ToolRequest{
		Tool: "get_events_around_time", Arguments: map[string]interface{}{"event_id": "child", "window_minutes": 5},
	}, todo)
	if err != nil {
		t.Fatalf("normalize around-time request: %v", err)
	}
	result, err := engine.executeToolRequest(context.Background(), around, todo)
	events := result.Events
	if err != nil {
		t.Fatalf("execute around-time request: %v", err)
	}
	if len(events) != 2 || around.Arguments["max_score"] != 20 {
		t.Fatalf("default score-shadow temporal results = %#v args=%#v, want scores <= 20", events, around.Arguments)
	}

	related, err := normalizeToolRequest(llm.ToolRequest{
		Tool: "find_related_events", Arguments: map[string]interface{}{"event_id": "child", "max_score": 0, "limit": 50},
	}, todo)
	if err != nil {
		t.Fatalf("normalize related request: %v", err)
	}
	result, err = engine.executeToolRequest(context.Background(), related, todo)
	events = result.Events
	if err != nil {
		t.Fatalf("execute related request: %v", err)
	}
	if len(events) != 1 || events[0].EventID != "zero" {
		t.Fatalf("explicit related max_score results = %#v, want only score zero", events)
	}
	if len(client.relatedWindows) != 1 || client.relatedWindows[0] != 60 {
		t.Fatalf("default related window = %#v, want 60", client.relatedWindows)
	}
}

func TestRelatedFollowUpPreservesRequestedTimeWindow(t *testing.T) {
	client := &scoreShadowForensicClient{}
	engine := newScoreShadowTestEngine(client)
	request, err := normalizeToolRequest(llm.ToolRequest{
		Tool: "find_related_events",
		Arguments: map[string]interface{}{
			"event_id": "child", "time_window_minutes": 5, "limit": 20,
		},
	}, &TodoItem{EventID: "child", Lineage: Lineage{SeedEventID: "seed"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.executeToolRequest(context.Background(), request, &TodoItem{EventID: "child", Lineage: Lineage{SeedEventID: "seed"}}); err != nil {
		t.Fatal(err)
	}
	if len(client.relatedWindows) != 1 || client.relatedWindows[0] != 5 {
		t.Fatalf("related windows = %#v, want exact requested window 5", client.relatedWindows)
	}
}

func TestLogLineNeighborhoodAppliesScoreShadowChildCeiling(t *testing.T) {
	client := &scoreShadowForensicClient{logNeighborhood: &mcpclient.LogLineNeighborhoodResult{
		Events: []mcpclient.Event{{EventID: "zero", Score: 0}, {EventID: "twenty", Score: 20}, {EventID: "high", Score: 60}},
	}}
	engine := newScoreShadowTestEngine(client)
	request, err := normalizeToolRequest(llm.ToolRequest{
		Tool: "get_log_line_neighborhood", Arguments: map[string]interface{}{"event_id": "pivot", "radius": 5},
	}, &TodoItem{EventID: "pivot", Lineage: Lineage{SeedEventID: "seed"}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.executeToolRequest(context.Background(), request, &TodoItem{EventID: "pivot", Lineage: Lineage{SeedEventID: "seed"}})
	events := result.Events
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].EventID != "zero" || events[1].EventID != "twenty" {
		t.Fatalf("log neighborhood events = %#v, want only scores <= 20", events)
	}
}

func TestCrossSeedPromotionTransfersChildReservationAndLineage(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	event := mcpclient.Event{EventID: "shared-child", Entity: "C:/attack/shared.exe", Score: 0}
	if !engine.queueContextInvestigation(event, 20, 2, "parent-a", &TodoItem{Lineage: Lineage{SeedEventID: "seed-a"}}, "temporal candidate; relationship requires verification") {
		t.Fatal("initial child was not queued")
	}
	engine.cacheEvent(mcpclient.Event{EventID: "seed-b", Entity: event.Entity, Score: 84})
	engine.cacheEvent(mcpclient.Event{EventID: "parent-b", Entity: event.Entity, Score: 84})
	if !engine.queueContextInvestigation(event, -10, 1, "parent-b", &TodoItem{Lineage: Lineage{SeedEventID: "seed-b"}}, "direct/reference relationship to parent event parent-b") {
		t.Fatal("stronger cross-seed lineage did not promote queued child")
	}
	queued := engine.state.GetQueuedEvent(event.EventID)
	if queued == nil || queued.SeedEventID != "seed-b" || queued.ParentEventID != "parent-b" {
		t.Fatalf("promoted lineage = %#v, want seed-b/parent-b", queued)
	}
	if got := len(engine.shadowChildren["seed-a"]); got != 0 {
		t.Fatalf("old seed retained %d child reservations, want 0", got)
	}
	if got := len(engine.shadowChildren["seed-b"]); got != 1 {
		t.Fatalf("new seed reservations = %d, want 1", got)
	}
}

func TestUntimedLogLinePivotUsesSourceLineNeighborhood(t *testing.T) {
	client := &scoreShadowForensicClient{logNeighborhood: &mcpclient.LogLineNeighborhoodResult{
		Events: []mcpclient.Event{{
			EventID: "neighbor", ObjectType: "log line", TimeKind: "UNTIMED", TsPrecision: "none",
			LineDistance: 1, SharedOriginIDs: []string{"apache-access"},
		}},
	}}
	engine := newScoreShadowTestEngine(client)
	pivot := &mcpclient.Event{EventID: "pivot", ObjectType: "log line", TimeKind: "UNTIMED", TsPrecision: "none"}
	contextEvents, _, err := engine.collectInvestigationContext(context.Background(), pivot, &TodoItem{ID: "todo", Lineage: Lineage{SeedEventID: "pivot"}})
	if err != nil {
		t.Fatalf("collectInvestigationContext() error = %v", err)
	}
	if client.logCalls != 1 {
		t.Fatalf("log neighborhood calls = %d, want 1", client.logCalls)
	}
	found := false
	for _, event := range contextEvents {
		found = found || event.EventID == "neighbor"
	}
	if !found {
		t.Fatalf("untimed log neighbor missing from context: %#v", contextEvents)
	}
}

type lineageRecordingLLM struct {
	event      llm.EventData
	plan       *llm.MissionPlan
	analysis   *llm.Analysis
	actionPlan *llm.ActionPlan
	parseCalls int
}

func (c *lineageRecordingLLM) ParseMission(context.Context, string) (*llm.MissionPlan, error) {
	c.parseCalls++
	return c.plan, nil
}

func TestScoreShadowPlanningForcesConfiguredSeedThreshold(t *testing.T) {
	client := &scoreShadowForensicClient{}
	model := &lineageRecordingLLM{plan: &llm.MissionPlan{
		Goals: []llm.GoalData{{ID: "planner", Description: "planner goal", SuccessCriteria: "done"}},
		InitialTodos: []llm.TodoData{{
			Type: "query", Description: "Planner default", Priority: 1,
			Query: "get_high_score_events(min_score=70, limit=20)",
		}},
	}}
	engine := newScoreShadowTestEngine(client)
	engine.llmClient = model
	if err := engine.parseMission(context.Background()); err != nil {
		t.Fatalf("parseMission() error = %v", err)
	}
	todo := engine.state.PopTodo()
	if todo == nil || todo.Metadata["query"] != "get_high_score_events(min_score=60, limit=100)" {
		t.Fatalf("initial todo = %#v, want deterministic score >= 60 seed query", todo)
	}
	if model.parseCalls != 0 {
		t.Fatalf("ParseMission calls = %d, want zero for deterministic score-shadow planning", model.parseCalls)
	}
}
func (c *lineageRecordingLLM) AnalyzeEvent(_ context.Context, event llm.EventData, _ []llm.EventData) (*llm.Analysis, error) {
	c.event = event
	if c.analysis != nil {
		return c.analysis, nil
	}
	return &llm.Analysis{Summary: "contextual review", Severity: "info", Confidence: 0.2}, nil
}
func (c *lineageRecordingLLM) DecideActions(context.Context, llm.EventData, *llm.Analysis, []llm.GoalData) (*llm.ActionPlan, error) {
	if c.actionPlan != nil {
		return c.actionPlan, nil
	}
	return &llm.ActionPlan{}, nil
}
func (c *lineageRecordingLLM) Chat(context.Context, string, string) (string, error) {
	return "", nil
}
func (c *lineageRecordingLLM) ChatStructured(context.Context, string, string, interface{}) (interface{}, error) {
	return nil, nil
}

func TestPerEventAnalysisCarriesMissionGoalsAndSeedLineage(t *testing.T) {
	primary := mcpclient.Event{
		EventID: "child", ObjectType: "Process", Title: "whoami", Score: 0,
		Timestamp: time.Date(2026, 8, 3, 20, 48, 41, 0, time.UTC), TsPrecision: "second", TimeKind: "CREATED",
	}
	client := &scoreShadowForensicClient{events: map[string]mcpclient.Event{"child": primary}}
	model := &lineageRecordingLLM{}
	engine := newScoreShadowTestEngine(client)
	engine.llmClient = model
	err := engine.investigateEvent(context.Background(), &TodoItem{
		ID: "child-todo", Type: "investigate", EventID: "child",
		Lineage: Lineage{
			SeedEventID:   "seed",
			ParentEventID: "parent", Relationship: "same source log access.log",
			CandidateFamily: "discovery", RelationType: scoreShadowRelationSameSourceLog,
			EvidenceEventIDs: []string{"seed", "parent", "child"},
		},
		Depth: 1,
	})
	if err != nil {
		t.Fatalf("investigateEvent() error = %v", err)
	}
	ctx := model.event.Investigation
	if ctx == nil || ctx.Mission != "Correlate low-score evidence" || ctx.SeedEventID != "seed" || ctx.ParentEventID != "parent" || ctx.Relationship != "same source log access.log" {
		t.Fatalf("investigation context = %#v", ctx)
	}
	if ctx.CandidateFamily != "discovery" || ctx.RelationType != scoreShadowRelationSameSourceLog || !sameCanonicalEventIDSet(ctx.EvidenceEventIDs, []string{"seed", "parent", "child"}) {
		t.Fatalf("structured lineage proof missing from analysis context: %#v", ctx)
	}
	if !ctx.ScoreShadow || ctx.SeedMinScore != 60 || ctx.ChildMaxScore != 20 || len(ctx.Goals) != 1 {
		t.Fatalf("score-shadow mission context incomplete: %#v", ctx)
	}
	if ctx.AnnotationContext != scenario.AnnotationContextAll {
		t.Fatalf("annotation context = %q, want all", ctx.AnnotationContext)
	}
}

func TestInvestigationSkipsAuthoritativelyDismissedEvent(t *testing.T) {
	event := mcpclient.Event{
		EventID: "event", TimeKind: "UNTIMED", TsPrecision: "none",
		CaseDisposition: &mcpclient.CaseDisposition{Disposition: "dismissed", Reason: "false_positive"},
	}
	client := &scoreShadowForensicClient{events: map[string]mcpclient.Event{"event": event}}
	model := &lineageRecordingLLM{}
	engine := newScoreShadowTestEngine(client)
	engine.llmClient = model

	err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: "event"})
	if !errors.Is(err, errTodoSkipped) {
		t.Fatalf("investigateEvent() error = %v, want skipped", err)
	}
	if model.event.EventID != "" || len(client.tagsAdded) != 0 || len(client.commentsAdded) != 0 {
		t.Fatalf("dismissed event reached model or mutation path: model=%#v client=%#v", model.event, client)
	}
}

func TestInvestigationRetriesWhenVisibleAnnotationsChangeBeforeMutation(t *testing.T) {
	before := mcpclient.Event{EventID: "event", TimeKind: "UNTIMED", TsPrecision: "none"}
	after := before
	after.Comments = []mcpclient.Comment{{ID: 1, Comment: "Analyst says false positive", Category: "human"}}
	client := &scoreShadowForensicClient{eventVersions: map[string][]mcpclient.Event{"event": {before, after}}}
	model := &lineageRecordingLLM{
		analysis:   &llm.Analysis{Summary: "Suspicious", Severity: "high", Disposition: "suspicious", Confidence: 0.9},
		actionPlan: &llm.ActionPlan{Actions: []llm.Action{{Type: "tag", EventID: "event", Value: "suspicious"}}},
	}
	engine := newScoreShadowTestEngine(client)
	engine.llmClient = model

	err := engine.investigateEvent(context.Background(), &TodoItem{
		ID: "todo", Type: "investigate", EventID: "event",
		Lineage: Lineage{SeedEventID: "event"},
	})
	if err == nil || !strings.Contains(err.Error(), "annotations changed during analysis") {
		t.Fatalf("investigateEvent() error = %v, want fresh-context retry", err)
	}
	if len(client.tagsAdded) != 0 || len(client.commentsAdded) != 0 {
		t.Fatalf("stale mutation was applied: tags=%#v comments=%#v", client.tagsAdded, client.commentsAdded)
	}
}

func TestScoreShadowMutationQualityGuard(t *testing.T) {
	tests := []struct {
		name             string
		score            float64
		severity         string
		disposition      string
		confidence       float64
		seedEventID      string
		depth            int
		relationType     string
		relationship     string
		claim            bool
		claimSeedEventID string
		claimEvidence    []string
		actions          []llm.Action
		reasoning        string
		wantTags         int
		wantComments     int
		wantLogText      string
	}{
		{
			name: "exact verified medium child writes atomic pair", score: 0, severity: "medium", disposition: "suspicious", confidence: 0.9,
			seedEventID: "seed", depth: 1, relationType: scoreShadowRelationSameSourceLog,
			relationship: "same source log access.log as seed seed; line distance 2", claim: true,
			wantTags: 1, wantComments: 1,
		},
		{
			name: "low severity child", score: 0, severity: "low", disposition: "suspicious", confidence: 0.9,
			seedEventID: "seed", depth: 1, relationType: scoreShadowRelationSameSourceLog,
			relationship: "same source log access.log as seed seed; line distance 2", claim: true,
			wantLogText: "below the required medium",
		},
		{
			name: "temporal lineage child", score: 0, severity: "high", disposition: "malicious", confidence: 0.9,
			seedEventID: "seed", depth: 1, relationType: scoreShadowRelationTemporal,
			relationship: "candidate occurred within 2s of seed; temporal proximity alone is not verified", claim: true,
			wantLogText: "not an engine-verified relation",
		},
		{
			name: "family match alone", score: 20, severity: "critical", disposition: "malicious", confidence: 0.9,
			seedEventID: "seed", depth: 1, relationType: scoreShadowRelationFamilyMatch,
			relationship: "candidate matched family; relationship requires verification", claim: true,
			wantLogText: "not an engine-verified relation",
		},
		{
			name: "low-score self-root remains gated", score: 0, severity: "low", confidence: 0.9,
			seedEventID: "event", depth: 0, relationship: "temporal candidate; relationship requires verification",
			wantLogText: "below the required medium",
		},
		{
			name: "non-root child above score ceiling remains gated", score: 60, severity: "low", disposition: "suspicious", confidence: 0.9,
			seedEventID: "seed", depth: 1, relationType: scoreShadowRelationSameSourceLog,
			relationship: "same source log access.log as seed seed; line distance 2", claim: true,
			wantLogText: "below the required medium",
		},
		{
			name: "confidence threshold still applies", score: 0, severity: "medium", disposition: "suspicious", confidence: 0.6,
			seedEventID: "seed", depth: 1, relationType: scoreShadowRelationSameSourceLog,
			relationship: "same source log access.log as seed seed; line distance 2", claim: true,
			wantLogText: "below the 0.70 mutation threshold",
		},
		{
			name: "missing structured claim", score: 0, severity: "high", disposition: "malicious", confidence: 0.9,
			seedEventID: "seed", depth: 1, relationType: scoreShadowRelationSameSourceLog,
			relationship: "same source log access.log as seed seed; line distance 2",
			wantLogText:  "no structured correlation claim",
		},
		{
			name: "mismatched seed claim", score: 0, severity: "high", disposition: "malicious", confidence: 0.9,
			seedEventID: "seed", depth: 1, relationType: scoreShadowRelationSameSourceLog,
			relationship: "same source log access.log as seed seed; line distance 2", claim: true,
			claimSeedEventID: "fabricated-seed", wantLogText: "seed_event_id does not exactly match",
		},
		{
			name: "incomplete evidence claim", score: 0, severity: "high", disposition: "malicious", confidence: 0.9,
			seedEventID: "seed", depth: 1, relationType: scoreShadowRelationSameSourceLog,
			relationship: "same source log access.log as seed seed; line distance 2", claim: true,
			claimEvidence: []string{"seed", "event"}, wantLogText: "evidence_event_ids do not exactly match",
		},
		{
			name: "critical routine conclusion", score: 0, severity: "critical", disposition: "suspicious", confidence: 0.9,
			seedEventID: "seed", depth: 1, relationType: scoreShadowRelationSameSourceLog,
			relationship: "same source log access.log as seed seed; line distance 2", claim: true,
			reasoning: "This is routine administrative activity.", wantLogText: "affirmatively concludes",
		},
		{
			name: "tag only proposal", score: 0, severity: "high", disposition: "malicious", confidence: 0.9,
			seedEventID: "seed", depth: 1, relationType: scoreShadowRelationSameSourceLog,
			relationship: "same source log access.log as seed seed; line distance 2", claim: true,
			actions:     []llm.Action{{Type: "tag", EventID: "event", Value: "score-shadow-related"}},
			wantLogText: "requires at least one tag and exactly one non-empty comment",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			event := mcpclient.Event{
				EventID: "event", ObjectType: "process", Title: "candidate", Entity: "candidate.exe",
				Score: test.score, TimeKind: "UNTIMED", TsPrecision: "none",
			}
			client := &scoreShadowForensicClient{events: map[string]mcpclient.Event{"event": event}}
			model := &lineageRecordingLLM{
				analysis: &llm.Analysis{
					Summary: "candidate assessment", Severity: test.severity, Disposition: test.disposition,
					Confidence: test.confidence, Reasoning: test.reasoning,
				},
			}
			evidence := []string{"seed", "parent", "event"}
			if test.claimEvidence != nil {
				evidence = test.claimEvidence
			}
			if test.claim {
				claimSeed := test.seedEventID
				if test.claimSeedEventID != "" {
					claimSeed = test.claimSeedEventID
				}
				model.analysis.Correlation = &llm.CorrelationAssessment{
					Verdict: "verified", SeedEventID: claimSeed, ParentEventID: "parent",
					RelationType: test.relationType, EvidenceEventIDs: evidence, Relationship: test.relationship,
				}
			}
			actions := test.actions
			if actions == nil {
				actions = []llm.Action{
					{Type: "tag", EventID: "event", Value: "score-shadow-related"},
					{Type: "comment", EventID: "event", Value: "Verified correlated activity."},
				}
			}
			if test.seedEventID == "event" {
				actions = []llm.Action{{Type: "tag", EventID: "event", Value: "root-reviewed"}}
			}
			model.actionPlan = &llm.ActionPlan{Actions: actions}
			engine := newScoreShadowTestEngine(client)
			engine.llmClient = model
			err := engine.investigateEvent(context.Background(), &TodoItem{
				ID: "todo", Type: "investigate", EventID: "event",
				Lineage: Lineage{
					SeedEventID:   test.seedEventID,
					ParentEventID: "parent", Relationship: test.relationship,
					CandidateFamily: "discovery", RelationType: test.relationType,
					EvidenceEventIDs: []string{"seed", "parent", "event"},
				},
				Depth: test.depth,
			})
			if err != nil {
				t.Fatalf("investigateEvent() error = %v", err)
			}
			if len(client.tagsAdded) != test.wantTags {
				t.Fatalf("tags added = %#v, want %d", client.tagsAdded, test.wantTags)
			}
			if len(client.commentsAdded) != test.wantComments {
				t.Fatalf("comments added = %#v, want %d", client.commentsAdded, test.wantComments)
			}
			if test.wantTags > 0 && test.seedEventID != "event" {
				if len(client.bundleProvenance) != 1 || client.bundleProvenance[0].GateVersion != scoreShadowGateVersion {
					t.Fatalf("bundle provenance = %#v", client.bundleProvenance)
				}
			}
			if test.wantLogText != "" {
				found := false
				for _, entry := range engine.thinkingLog.GetAll() {
					if entry.Phase == PhaseSkipping && strings.Contains(entry.Details, test.wantLogText) {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("skip log does not contain %q: %#v", test.wantLogText, engine.thinkingLog.GetAll())
				}
			}
		})
	}
}

func TestScoreShadowBundleSeparatesAnalystCommentFromStructuredProvenance(t *testing.T) {
	client := &scoreShadowForensicClient{}
	engine := newScoreShadowTestEngine(client)
	todo := &TodoItem{
		Lineage: Lineage{
			SeedEventID:      "seed-event",
			ParentEventID:    "parent-event",
			Relationship:     "same source log access.log as seed seed-event; line distance 2",
			RelationType:     scoreShadowRelationSameSourceLog,
			CandidateFamily:  "anydesk",
			EvidenceEventIDs: []string{"seed-event", "parent-event", "child-event"},
		},
	}
	event := &mcpclient.Event{EventID: "child-event"}
	analysis := &llm.Analysis{
		Summary:     "AnyDesk was installed through the webshell",
		Severity:    "high",
		Disposition: "malicious",
		Confidence:  0.95,
		Correlation: &llm.CorrelationAssessment{
			Verdict:          "verified",
			SeedEventID:      "seed-event",
			ParentEventID:    "parent-event",
			Relationship:     todo.Relationship,
			RelationType:     scoreShadowRelationSameSourceLog,
			EvidenceEventIDs: []string{"seed-event", "parent-event", "child-event"},
		},
	}
	actionPlan := &llm.ActionPlan{Actions: []llm.Action{
		{Type: "tag", EventID: "child-event", Value: "anydesk"},
		{Type: "comment", EventID: "child-event", Value: "A webshell silently installed AnyDesk shortly after downloading it, indicating successful remote-access-tool deployment."},
	}}

	bundle, allowed, reason := engine.scoreShadowAnnotationBundleAllowed(todo, event, analysis, actionPlan)
	if !allowed {
		t.Fatalf("scoreShadowAnnotationBundleAllowed() rejected valid bundle: %s", reason)
	}
	const wantComment = "[AI agent] A webshell silently installed AnyDesk shortly after downloading it, indicating successful remote-access-tool deployment."
	if bundle.comment != wantComment {
		t.Fatalf("comment = %q, want %q", bundle.comment, wantComment)
	}
	for _, leaked := range []string{"seed-event", "parent-event", scoreShadowRelationSameSourceLog} {
		if strings.Contains(bundle.comment, leaked) {
			t.Fatalf("analyst comment leaked internal provenance %q: %q", leaked, bundle.comment)
		}
	}
	if bundle.provenance.SeedEventID != "seed-event" ||
		bundle.provenance.ParentEventID != "parent-event" ||
		bundle.provenance.RelationType != scoreShadowRelationSameSourceLog ||
		bundle.provenance.Relationship != todo.Relationship ||
		!sameCanonicalEventIDSet(bundle.provenance.EvidenceEventIDs, todo.EvidenceEventIDs) {
		t.Fatalf("structured provenance changed or was incomplete: %#v", bundle.provenance)
	}
}

func TestWeakScoreShadowLineageVocabulary(t *testing.T) {
	for _, relationship := range []string{
		"temporal proximity only",
		"relationship requires verification",
		"shared container is not sufficient to establish a link",
		"potential child process",
		"possibly related",
		"unverified ancestry",
		"related context",
		"generic related context to the seed",
		"entity/reference expansion",
	} {
		t.Run(relationship, func(t *testing.T) {
			if reason := weakScoreShadowLineageReason(relationship); reason == "" {
				t.Fatalf("relationship %q was not classified as weak", relationship)
			}
		})
	}
	for _, relationship := range []string{
		"direct reference from seed object",
		"same source log, line distance 2 from parent event seed",
		"same process parent and executable path as seed",
	} {
		t.Run("strong "+relationship, func(t *testing.T) {
			if reason := weakScoreShadowLineageReason(relationship); reason != "" {
				t.Fatalf("relationship %q classified as weak: %s", relationship, reason)
			}
		})
	}
}

func TestToolRequestAllowListRejectsMutation(t *testing.T) {
	_, err := normalizeToolRequest(llm.ToolRequest{Tool: "add_tag", Arguments: map[string]interface{}{
		"event_id": "event", "tag": "malicious",
	}}, &TodoItem{})
	if err == nil {
		t.Fatal("normalizeToolRequest() accepted a mutating MCP tool")
	}
}

func TestToolRequestAllowListKeepsPopulationToolsOutOfPerEventAgent(t *testing.T) {
	for _, tool := range []string{"get_event_statistics", "find_hosts", "get_host", "list_scans"} {
		t.Run(tool, func(t *testing.T) {
			_, err := normalizeToolRequest(llm.ToolRequest{Tool: tool}, &TodoItem{})
			if err == nil {
				t.Fatalf("normalizeToolRequest() accepted population tool %q", tool)
			}
		})
	}
}
