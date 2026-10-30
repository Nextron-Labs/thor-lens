package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// These tests pin how score-shadow candidate harvest and deterministic
// discovery read the details of compact search rows: in batches when the
// client can, and one at a time for whatever a batch does not return.

// batchingClient also reads event details in batches, as get_events_by_ids
// does. A batch leaves out the IDs that GetEvent would not find or fails
// for, and fails as a whole when it holds an ID of failBatch.
type batchingClient struct {
	*deterministicDiscoveryForensicClient
	batches   [][]string
	failBatch map[string]bool
}

func (c *batchingClient) GetEventsByIDs(_ context.Context, ids []string) ([]mcpclient.Event, error) {
	c.batches = append(c.batches, append([]string(nil), ids...))
	for _, id := range ids {
		if c.failBatch[id] {
			return nil, errors.New("tool error: Tool result exceeds the safe MCP response bound")
		}
	}
	var events []mcpclient.Event
	for _, id := range ids {
		if event, ok := c.events[id]; ok && c.getEventErrors[id] == nil {
			events = append(events, event)
		}
	}
	return events, nil
}

func batchSizes(batches [][]string) []int {
	sizes := make([]int, 0, len(batches))
	for _, batch := range batches {
		sizes = append(sizes, len(batch))
	}
	return sizes
}

// compactRegistryHits returns count compact registry rows and their details.
func compactRegistryHits(prefix string, count int) ([]mcpclient.Event, map[string]mcpclient.Event) {
	hits := make([]mcpclient.Event, 0, count)
	details := make(map[string]mcpclient.Event, count)
	for index := range count {
		hit := registryHit(fmt.Sprintf("%s%02d", prefix, index))
		hits = append(hits, hit)
		details[hit.EventID] = withRawObject(hit)
	}
	return hits, details
}

func TestDeterministicDiscoveryReadsDetailsInBatches(t *testing.T) {
	hits, details := compactRegistryHits("run", 60)
	client := &batchingClient{deterministicDiscoveryForensicClient: &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{"run": hits}, events: details,
	}}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, registryDiscoveryPolicy(100, 1, "run"))

	if err := engine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"}); err != nil {
		t.Fatalf("executeDeterministicDiscovery() error = %v", err)
	}
	if got, want := batchSizes(client.batches), []int{25, 25, 10}; !slices.Equal(got, want) {
		t.Errorf("detail batches = %v, want %v", got, want)
	}
	if calls := totalGetEventCalls(client.getEventCalls); calls != 0 {
		t.Errorf("GetEvent calls = %d, want none", calls)
	}
	if ids := queuedEventIDs(engine); len(ids) != 50 {
		t.Errorf("queued %d candidates, want the quota of 50", len(ids))
	}
	if metadata, want := traceMetadata(engine, "deterministic_discovery", "classified_candidates", "mcp_calls", "hydration_failures"),
		[]string{"classified_candidates=60 mcp_calls=4 hydration_failures=0"}; !slices.Equal(metadata, want) {
		t.Errorf("deterministic_discovery metadata = %q, want %q", metadata, want)
	}
}

func TestScoreShadowHarvestReadsSeedAndCandidateDetailsInBatches(t *testing.T) {
	seeds := []mcpclient.Event{harvestSeed(), harvestFile("seed-2", "/mnt/wp2shell/seed-2.exe", 70)}
	details := map[string]mcpclient.Event{}
	for _, seed := range seeds {
		details[seed.EventID] = seed
	}
	var hits []mcpclient.Event
	for index := range 30 {
		child := harvestFile(fmt.Sprintf("child%02d", index), fmt.Sprintf("/mnt/wp2shell/anydesk-%02d.exe", index), 0)
		hits = append(hits, compactRow(child))
		details[child.EventID] = child
	}
	inner := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{"anydesk": hits}, events: details,
		highScoreEvents: []mcpclient.Event{compactRow(seeds[0]), compactRow(seeds[1])},
	}
	client := &batchingClient{deterministicDiscoveryForensicClient: inner}
	engine := newScoreShadowTestEngine(client)
	engine.scenario.ScoreShadow.MaxChildrenPerSeed = 50
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(100, 1, 30, "anydesk")

	if err := engine.executeQuery(context.Background(), &TodoItem{
		ID: "seeds", Type: "query", Source: "mission",
		Metadata: map[string]interface{}{"query": "get_high_score_events(min_score=60, limit=100)"},
	}); err != nil {
		t.Fatalf("executeQuery() error = %v", err)
	}
	// One batch for the two seeds, two for the 30 probed children.
	if got, want := batchSizes(client.batches), []int{2, 25, 5}; !slices.Equal(got, want) {
		t.Errorf("detail batches = %v, want %v", got, want)
	}
	if calls := totalGetEventCalls(inner.getEventCalls); calls != 0 {
		t.Errorf("GetEvent calls = %d, want none", calls)
	}
	if cached := engine.eventCache["seed-2"]; cached.RawObject == "" {
		t.Error("the seed read in a batch was not cached with its raw object")
	}
	// One seed query, one harvest search and three batches.
	if got := engine.state.GetStats().MCPCalls; got != 5 {
		t.Errorf("MCP calls = %d, want 5", got)
	}
	if ids := queuedEventIDs(engine); len(ids) != 32 {
		t.Errorf("queued %d todos, want the 30 candidates and both seeds", len(ids))
	}
}

func TestDetailBatchesFallBackToSingleReads(t *testing.T) {
	hits, details := compactRegistryHits("run", 30)
	inner := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{"run": hits}, events: details,
		// A missing detail and one that fails: get_events_by_ids leaves both
		// out, and GetEvent fails for both.
		getEventErrors: map[string]error{"run27": errors.New("detail unavailable")},
	}
	delete(details, "run28")
	client := &batchingClient{deterministicDiscoveryForensicClient: inner, failBatch: map[string]bool{"run03": true}}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, registryDiscoveryPolicy(100, 1, "run"))

	err := engine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"})
	if err == nil || !strings.Contains(err.Error(), "incomplete: 0 search failure(s), 2 hydration failure(s)") {
		t.Fatalf("executeDeterministicDiscovery() error = %v, want the two unreadable details reported", err)
	}
	// The first batch failed, so its 25 rows were read one at a time; of the
	// second, the two rows it did not return were.
	if got, want := batchSizes(client.batches), []int{25, 5}; !slices.Equal(got, want) {
		t.Errorf("detail batches = %v, want %v", got, want)
	}
	singles := slices.Sorted(maps.Keys(inner.getEventCalls))
	if len(singles) != 27 || totalGetEventCalls(inner.getEventCalls) != 27 || inner.getEventCalls["run27"] != 1 || inner.getEventCalls["run28"] != 1 {
		t.Errorf("GetEvent calls = %v, want one for each of the 25 rows of the failed batch and for run27 and run28", inner.getEventCalls)
	}
	if ids := queuedEventIDs(engine); len(ids) != 28 {
		t.Errorf("queued %d candidates, want the 28 readable ones", len(ids))
	}
}
