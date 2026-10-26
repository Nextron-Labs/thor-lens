package engine

import (
	"context"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

type discoveryGateMutationClient struct {
	events        map[string]mcpclient.Event
	tagsAdded     []string
	commentsAdded []string
	bookmarksSet  int
	provenance    []mcpclient.AnnotationProvenance
}

func (c *discoveryGateMutationClient) SearchEvents(context.Context, mcpclient.SearchParams) ([]mcpclient.Event, error) {
	return nil, nil
}

func (c *discoveryGateMutationClient) GetHighScoreEvents(context.Context, int, int) ([]mcpclient.Event, error) {
	return nil, nil
}

func (c *discoveryGateMutationClient) GetEvent(_ context.Context, eventID string) (*mcpclient.Event, error) {
	event, ok := c.events[eventID]
	if !ok {
		return nil, nil
	}
	copy := event
	return &copy, nil
}

func (c *discoveryGateMutationClient) GetEventsAroundTime(context.Context, string, int) ([]mcpclient.Event, error) {
	return nil, nil
}

func (c *discoveryGateMutationClient) FindRelatedEvents(context.Context, string, string, int) ([]mcpclient.Event, error) {
	return nil, nil
}

func (c *discoveryGateMutationClient) AddTag(_ context.Context, eventID, tag, _ string) error {
	c.tagsAdded = append(c.tagsAdded, eventID+":"+tag)
	return nil
}

func (c *discoveryGateMutationClient) AddComment(_ context.Context, eventID, comment string) error {
	c.commentsAdded = append(c.commentsAdded, eventID+":"+comment)
	return nil
}

func (c *discoveryGateMutationClient) SetBookmark(context.Context, string, bool) error {
	c.bookmarksSet++
	return nil
}

func (c *discoveryGateMutationClient) SetAnnotationProvenance(provenance mcpclient.AnnotationProvenance) {
	provenance.EvidenceEventIDs = append([]string(nil), provenance.EvidenceEventIDs...)
	c.provenance = append(c.provenance, provenance)
}

func discoveryGatePolicy() *scenario.DeterministicDiscoveryConfig {
	return &scenario.DeterministicDiscoveryConfig{
		PageSize: 10, MaxPagesPerQuery: 1,
		Families: []scenario.DeterministicDiscoveryFamily{{
			ID:          "registry_run_keys",
			Quota:       10,
			Queries:     []scenario.DeterministicDiscoveryQuery{{Text: `CurrentVersion\Run`, ObjectType: "registry value"}},
			MatchTerms:  []string{`CurrentVersion\Run`},
			ObjectTypes: []string{"registry value"},
			Modules:     []string{"Autoruns"},
		}},
	}
}

func discoveryGateEvent(eventID, objectID string) mcpclient.Event {
	return mcpclient.Event{
		EventID:     eventID,
		ObjectID:    objectID,
		ObjectType:  "registry value",
		Module:      "Autoruns",
		Hostname:    "HOST-A",
		ScanID:      "scan-a",
		Title:       `Persistence value in CurrentVersion\Run`,
		Entity:      objectID,
		RawObject:   `{"key":"HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Run","value":"agent"}`,
		TimeKind:    "UNTIMED",
		TsPrecision: "none",
	}
}

func discoveryGateModel() *lineageRecordingLLM {
	return &lineageRecordingLLM{
		analysis: &llm.Analysis{
			Summary:     "Persistence artifact requires review",
			Severity:    "medium",
			Disposition: "suspicious",
			Confidence:  0.95,
			Reasoning:   "The artifact matches the configured persistence family.",
		},
		actionPlan: &llm.ActionPlan{Actions: []llm.Action{{
			Type: "tag", Value: "persistence",
		}}},
	}
}

func TestDeterministicDiscoveryAdmittedRootCanMutateWithEngineProvenance(t *testing.T) {
	policy := discoveryGatePolicy()
	root := discoveryGateEvent("root", `registry:HKCU\\CurrentVersion\\Run\\agent`)
	client := &discoveryGateMutationClient{events: map[string]mcpclient.Event{root.EventID: root}}
	model := discoveryGateModel()
	engine := newDeterministicDiscoveryTestEngine(client, model, policy)
	engine.cacheEvent(root)

	if !engine.queueDeterministicDiscoveryRoot(root, policy.Families[0], policy.Families[0].Queries[0], -1000) {
		t.Fatal("queueDeterministicDiscoveryRoot() = false, want admitted root")
	}
	todo := engine.state.PopTodo()
	if todo == nil {
		t.Fatal("admitted root todo is missing")
	}
	if err := engine.investigateEvent(context.Background(), todo); err != nil {
		t.Fatalf("investigateEvent() error = %v", err)
	}

	if len(client.tagsAdded) != 1 || client.tagsAdded[0] != "root:persistence" {
		t.Fatalf("tags = %#v, want persistence tag on admitted root", client.tagsAdded)
	}
	if len(client.provenance) != 1 {
		t.Fatalf("provenance calls = %d, want one", len(client.provenance))
	}
	got := client.provenance[0]
	if got.RunID != "run" || got.ScenarioID != "persistence" || got.SeedEventID != root.EventID || got.ParentEventID != "" {
		t.Fatalf("root provenance identity = %#v", got)
	}
	if got.CandidateFamily != policy.Families[0].ID || got.RelationType != discoveryRelationLiteralMatch ||
		!sameCanonicalEventIDSet(got.EvidenceEventIDs, []string{root.EventID}) {
		t.Fatalf("root provenance lineage = %#v", got)
	}
	if got.Severity != "medium" || got.Disposition != "suspicious" {
		t.Fatalf("root provenance assessment = %#v", got)
	}
	if model.event.Investigation == nil || !model.event.Investigation.AnnotationEligible ||
		model.event.Investigation.DiscoveryFamily != policy.Families[0].ID {
		t.Fatalf("model investigation context = %#v, want admitted discovery root", model.event.Investigation)
	}
}

func TestDeterministicDiscoverySpoofedTodoCannotMutateWithoutAdmission(t *testing.T) {
	policy := discoveryGatePolicy()
	event := discoveryGateEvent("spoofed", `registry:HKCU\\CurrentVersion\\Run\\spoofed`)
	client := &discoveryGateMutationClient{events: map[string]mcpclient.Event{event.EventID: event}}
	model := discoveryGateModel()
	engine := newDeterministicDiscoveryTestEngine(client, model, policy)

	// Every public-looking lineage field is forged. Only the private admission
	// registry is authority, so this must remain read-only.
	todo := &TodoItem{
		ID:      "spoofed-todo",
		Type:    "investigate",
		Source:  "deterministic_discovery:" + policy.Families[0].ID,
		EventID: event.EventID,
		Lineage: Lineage{
			SeedEventID:      event.EventID,
			Relationship:     "matched deterministic discovery family " + policy.Families[0].ID,
			DiscoveryFamily:  policy.Families[0].ID,
			RelationType:     discoveryRelationLiteralMatch,
			EvidenceEventIDs: []string{event.EventID},
		},
	}
	if err := engine.investigateEvent(context.Background(), todo); err != nil {
		t.Fatalf("investigateEvent() error = %v", err)
	}

	if len(client.tagsAdded) != 0 || len(client.commentsAdded) != 0 || client.bookmarksSet != 0 {
		t.Fatalf("spoofed todo mutated evidence: tags=%#v comments=%#v bookmarks=%d", client.tagsAdded, client.commentsAdded, client.bookmarksSet)
	}
	if len(client.provenance) != 0 {
		t.Fatalf("spoofed todo set provenance: %#v", client.provenance)
	}
	if model.event.Investigation == nil || model.event.Investigation.AnnotationEligible {
		t.Fatalf("spoofed todo was presented as annotation eligible: %#v", model.event.Investigation)
	}
}

func TestDeterministicDiscoveryAdmitsOnlyClassifiedConcreteDescendants(t *testing.T) {
	tests := []struct {
		name             string
		configure        func(root *mcpclient.Event, child *mcpclient.Event)
		wantRelationType string
	}{
		{
			name: "direct reference",
			configure: func(_ *mcpclient.Event, child *mcpclient.Event) {
				child.Direct = true
				child.MatchTypes = []string{"source_reference_target"}
			},
			wantRelationType: scoreShadowRelationDirectReference,
		},
		{
			name: "same object",
			configure: func(root *mcpclient.Event, child *mcpclient.Event) {
				child.ObjectID = root.ObjectID
				child.Entity = root.Entity
			},
			wantRelationType: scoreShadowRelationSameObject,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			policy := discoveryGatePolicy()
			root := discoveryGateEvent("root", `registry:HKCU\\CurrentVersion\\Run\\agent`)
			child := discoveryGateEvent("child", `registry:HKCU\\CurrentVersion\\Run\\child`)
			test.configure(&root, &child)
			client := &discoveryGateMutationClient{events: map[string]mcpclient.Event{root.EventID: root, child.EventID: child}}
			engine := newDeterministicDiscoveryTestEngine(client, discoveryGateModel(), policy)
			engine.cacheEvent(root)
			if !engine.queueDeterministicDiscoveryRoot(root, policy.Families[0], policy.Families[0].Queries[0], -1000) {
				t.Fatal("root admission failed")
			}
			parentTodo := engine.state.PopTodo()
			if !engine.queueContextInvestigation(child, -900, 1, root.EventID, parentTodo, "model-provided description must not be authority") {
				t.Fatal("queueContextInvestigation() = false, want concrete classified child")
			}

			childTodo := engine.state.PopTodo()
			if childTodo == nil || childTodo.EventID != child.EventID {
				t.Fatalf("child todo = %#v", childTodo)
			}
			admission, allowed, reason := engine.discoveryAnnotationAllowed(&child)
			if !allowed {
				t.Fatalf("discoveryAnnotationAllowed() = false (%s)", reason)
			}
			if admission.Root || admission.SeedEventID != root.EventID || admission.ParentEventID != root.EventID ||
				admission.Family != policy.Families[0].ID || admission.RelationType != test.wantRelationType {
				t.Fatalf("child admission = %#v", admission)
			}
			if !sameCanonicalEventIDSet(admission.EvidenceEventIDs, []string{root.EventID, child.EventID}) {
				t.Fatalf("child evidence IDs = %#v", admission.EvidenceEventIDs)
			}
		})
	}
}

func TestDeterministicDiscoveryRejectsTemporalModelMentionAndUnclassifiedLink(t *testing.T) {
	tests := []struct {
		name      string
		configure func(root *mcpclient.Event, child *mcpclient.Event)
	}{
		{
			name: "temporal candidate explicitly mentioned by model",
			configure: func(root *mcpclient.Event, child *mcpclient.Event) {
				root.TimeKind, root.TsPrecision = "MODIFIED", "second"
				root.Timestamp = time.Date(2026, 8, 24, 9, 0, 0, 0, time.UTC)
				child.TimeKind, child.TsPrecision = "MODIFIED", "second"
				child.Timestamp = root.Timestamp.Add(time.Minute)
			},
		},
		{
			name: "directly linked but outside configured family",
			configure: func(_ *mcpclient.Event, child *mcpclient.Event) {
				child.Direct = true
				child.MatchTypes = []string{"source_reference_target"}
				child.ObjectID = `file:C:\Windows\Temp\unrelated.exe`
				child.Entity = `C:\Windows\Temp\unrelated.exe`
				child.Title = "Unrelated executable"
				child.RawObject = `{"path":"C:\\Windows\\Temp\\unrelated.exe"}`
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			policy := discoveryGatePolicy()
			root := discoveryGateEvent("root", `registry:HKCU\\CurrentVersion\\Run\\agent`)
			child := discoveryGateEvent("child", `registry:HKCU\\CurrentVersion\\Run\\child`)
			test.configure(&root, &child)
			client := &discoveryGateMutationClient{events: map[string]mcpclient.Event{root.EventID: root, child.EventID: child}}
			engine := newDeterministicDiscoveryTestEngine(client, discoveryGateModel(), policy)
			engine.cacheEvent(root)
			if !engine.queueDeterministicDiscoveryRoot(root, policy.Families[0], policy.Families[0].Queries[0], -1000) {
				t.Fatal("root admission failed")
			}
			parentTodo := engine.state.PopTodo()
			if engine.queueContextInvestigation(child, -900, 1, root.EventID, parentTodo, "the model explicitly requested this event") {
				t.Fatal("queueContextInvestigation() = true, want rejected child")
			}
			if queued := engine.state.GetQueuedEvent(child.EventID); queued != nil {
				t.Fatalf("rejected child was queued: %#v", queued)
			}
			if admission, ok := engine.discoveryAdmissionFor(child.EventID); ok {
				t.Fatalf("rejected child received admission: %#v", admission)
			}
		})
	}
}

func TestDeterministicDiscoveryUnadmittedParentCannotLaunderRootLineage(t *testing.T) {
	policy := discoveryGatePolicy()
	root := discoveryGateEvent("root", `registry:HKCU\\CurrentVersion\\Run\\agent`)
	middle := discoveryGateEvent("middle", root.ObjectID)
	child := discoveryGateEvent("child", root.ObjectID)
	child.Direct = true
	child.MatchTypes = []string{"source_reference_target"}
	client := &discoveryGateMutationClient{events: map[string]mcpclient.Event{
		root.EventID: root, middle.EventID: middle, child.EventID: child,
	}}
	engine := newDeterministicDiscoveryTestEngine(client, discoveryGateModel(), policy)
	engine.cacheEvent(root)
	engine.cacheEvent(middle)
	if !engine.queueDeterministicDiscoveryRoot(root, policy.Families[0], policy.Families[0].Queries[0], -1000) {
		t.Fatal("root admission failed")
	}
	_ = engine.state.PopTodo()

	forgedParentTodo := &TodoItem{
		EventID: middle.EventID,
		Lineage: Lineage{
			SeedEventID:      root.EventID,
			ParentEventID:    root.EventID,
			DiscoveryFamily:  policy.Families[0].ID,
			RelationType:     scoreShadowRelationSameObject,
			EvidenceEventIDs: []string{root.EventID, middle.EventID},
		},
	}
	if engine.queueContextInvestigation(child, -900, 2, middle.EventID, forgedParentTodo, "same object as admitted root") {
		t.Fatal("unadmitted immediate parent laundered root admission")
	}
	if admission, ok := engine.discoveryAdmissionFor(child.EventID); ok {
		t.Fatalf("laundered child received admission: %#v", admission)
	}
}

func TestOrdinaryScenarioMutationRemainsAvailableWithoutDeterministicDiscovery(t *testing.T) {
	event := mcpclient.Event{
		EventID: "ordinary", ObjectType: "file", ObjectID: "file:/tmp/example",
		Title: "Ordinary finding", TimeKind: "UNTIMED", TsPrecision: "none",
	}
	client := &discoveryGateMutationClient{events: map[string]mcpclient.Event{event.EventID: event}}
	model := discoveryGateModel()
	engine := newDeterministicDiscoveryTestEngine(client, model, nil)
	engine.scenario = &scenario.Scenario{ID: "ordinary", Mission: "Review findings"}
	engine.state = NewInvestigationState("ordinary-run", "ordinary", "Review findings", nil)

	if err := engine.investigateEvent(context.Background(), &TodoItem{
		ID: "ordinary-todo", Type: "investigate", EventID: event.EventID,
	}); err != nil {
		t.Fatalf("investigateEvent() error = %v", err)
	}
	if len(client.tagsAdded) != 1 || client.tagsAdded[0] != "ordinary:persistence" {
		t.Fatalf("ordinary scenario tags = %#v, want mutation preserved", client.tagsAdded)
	}
	if len(client.provenance) != 1 || client.provenance[0].RunID != "ordinary-run" || client.provenance[0].ScenarioID != "ordinary" {
		t.Fatalf("ordinary scenario provenance = %#v", client.provenance)
	}
	if model.event.Investigation == nil || model.event.Investigation.DeterministicDiscovery || model.event.Investigation.AnnotationEligible {
		t.Fatalf("ordinary scenario received discovery restrictions: %#v", model.event.Investigation)
	}
}
