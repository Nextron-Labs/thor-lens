package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// These tests pin what the engine does with an event the case does not have:
// a read cannot succeed on a retry, so it is skipped with a trace entry and
// does not make the run partial. Any other failed read stays a failure.

// errUnknownEvent is what the client returns for the server's not-found reply.
var errUnknownEvent = fmt.Errorf("tool error: %w", mcpclient.ErrEventNotFound)

func TestInvestigateTodoOfUnknownEventIsSkippedWithoutRetry(t *testing.T) {
	const missing = "ffffffffffffffff"
	tests := []struct {
		name        string
		reply       string
		wantCalls   int
		wantSkipped int
		wantFailed  int
	}{
		{name: "unknown event", reply: `{"error":"Event not found","event_id":"ffffffffffffffff"}`, wantCalls: 1, wantSkipped: 1},
		{name: "failed read", reply: `{"error":"Failed to load event","event_id":"ffffffffffffffff","details":"database is closed"}`, wantCalls: maxTodoAttempts, wantFailed: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, calledTools := newToolReplyServer(t, tt.reply)
			engine := newPlanValidationEngine(newPlanValidationClient(), &llm.ActionPlan{}, nil)
			engine.mcpClient = mcpclient.NewClient(server.URL)
			todo := TodoItem{ID: "review", Type: "investigate", EventID: missing, Description: "Review a queued event"}
			engine.state.AddTodo(todo)

			if err := engine.investigationLoop(context.Background()); err != nil {
				t.Fatal(err)
			}

			progress := engine.state.GetProgress()
			if progress.Skipped != tt.wantSkipped || progress.Failed != tt.wantFailed {
				t.Fatalf("progress = %+v, want skipped %d and failed %d", progress, tt.wantSkipped, tt.wantFailed)
			}
			if got := engine.HasIncompleteWork(); got != (tt.wantFailed > 0) {
				t.Fatalf("HasIncompleteWork() = %t with %d failed todos", got, tt.wantFailed)
			}
			if got := calledTools(); len(got) != tt.wantCalls {
				t.Fatalf("tools called = %v, want get_event %d time(s)", got, tt.wantCalls)
			}
			if got := hasThinkingEntry(engine, PhaseSkipping, "Event not found"); got != (tt.wantSkipped == 1) {
				t.Fatalf("trace entry for the unknown event = %t: %+v", got, engine.thinkingLog.GetAll())
			}
			// As after a failed todo, later results cannot queue the event again.
			if engine.state.AddTodo(todo) {
				t.Fatal("the event was queued again")
			}
		})
	}
}

// vanishingEventClient has the event for its first read only, as when a scan
// is removed from a live case during the analysis.
type vanishingEventClient struct {
	*planValidationClient
}

func (c *vanishingEventClient) GetEvent(ctx context.Context, eventID string) (*mcpclient.Event, error) {
	if c.getEventCalls > 0 {
		c.getEventCalls++
		return nil, errUnknownEvent
	}
	return c.planValidationClient.GetEvent(ctx, eventID)
}

// An event that disappears during the analysis fails that attempt, and the
// retry finds that the event is gone.
func TestEventThatDisappearsDuringAnalysisIsSkippedOnRetry(t *testing.T) {
	client := newPlanValidationClient()
	engine := newPlanValidationEngine(client, &llm.ActionPlan{}, nil)
	engine.mcpClient = &vanishingEventClient{planValidationClient: client}
	engine.state.AddTodo(TodoItem{ID: "review", Type: "investigate", EventID: "event", Description: "Review an event"})

	if err := engine.investigationLoop(context.Background()); err != nil {
		t.Fatal(err)
	}

	progress := engine.state.GetProgress()
	if progress.Skipped != 1 || progress.Failed != 0 || engine.HasIncompleteWork() {
		t.Fatalf("progress = %+v, want the event skipped on its retry", progress)
	}
	// The first load, the refresh after the analysis, and the retry's load.
	if client.getEventCalls != 3 {
		t.Fatalf("GetEvent calls = %d, want 3", client.getEventCalls)
	}
}

// unknownDetailClients are the two ways a client can report that the event
// "gone" has no detail. The only detail they have is kept's.
func unknownDetailClients(kept mcpclient.Event, detail mcpclient.Event) map[string]*deterministicDiscoveryForensicClient {
	build := func(getEventErrors map[string]error) *deterministicDiscoveryForensicClient {
		return &deterministicDiscoveryForensicClient{
			events:         map[string]mcpclient.Event{kept.EventID: detail},
			getEventErrors: getEventErrors,
		}
	}
	return map[string]*deterministicDiscoveryForensicClient{
		"the server's not-found reply": build(map[string]error{"gone": errUnknownEvent}),
		"no detail row":                build(nil),
	}
}

func TestDeterministicDiscoveryDropsAHitOfAnUnknownEvent(t *testing.T) {
	kept := registryHit("run-1")
	for name, client := range unknownDetailClients(kept, withRawObject(kept)) {
		t.Run(name, func(t *testing.T) {
			client.searchResults = map[string][]mcpclient.Event{"run": {kept, registryHit("gone")}}
			engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, registryDiscoveryPolicy(10, 1, "run"))

			if err := engine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"}); err != nil {
				t.Fatalf("executeDeterministicDiscovery() error = %v", err)
			}
			if got, want := queuedEventIDs(engine), []string{"run-1"}; !slices.Equal(got, want) {
				t.Errorf("queued = %v, want %v", got, want)
			}
			if metadata, want := traceMetadata(engine, "deterministic_discovery", "classified_candidates", "hydration_failures"),
				[]string{"classified_candidates=1 hydration_failures=0"}; !slices.Equal(metadata, want) {
				t.Errorf("deterministic_discovery metadata = %q, want %q", metadata, want)
			}
			requireEventNotFoundTrace(t, engine, "gone")
		})
	}
}

func TestDeterministicDiscoveryOfOnlyUnknownEventsIsAnEmptyResult(t *testing.T) {
	client := &deterministicDiscoveryForensicClient{
		searchResults:  map[string][]mcpclient.Event{"run": {registryHit("gone"), registryHit("removed")}},
		getEventErrors: map[string]error{"gone": errUnknownEvent, "removed": errUnknownEvent},
	}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, registryDiscoveryPolicy(10, 1, "run"))

	if err := engine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"}); err != nil {
		t.Fatalf("executeDeterministicDiscovery() error = %v", err)
	}
	if ids := queuedEventIDs(engine); len(ids) != 0 {
		t.Fatalf("queued = %v, want nothing", ids)
	}
}

// A batch leaves an unknown event out, and the read that follows it is as
// before: the calls do not change, only what the answer means.
func TestDeterministicDiscoveryReadsAnUnknownEventAfterItsBatch(t *testing.T) {
	hits, details := compactRegistryHits("run", 3)
	hits = append(hits, registryHit("gone"))
	client := &batchingClient{deterministicDiscoveryForensicClient: &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{"run": hits}, events: details,
		getEventErrors: map[string]error{"gone": errUnknownEvent},
	}}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, registryDiscoveryPolicy(10, 1, "run"))

	if err := engine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"}); err != nil {
		t.Fatalf("executeDeterministicDiscovery() error = %v", err)
	}
	if got, want := batchSizes(client.batches), []int{4}; !slices.Equal(got, want) {
		t.Errorf("detail batches = %v, want %v", got, want)
	}
	if want := map[string]int{"gone": 1}; !maps.Equal(client.getEventCalls, want) {
		t.Errorf("GetEvent calls = %v, want %v", client.getEventCalls, want)
	}
	if metadata, want := traceMetadata(engine, "deterministic_discovery", "classified_candidates", "mcp_calls", "hydration_failures"),
		[]string{"classified_candidates=3 mcp_calls=3 hydration_failures=0"}; !slices.Equal(metadata, want) {
		t.Errorf("deterministic_discovery metadata = %q, want %q", metadata, want)
	}
}

func TestScoreShadowHarvestDropsACandidateOfAnUnknownEvent(t *testing.T) {
	good := harvestFile("good", "/mnt/wp2shell/anydesk-good.exe", 0)
	gone := harvestFile("gone", "/mnt/wp2shell/anydesk-gone.exe", 0)
	for name, client := range unknownDetailClients(good, good) {
		t.Run(name, func(t *testing.T) {
			client.searchResults = map[string][]mcpclient.Event{"anydesk": {compactRow(good), compactRow(gone)}}
			engine := newScoreShadowTestEngine(client)
			engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(10, 1, 3, "anydesk")

			selected, calls, err := engine.harvestScoreShadowCandidates(context.Background(), []mcpclient.Event{harvestSeed()})
			if err != nil {
				t.Fatalf("harvestScoreShadowCandidates() error = %v", err)
			}
			if got := selectedEventIDs(selected); got != "good" {
				t.Errorf("selected = %s, want the other candidate", got)
			}
			if calls != 4 {
				t.Errorf("calls = %d, want a search, an empty detail batch and two details", calls)
			}
			entries := traceEntries(engine, "candidate_harvest")
			if len(entries) != 1 || entries[0].Metadata["hydration_failures"] != 0 {
				t.Errorf("candidate_harvest entries = %#v, want no hydration failure", entries)
			}
			requireEventNotFoundTrace(t, engine, "gone")
		})
	}
}

// The run stays complete, where a failed read leaves it partial
// (TestScoreShadowHarvestFailureLeavesTheRunPartial).
func TestScoreShadowHarvestOfAnUnknownEventLeavesTheRunComplete(t *testing.T) {
	seed := harvestSeed()
	child := harvestFile("child", "/mnt/wp2shell/anydesk.exe", 0)
	gone := harvestFile("gone", "/mnt/wp2shell/anydesk-gone.exe", 0)
	client := &deterministicDiscoveryForensicClient{
		searchResults:   map[string][]mcpclient.Event{"anydesk": {compactRow(child), compactRow(gone)}},
		events:          map[string]mcpclient.Event{"seed": seed, "child": child},
		getEventErrors:  map[string]error{"gone": errUnknownEvent},
		highScoreEvents: []mcpclient.Event{compactRow(seed)},
	}
	engine := newScoreShadowTestEngine(client)
	engine.llmClient = &lineageRecordingLLM{}
	engine.limits.maxSteps = 100
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(10, 1, 3, "anydesk")
	if !engine.addTodo(TodoItem{
		ID: "seeds", Type: "query", Source: "mission", Description: "seed query",
		Metadata: map[string]interface{}{"query": "get_high_score_events(min_score=60, limit=100)"},
	}) {
		t.Fatal("could not queue the seed query")
	}

	if err := engine.investigationLoop(context.Background()); err != nil {
		t.Fatalf("investigationLoop() error = %v", err)
	}
	if engine.HasIncompleteWork() || engine.state.GetStats().TodosFailed != 0 {
		t.Fatalf("incomplete %v, stats %#v; want a complete run", engine.HasIncompleteWork(), engine.state.GetStats())
	}
	if !engine.state.IsEventProcessed(seed.EventID) || !engine.state.IsEventProcessed(child.EventID) {
		t.Fatal("the seed and the other candidate were not analyzed")
	}
}

// A seed the case does not have is not analyzed and cannot parent a candidate,
// where a seed whose read failed stays in its compact form
// (TestScoreShadowSeedsAreHydratedBeforeTheHarvest).
func TestScoreShadowSeedOfAnUnknownEventIsDropped(t *testing.T) {
	good := harvestFile("seed-good", "/mnt/wp2shell/seed.exe", 80)
	gone := harvestFile("seed-gone", "/mnt/wp2shell/seed2.exe", 90)
	client := &deterministicDiscoveryForensicClient{
		events:          map[string]mcpclient.Event{"seed-good": good},
		getEventErrors:  map[string]error{"seed-gone": errUnknownEvent},
		highScoreEvents: []mcpclient.Event{compactRow(good), compactRow(gone)},
	}
	engine := newScoreShadowTestEngine(client)
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(10, 1, 3, "anydesk")

	if err := engine.executeQuery(context.Background(), &TodoItem{
		ID: "seeds", Type: "query", Source: "mission",
		Metadata: map[string]interface{}{"query": "get_high_score_events(min_score=60, limit=100)"},
	}); err != nil {
		t.Fatalf("executeQuery() error = %v", err)
	}
	if got, want := queuedEventIDs(engine), []string{"seed-good"}; !slices.Equal(got, want) {
		t.Errorf("queued = %v, want %v", got, want)
	}
	if entries := traceEntries(engine, "candidate_hydration_error"); len(entries) != 0 {
		t.Errorf("hydration error entries = %#v, want none", entries)
	}
	requireEventNotFoundTrace(t, engine, "seed-gone")
	// One seed query, an empty seed detail batch, two seed details and one
	// harvest search, as for a seed whose read failed.
	if got := engine.state.GetStats().MCPCalls; got != 5 {
		t.Errorf("MCP calls = %d, want 5", got)
	}
}

// A detail row the client reports as missing satisfies errors.Is like the
// server's reply does.
func TestHydrateIfCompactReportsAMissingRowAsErrEventNotFound(t *testing.T) {
	engine := newDeterministicDiscoveryTestEngine(&deterministicDiscoveryForensicClient{}, &lineageRecordingLLM{}, registryDiscoveryPolicy(10, 1, "run"))
	_, calls, err := engine.hydrateIfCompact(context.Background(), registryHit("gone"))
	if calls != 1 || err == nil || !strings.Contains(err.Error(), "gone") {
		t.Fatalf("hydrateIfCompact() = %d calls, error %v; want one call and an error naming the event", calls, err)
	}
	if !errors.Is(err, mcpclient.ErrEventNotFound) {
		t.Fatalf("hydrateIfCompact() error = %v, want ErrEventNotFound", err)
	}
}

// requireEventNotFoundTrace fails unless the trace says, without calling it an
// error, that the case does not have the event.
func requireEventNotFoundTrace(t *testing.T, engine *Engine, eventID string) {
	t.Helper()
	for _, entry := range engine.thinkingLog.GetAll() {
		if entry.Phase == PhaseSkipping && entry.Summary == "Event not found" && entry.EventID == eventID {
			return
		}
	}
	t.Errorf("no trace entry for the unknown event %s: %+v", eventID, engine.thinkingLog.GetAll())
}
