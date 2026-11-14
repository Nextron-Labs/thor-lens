package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// These golden tests pin the lineage tuple (seed, parent, relationship,
// candidate and discovery family, relation type, evidence IDs) wherever it
// leaves the engine: the todo encoding, the todos every discovery path
// queues, the investigation context the model receives, and the provenance
// and assessment evidence that are persisted with an annotation.

func lineageGoldenJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("json.Marshal(%T) error = %v", value, err)
	}
	return string(encoded)
}

// lineageGoldenTodo encodes a todo without the two fields that change on
// every run: the generated ID and the creation time.
func lineageGoldenTodo(t *testing.T, item *TodoItem) string {
	t.Helper()
	stable := *item
	stable.ID = ""
	stable.CreatedAt = time.Time{}
	return lineageGoldenJSON(t, stable)
}

func drainLineageGoldenTodos(t *testing.T, state *InvestigationState) []string {
	t.Helper()
	var got []string
	for item := state.PopTodo(); item != nil; item = state.PopTodo() {
		got = append(got, lineageGoldenTodo(t, item))
	}
	return got
}

func assertLineageGolden(t *testing.T, got, want []string) {
	t.Helper()
	if reflect.DeepEqual(got, want) {
		return
	}
	var quoted strings.Builder
	for _, line := range got {
		fmt.Fprintf(&quoted, "\t\t`%s`,\n", line)
	}
	t.Fatalf("golden mismatch\ngot:\n%s\nwant:\n%s", quoted.String(), strings.Join(want, "\n"))
}

func TestTodoItemJSONGolden(t *testing.T) {
	var item TodoItem
	item.ID = "todo-1"
	item.Type = "investigate"
	item.Description = "Investigate related context"
	item.Priority = -80
	item.Depth = 2
	item.Source = "context:parent"
	item.EventID = "child"
	item.SeedEventID = "seed"
	item.ParentEventID = "parent"
	item.Relationship = "same underlying object"
	item.CandidateFamily = "payload"
	item.DiscoveryFamily = "registry_run_keys"
	item.RelationType = scoreShadowRelationSameObject
	item.EvidenceEventIDs = []string{"seed", "parent", "child"}
	item.Metadata = map[string]interface{}{"query": "get_high_score_events(min_score=60, limit=100)"}
	item.CreatedAt = time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	item.Attempts = 1

	const full = `{"id":"todo-1","type":"investigate","description":"Investigate related context","priority":-80,"depth":2,"source":"context:parent","event_id":"child","seed_event_id":"seed","parent_event_id":"parent","relationship":"same underlying object","candidate_family":"payload","discovery_family":"registry_run_keys","relation_type":"same_object","evidence_event_ids":["seed","parent","child"],"metadata":{"query":"get_high_score_events(min_score=60, limit=100)"},"created_at":"2026-10-26T12:00:00Z","attempts":1}`
	const empty = `{"id":"","type":"","description":"","priority":0,"depth":0,"source":"","created_at":"0001-01-01T00:00:00Z"}`
	assertLineageGolden(t, []string{lineageGoldenJSON(t, item), lineageGoldenJSON(t, TodoItem{})}, []string{full, empty})

	var decoded TodoItem
	if err := json.Unmarshal([]byte(full), &decoded); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if !reflect.DeepEqual(decoded, item) {
		t.Fatalf("decoded todo = %#v, want %#v", decoded, item)
	}
}

func TestScoreShadowSeedQueryLineageGolden(t *testing.T) {
	seed := mcpclient.Event{
		EventID: "seed-web", ObjectID: "seed-web-object", ObjectType: "log line", Title: "web shell", Score: 84,
		RawObject:     `{"type":"log line","line_index":719,"line":"GET /wordpress/wp-content/plugins/wp2shell_316380ef/wp2shell.php"}`,
		RawReferences: `[{"target_id":"File:/mnt/xampp/apache/logs/access.log","relation_name":"origin"}]`,
	}
	other := mcpclient.Event{EventID: "seed-other", ObjectID: "seed-other-object", ObjectType: "file", Title: "other", Score: 70}
	child := mcpclient.Event{
		EventID: "whoami-child", ObjectID: "whoami-object", ObjectType: "log line", Title: "whoami", Score: 0,
		RawObject:     `{"type":"log line","line_index":715,"line":"GET /wordpress/wp-content/plugins/wp2shell_316380ef/wp2shell.php?c=whoami"}`,
		RawReferences: `[{"target_id":"File:/mnt/xampp/apache/logs/access.log","relation_name":"origin"}]`,
	}
	client := &scoreShadowForensicClient{
		highScoreEvents: []mcpclient.Event{seed, other},
		events:          map[string]mcpclient.Event{seed.EventID: seed, other.EventID: other, child.EventID: child},
		searchResultsByQuery: map[string][]mcpclient.Event{
			"whoami": {{EventID: child.EventID, ObjectID: child.ObjectID, ObjectType: child.ObjectType, Title: child.Title}},
		},
	}
	engine := newScoreShadowTestEngine(client)
	engine.scenario.ScoreShadow.CandidateHarvest = &scenario.ScoreShadowCandidateHarvestConfig{
		PageSize: 5, MaxPagesPerQuery: 1,
		Families: []scenario.ScoreShadowCandidateFamily{
			{ID: "discovery", Quota: 2, Queries: []string{"whoami"}, MatchTerms: []string{"whoami"}, SeedTerms: []string{"wp2shell"}},
		},
	}
	if err := engine.executeQuery(context.Background(), &TodoItem{
		ID: "seed-harvest", Type: "query", Source: "mission",
		Metadata: map[string]interface{}{"query": "get_high_score_events(min_score=60, limit=100)"},
	}); err != nil {
		t.Fatalf("executeQuery() error = %v", err)
	}

	assertLineageGolden(t, drainLineageGoldenTodos(t, engine.state), []string{
		`{"id":"","type":"investigate","description":"Assess harvested discovery candidate: whoami (score: 0)","priority":-10000,"depth":1,"source":"candidate_harvest:discovery","event_id":"whoami-child","seed_event_id":"seed-web","parent_event_id":"seed-web","relationship":"same source log file:/mnt/xampp/apache/logs/access.log as seed seed-web; line distance 4","candidate_family":"discovery","relation_type":"same_source_log","evidence_event_ids":["seed-web","whoami-child"],"created_at":"0001-01-01T00:00:00Z"}`,
		`{"id":"","type":"investigate","description":"Investigate: other (score: 70)","priority":0,"depth":0,"source":"query","event_id":"seed-other","seed_event_id":"seed-other","relationship":"distinct seed with THOR score 70","created_at":"0001-01-01T00:00:00Z"}`,
		`{"id":"","type":"investigate","description":"Investigate: web shell (score: 84)","priority":1,"depth":0,"source":"query","event_id":"seed-web","seed_event_id":"seed-web","relationship":"distinct seed with THOR score 84","created_at":"0001-01-01T00:00:00Z"}`,
	})
}

func TestScoreShadowFollowUpQueryLineageGolden(t *testing.T) {
	seed := mcpclient.Event{EventID: "seed", ObjectID: "process:seed", ObjectType: "process", Entity: "C:/attack/tool.exe", Score: 84}
	client := &scoreShadowForensicClient{searchResults: []mcpclient.Event{
		{EventID: "same-object", ObjectID: "process:seed", ObjectType: "process", Title: "same object", Score: 0},
		{EventID: "unrelated", ObjectID: "log:unrelated", ObjectType: "log line", Title: "unrelated", Score: 10},
	}}
	engine := newScoreShadowTestEngine(client)
	engine.cacheEvent(seed)
	request := llm.ToolRequest{
		Tool:      "search_events",
		Arguments: map[string]interface{}{"query": "tool.exe", "limit": 50},
		Rationale: "Find events naming the tool",
	}
	var todo TodoItem
	todo.ID = "follow-up"
	todo.Type = "query"
	todo.Source = "follow-up:seed"
	todo.Depth = 1
	todo.SeedEventID = "seed"
	todo.ParentEventID = "seed"
	todo.Relationship = "shared tool path"
	todo.CandidateFamily = "payload"
	todo.RelationType = scoreShadowRelationSameEntity
	todo.EvidenceEventIDs = []string{"seed"}
	todo.Metadata = map[string]interface{}{"tool_request": request}
	if err := engine.executeQuery(context.Background(), &todo); err != nil {
		t.Fatalf("executeQuery() error = %v", err)
	}

	assertLineageGolden(t, drainLineageGoldenTodos(t, engine.state), []string{
		`{"id":"","type":"investigate","description":"Investigate: same object (score: 0)","priority":-87,"depth":1,"source":"query","event_id":"same-object","seed_event_id":"seed","parent_event_id":"seed","relationship":"same underlying object process:seed as seed seed","candidate_family":"dynamic-pivot","relation_type":"same_object","evidence_event_ids":["seed","same-object"],"created_at":"0001-01-01T00:00:00Z"}`,
		`{"id":"","type":"investigate","description":"Investigate: unrelated (score: 10)","priority":-87,"depth":1,"source":"query","event_id":"unrelated","seed_event_id":"seed","parent_event_id":"seed","relationship":"candidate matched deterministic family payload; relationship requires verification","relation_type":"family_match","evidence_event_ids":["seed","unrelated"],"created_at":"0001-01-01T00:00:00Z"}`,
	})
}

func TestOrdinaryQueryLineageGolden(t *testing.T) {
	client := &scoreShadowForensicClient{searchResults: []mcpclient.Event{
		{EventID: "first", ObjectID: "file:first", ObjectType: "file", Title: "first", Score: 40},
		{EventID: "second", ObjectID: "file:second", ObjectType: "file", Title: "second", Score: 75},
	}}
	request := llm.ToolRequest{Tool: "search_events", Arguments: map[string]interface{}{"query": "dropper", "limit": 10}}
	for _, test := range []struct {
		name string
		seed string
		want []string
	}{
		{name: "inherits branch", seed: "root", want: []string{
			`{"id":"","type":"investigate","description":"Investigate: second (score: 75)","priority":25,"depth":1,"source":"query","event_id":"second","seed_event_id":"root","parent_event_id":"root","relationship":"named the dropper","candidate_family":"payload","discovery_family":"planted","relation_type":"same_entity","evidence_event_ids":["root"],"created_at":"0001-01-01T00:00:00Z"}`,
			`{"id":"","type":"investigate","description":"Investigate: first (score: 40)","priority":60,"depth":1,"source":"query","event_id":"first","seed_event_id":"root","parent_event_id":"root","relationship":"named the dropper","candidate_family":"payload","discovery_family":"planted","relation_type":"same_entity","evidence_event_ids":["root"],"created_at":"0001-01-01T00:00:00Z"}`,
		}},
		{name: "starts branches", seed: "", want: []string{
			`{"id":"","type":"investigate","description":"Investigate: second (score: 75)","priority":25,"depth":1,"source":"query","event_id":"second","seed_event_id":"second","relationship":"distinct seed with THOR score 75","discovery_family":"planted","created_at":"0001-01-01T00:00:00Z"}`,
			`{"id":"","type":"investigate","description":"Investigate: first (score: 40)","priority":60,"depth":1,"source":"query","event_id":"first","seed_event_id":"first","relationship":"distinct seed with THOR score 40","discovery_family":"planted","created_at":"0001-01-01T00:00:00Z"}`,
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			engine := newScoreShadowTestEngine(client)
			engine.scenario = &scenario.Scenario{ID: "ordinary", Mission: "Review findings"}
			var todo TodoItem
			todo.ID = "query"
			todo.Type = "query"
			todo.Source = "follow-up:root"
			todo.Depth = 1
			todo.SeedEventID = test.seed
			todo.ParentEventID = "root"
			todo.Relationship = "named the dropper"
			todo.CandidateFamily = "payload"
			todo.DiscoveryFamily = "planted"
			todo.RelationType = scoreShadowRelationSameEntity
			todo.EvidenceEventIDs = []string{"root"}
			todo.Metadata = map[string]interface{}{"tool_request": request}
			if err := engine.executeQuery(context.Background(), &todo); err != nil {
				t.Fatalf("executeQuery() error = %v", err)
			}
			assertLineageGolden(t, drainLineageGoldenTodos(t, engine.state), test.want)
		})
	}
}

// lineageDiscoverySearchClient answers searches with fixed events on top of
// the discovery mutation client.
type lineageDiscoverySearchClient struct {
	*discoveryGateMutationClient
	results []mcpclient.Event
}

func (c *lineageDiscoverySearchClient) SearchEvents(context.Context, mcpclient.SearchParams) ([]mcpclient.Event, error) {
	return append([]mcpclient.Event(nil), c.results...), nil
}

func TestDeterministicDiscoveryQueryLineageGolden(t *testing.T) {
	policy := discoveryGatePolicy()
	root := discoveryGateEvent("root", `registry:HKCU\\CurrentVersion\\Run\\agent`)
	sameObject := discoveryGateEvent("same-object", root.ObjectID)
	unrelated := discoveryGateEvent("unrelated", `registry:HKCU\\CurrentVersion\\Run\\other`)
	unrelated.ScanID = "scan-b"
	client := &lineageDiscoverySearchClient{
		discoveryGateMutationClient: &discoveryGateMutationClient{events: map[string]mcpclient.Event{
			root.EventID: root, sameObject.EventID: sameObject, unrelated.EventID: unrelated,
		}},
		results: []mcpclient.Event{sameObject, unrelated},
	}
	engine := newDeterministicDiscoveryTestEngine(client, discoveryGateModel(), policy)
	engine.cacheEvent(root)
	if !engine.queueDeterministicDiscoveryRoot(root, policy.Families[0], policy.Families[0].Queries[0], -1000) {
		t.Fatal("root admission failed")
	}
	rootTodo := engine.state.PopTodo()
	got := []string{lineageGoldenTodo(t, rootTodo)}

	request := llm.ToolRequest{Tool: "search_events", Arguments: map[string]interface{}{"query": "agent", "limit": 10}}
	var todo TodoItem
	todo.ID = "follow-up"
	todo.Type = "query"
	todo.Source = "follow-up:root"
	todo.Depth = 1
	todo.SeedEventID = root.EventID
	todo.ParentEventID = root.EventID
	todo.Relationship = "follow-up via search_events"
	todo.Metadata = map[string]interface{}{"tool_request": request}
	if err := engine.executeQuery(context.Background(), &todo); err != nil {
		t.Fatalf("executeQuery() error = %v", err)
	}
	got = append(got, drainLineageGoldenTodos(t, engine.state)...)
	for _, eventID := range []string{root.EventID, sameObject.EventID, unrelated.EventID} {
		admission, ok := engine.discoveryAdmissionFor(eventID)
		got = append(got, fmt.Sprintf("%s admitted=%t %s", eventID, ok, lineageGoldenJSON(t, admission)))
	}

	assertLineageGolden(t, got, []string{
		`{"id":"","type":"investigate","description":"Assess discovered registry_run_keys event: Persistence value in CurrentVersion\\Run (score: 0)","priority":-1000,"depth":0,"source":"deterministic_discovery:registry_run_keys","event_id":"root","seed_event_id":"root","relationship":"matched deterministic discovery family registry_run_keys via literal query \"CurrentVersion\\\\Run\"","discovery_family":"registry_run_keys","relation_type":"discovery_literal_match","evidence_event_ids":["root"],"created_at":"0001-01-01T00:00:00Z"}`,
		`{"id":"","type":"investigate","description":"Investigate: Persistence value in CurrentVersion\\Run (score: 0)","priority":100,"depth":1,"source":"query","event_id":"same-object","seed_event_id":"root","parent_event_id":"root","relationship":"same underlying object registry:HKCU\\\\CurrentVersion\\\\Run\\\\agent as seed root","discovery_family":"registry_run_keys","relation_type":"same_object","evidence_event_ids":["root","same-object"],"created_at":"0001-01-01T00:00:00Z"}`,
		`root admitted=true {"Root":true,"Family":"registry_run_keys","SeedEventID":"root","ParentEventID":"","Relationship":"matched deterministic discovery family registry_run_keys via literal query \"CurrentVersion\\\\Run\"","RelationType":"discovery_literal_match","EvidenceEventIDs":["root"],"Strength":1000}`,
		`same-object admitted=true {"Root":false,"Family":"registry_run_keys","SeedEventID":"root","ParentEventID":"root","Relationship":"same underlying object registry:HKCU\\\\CurrentVersion\\\\Run\\\\agent as seed root","RelationType":"same_object","EvidenceEventIDs":["root","same-object"],"Strength":650}`,
		`unrelated admitted=false {"Root":false,"Family":"","SeedEventID":"","ParentEventID":"","Relationship":"","RelationType":"","EvidenceEventIDs":null,"Strength":0}`,
	})
}

func TestScoreShadowContextLineageGolden(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	shared := mcpclient.Event{EventID: "shared-child", Entity: "C:/attack/shared.exe", Score: 0}
	sameObject := mcpclient.Event{EventID: "same-object-child", ObjectID: "process:parent-b", Score: 0}
	engine.cacheEvent(mcpclient.Event{EventID: "parent-a", ObjectID: "process:parent-a", Score: 84})
	engine.cacheEvent(mcpclient.Event{EventID: "seed-b", Entity: shared.Entity, Score: 84})
	engine.cacheEvent(mcpclient.Event{EventID: "parent-b", ObjectID: "process:parent-b", Entity: shared.Entity, Score: 84})

	var parentA TodoItem
	parentA.SeedEventID = "seed-a"
	parentA.CandidateFamily = "payload"
	var parentB TodoItem
	parentB.SeedEventID = "seed-b"
	parentB.ParentEventID = "seed-b"
	parentB.CandidateFamily = "payload"
	parentB.RelationType = scoreShadowRelationSameEntity

	var got []string
	record := func(label string, queued bool) {
		got = append(got, fmt.Sprintf("%s queued=%t", label, queued))
	}
	// A temporal candidate first, then a stronger proof from another seed
	// takes it over, then a weaker one only moves it forward in the queue.
	record("temporal", engine.queueContextInvestigation(shared, 20, 2, "parent-a", &parentA, "temporal candidate; relationship requires verification"))
	record("stronger", engine.queueContextInvestigation(shared, -10, 1, "parent-b", &parentB, "direct/reference relationship to parent event parent-b"))
	record("weaker", engine.queueContextInvestigation(shared, -20, 1, "parent-a", &parentA, "temporal candidate; relationship requires verification"))
	record("same object", engine.queueContextInvestigation(sameObject, 5, 1, "parent-b", &parentB, "related context discovered from parent event parent-b"))
	record("uncached parent", engine.queueContextInvestigation(mcpclient.Event{EventID: "orphan-child"}, 30, 1, "missing-parent", &parentB, "related context discovered from parent event missing-parent"))
	got = append(got, drainLineageGoldenTodos(t, engine.state)...)

	assertLineageGolden(t, got, []string{
		`temporal queued=true`,
		`stronger queued=true`,
		`weaker queued=true`,
		`same object queued=true`,
		`uncached parent queued=true`,
		`{"id":"","type":"investigate","description":"Investigate related context:  (score: 0)","priority":-20,"depth":1,"source":"context:parent-a","event_id":"shared-child","seed_event_id":"seed-b","parent_event_id":"parent-b","relationship":"shared specific artifact path c:/attack/shared.exe with seed seed-b","candidate_family":"dynamic-pivot","relation_type":"shared_artifact_path","evidence_event_ids":["seed-b","parent-b","shared-child"],"created_at":"0001-01-01T00:00:00Z"}`,
		`{"id":"","type":"investigate","description":"Investigate related context:  (score: 0)","priority":5,"depth":1,"source":"context:parent-b","event_id":"same-object-child","seed_event_id":"seed-b","parent_event_id":"parent-b","relationship":"same underlying object process:parent-b as seed parent-b; branch seed seed-b","candidate_family":"dynamic-pivot","relation_type":"same_object","evidence_event_ids":["seed-b","parent-b","same-object-child"],"created_at":"0001-01-01T00:00:00Z"}`,
		`{"id":"","type":"investigate","description":"Investigate related context:  (score: 0)","priority":30,"depth":1,"source":"context:missing-parent","event_id":"orphan-child","seed_event_id":"seed-b","parent_event_id":"missing-parent","relationship":"related context discovered from parent event missing-parent","created_at":"0001-01-01T00:00:00Z"}`,
	})
}

func TestOrdinaryContextLineageGolden(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	engine.scenario = &scenario.Scenario{ID: "ordinary", Mission: "Review findings"}
	var parent TodoItem
	parent.SeedEventID = "root"
	parent.ParentEventID = "root"
	parent.CandidateFamily = "payload"
	parent.RelationType = scoreShadowRelationSameEntity
	parent.EvidenceEventIDs = []string{"root", "parent"}

	var got []string
	got = append(got, fmt.Sprintf("with parent todo queued=%t",
		engine.queueContextInvestigation(mcpclient.Event{EventID: "child", Title: "child", Score: 5}, 40, 2, "parent", &parent, "same entity as parent event parent")))
	got = append(got, fmt.Sprintf("without parent todo queued=%t",
		engine.queueContextInvestigation(mcpclient.Event{EventID: "loose", Title: "loose", Score: 5}, 50, 1, "parent", nil, "entity/reference expansion")))
	got = append(got, drainLineageGoldenTodos(t, engine.state)...)

	assertLineageGolden(t, got, []string{
		`with parent todo queued=true`,
		`without parent todo queued=true`,
		`{"id":"","type":"investigate","description":"Investigate related context: child (score: 5)","priority":40,"depth":2,"source":"context:parent","event_id":"child","seed_event_id":"root","parent_event_id":"parent","relationship":"same entity as parent event parent","candidate_family":"payload","created_at":"0001-01-01T00:00:00Z"}`,
		`{"id":"","type":"investigate","description":"Investigate related context: loose (score: 5)","priority":50,"depth":1,"source":"context:parent","event_id":"loose","seed_event_id":"parent","parent_event_id":"parent","relationship":"entity/reference expansion","created_at":"0001-01-01T00:00:00Z"}`,
	})
}

func TestDeterministicDiscoveryContextLineageGolden(t *testing.T) {
	policy := discoveryGatePolicy()
	root := discoveryGateEvent("root", `registry:HKCU\\CurrentVersion\\Run\\agent`)
	child := discoveryGateEvent("child", root.ObjectID)
	other := discoveryGateEvent("other-root", root.ObjectID)
	client := &discoveryGateMutationClient{events: map[string]mcpclient.Event{
		root.EventID: root, child.EventID: child, other.EventID: other,
	}}
	engine := newDeterministicDiscoveryTestEngine(client, discoveryGateModel(), policy)
	engine.cacheEvent(root)
	engine.cacheEvent(other)
	// A second admitted parent finds the queued child again: it may only
	// move it forward in the queue, never replace its admitted lineage.
	if !engine.queueDeterministicDiscoveryRoot(root, policy.Families[0], policy.Families[0].Queries[0], -1000) ||
		!engine.queueDeterministicDiscoveryRoot(other, policy.Families[0], policy.Families[0].Queries[0], -999) {
		t.Fatal("root admission failed")
	}
	rootTodo := engine.state.PopTodo()
	otherTodo := engine.state.PopTodo()

	var got []string
	got = append(got, fmt.Sprintf("first parent queued=%t",
		engine.queueContextInvestigation(child, -900, 1, root.EventID, rootTodo, "model-provided description must not be authority")))
	got = append(got, fmt.Sprintf("second parent queued=%t",
		engine.queueContextInvestigation(child, -950, 1, other.EventID, otherTodo, "another description")))
	got = append(got, drainLineageGoldenTodos(t, engine.state)...)
	admission, ok := engine.discoveryAdmissionFor(child.EventID)
	got = append(got, fmt.Sprintf("child admitted=%t %s", ok, lineageGoldenJSON(t, admission)))

	assertLineageGolden(t, got, []string{
		`first parent queued=true`,
		`second parent queued=true`,
		`{"id":"","type":"investigate","description":"Investigate related context: Persistence value in CurrentVersion\\Run (score: 0)","priority":-950,"depth":1,"source":"context:other-root","event_id":"child","seed_event_id":"root","parent_event_id":"root","relationship":"same underlying object registry:HKCU\\\\CurrentVersion\\\\Run\\\\agent as seed root","discovery_family":"registry_run_keys","relation_type":"same_object","evidence_event_ids":["root","child"],"created_at":"0001-01-01T00:00:00Z"}`,
		`child admitted=true {"Root":false,"Family":"registry_run_keys","SeedEventID":"root","ParentEventID":"root","Relationship":"same underlying object registry:HKCU\\\\CurrentVersion\\\\Run\\\\agent as seed root","RelationType":"same_object","EvidenceEventIDs":["root","child"],"Strength":650}`,
	})
}

func TestModelFollowUpLineageGolden(t *testing.T) {
	var got []string
	for _, relationType := range []string{scoreShadowRelationSameObject, scoreShadowRelationTemporal} {
		engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
		var todo TodoItem
		todo.ID = "child-todo"
		todo.EventID = "child"
		todo.Depth = 1
		todo.SeedEventID = "seed"
		todo.ParentEventID = "seed"
		todo.Relationship = "same underlying object as seed seed"
		todo.CandidateFamily = "payload"
		todo.RelationType = relationType
		todo.EvidenceEventIDs = []string{"seed", "child"}
		event := &mcpclient.Event{EventID: "child", Score: 84}
		engine.queueModelFollowUps(&todo, event, &llm.Analysis{Severity: "high", FollowUpRequests: []llm.ToolRequest{{
			Tool: "find_related_events", Arguments: map[string]interface{}{"limit": 50},
			Rationale: "Trace exact references", Relationship: "reference chain",
		}}}, &llm.ActionPlan{})
		got = append(got, drainLineageGoldenTodos(t, engine.state)...)
	}

	assertLineageGolden(t, got, []string{
		`{"id":"","type":"query","description":"Execute find_related_events follow-up: Trace exact references","priority":-107,"depth":2,"source":"follow-up:child","seed_event_id":"seed","parent_event_id":"child","relationship":"reference chain","candidate_family":"payload","model_written":true,"metadata":{"tool_request":{"tool":"find_related_events","arguments":{"event_id":"child","limit":50,"max_score":20},"rationale":"Trace exact references","relationship":"reference chain"}},"created_at":"0001-01-01T00:00:00Z"}`,
		`{"id":"","type":"query","description":"Execute find_related_events follow-up: Trace exact references","priority":-107,"depth":2,"source":"follow-up:child","seed_event_id":"seed","parent_event_id":"child","relationship":"reference chain","model_written":true,"metadata":{"tool_request":{"tool":"find_related_events","arguments":{"event_id":"child","limit":50,"max_score":20},"rationale":"Trace exact references","relationship":"reference chain"}},"created_at":"0001-01-01T00:00:00Z"}`,
	})
}

// lineageGoldenAssessments records the assessments an engine writes.
func lineageGoldenAssessments(engine *Engine) *[]EventAssessment {
	recorded := &[]EventAssessment{}
	engine.assessmentRecorder = func(_ context.Context, assessment EventAssessment) (AssessmentWriteOutcome, error) {
		*recorded = append(*recorded, assessment)
		return AssessmentWriteOutcome{MaterialChange: true}, nil
	}
	return recorded
}

func lineageGoldenAssessmentEvidence(assessments []EventAssessment) string {
	parts := make([]string, 0, len(assessments))
	for _, assessment := range assessments {
		parts = append(parts, assessment.EventID+"="+strings.Join(assessment.EvidenceEventIDs, ","))
	}
	return "assessment evidence: " + strings.Join(parts, " ")
}

func TestScoreShadowModelInputAndProvenanceGolden(t *testing.T) {
	event := mcpclient.Event{
		EventID: "event", ObjectType: "process", Title: "candidate", Entity: "candidate.exe",
		Score: 0, TimeKind: "UNTIMED", TsPrecision: "none",
	}
	client := &scoreShadowForensicClient{events: map[string]mcpclient.Event{"event": event}}
	relationship := "same source log access.log as seed seed; line distance 2"
	model := &lineageRecordingLLM{
		analysis: &llm.Analysis{
			Summary: "candidate assessment", Severity: "medium", Disposition: "suspicious", Confidence: 0.9,
			Correlation: &llm.CorrelationAssessment{
				Verdict: "verified", SeedEventID: "seed", ParentEventID: "parent",
				RelationType: scoreShadowRelationSameSourceLog, EvidenceEventIDs: []string{"seed", "parent", "event"},
				Relationship: relationship,
			},
		},
		actionPlan: &llm.ActionPlan{Actions: []llm.Action{
			{Type: "tag", EventID: "event", Value: "score-shadow-related"},
			{Type: "comment", EventID: "event", Value: "Verified correlated activity."},
		}},
	}
	engine := newScoreShadowTestEngine(client)
	engine.llmClient = model
	assessments := lineageGoldenAssessments(engine)
	var todo TodoItem
	todo.ID = "todo"
	todo.Type = "investigate"
	todo.EventID = "event"
	todo.Depth = 1
	todo.SeedEventID = "seed"
	todo.ParentEventID = "parent"
	todo.Relationship = relationship
	todo.CandidateFamily = "discovery"
	todo.RelationType = scoreShadowRelationSameSourceLog
	todo.EvidenceEventIDs = []string{"seed", "parent", "event"}
	if err := engine.investigateEvent(context.Background(), &todo); err != nil {
		t.Fatalf("investigateEvent() error = %v", err)
	}

	got := []string{lineageGoldenJSON(t, model.event.Investigation)}
	for _, provenance := range client.bundleProvenance {
		got = append(got, lineageGoldenJSON(t, provenance))
	}
	got = append(got, lineageGoldenAssessmentEvidence(*assessments))
	assertLineageGolden(t, got, []string{
		`{"mission":"Correlate low-score evidence","goals":[{"id":"goal","description":"Find score shadow","success_criteria":"Linked evidence found","priority":0}],"annotation_context":"all","seed_event_id":"seed","parent_event_id":"parent","relationship":"same source log access.log as seed seed; line distance 2","candidate_family":"discovery","relation_type":"same_source_log","evidence_event_ids":["seed","parent","event"],"depth":1,"score_shadow":true,"seed_min_score":60,"child_max_score":20}`,
		`{"run_id":"run","scenario_id":"score-shadow","seed_event_id":"seed","parent_event_id":"parent","relationship":"same source log access.log as seed seed; line distance 2","relation_type":"same_source_log","evidence_event_ids":["seed","parent","event"],"candidate_family":"discovery","severity":"medium","disposition":"suspicious","gate_version":"score-shadow-v1","reason":"candidate assessment"}`,
		`assessment evidence: event=event,seed,parent`,
	})
}

func TestOrdinaryModelInputAndProvenanceGolden(t *testing.T) {
	event := mcpclient.Event{
		EventID: "ordinary", ObjectType: "file", ObjectID: "file:/tmp/example",
		Title: "Ordinary finding", TimeKind: "UNTIMED", TsPrecision: "none",
	}
	var got []string
	for _, seed := range []string{"", "root"} {
		client := &discoveryGateMutationClient{events: map[string]mcpclient.Event{event.EventID: event}}
		model := discoveryGateModel()
		engine := newDeterministicDiscoveryTestEngine(client, model, nil)
		engine.scenario = &scenario.Scenario{ID: "ordinary", Mission: "Review findings"}
		engine.state = NewInvestigationState("ordinary-run", "ordinary", "Review findings", nil)
		assessments := lineageGoldenAssessments(engine)
		var todo TodoItem
		todo.ID = "ordinary-todo"
		todo.Type = "investigate"
		todo.EventID = event.EventID
		todo.SeedEventID = seed
		if seed != "" {
			todo.ParentEventID = "parent"
			todo.Relationship = "  same entity as parent event parent  "
			todo.CandidateFamily = "payload"
			todo.DiscoveryFamily = "planted"
			todo.RelationType = scoreShadowRelationSameEntity
			todo.EvidenceEventIDs = []string{"root", "parent"}
		}
		if err := engine.investigateEvent(context.Background(), &todo); err != nil {
			t.Fatalf("investigateEvent() error = %v", err)
		}
		got = append(got, lineageGoldenJSON(t, model.event.Investigation))
		for _, provenance := range client.provenance {
			got = append(got, lineageGoldenJSON(t, provenance))
		}
		got = append(got, lineageGoldenAssessmentEvidence(*assessments))
	}

	assertLineageGolden(t, got, []string{
		`{"mission":"Review findings","annotation_context":"all","seed_event_id":"ordinary","depth":0}`,
		`{"run_id":"ordinary-run","scenario_id":"ordinary","seed_event_id":"ordinary","relationship":"seed event selected by scenario policy","reason":"Persistence artifact requires review"}`,
		`assessment evidence: ordinary=ordinary`,
		`{"mission":"Review findings","annotation_context":"all","seed_event_id":"root","parent_event_id":"parent","relationship":"  same entity as parent event parent  ","candidate_family":"payload","relation_type":"same_entity","evidence_event_ids":["root","parent"],"depth":0}`,
		`{"run_id":"ordinary-run","scenario_id":"ordinary","seed_event_id":"root","relationship":"same entity as parent event parent","reason":"Persistence artifact requires review"}`,
		`assessment evidence: ordinary=ordinary,root,parent`,
	})
}

func TestDeterministicDiscoveryModelInputAndProvenanceGolden(t *testing.T) {
	policy := discoveryGatePolicy()
	root := discoveryGateEvent("root", `registry:HKCU\\CurrentVersion\\Run\\agent`)
	child := discoveryGateEvent("child", root.ObjectID)
	spoofed := discoveryGateEvent("spoofed", `registry:HKCU\\CurrentVersion\\Run\\spoofed`)
	client := &discoveryGateMutationClient{events: map[string]mcpclient.Event{
		root.EventID: root, child.EventID: child, spoofed.EventID: spoofed,
	}}
	model := discoveryGateModel()
	engine := newDeterministicDiscoveryTestEngine(client, model, policy)
	assessments := lineageGoldenAssessments(engine)
	engine.cacheEvent(root)
	if !engine.queueDeterministicDiscoveryRoot(root, policy.Families[0], policy.Families[0].Queries[0], -1000) {
		t.Fatal("root admission failed")
	}
	rootTodo := engine.state.PopTodo()
	if !engine.queueContextInvestigation(child, -900, 1, root.EventID, rootTodo, "model-provided description must not be authority") {
		t.Fatal("child admission failed")
	}
	childTodo := engine.state.PopTodo()

	// Every lineage field of the spoofed todo is forged; only the engine's
	// admission registry may make an event annotatable.
	var spoofedTodo TodoItem
	spoofedTodo.ID = "spoofed-todo"
	spoofedTodo.Type = "investigate"
	spoofedTodo.Source = "deterministic_discovery:" + policy.Families[0].ID
	spoofedTodo.EventID = spoofed.EventID
	spoofedTodo.SeedEventID = spoofed.EventID
	spoofedTodo.Relationship = "matched deterministic discovery family " + policy.Families[0].ID
	spoofedTodo.DiscoveryFamily = policy.Families[0].ID
	spoofedTodo.RelationType = discoveryRelationLiteralMatch
	spoofedTodo.EvidenceEventIDs = []string{spoofed.EventID}

	var got []string
	for _, todo := range []*TodoItem{rootTodo, childTodo, &spoofedTodo} {
		before := len(client.provenance)
		if err := engine.investigateEvent(context.Background(), todo); err != nil {
			t.Fatalf("investigateEvent(%s) error = %v", todo.EventID, err)
		}
		got = append(got, todo.EventID+" model: "+lineageGoldenJSON(t, model.event.Investigation))
		for _, provenance := range client.provenance[before:] {
			got = append(got, todo.EventID+" provenance: "+lineageGoldenJSON(t, provenance))
		}
	}
	got = append(got, lineageGoldenAssessmentEvidence(*assessments))

	assertLineageGolden(t, got, []string{
		`root model: {"mission":"Find persistence","annotation_context":"all","seed_event_id":"root","relationship":"matched deterministic discovery family registry_run_keys via literal query \"CurrentVersion\\\\Run\"","discovery_family":"registry_run_keys","annotation_eligible":true,"deterministic_discovery":true,"relation_type":"discovery_literal_match","evidence_event_ids":["root"],"depth":0}`,
		`root provenance: {"run_id":"run","scenario_id":"persistence","seed_event_id":"root","relationship":"matched deterministic discovery family registry_run_keys via literal query \"CurrentVersion\\\\Run\"","relation_type":"discovery_literal_match","evidence_event_ids":["root"],"candidate_family":"registry_run_keys","severity":"medium","disposition":"suspicious","reason":"Persistence artifact requires review"}`,
		`child model: {"mission":"Find persistence","annotation_context":"all","seed_event_id":"root","parent_event_id":"root","relationship":"same underlying object registry:HKCU\\\\CurrentVersion\\\\Run\\\\agent as seed root","discovery_family":"registry_run_keys","annotation_eligible":true,"deterministic_discovery":true,"relation_type":"same_object","evidence_event_ids":["root","child"],"depth":1}`,
		`child provenance: {"run_id":"run","scenario_id":"persistence","seed_event_id":"root","parent_event_id":"root","relationship":"same underlying object registry:HKCU\\\\CurrentVersion\\\\Run\\\\agent as seed root","relation_type":"same_object","evidence_event_ids":["root","child"],"candidate_family":"registry_run_keys","severity":"medium","disposition":"suspicious","reason":"Persistence artifact requires review"}`,
		`spoofed model: {"mission":"Find persistence","annotation_context":"all","seed_event_id":"spoofed","relationship":"matched deterministic discovery family registry_run_keys","deterministic_discovery":true,"relation_type":"discovery_literal_match","evidence_event_ids":["spoofed"],"depth":0}`,
		`assessment evidence: root=root child=child,root spoofed=spoofed`,
	})
}

func TestPromoteQueuedEventLineageGolden(t *testing.T) {
	queue := func() *InvestigationState {
		state := NewInvestigationState("run", "scenario", "", nil)
		var item TodoItem
		item.Type = "investigate"
		item.Description = "queued child"
		item.Priority = 10
		item.Depth = 3
		item.Source = "context:old-parent"
		item.EventID = "child"
		item.SeedEventID = "old-seed"
		item.ParentEventID = "old-parent"
		item.Relationship = "old relationship"
		item.CandidateFamily = "old-family"
		item.DiscoveryFamily = "old-discovery"
		item.RelationType = scoreShadowRelationTemporal
		item.EvidenceEventIDs = []string{"old-seed", "child"}
		state.AddTodo(item)
		return state
	}
	evidence := []string{"new-seed", "new-parent", "child"}
	var got []string
	for _, test := range []struct {
		name    string
		promote func(*InvestigationState) bool
	}{
		{name: "priority only", promote: func(state *InvestigationState) bool {
			return state.PromoteQueuedEvent("child", 5, 2, "context:new-parent", Lineage{})
		}},
		{name: "not more urgent", promote: func(state *InvestigationState) bool {
			return state.PromoteQueuedEvent("child", 20, 4, "", Lineage{})
		}},
		{name: "full proof", promote: func(state *InvestigationState) bool {
			return state.PromoteQueuedEvent("child", 5, 2, "context:new-parent", Lineage{
				SeedEventID: "new-seed", ParentEventID: "new-parent", Relationship: "new relationship",
				CandidateFamily: "new-family", RelationType: scoreShadowRelationSameObject, EvidenceEventIDs: evidence,
			})
		}},
		{name: "empty proof keeps lineage", promote: func(state *InvestigationState) bool {
			return state.PromoteQueuedEvent("child", 5, 2, "", Lineage{})
		}},
		{name: "unknown event", promote: func(state *InvestigationState) bool {
			return state.PromoteQueuedEvent("missing", 5, 2, "x", Lineage{SeedEventID: "new-seed", EvidenceEventIDs: evidence})
		}},
	} {
		state := queue()
		promoted := test.promote(state)
		// The queued todo owns its evidence: a later change to the caller's
		// slice must not reach it.
		evidence[0] = "mutated"
		got = append(got, fmt.Sprintf("%s promoted=%t %s", test.name, promoted, lineageGoldenTodo(t, state.PopTodo())))
		evidence[0] = "new-seed"
	}

	assertLineageGolden(t, got, []string{
		`priority only promoted=true {"id":"","type":"investigate","description":"queued child","priority":5,"depth":2,"source":"context:new-parent","event_id":"child","seed_event_id":"old-seed","parent_event_id":"old-parent","relationship":"old relationship","candidate_family":"old-family","discovery_family":"old-discovery","relation_type":"temporal_proximity","evidence_event_ids":["old-seed","child"],"created_at":"0001-01-01T00:00:00Z"}`,
		`not more urgent promoted=true {"id":"","type":"investigate","description":"queued child","priority":10,"depth":3,"source":"context:old-parent","event_id":"child","seed_event_id":"old-seed","parent_event_id":"old-parent","relationship":"old relationship","candidate_family":"old-family","discovery_family":"old-discovery","relation_type":"temporal_proximity","evidence_event_ids":["old-seed","child"],"created_at":"0001-01-01T00:00:00Z"}`,
		`full proof promoted=true {"id":"","type":"investigate","description":"queued child","priority":5,"depth":2,"source":"context:new-parent","event_id":"child","seed_event_id":"new-seed","parent_event_id":"new-parent","relationship":"new relationship","candidate_family":"new-family","discovery_family":"old-discovery","relation_type":"same_object","evidence_event_ids":["new-seed","new-parent","child"],"created_at":"0001-01-01T00:00:00Z"}`,
		`empty proof keeps lineage promoted=true {"id":"","type":"investigate","description":"queued child","priority":5,"depth":2,"source":"context:old-parent","event_id":"child","seed_event_id":"old-seed","parent_event_id":"old-parent","relationship":"old relationship","candidate_family":"old-family","discovery_family":"old-discovery","relation_type":"temporal_proximity","evidence_event_ids":["old-seed","child"],"created_at":"0001-01-01T00:00:00Z"}`,
		`unknown event promoted=false {"id":"","type":"investigate","description":"queued child","priority":10,"depth":3,"source":"context:old-parent","event_id":"child","seed_event_id":"old-seed","parent_event_id":"old-parent","relationship":"old relationship","candidate_family":"old-family","discovery_family":"old-discovery","relation_type":"temporal_proximity","evidence_event_ids":["old-seed","child"],"created_at":"0001-01-01T00:00:00Z"}`,
	})
}
