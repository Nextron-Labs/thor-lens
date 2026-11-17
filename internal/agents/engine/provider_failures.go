package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
)

// maxConsecutiveProviderFailures is the number of model calls in a row that
// may fail at the provider before the run fails. Each call has already had
// its transport retries (llm.retry_attempts, with backoff and Retry-After),
// so five in a row means the provider is not serving the run; going on only
// turns the rest of the budget into failed todos.
const maxConsecutiveProviderFailures = 5

// errProviderFailed ends a run whose model provider cannot serve it.
var errProviderFailed = errors.New("the model provider cannot serve this run")

// noteProviderOutcome counts how a model call ended. It returns an error
// that ends the run for a refusal no retry changes (a wrong key, no access,
// an unknown model) and for the maxConsecutiveProviderFailures-th call in a
// row that the provider failed. A call the provider answered resets the
// count; one the run ended or the budget refused leaves it.
func (e *Engine) noteProviderOutcome(err error) error {
	var providerErr *llm.ProviderError
	switch {
	case err == nil:
		e.providerFailures = 0
		return nil
	case errors.As(err, &providerErr):
	case errors.Is(err, ErrLimitReached), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return nil
	default:
		// The provider answered; the answer was not usable.
		e.providerFailures = 0
		return nil
	}

	if providerErr.Permanent() {
		return fmt.Errorf("%w: it answered %s (%s)", errProviderFailed, providerErr.Cause(), permanentRefusalHint(providerErr.Status))
	}
	e.providerFailures++
	if e.providerFailures < maxConsecutiveProviderFailures {
		return nil
	}
	return fmt.Errorf("%w: %d model calls in a row failed; the last: %s", errProviderFailed, e.providerFailures, providerErr.Cause())
}

// permanentRefusalHint says what to check for a permanent refusal.
func permanentRefusalHint(status int) string {
	switch status {
	case http.StatusUnauthorized:
		return "check the provider's API key in the agent configuration"
	case http.StatusForbidden:
		return "the API key has no access to this model or endpoint"
	default:
		return "check the model name and the base URL in the agent configuration"
	}
}
