package engine

import "time"

// Default run limits. NewEngine applies them to every limit an EngineConfig
// leaves unset, and the agent runtime resolves scenario budgets against them,
// so a run started from the CLI and one started from Agent Management get the
// same budget.
const (
	DefaultMaxRuntime  = 30 * time.Minute
	DefaultMaxLLMCalls = 100
	// DefaultMaxLLMTokens fits DefaultMaxLLMCalls of the about 7,500 tokens
	// (input plus output) an analysis or decision request used in the
	// built-in scenarios' runs.
	DefaultMaxLLMTokens = 750_000
	DefaultMaxActions   = 500
	DefaultMaxTodos     = 1000
	// DefaultMaxSteps is the step budget of a run that sets neither a step nor
	// a todo budget; NewEngine otherwise uses the todo budget.
	DefaultMaxSteps         = DefaultMaxTodos
	DefaultMaxDepth         = 4
	DefaultPatternThreshold = 5
)
