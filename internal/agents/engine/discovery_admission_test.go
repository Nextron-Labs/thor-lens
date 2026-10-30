package engine

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// These tests pin the admission rules of deterministic discovery: which roots
// and descendants the engine admits, which admission it keeps for an event,
// and when an admitted event may be annotated. The context-admission tests at
// the end pin the refusals of queueContextInvestigation.

// twoFamilyDiscoveryPolicy adds a scheduled-task family to discoveryGatePolicy,
// so a descendant can match a configured family other than its parent's.
func twoFamilyDiscoveryPolicy() *scenario.DeterministicDiscoveryConfig {
	policy := discoveryGatePolicy()
	policy.Families = append(policy.Families, scenario.DeterministicDiscoveryFamily{
		ID:          "scheduled_tasks",
		Quota:       10,
		Queries:     []scenario.DeterministicDiscoveryQuery{{Text: `System32\Tasks`, ObjectType: "file"}},
		MatchTerms:  []string{`Windows\System32\Tasks`},
		ObjectTypes: []string{"file"},
	})
	return policy
}

func discoveryRootEvent() mcpclient.Event {
	return discoveryGateEvent("root", `registry:HKCU\\CurrentVersion\\Run\\agent`)
}

func TestDeterministicDiscoveryRootNeedsAConfiguredFamilyQueryAndMatch(t *testing.T) {
	tests := []struct {
		name   string
		noPlan bool
		change func(engine *Engine, event *mcpclient.Event, family *scenario.DeterministicDiscoveryFamily, query *scenario.DeterministicDiscoveryQuery)
		want   bool
	}{
		{name: "configured family, query and match", want: true},
		{
			name: "family and query differ only in case and padding",
			change: func(_ *Engine, _ *mcpclient.Event, family *scenario.DeterministicDiscoveryFamily, query *scenario.DeterministicDiscoveryQuery) {
				family.ID = " Registry_Run_Keys "
				query.Text = "  " + query.Text + " "
				query.ObjectType = "Registry Value"
			},
			want: true,
		},
		{name: "no deterministic discovery", noPlan: true},
		{name: "event without an ID", change: func(_ *Engine, event *mcpclient.Event, _ *scenario.DeterministicDiscoveryFamily, _ *scenario.DeterministicDiscoveryQuery) {
			event.EventID = ""
		}},
		{name: "family that is not configured", change: func(_ *Engine, _ *mcpclient.Event, family *scenario.DeterministicDiscoveryFamily, _ *scenario.DeterministicDiscoveryQuery) {
			family.ID = "scheduled_tasks"
		}},
		{name: "query that is not configured", change: func(_ *Engine, _ *mcpclient.Event, _ *scenario.DeterministicDiscoveryFamily, query *scenario.DeterministicDiscoveryQuery) {
			query.Text = `CurrentVersion\RunOnce`
		}},
		{name: "query for another object type", change: func(_ *Engine, _ *mcpclient.Event, _ *scenario.DeterministicDiscoveryFamily, query *scenario.DeterministicDiscoveryQuery) {
			query.ObjectType = "file"
		}},
		{name: "event of another module", change: func(_ *Engine, event *mcpclient.Event, _ *scenario.DeterministicDiscoveryFamily, _ *scenario.DeterministicDiscoveryQuery) {
			event.Module = "Filescan"
		}},
		{name: "event of another object type", change: func(_ *Engine, event *mcpclient.Event, _ *scenario.DeterministicDiscoveryFamily, _ *scenario.DeterministicDiscoveryQuery) {
			event.ObjectType = "file"
		}},
		{name: "event without a match term", change: func(_ *Engine, event *mcpclient.Event, _ *scenario.DeterministicDiscoveryFamily, _ *scenario.DeterministicDiscoveryQuery) {
			event.ObjectID, event.Entity, event.Title = "registry:HKCU\\Environment\\Path", "Path", "Environment value"
			event.RawObject = `{"key":"HKCU\\Environment","value":"Path"}`
		}},
		{name: "event processed already", change: func(engine *Engine, event *mcpclient.Event, _ *scenario.DeterministicDiscoveryFamily, _ *scenario.DeterministicDiscoveryQuery) {
			engine.state.MarkEventProcessed(event.EventID)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			policy := discoveryGatePolicy()
			if tt.noPlan {
				policy = nil
			}
			engine := newDeterministicDiscoveryTestEngine(&discoveryGateMutationClient{}, discoveryGateModel(), policy)
			event := discoveryRootEvent()
			family := discoveryGatePolicy().Families[0]
			query := family.Queries[0]
			if tt.change != nil {
				tt.change(engine, &event, &family, &query)
			}

			if got := engine.queueDeterministicDiscoveryRoot(event, family, query, -1000); got != tt.want {
				t.Fatalf("queueDeterministicDiscoveryRoot() = %t, want %t", got, tt.want)
			}
			admission, admitted := engine.discoveryAdmissionFor("root")
			queued := engine.state.PopTodo()
			if !tt.want {
				if admitted || queued != nil {
					t.Fatalf("refused root left admission %+v (%t) and todo %+v", admission, admitted, queued)
				}
				return
			}
			want := discoveryAdmission{
				Root: true, Family: "registry_run_keys", SeedEventID: "root",
				Relationship:     `matched deterministic discovery family registry_run_keys via literal query "CurrentVersion\\Run"`,
				RelationType:     discoveryRelationLiteralMatch,
				EvidenceEventIDs: []string{"root"},
				Strength:         1000,
			}
			if !admitted || !reflect.DeepEqual(admission, want) {
				t.Fatalf("admission = %+v (%t), want %+v", admission, admitted, want)
			}
			if queued == nil || queued.EventID != "root" || queued.Priority != -1000 ||
				queued.Source != "deterministic_discovery:registry_run_keys" || !reflect.DeepEqual(queued.Lineage, want.lineage()) {
				t.Fatalf("queued root = %+v, want the admission's lineage", queued)
			}
		})
	}
}

func TestDeterministicDiscoveryDescendantAdmission(t *testing.T) {
	root := discoveryRootEvent()
	task := mcpclient.Event{
		EventID: "task", ObjectID: `file:C:\Windows\System32\Tasks\Updater`, ObjectType: "file",
		Title: "Scheduled task file", Hostname: "HOST-A", ScanID: "scan-a",
		Direct: true, MatchTypes: []string{"source_reference_target"},
	}
	tests := []struct {
		name       string
		parent     mcpclient.Event
		candidate  func() *mcpclient.Event
		wantFamily string
		wantType   string
	}{
		{
			name:   "same object in the parent's family",
			parent: root,
			candidate: func() *mcpclient.Event {
				child := discoveryGateEvent("child", root.ObjectID)
				return &child
			},
			wantFamily: "registry_run_keys", wantType: scoreShadowRelationSameObject,
		},
		{
			name:       "direct reference to an event of another configured family",
			parent:     root,
			candidate:  func() *mcpclient.Event { child := task; return &child },
			wantFamily: "scheduled_tasks", wantType: scoreShadowRelationDirectReference,
		},
		{
			name:   "direct reference to an event of no configured family",
			parent: root,
			candidate: func() *mcpclient.Event {
				child := task
				child.ObjectID = `file:C:\Users\Public\notes.txt`
				return &child
			},
		},
		{name: "no candidate", parent: root, candidate: func() *mcpclient.Event { return nil }},
		{name: "candidate without an ID", parent: root, candidate: func() *mcpclient.Event {
			child := discoveryGateEvent("", root.ObjectID)
			return &child
		}},
		{name: "the parent itself", parent: root, candidate: func() *mcpclient.Event {
			child := discoveryGateEvent("ROOT", root.ObjectID)
			return &child
		}},
		{name: "parent that is not admitted", parent: discoveryGateEvent("other", root.ObjectID), candidate: func() *mcpclient.Event {
			child := discoveryGateEvent("child", root.ObjectID)
			return &child
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			policy := twoFamilyDiscoveryPolicy()
			engine := newDeterministicDiscoveryTestEngine(&discoveryGateMutationClient{}, discoveryGateModel(), policy)
			if !engine.queueDeterministicDiscoveryRoot(root, policy.Families[0], policy.Families[0].Queries[0], -1000) {
				t.Fatal("root admission failed")
			}
			parent := tt.parent
			candidate := tt.candidate()

			admission, admitted := engine.buildDeterministicDiscoveryDescendantAdmission(&parent, candidate)
			if tt.wantFamily == "" {
				if admitted {
					t.Fatalf("admission = %+v, want the candidate refused", admission)
				}
				return
			}
			if !admitted || admission.Root || admission.Family != tt.wantFamily || admission.RelationType != tt.wantType ||
				admission.SeedEventID != root.EventID || admission.ParentEventID != root.EventID ||
				!reflect.DeepEqual(admission.EvidenceEventIDs, canonicalEvidenceEventIDs(root.EventID, candidate.EventID)) {
				t.Fatalf("admission = %+v (%t), want family %s by %s from root", admission, admitted, tt.wantFamily, tt.wantType)
			}
		})
	}
}

func TestStoreDiscoveryAdmissionKeepsTheRootAndTheStrongestProof(t *testing.T) {
	policy := discoveryGatePolicy()
	engine := newDeterministicDiscoveryTestEngine(&discoveryGateMutationClient{}, discoveryGateModel(), policy)
	root := discoveryRootEvent()
	if !engine.queueDeterministicDiscoveryRoot(root, policy.Families[0], policy.Families[0].Queries[0], -1000) {
		t.Fatal("root admission failed")
	}
	descendant := func(relationship string, strength int) discoveryAdmission {
		return discoveryAdmission{
			Family: "registry_run_keys", SeedEventID: "root", ParentEventID: "root", Relationship: relationship,
			RelationType: scoreShadowRelationSameObject, EvidenceEventIDs: []string{"child", "root"}, Strength: strength,
		}
	}
	relationship := func(eventID string) string {
		admission, _ := engine.discoveryAdmissionFor(eventID)
		return admission.Relationship
	}

	weak := descendant("weak", 10)
	engine.storeDiscoveryAdmission(" Child ", weak)
	weak.EvidenceEventIDs[0] = "changed by the caller"
	if admission, ok := engine.discoveryAdmissionFor("child"); !ok || admission.Relationship != "weak" ||
		!reflect.DeepEqual(admission.EvidenceEventIDs, []string{"child", "root"}) {
		t.Fatalf("stored admission = %+v (%t), want the weak proof keyed by the trimmed lower-case ID with its own evidence", admission, ok)
	}
	engine.storeDiscoveryAdmission("child", descendant("stronger", 20))
	engine.storeDiscoveryAdmission("CHILD", descendant("equal", 20))
	engine.storeDiscoveryAdmission("child", descendant("weaker", 5))
	if got := relationship("child"); got != "stronger" {
		t.Fatalf("admission kept = %q, want the first strongest proof", got)
	}

	engine.storeDiscoveryAdmission("root", descendant("stronger than the root", 5000))
	if admission, _ := engine.discoveryAdmissionFor("root"); !admission.Root {
		t.Fatalf("root admission = %+v, want the root kept", admission)
	}
	engine.storeDiscoveryAdmission("  ", descendant("blank", 30))
	if _, ok := engine.discoveryAdmissions[""]; ok || len(engine.discoveryAdmissions) != 2 {
		t.Fatalf("admissions = %v, want only root and child", engine.discoveryAdmissions)
	}
}

func TestDiscoveryAnnotationAllowedNeedsAnIntactAdmission(t *testing.T) {
	root := discoveryRootEvent()
	child := discoveryGateEvent("child", root.ObjectID)
	descendant := discoveryAdmission{
		Family: "registry_run_keys", SeedEventID: "root", ParentEventID: "root",
		RelationType: scoreShadowRelationSameObject, EvidenceEventIDs: []string{"child", "root"}, Strength: 500,
	}
	tests := []struct {
		name       string
		noPlan     bool
		event      *mcpclient.Event
		admission  func(admissions map[string]discoveryAdmission)
		wantReason string
	}{
		{name: "ordinary scenario", noPlan: true, event: &child},
		{name: "admitted root", event: &root},
		{name: "admitted descendant", event: &child, admission: func(admissions map[string]discoveryAdmission) {
			admissions["child"] = descendant
		}},
		{name: "no event", wantReason: "the event is unavailable"},
		{name: "event without an admission", event: &child, wantReason: "the event was not admitted by deterministic discovery"},
		{name: "hydrated event that no longer matches its family", event: func() *mcpclient.Event {
			changed := root
			changed.Module = "Filescan"
			return &changed
		}(), wantReason: "the hydrated event does not match its configured persistence family"},
		{name: "family that is no longer configured", event: &child, admission: func(admissions map[string]discoveryAdmission) {
			removed := descendant
			removed.Family = "removed_family"
			admissions["child"] = removed
		}, wantReason: "the hydrated event does not match its configured persistence family"},
		{name: "root with a parent", event: &root, admission: func(admissions map[string]discoveryAdmission) {
			tampered := admissions["root"]
			tampered.ParentEventID = "other"
			admissions["root"] = tampered
		}, wantReason: "the discovery root has invalid engine lineage"},
		{name: "root seeded by another event", event: &root, admission: func(admissions map[string]discoveryAdmission) {
			tampered := admissions["root"]
			tampered.SeedEventID = "other"
			admissions["root"] = tampered
		}, wantReason: "the discovery root has invalid engine lineage"},
		{name: "root of another relation", event: &root, admission: func(admissions map[string]discoveryAdmission) {
			tampered := admissions["root"]
			tampered.RelationType = scoreShadowRelationSameObject
			admissions["root"] = tampered
		}, wantReason: "the discovery root has invalid engine lineage"},
		{name: "descendant without a parent", event: &child, admission: func(admissions map[string]discoveryAdmission) {
			orphan := descendant
			orphan.ParentEventID = ""
			admissions["child"] = orphan
		}, wantReason: "the related event lacks a concrete engine-verified lineage"},
		{name: "descendant related only in time", event: &child, admission: func(admissions map[string]discoveryAdmission) {
			temporal := descendant
			temporal.RelationType = scoreShadowRelationTemporal
			admissions["child"] = temporal
		}, wantReason: "the related event lacks a concrete engine-verified lineage"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			policy := discoveryGatePolicy()
			if tt.noPlan {
				policy = nil
			}
			engine := newDeterministicDiscoveryTestEngine(&discoveryGateMutationClient{}, discoveryGateModel(), policy)
			if !tt.noPlan && !engine.queueDeterministicDiscoveryRoot(root, policy.Families[0], policy.Families[0].Queries[0], -1000) {
				t.Fatal("root admission failed")
			}
			if tt.admission != nil {
				tt.admission(engine.discoveryAdmissions)
			}

			admission, allowed, reason := engine.discoveryAnnotationAllowed(tt.event)
			if allowed != (tt.wantReason == "") || reason != tt.wantReason {
				t.Fatalf("discoveryAnnotationAllowed() = %t, %q; want %t, %q", allowed, reason, tt.wantReason == "", tt.wantReason)
			}
			if !allowed && !reflect.DeepEqual(admission, discoveryAdmission{}) {
				t.Fatalf("refused annotation returned admission %+v", admission)
			}
			if tt.noPlan && !reflect.DeepEqual(admission, discoveryAdmission{}) {
				t.Fatalf("ordinary scenario returned admission %+v, want none", admission)
			}
		})
	}
}

func TestQueueContextInvestigationRefusals(t *testing.T) {
	root := discoveryRootEvent()
	child := discoveryGateEvent("child", root.ObjectID)
	newDiscoveryEngine := func(t *testing.T) (*Engine, *TodoItem) {
		t.Helper()
		policy := discoveryGatePolicy()
		engine := newDeterministicDiscoveryTestEngine(&discoveryGateMutationClient{}, discoveryGateModel(), policy)
		engine.cacheEvent(root)
		if !engine.queueDeterministicDiscoveryRoot(root, policy.Families[0], policy.Families[0].Queries[0], -1000) {
			t.Fatal("root admission failed")
		}
		return engine, engine.state.PopTodo()
	}

	t.Run("beyond the depth limit", func(t *testing.T) {
		engine := newAssessmentVerdictEngine(&assessmentVerdictClient{}, nil, nil)
		if engine.queueContextInvestigation(child, 10, engine.limits.maxDepth+1, "parent", &TodoItem{}, "related") {
			t.Fatal("queueContextInvestigation() = true, want a child beyond max depth refused")
		}
		if ids := queuedEventIDs(engine); len(ids) != 0 {
			t.Fatalf("queued = %v, want nothing", ids)
		}
	})

	t.Run("event processed already", func(t *testing.T) {
		engine := newAssessmentVerdictEngine(&assessmentVerdictClient{}, nil, nil)
		engine.state.MarkEventProcessed(child.EventID)
		if engine.queueContextInvestigation(child, 10, 1, "parent", &TodoItem{}, "related") {
			t.Fatal("queueContextInvestigation() = true, want a processed event refused")
		}
		if ids := queuedEventIDs(engine); len(ids) != 0 {
			t.Fatalf("queued = %v, want nothing", ids)
		}
	})

	t.Run("discovery parent not cached", func(t *testing.T) {
		engine, parentTodo := newDiscoveryEngine(t)
		delete(engine.eventCache, root.EventID)
		if engine.queueContextInvestigation(child, -900, 1, root.EventID, parentTodo, "related") {
			t.Fatal("queueContextInvestigation() = true, want the child refused without its parent's detail")
		}
		if _, admitted := engine.discoveryAdmissionFor(child.EventID); admitted || engine.state.GetQueuedEvent(child.EventID) != nil {
			t.Fatal("the refused child was admitted or queued")
		}
	})

	t.Run("discovery child queued without an admission", func(t *testing.T) {
		engine, parentTodo := newDiscoveryEngine(t)
		if !engine.addTodo(TodoItem{Type: "investigate", EventID: child.EventID, Priority: 50, Source: "query"}) {
			t.Fatal("ordinary child was not queued")
		}
		if engine.queueContextInvestigation(child, -900, 1, root.EventID, parentTodo, "related") {
			t.Fatal("queueContextInvestigation() = true, want an unadmitted queued child left alone")
		}
		queued := engine.state.GetQueuedEvent(child.EventID)
		if queued == nil || queued.Priority != 50 || queued.Source != "query" || queued.SeedEventID != "" {
			t.Fatalf("queued child = %+v, want it unchanged", queued)
		}
		if _, admitted := engine.discoveryAdmissionFor(child.EventID); admitted {
			t.Fatal("the queued child was admitted")
		}
	})

	t.Run("discovery child queued with an admission", func(t *testing.T) {
		engine, parentTodo := newDiscoveryEngine(t)
		if !engine.queueContextInvestigation(child, -900, 1, root.EventID, parentTodo, "related") {
			t.Fatal("child was not admitted")
		}
		if !engine.queueContextInvestigation(child, -950, 1, root.EventID, parentTodo, "related") {
			t.Fatal("queueContextInvestigation() = false, want the admitted child moved forward")
		}
		if queued := engine.state.GetQueuedEvent(child.EventID); queued == nil || queued.Priority != -950 {
			t.Fatalf("queued child = %+v, want priority -950", queued)
		}
	})

	t.Run("discovery cap", func(t *testing.T) {
		engine, parentTodo := newDiscoveryEngine(t)
		engine.limits.maxTodos = 1 // the root used the only slot
		if engine.queueContextInvestigation(child, -900, 1, root.EventID, parentTodo, "related") {
			t.Fatal("queueContextInvestigation() = true, want the child refused at the discovery cap")
		}
		if _, admitted := engine.discoveryAdmissionFor(child.EventID); admitted {
			t.Fatal("the child kept out by the cap was admitted")
		}
		if refused := engine.state.GetStats().TodosRefused; refused != 1 {
			t.Fatalf("todos refused = %d, want 1", refused)
		}
	})
}

// A stronger lineage from another seed moves a queued child to that seed only
// while the seed has room for another child; otherwise the child keeps its
// branch and reservation and only moves forward in the queue.
func TestCrossSeedPromotionAtTheNewSeedsChildCapOnlyMovesTheChildForward(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	event := mcpclient.Event{EventID: "shared-child", Entity: "C:/attack/shared.exe", Score: 0}
	if !engine.queueContextInvestigation(event, 20, 2, "parent-a", &TodoItem{Lineage: Lineage{SeedEventID: "seed-a"}}, "temporal candidate; relationship requires verification") {
		t.Fatal("initial child was not queued")
	}
	engine.cacheEvent(mcpclient.Event{EventID: "seed-b", Entity: event.Entity, Score: 84})
	engine.cacheEvent(mcpclient.Event{EventID: "parent-b", Entity: event.Entity, Score: 84})
	full := make(map[string]struct{})
	for index := range scoreShadowChildCap(engine.scoreShadowPolicy()) {
		full[fmt.Sprintf("other-child-%d", index)] = struct{}{}
	}
	engine.shadowChildren["seed-b"] = full

	if !engine.queueContextInvestigation(event, -10, 1, "parent-b", &TodoItem{Lineage: Lineage{SeedEventID: "seed-b"}}, "direct/reference relationship to parent event parent-b") {
		t.Fatal("queueContextInvestigation() = false, want the queued child moved forward")
	}
	queued := engine.state.GetQueuedEvent(event.EventID)
	if queued == nil || queued.SeedEventID != "seed-a" || queued.ParentEventID != "parent-a" || queued.Depth != 2 || queued.Priority != -10 {
		t.Fatalf("queued child = %+v, want seed-a/parent-a at depth 2 with priority -10", queued)
	}
	if !strings.HasPrefix(queued.Source, "context:parent-b") {
		t.Fatalf("source = %q, want the context that moved it forward", queued.Source)
	}
	if _, kept := engine.shadowChildren["seed-a"][event.EventID]; !kept {
		t.Fatal("the child lost its reservation under seed-a")
	}
	if got := len(engine.shadowChildren["seed-b"]); got != len(full) {
		t.Fatalf("seed-b reservations = %d, want %d", got, len(full))
	}
}
