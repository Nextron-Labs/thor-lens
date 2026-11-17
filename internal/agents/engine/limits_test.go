package engine

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
)

// engineLimits has the shape of Engine.limits.
type engineLimits = struct {
	maxRuntime   time.Duration
	maxLLMCalls  int
	maxActions   int
	maxTodos     int
	maxSteps     int
	maxDepth     int
	maxLLMTokens int64
}

func TestNewEngineAppliesDefaultLimits(t *testing.T) {
	tests := []struct {
		name string
		cfg  EngineConfig
		want engineLimits
	}{
		{
			name: "unset",
			want: engineLimits{maxRuntime: 30 * time.Minute, maxLLMCalls: 100, maxActions: 500, maxTodos: 1000, maxSteps: 1000, maxDepth: 4, maxLLMTokens: 750000},
		},
		{
			name: "negative",
			cfg:  EngineConfig{MaxRuntime: -time.Second, MaxLLMCalls: -1, MaxLLMTokens: -1, MaxActions: -1, MaxTodos: -1, MaxSteps: -1, MaxDepth: -1, PatternThreshold: -1},
			want: engineLimits{maxRuntime: 30 * time.Minute, maxLLMCalls: 100, maxActions: 500, maxTodos: 1000, maxSteps: 1000, maxDepth: 4, maxLLMTokens: 750000},
		},
		{
			name: "steps follow the todo budget",
			cfg:  EngineConfig{MaxTodos: 20},
			want: engineLimits{maxRuntime: 30 * time.Minute, maxLLMCalls: 100, maxActions: 500, maxTodos: 20, maxSteps: 20, maxDepth: 4, maxLLMTokens: 750000},
		},
		{
			name: "set",
			cfg:  EngineConfig{MaxRuntime: time.Minute, MaxLLMCalls: 7, MaxLLMTokens: 7000, MaxActions: 77, MaxTodos: 50, MaxSteps: 70, MaxDepth: 3, PatternThreshold: 6},
			want: engineLimits{maxRuntime: time.Minute, maxLLMCalls: 7, maxActions: 77, maxTodos: 50, maxSteps: 70, maxDepth: 3, maxLLMTokens: 7000},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.cfg
			cfg.LLMProvider = llm.ProviderOllama

			eng, err := NewEngine(cfg)
			if err != nil {
				t.Fatalf("NewEngine() error = %v", err)
			}
			if eng.limits != tt.want {
				t.Fatalf("limits = %+v, want %+v", eng.limits, tt.want)
			}
		})
	}
}

func TestNewEngineAppliesDefaultPatternThreshold(t *testing.T) {
	for _, threshold := range []int{0, -1} {
		eng, err := NewEngine(EngineConfig{LLMProvider: llm.ProviderOllama, PatternThreshold: threshold})
		if err != nil {
			t.Fatalf("NewEngine() error = %v", err)
		}
		if eng.patternTracker.threshold != 5 {
			t.Fatalf("pattern threshold for %d = %d, want 5", threshold, eng.patternTracker.threshold)
		}
	}
}

// A todo the discovery cap refuses is work the run never did, so the run ends
// partial at that limit instead of reporting completion.
func TestDiscoveryCapEndsTheRunPartial(t *testing.T) {
	state := NewInvestigationState("run", "scenario", "mission", nil)
	e := newLoopTestEngine(state)
	e.limits.maxTodos = 3
	added := 0
	for i := range 6 {
		if e.addTodo(TodoItem{Type: "expand", Source: "mission", Description: fmt.Sprintf("todo %d", i), Priority: i}) {
			added++
		}
	}
	if added != 3 {
		t.Fatalf("added %d todos, want 3 under a cap of 3", added)
	}

	if err := e.investigationLoop(context.Background()); err != nil {
		t.Fatalf("investigationLoop() error = %v", err)
	}

	if progress := state.GetProgress(); progress.Processed != 3 || progress.Pending != 0 {
		t.Fatalf("progress = %+v, want the 3 queued todos processed", progress)
	}
	const wantReason = "limit reached: discovery cap (3 todos); 3 discovered todos were not queued"
	if !e.LimitReached() || e.CompletionReason() != wantReason {
		t.Fatalf("LimitReached() = %v, CompletionReason() = %q; want true, %q", e.LimitReached(), e.CompletionReason(), wantReason)
	}
	traced := 0
	for _, entry := range e.thinkingLog.GetAll() {
		if entry.Summary == "Discovery cap reached" {
			traced++
		}
	}
	if traced != 1 {
		t.Fatalf("%d \"Discovery cap reached\" trace entries, want one for the first refused todo", traced)
	}
}

// A run that queues exactly as many todos as the cap allows refused nothing,
// so it completes.
func TestDiscoveryCapFilledExactlyCompletes(t *testing.T) {
	state := NewInvestigationState("run", "scenario", "mission", nil)
	e := newLoopTestEngine(state)
	e.limits.maxTodos = 3
	for i := range 3 {
		if !e.addTodo(TodoItem{Type: "expand", Source: "mission", Description: fmt.Sprintf("todo %d", i), Priority: i}) {
			t.Fatalf("todo %d was refused under a cap of 3", i)
		}
	}

	if err := e.investigationLoop(context.Background()); err != nil {
		t.Fatalf("investigationLoop() error = %v", err)
	}

	if e.LimitReached() || e.CompletionReason() != "" {
		t.Fatalf("LimitReached() = %v, CompletionReason() = %q; want a completed run", e.LimitReached(), e.CompletionReason())
	}
}
