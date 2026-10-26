package engine

import "fmt"

// checkLimits checks if any limits have been reached
func (e *Engine) checkLimits() error {
	stats := e.state.GetStats()

	if stats.LLMCalls >= e.limits.maxLLMCalls {
		return fmt.Errorf("%w: max LLM calls (%d)", ErrLimitReached, e.limits.maxLLMCalls)
	}

	actions := stats.TagsApplied + stats.CommentsAdded + stats.BookmarksSet
	if actions >= e.limits.maxActions {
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
	stats := e.state.GetStats()
	actions := stats.TagsApplied + stats.CommentsAdded + stats.BookmarksSet
	if actions >= e.limits.maxActions {
		return fmt.Errorf("%w: max actions (%d)", ErrLimitReached, e.limits.maxActions)
	}
	return nil
}
