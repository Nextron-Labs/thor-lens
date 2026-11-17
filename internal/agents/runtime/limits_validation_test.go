package runtime

import (
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

func TestValidateLimits(t *testing.T) {
	withLimits := func(limits scenario.ScenarioLimits) *scenario.Scenario {
		return &scenario.Scenario{Limits: &limits}
	}
	tests := []struct {
		name      string
		scenario  *scenario.Scenario
		requested int
		wantErr   string // "" for none
	}{
		{name: "no scenario"},
		{name: "no limits", scenario: &scenario.Scenario{}},
		{name: "zero values take the defaults", scenario: withLimits(scenario.ScenarioLimits{MaxRuntime: "0s"})},
		{name: "whole seconds", scenario: withLimits(scenario.ScenarioLimits{MaxRuntime: "1m30s", MaxLLMCalls: 7, MaxLLMTokens: 7000})},
		{name: "at the maxima", scenario: withLimits(scenario.ScenarioLimits{
			MaxRuntime: "24h", MaxLLMCalls: MaxRunLLMCalls, MaxLLMTokens: MaxRunLLMTokens, MaxTotalActions: MaxRunActions,
			MaxTodos: MaxRunTodos, MaxSteps: MaxRunSteps, MaxDepth: MaxRunDepth, SkipPatternThreshold: MaxRunPatternThreshold,
		}), requested: MaxRunActions},
		{name: "sub-second runtime", scenario: withLimits(scenario.ScenarioLimits{MaxRuntime: "500ms"}),
			wantErr: `invalid limits: max_runtime "500ms" is not a whole number of seconds`},
		{name: "fractional runtime", scenario: withLimits(scenario.ScenarioLimits{MaxRuntime: "1.5s"}),
			wantErr: `max_runtime "1.5s" is not a whole number of seconds`},
		{name: "negative runtime", scenario: withLimits(scenario.ScenarioLimits{MaxRuntime: "-5m"}),
			wantErr: `max_runtime "-5m" is negative; use 0 for the default`},
		{name: "runtime over a day", scenario: withLimits(scenario.ScenarioLimits{MaxRuntime: "24h0m1s"}),
			wantErr: `max_runtime "24h0m1s" is longer than 24h`},
		{name: "unparsable runtime", scenario: withLimits(scenario.ScenarioLimits{MaxRuntime: "soon"}),
			wantErr: `max_runtime "soon" is not a duration`},
		{name: "negative tokens", scenario: withLimits(scenario.ScenarioLimits{MaxLLMTokens: -1}),
			wantErr: "max_llm_tokens -1 must be between 1 and 100000000, or 0 for the default"},
		{name: "too deep", scenario: withLimits(scenario.ScenarioLimits{MaxDepth: MaxRunDepth + 1}),
			wantErr: "max_depth 21 must be between 1 and 20"},
		{name: "negative request", requested: -1, wantErr: "invalid limits: max_actions -1 must be between 1 and 100000, or 0 for the scenario's"},
		{name: "every problem", scenario: withLimits(scenario.ScenarioLimits{MaxRuntime: "-1s", MaxTodos: -1}), requested: -1,
			wantErr: `max_actions -1 must be between 1 and 100000, or 0 for the scenario's; max_runtime "-1s" is negative; use 0 for the default; max_todos -1`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateLimits(tt.scenario, tt.requested, "max_actions")
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateLimits() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("ValidateLimits() error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}
