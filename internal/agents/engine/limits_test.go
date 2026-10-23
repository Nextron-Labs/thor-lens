package engine

import (
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
)

// engineLimits has the shape of Engine.limits.
type engineLimits = struct {
	maxRuntime  time.Duration
	maxLLMCalls int
	maxActions  int
	maxTodos    int
	maxSteps    int
	maxDepth    int
}

func TestNewEngineAppliesDefaultLimits(t *testing.T) {
	tests := []struct {
		name string
		cfg  EngineConfig
		want engineLimits
	}{
		{
			name: "unset",
			want: engineLimits{maxRuntime: 30 * time.Minute, maxLLMCalls: 100, maxActions: 500, maxTodos: 1000, maxSteps: 1000, maxDepth: 4},
		},
		{
			name: "negative",
			cfg:  EngineConfig{MaxRuntime: -time.Second, MaxLLMCalls: -1, MaxActions: -1, MaxTodos: -1, MaxSteps: -1, MaxDepth: -1, PatternThreshold: -1},
			want: engineLimits{maxRuntime: 30 * time.Minute, maxLLMCalls: 100, maxActions: 500, maxTodos: 1000, maxSteps: 1000, maxDepth: 4},
		},
		{
			name: "steps follow the todo budget",
			cfg:  EngineConfig{MaxTodos: 20},
			want: engineLimits{maxRuntime: 30 * time.Minute, maxLLMCalls: 100, maxActions: 500, maxTodos: 20, maxSteps: 20, maxDepth: 4},
		},
		{
			name: "set",
			cfg:  EngineConfig{MaxRuntime: time.Minute, MaxLLMCalls: 7, MaxActions: 77, MaxTodos: 50, MaxSteps: 70, MaxDepth: 3, PatternThreshold: 6},
			want: engineLimits{maxRuntime: time.Minute, maxLLMCalls: 7, maxActions: 77, maxTodos: 50, maxSteps: 70, maxDepth: 3},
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
