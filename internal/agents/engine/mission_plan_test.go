package engine

import (
	"context"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
)

// missionPlanModel returns a fixed mission plan.
type missionPlanModel struct {
	assessmentVerdictModel
	plan llm.MissionPlan
}

func (m *missionPlanModel) ParseMission(context.Context, string) (*llm.MissionPlan, error) {
	plan := m.plan
	plan.InitialTodos = append([]llm.TodoData(nil), m.plan.InitialTodos...)
	return &plan, nil
}

func TestMissionPlanWithFourTodos(t *testing.T) {
	todo := func(query string, priority int) llm.TodoData {
		return llm.TodoData{Type: "query", Description: "Search " + query, Priority: priority, Query: "search_events(query='" + query + "')"}
	}
	engine := newPlanValidationEngine(newPlanValidationClient(), &llm.ActionPlan{}, nil)
	engine.llmClient = &missionPlanModel{plan: llm.MissionPlan{InitialTodos: []llm.TodoData{
		todo("fourth", 4), todo("first", 1), todo("second", 2), todo("third", 3),
	}}}

	if err := engine.parseMission(context.Background()); err != nil {
		t.Fatalf("parseMission() error = %v, want the plan truncated to %d todos", err, maxInitialTodos)
	}
	if got := popTodoLabels(engine.state); got != "Search firstSearch secondSearch third" {
		t.Fatalf("queued todos = %q, want the three highest-priority searches in order", got)
	}
	if !hasThinkingEntry(engine, PhaseSkipping, "Initial tasks dropped") {
		t.Fatalf("no trace entry for the dropped todo: %+v", engine.thinkingLog.GetAll())
	}
}

func TestMissionPlanKeepsValidTodosBesideAnInvalidOne(t *testing.T) {
	for _, invalid := range []string{
		`search_events(query='Run|Startup')`,
		`search_events(query='Run', limit=many)`,
	} {
		t.Run(invalid, func(t *testing.T) {
			engine := newPlanValidationEngine(newPlanValidationClient(), &llm.ActionPlan{}, nil)
			engine.llmClient = &missionPlanModel{plan: llm.MissionPlan{InitialTodos: []llm.TodoData{
				{Type: "query", Description: "Invalid search", Priority: 1, Query: invalid},
				{Type: "query", Description: "Valid search", Priority: 2, Query: "search_events(query='Startup')"},
			}}}

			if err := engine.parseMission(context.Background()); err != nil {
				t.Fatalf("parseMission() error = %v, want the invalid todo dropped", err)
			}
			if got := popTodoLabels(engine.state); got != "Valid search" {
				t.Fatalf("queued todos = %q, want only the valid search", got)
			}
		})
	}
}
