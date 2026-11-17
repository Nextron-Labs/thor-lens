package mcp

import (
	"context"
	"fmt"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/rs/zerolog/log"
)

// maxConcurrentToolCalls bounds the tool calls that run at once on one case
// activation, whichever transport sends them: Streamable HTTP, legacy SSE or
// stdio. A built-in agent run sends one call at a time and a batch starts one
// run per built-in scenario (four today), so the service's own agents and an
// interactive client or two stay well below it. Each running call holds a DuckDB
// connection and a query-generation lease, which a live publication waits for;
// DuckDB runs the queries on one thread pool the size of the machine's cores,
// so calls past this number only queue there and hold memory and leases longer.
const maxConcurrentToolCalls = 16

// toolCallSlotWait is how long a call over maxConcurrentToolCalls waits for a
// running call to finish. A burst waits instead of failing; a client whose
// calls all stay busy longer than this, which the 120-second tool timeout
// allows, gets an error it can retry instead of an answer that never comes.
const toolCallSlotWait = 30 * time.Second

// withToolCallLimit runs at most maxConcurrentToolCalls tool calls at once.
// A call over the limit waits up to toolCallSlotWait for a free slot; it does
// not hold a query-generation lease meanwhile, so it delays no publication.
// It is refused with a tool error when the wait runs out, and when the case
// closes or the client goes away while it waits.
func (h *Handler) withToolCallLimit(next mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
	return func(ctx context.Context, request mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		select {
		case h.toolCalls <- struct{}{}:
		default:
			wait := h.toolCallWait
			if wait <= 0 {
				wait = toolCallSlotWait
			}
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case h.toolCalls <- struct{}{}:
			case <-ctx.Done():
				message := "the tool call was cancelled while it waited for a free slot"
				if h.lifecycleCtx.Err() != nil {
					message = "active case is being deactivated"
				}
				return h.withMCPResultMetadata(toolError(message), 0), nil
			case <-timer.C:
				log.Warn().Str("tool", request.Params.Name).Str("session", mcpSessionID(ctx)).Int("limit", cap(h.toolCalls)).
					Msg("MCP tool call refused: the limit of concurrent tool calls was reached")
				return h.withMCPResultMetadata(toolError(
					fmt.Sprintf("THOR Lens is busy: %d MCP tool calls are running and none finished within %s; retry the call", cap(h.toolCalls), wait),
					map[string]interface{}{"retryable": true, "max_concurrent_tool_calls": cap(h.toolCalls)},
				), 0), nil
			}
		}
		defer func() { <-h.toolCalls }()
		return next(ctx, request)
	}
}
