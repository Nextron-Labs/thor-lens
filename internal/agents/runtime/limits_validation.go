package runtime

import (
	"fmt"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// The largest limits a run accepts. Each is far above the built-in
// scenarios' budgets; a larger value is a mistake, not a budget.
const (
	MaxRunRuntime          = 24 * time.Hour
	MaxRunLLMCalls         = 10_000
	MaxRunLLMTokens        = 100_000_000
	MaxRunActions          = 100_000
	MaxRunTodos            = 100_000
	MaxRunSteps            = 100_000
	MaxRunDepth            = 20
	MaxRunPatternThreshold = 1_000
)

// ValidateLimits checks that a run of sc can keep its limits as written, and
// requestedMaxActions, which the request names maxActionsName (the API's
// max_actions or the CLI's --max-actions). A limit that is not set, or zero,
// takes the default. One that is negative, above its maximum or, for
// max_runtime, not a whole number of seconds is refused: the run record keeps
// whole seconds, and a run must not get another budget than its scenario
// names.
func ValidateLimits(sc *scenario.Scenario, requestedMaxActions int, maxActionsName string) error {
	var problems []string
	if requestedMaxActions < 0 || requestedMaxActions > MaxRunActions {
		problems = append(problems, fmt.Sprintf("%s %d must be between 1 and %d, or 0 for the scenario's",
			maxActionsName, requestedMaxActions, MaxRunActions))
	}
	if sc != nil && sc.Limits != nil {
		limits := sc.Limits
		if problem := runtimeProblem(limits.MaxRuntime); problem != "" {
			problems = append(problems, problem)
		}
		for _, limit := range []struct {
			name  string
			value int64
			max   int64
		}{
			{"max_llm_calls", int64(limits.MaxLLMCalls), MaxRunLLMCalls},
			{"max_llm_tokens", limits.MaxLLMTokens, MaxRunLLMTokens},
			{"max_total_actions", int64(limits.MaxTotalActions), MaxRunActions},
			{"max_todos", int64(limits.MaxTodos), MaxRunTodos},
			{"max_steps", int64(limits.MaxSteps), MaxRunSteps},
			{"max_depth", int64(limits.MaxDepth), MaxRunDepth},
			{"skip_pattern_threshold", int64(limits.SkipPatternThreshold), MaxRunPatternThreshold},
		} {
			if limit.value < 0 || limit.value > limit.max {
				problems = append(problems, fmt.Sprintf("%s %d must be between 1 and %d, or 0 for the default", limit.name, limit.value, limit.max))
			}
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("invalid limits: %s", strings.Join(problems, "; "))
	}
	return nil
}

// runtimeProblem says what is wrong with a max_runtime, or "".
func runtimeProblem(value string) string {
	if value == "" {
		return ""
	}
	maxRuntime, err := time.ParseDuration(value)
	switch {
	case err != nil:
		return fmt.Sprintf("max_runtime %q is not a duration such as 30m or 2h", value)
	case maxRuntime == 0:
		return ""
	case maxRuntime < 0:
		return fmt.Sprintf("max_runtime %q is negative; use 0 for the default", value)
	case maxRuntime%time.Second != 0:
		return fmt.Sprintf("max_runtime %q is not a whole number of seconds", value)
	case maxRuntime > MaxRunRuntime:
		return fmt.Sprintf("max_runtime %q is longer than %s", value, strings.TrimSuffix(MaxRunRuntime.String(), "0m0s"))
	}
	return ""
}
