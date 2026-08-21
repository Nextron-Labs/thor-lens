package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

func TestValidateMissionPlan(t *testing.T) {
	valid := &llm.MissionPlan{InitialTodos: []llm.TodoData{{
		Type:        "query",
		Description: "Find high-score events",
		Priority:    1,
		Query:       "get_high_score_events(min_score=70, limit=20)",
	}}}
	if err := validateMissionPlan(valid); err != nil {
		t.Fatalf("validateMissionPlan(valid) error = %v", err)
	}

	placeholder := *valid
	placeholder.InitialTodos = append([]llm.TodoData(nil), valid.InitialTodos...)
	placeholder.InitialTodos[0].Query = "search_events(query='{entity}')"
	if err := validateMissionPlan(&placeholder); err == nil {
		t.Fatal("validateMissionPlan() accepted a placeholder query")
	}

	unsupported := *valid
	unsupported.InitialTodos = append([]llm.TodoData(nil), valid.InitialTodos...)
	unsupported.InitialTodos[0].Query = "delete_all_events()"
	if err := validateMissionPlan(&unsupported); err == nil {
		t.Fatal("validateMissionPlan() accepted an unsupported query")
	}
}

func TestValidateMissionPlanDropsUnsupportedInitialFollowups(t *testing.T) {
	plan := &llm.MissionPlan{InitialTodos: []llm.TodoData{
		{
			Type:        "query",
			Description: "Find high-score events",
			Priority:    1,
			Query:       "get_high_score_events(min_score=70, limit=20)",
		},
		{
			Type:        "query",
			Description: "Expand around selected events",
			Priority:    2,
			Query:       "get_events_around_time(event_id=X, window_minutes=5)",
		},
	}}

	if err := validateMissionPlan(plan); err != nil {
		t.Fatalf("validateMissionPlan() rejected mixed initial plan: %v", err)
	}
	if len(plan.InitialTodos) != 1 {
		t.Fatalf("InitialTodos len = %d, want 1", len(plan.InitialTodos))
	}
	if plan.InitialTodos[0].Query != "get_high_score_events(min_score=70, limit=20)" {
		t.Fatalf("remaining query = %q", plan.InitialTodos[0].Query)
	}
}

func TestNormalizeActionRestrictsMutationScope(t *testing.T) {
	if _, err := normalizeAction(llm.Action{
		Type:    "tag",
		EventID: "different-event",
		Value:   "suspicious",
	}, "analyzed-event"); err == nil {
		t.Fatal("normalizeAction() accepted a different event target")
	}

	comment, err := normalizeAction(llm.Action{Type: "comment", Value: "Observed suspicious behavior"}, "analyzed-event")
	if err != nil {
		t.Fatalf("normalizeAction(comment) error = %v", err)
	}
	if !strings.HasPrefix(comment.Value.(string), agentCommentPrefix) {
		t.Fatalf("comment = %q, want AI provenance prefix", comment.Value)
	}

	if _, err := normalizeAction(llm.Action{Type: "bookmark", Value: false}, "analyzed-event"); err == nil {
		t.Fatal("normalizeAction() accepted a false bookmark action")
	}
}

func TestFilterDuplicateAnnotationActionsUsesHumanAndAgentState(t *testing.T) {
	event := &mcpclient.Event{
		Tags:       []mcpclient.Tag{{Name: "suspicious", Category: "human"}},
		Comments:   []mcpclient.Comment{{Comment: "[AI agent] Existing explanation", Category: "agent"}},
		Bookmarked: true,
	}
	actions, skipped := filterDuplicateAnnotationActions([]llm.Action{
		{Type: "tag", Value: "Suspicious"},
		{Type: "comment", Value: "  Existing   explanation "},
		{Type: "bookmark", Value: true},
		{Type: "tag", Value: "needs-review"},
	}, event)
	if skipped != 3 || len(actions) != 1 || actions[0].Value != "needs-review" {
		t.Fatalf("filtered actions = %#v, skipped = %d", actions, skipped)
	}
}

func TestEngineOperationBudgetsDoNotOverrun(t *testing.T) {
	state := NewInvestigationState("run", "scenario", "mission", nil)
	engine := &Engine{state: state}
	engine.limits.maxLLMCalls = 1
	engine.limits.maxActions = 1

	if err := engine.beginLLMCall(); err != nil {
		t.Fatalf("first beginLLMCall() error = %v", err)
	}
	if err := engine.beginLLMCall(); !errors.Is(err, ErrLimitReached) {
		t.Fatalf("second beginLLMCall() error = %v, want ErrLimitReached", err)
	}
	if state.GetStats().LLMCalls != 1 {
		t.Fatalf("LLM calls = %d, want 1", state.GetStats().LLMCalls)
	}

	state.IncrementStat("tags_applied")
	if err := engine.ensureActionBudget(); !errors.Is(err, ErrLimitReached) {
		t.Fatalf("ensureActionBudget() error = %v, want ErrLimitReached", err)
	}
}

func TestInvestigationStateDeduplicatesAndCapsTodos(t *testing.T) {
	state := NewInvestigationState("run", "scenario", "mission", nil)
	todo := TodoItem{Type: "investigate", EventID: "event-1", Description: "first"}
	if !state.AddTodoWithLimit(todo, 2) {
		t.Fatal("first AddTodoWithLimit() rejected")
	}
	if state.AddTodoWithLimit(todo, 2) {
		t.Fatal("AddTodoWithLimit() accepted duplicate queued event")
	}
	if !state.AddTodoWithLimit(TodoItem{Type: "query", Description: "second"}, 2) {
		t.Fatal("second unique AddTodoWithLimit() rejected")
	}
	if state.AddTodoWithLimit(TodoItem{Type: "query", Description: "third"}, 2) {
		t.Fatal("AddTodoWithLimit() exceeded total discovery cap")
	}
	if got := state.GetProgress().TotalDiscovered; got != 2 {
		t.Fatalf("TotalDiscovered = %d, want 2", got)
	}
}
