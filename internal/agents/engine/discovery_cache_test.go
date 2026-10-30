package engine

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// These tests pin what a retried score-shadow candidate harvest or
// deterministic discovery reads from MCP again: only the searches and detail
// reads that failed.

func searchesByQuery(params []mcpclient.SearchParams) map[string]int {
	searches := make(map[string]int)
	for _, page := range params {
		searches[page.Query]++
	}
	return searches
}

func TestDeterministicDiscoveryRetryRepeatsOnlyFailedWork(t *testing.T) {
	details := make(map[string]mcpclient.Event)
	var hits []mcpclient.Event
	for _, id := range []string{"run-1", "run-2", "flaky"} {
		hit := registryHit(id)
		hits = append(hits, hit)
		details[id] = withRawObject(hit)
	}
	client := &deterministicDiscoveryForensicClient{
		searchResults:  map[string][]mcpclient.Event{"run": hits},
		searchErrors:   map[string]error{"broken": errors.New("receiver snapshot unavailable")},
		events:         details,
		getEventErrors: map[string]error{"flaky": errors.New("detail unavailable")},
	}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, registryDiscoveryPolicy(10, 1, "run", "broken"))

	// The investigation loop retries a failed discovery todo with this call.
	for attempt := 1; attempt <= 2; attempt++ {
		err := engine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"})
		if err == nil || !strings.Contains(err.Error(), "incomplete: 1 search failure(s), 1 hydration failure(s)") {
			t.Fatalf("attempt %d error = %v, want the failed search and detail read reported", attempt, err)
		}
	}

	// The retry repeats the failed search and the failed detail read only.
	if got, want := searchesByQuery(client.searchParams), map[string]int{"run": 1, "broken": 2}; !maps.Equal(got, want) {
		t.Errorf("searches = %v, want %v", got, want)
	}
	if want := map[string]int{"run-1": 1, "run-2": 1, "flaky": 2}; !maps.Equal(client.getEventCalls, want) {
		t.Errorf("GetEvent calls = %v, want %v", client.getEventCalls, want)
	}
	// Both attempts report the same hits, each with the calls it made: the
	// first one also an empty detail batch for its three compact rows.
	metadata := traceMetadata(engine, "deterministic_discovery",
		"search_hits", "classified_candidates", "mcp_calls", "search_failures", "hydration_failures")
	if want := []string{
		"search_hits=3 classified_candidates=2 mcp_calls=6 search_failures=1 hydration_failures=1",
		"search_hits=3 classified_candidates=2 mcp_calls=2 search_failures=1 hydration_failures=1",
	}; !slices.Equal(metadata, want) {
		t.Errorf("deterministic_discovery metadata = %q\nwant %q", metadata, want)
	}
	if got := engine.state.GetStats().MCPCalls; got != 8 {
		t.Errorf("MCP calls = %d, want 8", got)
	}
}

// runScoreShadowSeedQuery runs the investigation loop on a score-shadow seed
// query whose harvest searches queries, and returns the client it used.
func runScoreShadowSeedQuery(t *testing.T, queries ...string) (*Engine, *deterministicDiscoveryForensicClient) {
	t.Helper()
	seed := harvestSeed()
	child := harvestFile("child", "/mnt/wp2shell/anydesk.exe", 0)
	inner := &deterministicDiscoveryForensicClient{
		searchResults:   map[string][]mcpclient.Event{"anydesk": {compactRow(child)}},
		searchErrors:    map[string]error{"anydesk-broken": errors.New("receiver snapshot unavailable")},
		events:          map[string]mcpclient.Event{"seed": seed, "child": child},
		highScoreEvents: []mcpclient.Event{compactRow(seed)},
	}
	engine := newScoreShadowTestEngine(inner)
	engine.llmClient = &lineageRecordingLLM{}
	engine.limits.maxSteps = 100
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(10, 1, 3, queries...)
	if !engine.addTodo(TodoItem{
		ID: "seeds", Type: "query", Source: "mission", Description: "seed query",
		Metadata: map[string]interface{}{"query": "get_high_score_events(min_score=60, limit=100)"},
	}) {
		t.Fatal("could not queue the seed query")
	}
	if err := engine.investigationLoop(context.Background()); err != nil {
		t.Fatalf("investigationLoop() error = %v", err)
	}
	return engine, inner
}

func TestScoreShadowHarvestRetryRepeatsOnlyFailedWork(t *testing.T) {
	clean, cleanClient := runScoreShadowSeedQuery(t, "anydesk")
	retried, retriedClient := runScoreShadowSeedQuery(t, "anydesk", "anydesk-broken")
	if clean.state.GetStats().TodosFailed != 0 || retried.state.GetStats().TodosFailed != 1 {
		t.Fatalf("failed todos = %d and %d, want the seed query failed after its retry only with the broken query",
			clean.state.GetStats().TodosFailed, retried.state.GetStats().TodosFailed)
	}
	// The retried seed query searches the failed query again, but not the
	// one that succeeded.
	if got, want := searchesByQuery(retriedClient.searchParams), map[string]int{"anydesk": 1, "anydesk-broken": 2}; !maps.Equal(got, want) {
		t.Errorf("searches = %v, want %v", got, want)
	}
	// The retry reads no seed or candidate detail again: the details read are
	// those of the run without a retry (harvest and investigation).
	if !maps.Equal(retriedClient.getEventCalls, cleanClient.getEventCalls) {
		t.Errorf("GetEvent calls = %v, want those of the run without a retry, %v", retriedClient.getEventCalls, cleanClient.getEventCalls)
	}
}
