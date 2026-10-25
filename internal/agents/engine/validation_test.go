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
	if _, err := validateMissionPlan(valid); err != nil {
		t.Fatalf("validateMissionPlan(valid) error = %v", err)
	}

	placeholder := *valid
	placeholder.InitialTodos = append([]llm.TodoData(nil), valid.InitialTodos...)
	placeholder.InitialTodos[0].Query = "search_events(query='{entity}')"
	if _, err := validateMissionPlan(&placeholder); err == nil {
		t.Fatal("validateMissionPlan() accepted a placeholder query")
	}

	unsupported := *valid
	unsupported.InitialTodos = append([]llm.TodoData(nil), valid.InitialTodos...)
	unsupported.InitialTodos[0].Query = "delete_all_events()"
	if _, err := validateMissionPlan(&unsupported); err == nil {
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

	if _, err := validateMissionPlan(plan); err != nil {
		t.Fatalf("validateMissionPlan() rejected mixed initial plan: %v", err)
	}
	if len(plan.InitialTodos) != 1 {
		t.Fatalf("InitialTodos len = %d, want 1", len(plan.InitialTodos))
	}
	if plan.InitialTodos[0].Query != "get_high_score_events(min_score=70, limit=20)" {
		t.Fatalf("remaining query = %q", plan.InitialTodos[0].Query)
	}
}

func TestValidateMissionPlanRejectsExpressionLikeInitialSearches(t *testing.T) {
	tests := []struct {
		name  string
		query string
	}{
		{name: "pipe alternatives", query: `search_events(query='Run|Startup|Schedule|Service')`},
		{name: "boolean OR", query: `search_events(query='Run OR Startup')`},
		{name: "boolean AND", query: `search_events(query='Run AND Startup')`},
		{name: "wildcard", query: `search_events(query='Startup*')`},
		{name: "regex anchors", query: `search_events(query='^RunOnce$')`},
		{name: "regex character class", query: `search_events(query='service[0-9]')`},
		{name: "regex literal character class", query: `search_events(query='service[abc]')`},
		{name: "regex one or more", query: `search_events(query='service.+')`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan := &llm.MissionPlan{InitialTodos: []llm.TodoData{{
				Type:        "query",
				Description: "Find persistence evidence",
				Priority:    1,
				Query:       tt.query,
			}}}
			_, err := validateMissionPlan(plan)
			if err == nil {
				t.Fatalf("validateMissionPlan() accepted expression-like query %q", tt.query)
			}
			message := err.Error()
			for _, guidance := range []string{"exactly one literal substring", "separate search_events initial todo"} {
				if !strings.Contains(message, guidance) {
					t.Fatalf("error %q does not contain actionable guidance %q", message, guidance)
				}
			}
		})
	}
}

func TestValidateMissionPlanRejectsMalformedInitialSearches(t *testing.T) {
	for _, query := range []string{
		`search_events()`,
		`search_events(limit=500)`,
		`search_events(query='')`,
		`search_events(query='foo)`,
		`search_events(query='foo') trailing`,
		`search_events(query='foo', include_untimed=maybe)`,
	} {
		plan := &llm.MissionPlan{InitialTodos: []llm.TodoData{{
			Type: "query", Description: "Find literal evidence", Priority: 1, Query: query,
		}}}
		if _, err := validateMissionPlan(plan); err == nil {
			t.Fatalf("validateMissionPlan() accepted malformed query %q", query)
		}
	}
}

func TestValidateMissionPlanAllowsLiteralInitialSearches(t *testing.T) {
	for _, query := range []string{
		`search_events(query='CurrentVersion\\Run', object_type='registry_value')`,
		`search_events(query='Program Files (x86)')`,
		`search_events(query='named pipe')`,
		`search_events(query='123')`,
		`search_events(query=123)`, // query is a string argument, quoted or not
		`search_events(query='true')`,
		`search_events(query='C:\')`,
	} {
		plan := &llm.MissionPlan{InitialTodos: []llm.TodoData{{
			Type:        "query",
			Description: "Find literal evidence",
			Priority:    1,
			Query:       query,
		}}}
		if _, err := validateMissionPlan(plan); err != nil {
			t.Fatalf("validateMissionPlan() rejected literal query %q: %v", query, err)
		}
	}
}

func TestLiteralPipeRemainsValidOutsideInitialMissionValidation(t *testing.T) {
	request, err := parseToolRequestString(`search_events(query='named|pipe', limit=10)`)
	if err != nil {
		t.Fatalf("parseToolRequestString() rejected literal pipe: %v", err)
	}
	request, err = normalizeToolRequest(request, nil)
	if err != nil {
		t.Fatalf("normalizeToolRequest() rejected literal pipe: %v", err)
	}
	if got := toolStringArgument(request, "query", ""); got != "named|pipe" {
		t.Fatalf("literal query = %q, want %q", got, "named|pipe")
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

func TestFilterDuplicateAnnotationActionsDeduplicatesOneModelResponse(t *testing.T) {
	actions, skipped := filterDuplicateAnnotationActions([]llm.Action{
		{Type: "tag", Value: "needs-review"},
		{Type: "tag", Value: " Needs-Review "},
		{Type: "comment", Value: "same explanation"},
		{Type: "comment", Value: "[AI agent]  Same   explanation"},
		{Type: "bookmark", Value: true},
		{Type: "bookmark", Value: true},
	}, &mcpclient.Event{})
	if skipped != 3 || len(actions) != 3 {
		t.Fatalf("filtered actions = %#v, skipped = %d; want one of each action type", actions, skipped)
	}
}

func TestLimitCommentActionsPreservesOtherActionsAndOrder(t *testing.T) {
	actions, suppressed := limitCommentActions([]llm.Action{
		{Type: "comment", Value: "first"},
		{Type: "tag", Value: "one"},
		{Type: "COMMENT", Value: "second"},
		{Type: "bookmark", Value: true},
	}, 1)
	if suppressed != 1 || len(actions) != 3 || actions[0].Value != "first" ||
		actions[1].Type != "tag" || actions[2].Type != "bookmark" {
		t.Fatalf("limited actions = %#v, suppressed = %d", actions, suppressed)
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
	// A duplicate at the cap is known work, not work the cap refused.
	if state.AddTodoWithLimit(todo, 2) {
		t.Fatal("AddTodoWithLimit() accepted duplicate queued event at the cap")
	}
	if got := state.GetStats().TodosRefused; got != 1 {
		t.Fatalf("TodosRefused = %d, want 1 (the third todo only)", got)
	}
}
