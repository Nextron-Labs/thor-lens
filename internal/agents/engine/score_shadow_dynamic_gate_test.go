package engine

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

func TestScoreShadowRootSeedRequiresRegisteredHighScoreRootShape(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	event := &mcpclient.Event{EventID: "harvested-root", Score: 84}
	todo := &TodoItem{
		Type: "investigate", EventID: event.EventID, Depth: 0,
		Lineage: Lineage{SeedEventID: event.EventID},
	}

	if engine.isScoreShadowRootSeed(todo, event) {
		t.Fatal("unregistered self-root bypassed the score-shadow child gate")
	}
	engine.state.RegisterScoreShadowRootSeed(event.EventID)
	if !engine.isScoreShadowRootSeed(todo, event) {
		t.Fatal("registered high-score root with exact root shape was rejected")
	}

	tests := []struct {
		name  string
		todo  TodoItem
		event mcpclient.Event
	}{
		{name: "non-zero depth", todo: TodoItem{Type: "investigate", EventID: event.EventID, Lineage: Lineage{SeedEventID: event.EventID}, Depth: 1}, event: *event},
		{name: "parent present", todo: TodoItem{Type: "investigate", EventID: event.EventID, Lineage: Lineage{SeedEventID: event.EventID, ParentEventID: "parent"}}, event: *event},
		{name: "todo event mismatch", todo: TodoItem{Type: "investigate", EventID: "other", Lineage: Lineage{SeedEventID: event.EventID}}, event: *event},
		{name: "seed mismatch", todo: TodoItem{Type: "investigate", EventID: event.EventID, Lineage: Lineage{SeedEventID: "other"}}, event: *event},
		{name: "below seed threshold", todo: *todo, event: mcpclient.Event{EventID: event.EventID, Score: 59}},
		{name: "invalid score", todo: *todo, event: mcpclient.Event{EventID: event.EventID, Score: math.NaN()}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if engine.isScoreShadowRootSeed(&test.todo, &test.event) {
				t.Fatal("invalid root shape bypassed the score-shadow child gate")
			}
		})
	}
}

func TestInitialHighScoreHarvestRegistersOnlyThresholdRoots(t *testing.T) {
	client := &scoreShadowForensicClient{highScoreEvents: []mcpclient.Event{
		{EventID: "high-root", ObjectID: "high-root", Score: 84},
		{EventID: "low-self-root", ObjectID: "low-self-root", Score: 0},
	}}
	engine := newScoreShadowTestEngine(client)
	if err := engine.executeQuery(context.Background(), &TodoItem{
		ID: "seed-harvest", Type: "query", Source: "mission",
		Metadata: map[string]interface{}{"query": "get_high_score_events(min_score=60, limit=100)"},
	}); err != nil {
		t.Fatalf("executeQuery() error = %v", err)
	}
	if !engine.state.IsScoreShadowRootSeedRegistered("high-root") {
		t.Fatal("admitted high-score root was not registered")
	}
	if engine.state.IsScoreShadowRootSeedRegistered("low-self-root") {
		t.Fatal("below-threshold result was registered as a trusted root")
	}

	queued := make(map[string]*TodoItem)
	for item := engine.state.PopTodo(); item != nil; item = engine.state.PopTodo() {
		queued[item.EventID] = item
	}
	if !engine.isScoreShadowRootSeed(queued["high-root"], &client.highScoreEvents[0]) {
		t.Fatal("harvested high-score todo was not recognized as its registered root")
	}
	if engine.isScoreShadowRootSeed(queued["low-self-root"], &client.highScoreEvents[1]) {
		t.Fatal("low-score self-root escaped the score-shadow child path")
	}
}

func TestScoreShadowDynamicFollowUpFamilyRequiresVerifiedProof(t *testing.T) {
	seed := mcpclient.Event{EventID: "seed", Entity: "C:/attack/tool.exe", Score: 84}
	client := &scoreShadowForensicClient{searchResults: []mcpclient.Event{
		{EventID: "verified-child", Entity: seed.Entity, Score: 0},
		{EventID: "unverified-child", Entity: "C:/Windows/System32/notepad.exe", Score: 0},
	}}
	engine := newScoreShadowTestEngine(client)
	engine.cacheEvent(seed)
	if err := engine.executeQuery(context.Background(), &TodoItem{
		ID: "follow-up", Type: "query", Source: "follow-up:seed", Depth: 1,
		Lineage: Lineage{SeedEventID: seed.EventID, ParentEventID: seed.EventID, CandidateFamily: "configured-family"},
		Metadata: map[string]interface{}{"tool_request": llm.ToolRequest{
			Tool: "search_events", Arguments: map[string]interface{}{"query": "tool.exe", "max_score": 20},
		}},
	}); err != nil {
		t.Fatalf("executeQuery() error = %v", err)
	}

	queued := make(map[string]*TodoItem)
	for item := engine.state.PopTodo(); item != nil; item = engine.state.PopTodo() {
		queued[item.EventID] = item
	}
	verified := queued["verified-child"]
	if verified == nil || verified.CandidateFamily != scoreShadowDynamicFamily || !isVerifiedScoreShadowRelation(verified.RelationType) {
		t.Fatalf("verified dynamic child = %#v, want family %q and verified relation", verified, scoreShadowDynamicFamily)
	}
	unverified := queued["unverified-child"]
	if unverified == nil || unverified.CandidateFamily != "" || isVerifiedScoreShadowRelation(unverified.RelationType) {
		t.Fatalf("unverified dynamic child = %#v, want empty family and gated relation", unverified)
	}
}

func TestScoreShadowModelFollowUpDoesNotPropagateUnverifiedFamily(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	engine.queueModelFollowUps(
		&TodoItem{
			ID: "unverified-parent", Type: "investigate", EventID: "parent", Depth: 1,
			Lineage: Lineage{
				SeedEventID: "seed", ParentEventID: "seed", CandidateFamily: "must-not-leak",
				RelationType: scoreShadowRelationTemporal,
			},
		},
		&mcpclient.Event{EventID: "parent", Score: 0},
		&llm.Analysis{Severity: "high", FollowUpRequests: []llm.ToolRequest{{
			Tool: "search_events", Arguments: map[string]interface{}{"query": "exact-pivot.exe"},
		}}},
		&llm.ActionPlan{},
	)
	queued := engine.state.PopTodo()
	if queued == nil || queued.CandidateFamily != "" {
		t.Fatalf("unverified follow-up = %#v, want empty candidate family", queued)
	}
}

func TestScoreShadowDynamicContextPromotionFamilyRequiresVerifiedProof(t *testing.T) {
	primary := &mcpclient.Event{EventID: "seed", Entity: "C:/attack/tool.exe", Score: 84}
	verified := mcpclient.Event{EventID: "context-child", Entity: primary.Entity, Score: 0}
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	engine.cacheEvent(*primary)
	engine.promoteContextEvents(
		&TodoItem{ID: "seed-todo", Type: "investigate", EventID: primary.EventID, Lineage: Lineage{SeedEventID: primary.EventID}},
		primary,
		[]mcpclient.Event{verified},
		[]llm.EventData{{EventID: verified.EventID}},
		&llm.Analysis{},
		&llm.ActionPlan{},
	)
	queued := engine.state.PopTodo()
	if queued == nil || queued.EventID != verified.EventID || queued.CandidateFamily != scoreShadowDynamicFamily || !isVerifiedScoreShadowRelation(queued.RelationType) {
		t.Fatalf("verified context promotion = %#v, want dynamic-pivot family with verified proof", queued)
	}

	timestamp := time.Date(2026, 8, 3, 20, 48, 41, 0, time.UTC)
	primary = &mcpclient.Event{
		EventID: "temporal-seed", Entity: "C:/attack/seed.exe", Score: 84,
		Timestamp: timestamp, TimeKind: "CREATED", TsPrecision: "second",
	}
	temporal := mcpclient.Event{
		EventID: "temporal-child", Entity: "C:/Windows/System32/notepad.exe", Score: 0,
		Timestamp: timestamp.Add(time.Second), TimeKind: "CREATED", TsPrecision: "second",
	}
	engine = newScoreShadowTestEngine(&scoreShadowForensicClient{})
	engine.cacheEvent(*primary)
	engine.promoteContextEvents(
		&TodoItem{ID: "seed-todo", Type: "investigate", EventID: primary.EventID, Lineage: Lineage{SeedEventID: primary.EventID}},
		primary,
		[]mcpclient.Event{temporal},
		[]llm.EventData{{EventID: temporal.EventID}},
		&llm.Analysis{RelatedFindings: []string{"Inspect exact event temporal-child"}},
		&llm.ActionPlan{},
	)
	queued = engine.state.PopTodo()
	if queued == nil || queued.EventID != temporal.EventID || queued.CandidateFamily != "" || isVerifiedScoreShadowRelation(queued.RelationType) {
		t.Fatalf("temporal-only context promotion = %#v, want empty family and gated relation", queued)
	}
}

func TestScoreShadowLineagePromotionStrengthIgnoresQueuePosition(t *testing.T) {
	queued := &TodoItem{
		Priority: 50, Depth: 4,
		Lineage: Lineage{
			SeedEventID: "seed", ParentEventID: "parent",
			Relationship: "same specific entity as seed", RelationType: scoreShadowRelationSameEntity,
			EvidenceEventIDs: []string{"seed", "parent", "child"},
		},
	}
	candidate := *queued
	candidate.Priority = -100
	candidate.Depth = 1
	if scoreShadowLineagePromotionIsStronger(queued, candidate) {
		t.Fatal("priority/depth improvement was treated as stronger lineage")
	}

	candidate.EvidenceEventIDs = []string{"CHILD", "seed", "parent", "corroborating-event"}
	if !scoreShadowLineagePromotionIsStronger(queued, candidate) {
		t.Fatal("strict evidence superset for the same relation was not stronger")
	}
	candidate.EvidenceEventIDs = []string{"seed", "child", "different-parent", "corroborating-event"}
	if scoreShadowLineagePromotionIsStronger(queued, candidate) {
		t.Fatal("different evidence set was mistaken for a strict superset")
	}

	weak := *queued
	weak.Relationship = "same entity relationship requires verification"
	candidate = weak
	candidate.Relationship = "same specific entity as seed"
	if !scoreShadowLineagePromotionIsStronger(&weak, candidate) {
		t.Fatal("removing a weak reason for the same relation was not stronger")
	}

	candidate = *queued
	candidate.RelationType = scoreShadowRelationSameObject
	if !scoreShadowLineagePromotionIsStronger(queued, candidate) {
		t.Fatal("higher engine relation strength was not stronger")
	}
}

func TestScoreShadowQueuePriorityPromotionPreservesExistingProof(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	queued := TodoItem{
		Type: "investigate", EventID: "shared-child", Priority: 50, Depth: 3,
		Lineage: Lineage{
			SeedEventID: "seed-a", ParentEventID: "parent-a",
			Relationship: "direct event reference", CandidateFamily: "harvest-family",
			RelationType:     scoreShadowRelationDirectReference,
			EvidenceEventIDs: []string{"seed-a", "parent-a", "shared-child"},
		},
	}
	if !engine.addTodo(queued) {
		t.Fatal("failed to queue initial child")
	}
	engine.cacheEvent(mcpclient.Event{EventID: "seed-b", Entity: "C:/different/seed.exe", Score: 84})
	engine.cacheEvent(mcpclient.Event{EventID: "parent-b", Entity: "C:/different/parent.exe", Score: 84})
	if !engine.queueContextInvestigation(
		mcpclient.Event{EventID: queued.EventID, Entity: "C:/unrelated/child.exe", Score: 0},
		1, 1, "parent-b", &TodoItem{Lineage: Lineage{SeedEventID: "seed-b", CandidateFamily: "unverified-family"}},
		"temporal candidate; relationship requires verification",
	) {
		t.Fatal("more urgent queue position was not promoted")
	}

	got := engine.state.GetQueuedEvent(queued.EventID)
	if got == nil || got.Priority != 1 || got.Depth != queued.Depth {
		t.Fatalf("queue position = %#v, want priority 1 with retained proof depth %d", got, queued.Depth)
	}
	if got.SeedEventID != queued.SeedEventID || got.ParentEventID != queued.ParentEventID ||
		got.Relationship != queued.Relationship || got.CandidateFamily != queued.CandidateFamily ||
		got.RelationType != queued.RelationType || !sameCanonicalEventIDSet(got.EvidenceEventIDs, queued.EvidenceEventIDs) {
		t.Fatalf("queue-only promotion replaced existing proof: got %#v want %#v", got, queued)
	}
}

func TestScoreShadowQueuedRootCannotPreemptRemainingCandidateHarvest(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	root := TodoItem{
		Type: "investigate", EventID: "related-root", Priority: 7, Depth: 0,
		Source:  "query",
		Lineage: Lineage{SeedEventID: "related-root"},
	}
	engine.state.RegisterScoreShadowRootSeed(root.EventID)
	if !engine.addTodo(root) {
		t.Fatal("failed to queue root seed")
	}
	if !engine.addTodo(TodoItem{
		Type: "investigate", EventID: "remaining-harvest", Priority: scoreShadowHarvestPriorityBase + 2,
		Depth: 1, Source: "candidate_harvest:payload",
		Lineage: Lineage{
			SeedEventID: "seed", ParentEventID: "seed",
			CandidateFamily: "payload",
		},
	}) {
		t.Fatal("failed to queue remaining harvested candidate")
	}

	parentTodo := &TodoItem{
		Type: "investigate", EventID: "harvested-parent",
		Lineage:  Lineage{SeedEventID: "seed"},
		Priority: scoreShadowHarvestPriorityBase, Depth: 1,
	}
	parent := &mcpclient.Event{EventID: parentTodo.EventID, Entity: "C:/shared/tool.exe", Score: 0}
	rootEvent := mcpclient.Event{EventID: root.EventID, Entity: parent.Entity, Score: 84}
	engine.cacheEvent(*parent)
	engine.promoteContextEvents(
		parentTodo, parent,
		[]mcpclient.Event{rootEvent},
		[]llm.EventData{{EventID: rootEvent.EventID}},
		&llm.Analysis{}, &llm.ActionPlan{},
	)

	queuedRoot := engine.state.GetQueuedEvent(root.EventID)
	if queuedRoot == nil || queuedRoot.Priority != scoreShadowRootPriorityFloor {
		t.Fatalf("queued root priority = %#v, want %d", queuedRoot, scoreShadowRootPriorityFloor)
	}
	if queuedRoot.SeedEventID != root.EventID || queuedRoot.Depth != root.Depth {
		t.Fatalf("queued root lineage changed: got %#v want self-root depth %d", queuedRoot, root.Depth)
	}
	if next := engine.state.PopTodo(); next == nil || next.EventID != "remaining-harvest" {
		t.Fatalf("next todo = %#v, want remaining harvested candidate before root", next)
	}
}
