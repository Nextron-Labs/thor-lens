package engine

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// These tests pin what a run that starts from an event assesses: that event
// itself and what its dimensions select, and nothing the engine or the model
// finds from there. A real run of the event alone had assessed three events:
// the two rows of the seed's process object and a file the process names.

const (
	seedProcessObjectID = "a2c7d5e4-3f3d-4f25-9a64-5fa30ec49cc3"
	seedFileObjectID    = "0b9f1c6e-77aa-4d0e-8f43-2f6f0f0f3a11"
)

// seedProcessRows are the two rows of one process object, one for each of its
// timestamps. The analyst started from the earlier one; the later one sorts
// first in discovery order.
func seedProcessRows() (seed, sibling mcpclient.Event) {
	row := func(eventID, timeKind string, at time.Time) mcpclient.Event {
		return mcpclient.Event{
			EventID: eventID, ObjectID: seedProcessObjectID, ObjectType: "process",
			Hostname: "HOST-A", ScanID: "scan-a", Score: 89,
			Title: "test.exe", Entity: `C:\xampp\htdocs\plugins\wp2shell\test.exe`,
			RawObject: `{"type":"process","id":"` + seedProcessObjectID + `","image":"test.exe"}`,
			TimeKind:  timeKind, Timestamp: at,
		}
	}
	created := time.Date(2026, 8, 3, 19, 4, 1, 0, time.UTC)
	return row("seed-row", "CREATED", created), row("sibling-row", "IMAGE_MODIFIED", created.Add(time.Hour))
}

// seedFileRow is the image of the process: another object, with a higher
// score, whose references name the process object.
func seedFileRow() mcpclient.Event {
	return mcpclient.Event{
		EventID: "file-row", ObjectID: seedFileObjectID, ObjectType: "file",
		Hostname: "HOST-A", ScanID: "scan-a", Score: 95,
		Title: "test.exe", Entity: `C:\xampp\htdocs\plugins\wp2shell\test.exe`,
		RawObject:     `{"type":"file","path":"C:\\xampp\\htdocs\\plugins\\wp2shell\\test.exe"}`,
		RawReferences: `[{"id":"` + seedProcessObjectID + `"}]`,
		TimeKind:      "CREATED", Timestamp: time.Date(2026, 8, 3, 18, 54, 34, 0, time.UTC),
	}
}

// eventAlonePolicy is the discovery of the built-in event investigation,
// started from the seed row with every dimension off.
func eventAlonePolicy(t *testing.T) *scenario.DeterministicDiscoveryConfig {
	t.Helper()
	builtIn, err := scenario.LoadScenario(filepath.Join("..", "..", "..", "scenarios", "built-in", "event-investigation.yaml"))
	if err != nil {
		t.Fatalf("LoadScenario() error = %v", err)
	}
	seeded, err := builtIn.WithEventSeed(scenario.EventSeed{EventID: "seed-row", ObjectID: seedProcessObjectID}, []string{})
	if err != nil {
		t.Fatalf("WithEventSeed() error = %v", err)
	}
	return seeded.DeterministicDiscovery
}

func newEventAloneEngine(t *testing.T, client *deterministicDiscoveryForensicClient, policy *scenario.DeterministicDiscoveryConfig) *Engine {
	t.Helper()
	engine := newDeterministicDiscoveryTestEngine(client, discoveryGateModel(), policy)
	if err := engine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"}); err != nil {
		t.Fatalf("executeDeterministicDiscovery() error = %v", err)
	}
	return engine
}

func TestEventInvestigationStartsFromTheEventItself(t *testing.T) {
	seed, sibling := seedProcessRows()
	file := seedFileRow()
	events := map[string]mcpclient.Event{seed.EventID: seed, sibling.EventID: sibling, file.EventID: file}

	tests := []struct {
		name string
		// hits is what a search for the seed's object ID returns.
		hits []mcpclient.Event
	}{
		// Both rows of the object and the file that names it match the
		// object ID, and the seed row is the last of them in discovery order.
		{name: "other rows match the object ID too", hits: []mcpclient.Event{file, sibling, seed}},
		// A search may not return the seed row at all, when more rows name
		// the object than the search reads.
		{name: "the search does not return the seed row", hits: []mcpclient.Event{file, sibling}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &deterministicDiscoveryForensicClient{
				searchResults: map[string][]mcpclient.Event{seedProcessObjectID: tt.hits},
				events:        events,
			}
			engine := newEventAloneEngine(t, client, eventAlonePolicy(t))
			if got, want := queuedEventIDs(engine), []string{seed.EventID}; !reflect.DeepEqual(got, want) {
				t.Fatalf("queued = %v, want the event the run started from: %v", got, want)
			}
		})
	}
}

// A dimension finds the seed's object again, in its other row: the run has
// that object already and takes the next one.
func TestEventInvestigationDimensionDoesNotRepeatTheSeedObject(t *testing.T) {
	seed, sibling := seedProcessRows()
	file := seedFileRow()
	const folder = `C:\xampp\htdocs\plugins\wp2shell\`
	builtIn, err := scenario.LoadScenario(filepath.Join("..", "..", "..", "scenarios", "built-in", "event-investigation.yaml"))
	if err != nil {
		t.Fatalf("LoadScenario() error = %v", err)
	}
	seeded, err := builtIn.WithEventSeed(
		scenario.EventSeed{EventID: seed.EventID, ObjectID: seedProcessObjectID, Folder: folder},
		[]string{scenario.EventDimensionFolder},
	)
	if err != nil {
		t.Fatalf("WithEventSeed() error = %v", err)
	}
	client := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{folder: {sibling, seed, file}},
		events:        map[string]mcpclient.Event{seed.EventID: seed, sibling.EventID: sibling, file.EventID: file},
	}
	engine := newEventAloneEngine(t, client, seeded.DeterministicDiscovery)
	if got, want := queuedEventIDs(engine), []string{seed.EventID, file.EventID}; !reflect.DeepEqual(got, want) {
		t.Fatalf("queued = %v, want the seed and the other object of its folder: %v", got, want)
	}
}

func TestEventInvestigationAssessesOnlyWhatItSelected(t *testing.T) {
	seed, sibling := seedProcessRows()
	file := seedFileRow()
	contextEvents := []mcpclient.Event{sibling, file}
	contextData := []llm.EventData{{EventID: sibling.EventID}, {EventID: file.EventID}}
	analysis := &llm.Analysis{
		Severity: "high", Disposition: "malicious", Confidence: 0.95,
		FollowUpRequests: []llm.ToolRequest{{
			Tool: "search_events", Arguments: map[string]interface{}{"query": "wp2shell"}, Rationale: "other files of the plugin",
		}},
	}

	// start returns an engine that has selected the seed, and the seed's todo.
	start := func(t *testing.T, policy *scenario.DeterministicDiscoveryConfig) (*Engine, *TodoItem) {
		t.Helper()
		client := &deterministicDiscoveryForensicClient{
			searchResults: map[string][]mcpclient.Event{seedProcessObjectID: {seed}},
			events:        map[string]mcpclient.Event{seed.EventID: seed, sibling.EventID: sibling, file.EventID: file},
		}
		engine := newEventAloneEngine(t, client, policy)
		// The built-in scenario's limit, which was meant to do this alone.
		engine.limits.maxDepth = 1
		todo := engine.state.PopTodo()
		if todo == nil || todo.EventID != seed.EventID {
			t.Fatalf("first todo = %+v, want the seed", todo)
		}
		for _, event := range contextEvents {
			engine.cacheEvent(event)
		}
		return engine, todo
	}

	t.Run("an event investigation follows nothing", func(t *testing.T) {
		engine, todo := start(t, eventAlonePolicy(t))
		engine.promoteContextEvents(todo, &seed, contextEvents, contextData, analysis, &llm.ActionPlan{})
		engine.queueModelFollowUps(todo, &seed, analysis, &llm.ActionPlan{})
		if engine.queueContextInvestigation(sibling, 10, todo.Depth+1, seed.EventID, todo, "same underlying object") {
			t.Error("queueContextInvestigation() = true, want the other row of the seed's object refused")
		}
		if engine.state.HasPendingTodos() {
			t.Fatalf("queued after the seed: %+v, want nothing", engine.state.PopTodo())
		}
	})

	// The same calls on a discovery that searches for the object ID and
	// follows its context queue the other row of the object: what the run of
	// the event alone had done.
	t.Run("another discovery still follows its context", func(t *testing.T) {
		policy := *eventAlonePolicy(t)
		policy.RootsOnly = false
		policy.Families = append([]scenario.DeterministicDiscoveryFamily(nil), policy.Families...)
		policy.Families[0].EventIDs = nil
		engine, todo := start(t, &policy)
		engine.promoteContextEvents(todo, &seed, contextEvents, contextData, analysis, &llm.ActionPlan{})
		if !engine.state.HasPendingTodos() {
			t.Fatal("nothing queued, want a discovery without RootsOnly to follow the seed's context")
		}
	})
}
