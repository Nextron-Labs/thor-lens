package engine

import "fmt"

// checkLimits checks if any limits have been reached
func (e *Engine) checkLimits() error {
	stats := e.state.GetStats()

	if stats.LLMCalls >= e.limits.maxLLMCalls {
		return fmt.Errorf("%w: max LLM calls (%d)", ErrLimitReached, e.limits.maxLLMCalls)
	}

	if actionsTaken(stats) >= e.limits.maxActions {
		return fmt.Errorf("%w: max actions (%d)", ErrLimitReached, e.limits.maxActions)
	}

	if stats.TodosProcessed >= e.limits.maxTodos {
		return fmt.Errorf("%w: max todos (%d)", ErrLimitReached, e.limits.maxTodos)
	}

	if e.stepsTaken >= e.limits.maxSteps {
		return fmt.Errorf("%w: scenario max steps (%d)", ErrLimitReached, e.limits.maxSteps)
	}

	return nil
}

func (e *Engine) beginLLMCall() error {
	if e.state.GetStats().LLMCalls >= e.limits.maxLLMCalls {
		return fmt.Errorf("%w: max LLM calls (%d)", ErrLimitReached, e.limits.maxLLMCalls)
	}
	e.state.IncrementStat("llm_calls")
	return nil
}

func (e *Engine) ensureActionBudget() error {
	if actionsTaken(e.state.GetStats()) >= e.limits.maxActions {
		return fmt.Errorf("%w: max actions (%d)", ErrLimitReached, e.limits.maxActions)
	}
	return nil
}

// ensureActionBundleBudget checks that count more actions, written together,
// fit the run's action budget.
func (e *Engine) ensureActionBundleBudget(count int) error {
	if count < 0 || actionsTaken(e.state.GetStats())+count > e.limits.maxActions {
		return fmt.Errorf("%w: max actions (%d)", ErrLimitReached, e.limits.maxActions)
	}
	return nil
}

// actionsTaken is the number of annotation actions a run has written: its
// tags, comments and bookmarks, which share the run's action budget.
func actionsTaken(stats ExecutionStats) int {
	return stats.TagsApplied + stats.CommentsAdded + stats.BookmarksSet
}
