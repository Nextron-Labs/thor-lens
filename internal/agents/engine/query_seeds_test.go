package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// These tests pin how executeQuery admits its results as investigate todos in
// the paths the lineage golden tests leave out: an ordinary seed query, a
// deterministic discovery follow-up whose results need their parent, a detail
// and a proof, and a score-shadow harvest that the run's end interrupts.

func TestExecuteQueryOrdinarySeedQueryQueuesDistinctFindingsFirst(t *testing.T) {
	seed := func(id, objectID, host string, score float64) mcpclient.Event {
		return mcpclient.Event{EventID: id, ObjectID: objectID, ObjectType: "file", Title: id, Hostname: host, ScanID: "scan-" + host, Score: score}
	}
	client := &scoreShadowForensicClient{highScoreEvents: []mcpclient.Event{
		seed("first", "file:x", "HOST-1", 90),
		seed("other-host", "file:x", "HOST-2", 80),
		seed("repeat", "file:x", "HOST-1", 70),
		seed("distinct", "file:y", "HOST-1", 75),
	}}
	engine := newScoreShadowTestEngine(client)
	engine.scenario = &scenario.Scenario{ID: "ordinary", Mission: "Review findings"}

	if err := engine.executeQuery(context.Background(), &TodoItem{
		ID: "seeds", Type: "query", Source: "mission",
		Metadata: map[string]interface{}{"query": "get_high_score_events(min_score=60, limit=100)"},
	}); err != nil {
		t.Fatalf("executeQuery() error = %v", err)
	}

	// The repeated row on HOST-1 is clustered away; the same object on another
	// host stays, but behind every distinct finding.
	assertLineageGolden(t, drainLineageGoldenTodos(t, engine.state), []string{
		`{"id":"","type":"investigate","description":"Investigate: first (score: 90)","priority":10,"depth":0,"source":"query","event_id":"first","seed_event_id":"first","relationship":"distinct seed with THOR score 90","created_at":"0001-01-01T00:00:00Z"}`,
		`{"id":"","type":"investigate","description":"Investigate: distinct (score: 75)","priority":25,"depth":0,"source":"query","event_id":"distinct","seed_event_id":"distinct","relationship":"distinct seed with THOR score 75","created_at":"0001-01-01T00:00:00Z"}`,
		`{"id":"","type":"investigate","description":"Investigate: other-host (score: 80)","priority":121,"depth":0,"source":"query","event_id":"other-host","seed_event_id":"other-host","relationship":"distinct seed with THOR score 80","created_at":"0001-01-01T00:00:00Z"}`,
	})
	if !hasThinkingEntry(engine, PhasePlanning, "Clustered 1 duplicate seed rows") {
		t.Fatalf("no trace entry for the clustered seed row: %+v", engine.thinkingLog.GetAll())
	}
	if len(traceEntries(engine, "seed_cap")) != 0 || len(traceEntries(engine, "candidate_harvest_queued")) != 0 {
		t.Fatal("an ordinary seed query reported a score-shadow seed cap or harvest")
	}
	for _, eventID := range []string{"first", "other-host", "distinct"} {
		if engine.state.IsScoreShadowRootSeedRegistered(eventID) {
			t.Fatalf("ordinary seed %s was registered as a score-shadow root", eventID)
		}
	}
	if got := engine.state.GetStats().MCPCalls; got != 1 {
		t.Fatalf("MCP calls = %d, want the one seed query", got)
	}
}

func TestExecuteQueryDiscoveryResultsNeedTheirParentADetailAndAProof(t *testing.T) {
	policy := discoveryGatePolicy()
	root := discoveryGateEvent("root", `registry:HKCU\\CurrentVersion\\Run\\agent`)
	sameObject := discoveryGateEvent("same-object", root.ObjectID)
	processed := discoveryGateEvent("processed", root.ObjectID)
	hydrated := discoveryGateEvent("hydrated", root.ObjectID)
	missing := discoveryGateEvent("missing", root.ObjectID)
	unrelated := discoveryGateEvent("unrelated", `registry:HKCU\\CurrentVersion\\Run\\other`)
	unrelated.ScanID = "scan-b"
	compact := func(event mcpclient.Event) mcpclient.Event {
		event.RawObject = ""
		return event
	}
	request := llm.ToolRequest{Tool: "search_events", Arguments: map[string]interface{}{"query": "agent", "limit": 10}}
	followUp := func() *TodoItem {
		var todo TodoItem
		todo.ID = "follow-up"
		todo.Type = "query"
		todo.Source = "follow-up:root"
		todo.Depth = 1
		todo.SeedEventID = root.EventID
		todo.ParentEventID = root.EventID
		todo.Relationship = "follow-up via search_events"
		todo.Metadata = map[string]interface{}{"tool_request": request}
		return &todo
	}
	newEngine := func() (*Engine, *lineageDiscoverySearchClient) {
		client := &lineageDiscoverySearchClient{
			discoveryGateMutationClient: &discoveryGateMutationClient{events: map[string]mcpclient.Event{
				root.EventID: root, hydrated.EventID: hydrated,
			}},
			// The detail of "missing" is not found, so it cannot be hydrated.
			results: []mcpclient.Event{compact(missing), processed, unrelated, sameObject, compact(hydrated)},
		}
		engine := newDeterministicDiscoveryTestEngine(client, discoveryGateModel(), policy)
		if !engine.queueDeterministicDiscoveryRoot(root, policy.Families[0], policy.Families[0].Queries[0], -1000) {
			t.Fatal("root admission failed")
		}
		engine.state.PopTodo()
		return engine, client
	}

	t.Run("parent not cached", func(t *testing.T) {
		engine, _ := newEngine()
		if err := engine.executeQuery(context.Background(), followUp()); err != nil {
			t.Fatalf("executeQuery() error = %v", err)
		}
		if ids := queuedEventIDs(engine); len(ids) != 0 {
			t.Fatalf("queued = %v, want nothing without the parent's cached proof", ids)
		}
		if got := engine.state.GetStats().MCPCalls; got != 1 {
			t.Fatalf("MCP calls = %d, want only the search", got)
		}
	})

	t.Run("parent cached", func(t *testing.T) {
		engine, _ := newEngine()
		engine.cacheEvent(root)
		engine.state.MarkEventProcessed(processed.EventID)
		if err := engine.executeQuery(context.Background(), followUp()); err != nil {
			t.Fatalf("executeQuery() error = %v", err)
		}
		if got, want := strings.Join(queuedEventIDs(engine), ","), "same-object,hydrated"; got != want {
			t.Fatalf("queued = %s, want %s", got, want)
		}
		var admitted []string
		for _, eventID := range []string{missing.EventID, processed.EventID, unrelated.EventID, sameObject.EventID, hydrated.EventID} {
			if _, ok := engine.discoveryAdmissionFor(eventID); ok {
				admitted = append(admitted, eventID)
			}
		}
		if got, want := strings.Join(admitted, ","), "same-object,hydrated"; got != want {
			t.Fatalf("admitted = %s, want %s: only queued results keep an admission", got, want)
		}
		// The search and the two compact rows' details.
		if got := engine.state.GetStats().MCPCalls; got != 3 {
			t.Fatalf("MCP calls = %d, want 3", got)
		}
		if cached := engine.eventCache[hydrated.EventID]; cached.RawObject == "" {
			t.Fatal("the hydrated result was not cached with its detail")
		}
	})
}

func TestExecuteQueryHarvestInterruptedByTheRunQueuesNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	seed := harvestFile("cancelled-seed", "/mnt/wp2shell/seed.exe", 80)
	inner := &cancellingClient{
		deterministicDiscoveryForensicClient: &deterministicDiscoveryForensicClient{
			searchResults: map[string][]mcpclient.Event{"anydesk": {compactRow(harvestFile("child", "/mnt/wp2shell/anydesk.exe", 0))}},
		},
		cancel: cancel, at: "search",
	}
	engine := newScoreShadowTestEngine(seedingClient{forensicClient: inner, seeds: []mcpclient.Event{seed}})
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(10, 1, 3, "anydesk")

	err := engine.executeQuery(ctx, &TodoItem{
		ID: "seeds", Type: "query", Source: "mission",
		Metadata: map[string]interface{}{"query": "get_high_score_events(min_score=60, limit=100)"},
	})
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "score-shadow candidate harvest failed: ") {
		t.Fatalf("executeQuery() error = %v, want the cancelled harvest reported", err)
	}
	if ids := queuedEventIDs(engine); len(ids) != 0 {
		t.Fatalf("queued = %v, want neither candidates nor seeds after the run ended", ids)
	}
	if engine.state.IsScoreShadowRootSeedRegistered(seed.EventID) {
		t.Fatal("the seed was registered as a root although it was not queued")
	}
	// The seed query and the cancelled harvest search.
	if got := engine.state.GetStats().MCPCalls; got != 2 {
		t.Fatalf("MCP calls = %d, want 2", got)
	}
}
