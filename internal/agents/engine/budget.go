package engine

import (
	"context"
	"fmt"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
)

// checkLimits checks if any limits have been reached
func (e *Engine) checkLimits() error {
	stats := e.state.GetStats()

	if stats.LLMCalls >= e.limits.maxLLMCalls {
		return fmt.Errorf("%w: max LLM calls (%d)", ErrLimitReached, e.limits.maxLLMCalls)
	}

	if err := e.ensureLLMTokenBudget(0); err != nil {
		return err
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

// beginLLMCall takes one model request of the run's call budget.
func (e *Engine) beginLLMCall() error {
	if err := e.ensureLLMCallBudget(); err != nil {
		return err
	}
	e.state.IncrementStat("llm_calls")
	return nil
}

func (e *Engine) ensureLLMCallBudget() error {
	if e.state.GetStats().LLMCalls >= e.limits.maxLLMCalls {
		return fmt.Errorf("%w: max LLM calls (%d)", ErrLimitReached, e.limits.maxLLMCalls)
	}
	return nil
}

// ensureLLMTokenBudget checks that a model request estimated at estimated
// tokens fits the run's token budget: the input and output tokens the
// provider reported for the run's earlier requests, plus the estimate, must
// not exceed it. A budget of zero is no budget.
func (e *Engine) ensureLLMTokenBudget(estimated int64) error {
	if e.limits.maxLLMTokens <= 0 {
		return nil
	}
	telemetry := llm.TelemetryFor(e.llmClient)
	used := telemetry.InputTokens + telemetry.OutputTokens
	switch {
	case used >= e.limits.maxLLMTokens:
		return fmt.Errorf("%w: max LLM tokens (%d)", ErrLimitReached, e.limits.maxLLMTokens)
	case used+estimated > e.limits.maxLLMTokens:
		return fmt.Errorf("%w: max LLM tokens (%d): %d used, the next request needs about %d",
			ErrLimitReached, e.limits.maxLLMTokens, used, estimated)
	}
	return nil
}

// llmCall is a model call in progress: one client method, which may send
// several requests to the provider.
type llmCall struct {
	engine  *Engine
	sent    int   // requests the client passed through the gate
	refused error // the budget's refusal of a request
}

// startLLMCall begins a model call if the run's budgets have room for it. It
// returns ctx with the gate that each request of the call passes before it
// is sent, a transport or corrective retry included: each takes one call of
// the call budget and must fit the token budget with its estimate.
func (e *Engine) startLLMCall(ctx context.Context) (context.Context, *llmCall, error) {
	if err := e.ensureLLMCallBudget(); err != nil {
		return nil, nil, err
	}
	if err := e.ensureLLMTokenBudget(0); err != nil {
		return nil, nil, err
	}
	call := &llmCall{engine: e}
	return llm.WithRequestGate(ctx, call.admit), call, nil
}

func (c *llmCall) admit(estimated int64) error {
	if err := c.engine.ensureLLMCallBudget(); err != nil {
		c.refused = err
		return err
	}
	if err := c.engine.ensureLLMTokenBudget(estimated); err != nil {
		c.refused = err
		return err
	}
	c.engine.state.IncrementStat("llm_calls")
	c.sent++
	return nil
}

// end ends the call, which returned err. It returns the error that ends the
// run, or nil: the budget's refusal of one of the call's requests, or a
// model provider that cannot serve the run (see noteProviderOutcome).
func (c *llmCall) end(err error) error {
	if c.refused != nil {
		return c.refused
	}
	if c.sent == 0 {
		// A client that does not pass its requests through the gate, such
		// as a test double, made one call.
		c.engine.state.IncrementStat("llm_calls")
	}
	return c.engine.noteProviderOutcome(err)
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
