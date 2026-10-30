package engine

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// These tests pin how Run ends: its error, completion reason, the control
// states it reports and the goals it investigates, for each way mission
// planning and the investigation loop can end; and which budget the loop's
// limit check names.

// runModel plans the mission from a script and analyzes every event as a
// confident suspicious finding.
type runModel struct {
	assessmentVerdictModel
	plan    *llm.MissionPlan
	planErr error
}

func (m *runModel) ParseMission(context.Context, string) (*llm.MissionPlan, error) {
	return m.plan, m.planErr
}

func TestRunOutcomes(t *testing.T) {
	searchPlan := func(goals ...llm.GoalData) *llm.MissionPlan {
		return &llm.MissionPlan{Goals: goals, InitialTodos: []llm.TodoData{{
			Type: "query", Description: "Search the dropper", Priority: 1, Query: "search_events(query='dropper')",
		}}}
	}
	plannerGoal := llm.GoalData{ID: "planner", Description: "planner goal", SuccessCriteria: "planner done"}
	scenarioGoal := scenario.ScenarioGoal{ID: "scenario", Description: "scenario goal", SuccessCriteria: "scenario done"}
	seed := mcpclient.Event{EventID: "seed-1", ObjectType: "file", Title: "dropper", Score: 80, TimeKind: "UNTIMED", TsPrecision: "none"}
	scoreShadow := &scenario.ScoreShadowConfig{SeedMinScore: 60, ChildMaxScore: 20}

	tests := []struct {
		name        string
		plan        *llm.MissionPlan
		planErr     error
		scoreShadow bool
		noMission   bool
		goals       []scenario.ScenarioGoal
		maxLLMCalls int
		wantErr     string
		wantIs      error
		wantStates  []ControlState
		wantReason  string
		wantGoals   []Goal
		wantPending int
	}{
		{
			name: "planning fails", planErr: errors.New("model unavailable"),
			wantErr:    "failed to parse mission: LLM failed to parse mission: model unavailable",
			wantStates: []ControlState{StateRunning, StateFailed},
		},
		{
			name:       "no mission plan",
			wantErr:    "failed to parse mission: LLM returned an empty mission plan",
			wantStates: []ControlState{StateRunning, StateFailed},
		},
		{
			name: "invalid mission plan", plan: &llm.MissionPlan{},
			wantErr:    "failed to parse mission: LLM returned an invalid mission plan: at least one initial query is required",
			wantStates: []ControlState{StateRunning, StateFailed},
		},
		{
			name: "no model call left for the mission", plan: searchPlan(), maxLLMCalls: -1,
			wantErr: "failed to parse mission: limit reached: max LLM calls (0)", wantIs: ErrLimitReached,
			wantStates: []ControlState{StateRunning, StateFailed},
		},
		{
			name: "no mission", noMission: true,
			wantStates: []ControlState{StateRunning, StateComplete},
		},
		{
			name: "limit reached during a todo", scoreShadow: true, maxLLMCalls: 1,
			wantStates: []ControlState{StateRunning, StateComplete},
			wantReason: "limit reached: max LLM calls (1)", wantPending: 1,
		},
		{
			name: "goals from the plan", plan: searchPlan(plannerGoal),
			wantStates: []ControlState{StateRunning, StateComplete},
			wantGoals:  []Goal{{ID: "planner", Description: "planner goal", SuccessCriteria: "planner done"}},
		},
		{
			name: "goals from the scenario", plan: searchPlan(plannerGoal), goals: []scenario.ScenarioGoal{scenarioGoal},
			wantStates: []ControlState{StateRunning, StateComplete},
			wantGoals:  []Goal{{ID: "scenario", Description: "scenario goal", SuccessCriteria: "scenario done"}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			engine := newLoopTestEngine(nil)
			engine.limits.maxRuntime = time.Minute
			switch {
			case test.maxLLMCalls < 0:
				engine.limits.maxLLMCalls = 0
			case test.maxLLMCalls > 0:
				engine.limits.maxLLMCalls = test.maxLLMCalls
			}
			engine.mcpClient = &scoreShadowForensicClient{
				highScoreEvents: []mcpclient.Event{seed},
				events:          map[string]mcpclient.Event{seed.EventID: seed},
			}
			engine.llmClient = &runModel{
				assessmentVerdictModel: assessmentVerdictModel{
					analysis: &llm.Analysis{Summary: "Dropped binary", Severity: "high", Disposition: "suspicious", Confidence: 0.9},
					plan:     &llm.ActionPlan{},
				},
				plan: test.plan, planErr: test.planErr,
			}
			var states []ControlState
			engine.SetOnStateChange(func(state ControlState) { states = append(states, state) })
			sc := &scenario.Scenario{ID: "run", Name: "run", Mission: "Find the dropper", Goals: test.goals}
			if test.scoreShadow {
				sc.ScoreShadow = scoreShadow
			}
			if test.noMission {
				sc.Mission = ""
			}

			err := engine.Run(context.Background(), sc, "run-"+test.name)
			switch {
			case test.wantErr == "" && err != nil:
				t.Fatalf("Run() error = %v, want nil", err)
			case test.wantErr != "" && (err == nil || err.Error() != test.wantErr):
				t.Fatalf("Run() error = %v, want %q", err, test.wantErr)
			case test.wantIs != nil && !errors.Is(err, test.wantIs):
				t.Fatalf("Run() error = %v, want it to wrap %v", err, test.wantIs)
			}
			if !reflect.DeepEqual(states, test.wantStates) {
				t.Fatalf("control states = %v, want %v", states, test.wantStates)
			}
			if engine.CompletionReason() != test.wantReason || engine.LimitReached() != (test.wantReason != "") {
				t.Fatalf("limit reached = %t, reason = %q; want %q", engine.LimitReached(), engine.CompletionReason(), test.wantReason)
			}
			if test.wantReason != "" && !hasThinkingEntry(engine, PhaseComplete, "Investigation stopped at configured limit") {
				t.Fatalf("no trace entry for the limit: %+v", engine.thinkingLog.GetAll())
			}
			if got := engine.GetState().Goals; test.wantGoals != nil && !reflect.DeepEqual(got, test.wantGoals) {
				t.Fatalf("goals = %+v, want %+v", got, test.wantGoals)
			}
			if got := engine.GetProgress().Pending; got != test.wantPending {
				t.Fatalf("pending todos = %d, want %d", got, test.wantPending)
			}
			summarized := hasThinkingEntry(engine, PhaseComplete, "Investigation Summary")
			if wantSummary := err == nil && test.wantReason == ""; summarized != wantSummary {
				t.Fatalf("summary traced = %t, want %t", summarized, wantSummary)
			}
		})
	}
}

func TestCheckLimitsNamesTheFirstBudgetReached(t *testing.T) {
	tests := []struct {
		name  string
		stats []string
		steps int
		want  string
	}{
		{name: "none reached", stats: []string{"llm_calls", "tags_applied", "comments_added", "todos_processed"}, steps: 1},
		{name: "model calls", stats: []string{"llm_calls", "llm_calls", "tags_applied", "comments_added", "bookmarks_set"}, want: "limit reached: max LLM calls (2)"},
		{name: "tags, comments and bookmarks together", stats: []string{"tags_applied", "comments_added", "bookmarks_set", "todos_processed", "todos_processed"}, want: "limit reached: max actions (3)"},
		{name: "processed todos", stats: []string{"todos_processed", "todos_processed"}, steps: 2, want: "limit reached: max todos (2)"},
		{name: "steps", steps: 2, want: "limit reached: scenario max steps (2)"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			engine := newLoopTestEngine(NewInvestigationState("run", "scenario", "mission", nil))
			engine.limits.maxLLMCalls = 2
			engine.limits.maxActions = 3
			engine.limits.maxTodos = 2
			engine.limits.maxSteps = 2
			for _, stat := range test.stats {
				engine.state.IncrementStat(stat)
			}
			engine.stepsTaken = test.steps

			err := engine.checkLimits()
			if test.want == "" {
				if err != nil {
					t.Fatalf("checkLimits() error = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, ErrLimitReached) || err.Error() != test.want {
				t.Fatalf("checkLimits() error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestActionBudgetsCountTagsCommentsAndBookmarks(t *testing.T) {
	engine := newLoopTestEngine(NewInvestigationState("run", "scenario", "mission", nil))
	engine.limits.maxActions = 4
	for _, stat := range []string{"tags_applied", "comments_added", "bookmarks_set"} {
		engine.state.IncrementStat(stat)
	}
	if err := engine.ensureActionBudget(); err != nil {
		t.Fatalf("ensureActionBudget() with 3 of 4 actions taken = %v, want nil", err)
	}
	if err := engine.ensureActionBundleBudget(1); err != nil {
		t.Fatalf("ensureActionBundleBudget(1) with 3 of 4 actions taken = %v, want nil", err)
	}
	for _, count := range []int{2, -1} {
		if err := engine.ensureActionBundleBudget(count); !errors.Is(err, ErrLimitReached) || err.Error() != "limit reached: max actions (4)" {
			t.Fatalf("ensureActionBundleBudget(%d) = %v, want the action limit", count, err)
		}
	}
	engine.state.IncrementStat("bookmarks_set")
	if err := engine.ensureActionBudget(); !errors.Is(err, ErrLimitReached) || err.Error() != "limit reached: max actions (4)" {
		t.Fatalf("ensureActionBudget() with 4 of 4 actions taken = %v, want the action limit", err)
	}
}

func TestRunStartsEveryRunAfresh(t *testing.T) {
	seed := mcpclient.Event{EventID: "seed-1", ObjectType: "file", Title: "dropper", Score: 80, TimeKind: "UNTIMED", TsPrecision: "none"}
	engine := newLoopTestEngine(nil)
	engine.limits.maxRuntime = time.Minute
	engine.limits.maxLLMCalls = 1
	engine.mcpClient = &scoreShadowForensicClient{
		highScoreEvents: []mcpclient.Event{seed},
		events:          map[string]mcpclient.Event{seed.EventID: seed},
	}
	engine.llmClient = &runModel{assessmentVerdictModel: assessmentVerdictModel{
		analysis: &llm.Analysis{Summary: "Dropped binary", Severity: "high", Disposition: "suspicious", Confidence: 0.9},
		plan:     &llm.ActionPlan{},
	}}
	first := &scenario.Scenario{
		ID: "first", Name: "first", Mission: "Find the dropper",
		ScoreShadow: &scenario.ScoreShadowConfig{SeedMinScore: 60, ChildMaxScore: 20},
	}
	if err := engine.Run(context.Background(), first, "run-first"); err != nil {
		t.Fatalf("first Run() error = %v", err)
	}
	if !engine.LimitReached() || len(engine.eventCache) == 0 || engine.stepsTaken == 0 {
		t.Fatalf("first run: limit %t, cached events %d, steps %d; want a limited run that cached its seed",
			engine.LimitReached(), len(engine.eventCache), engine.stepsTaken)
	}

	if err := engine.Run(context.Background(), &scenario.Scenario{ID: "second", Name: "second"}, "run-second"); err != nil {
		t.Fatalf("second Run() error = %v", err)
	}
	if engine.LimitReached() || engine.CompletionReason() != "" || engine.stepsTaken != 0 {
		t.Fatalf("second run: limit %t, reason %q, steps %d; want the first run's outcome cleared",
			engine.LimitReached(), engine.CompletionReason(), engine.stepsTaken)
	}
	if engine.eventCache == nil || engine.queuedFollowUps == nil || engine.shadowChildren == nil ||
		engine.shadowFollowUps == nil || engine.discoveryAdmissions == nil {
		t.Fatal("a run started without one of its per-run maps")
	}
	if n := len(engine.eventCache) + len(engine.queuedFollowUps) + len(engine.shadowChildren) +
		len(engine.shadowFollowUps) + len(engine.discoveryAdmissions); n != 0 {
		t.Fatalf("the second run kept %d entries of the first run's maps", n)
	}
}
