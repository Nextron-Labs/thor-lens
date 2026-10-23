package mcp

import (
	"context"
	"strings"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
)

// maxToolResultBytes bounds the text of one tool result; the population tools
// apply the same bound. A larger result floods an autonomous client's context,
// or the client cuts it without saying so.
const maxToolResultBytes = 256 * 1024

// unboundedResultTools are exempt from maxToolResultBytes because the built-in
// agent engine (internal/agents) must read their results in full: it asks for
// pages of up to 500 rows (deterministic_discovery.page_size, the temporal
// context of every analyzed event), log-line neighbors and reference matches
// carry raw fields, and no argument makes one get_event result smaller. They
// stay unbounded until they can return less without losing rows.
var unboundedResultTools = map[string]bool{
	"get_event":                 true,
	"search_events":             true,
	"get_high_score_events":     true,
	"get_events_around_time":    true,
	"find_related_events":       true,
	"get_log_line_neighborhood": true,
}

// narrowingArguments are the arguments that make a result smaller, in the
// order an oversized-result hint names them.
var narrowingArguments = []string{
	"limit", "event_ids", "tags", "from", "to", "window_minutes", "time_window_minutes", "radius", "bucket",
	"object_type", "min_score", "hostname", "query",
}

// boundToolResult replaces a successful result whose text exceeds
// maxToolResultBytes with an error that names the tool's own arguments that
// make the result smaller.
func boundToolResult(tool mcpgo.Tool, handler mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
	if unboundedResultTools[tool.Name] {
		return handler
	}
	hint := resultTooLargeHint(tool)
	return func(ctx context.Context, request mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		result, err := handler(ctx, request)
		if err != nil || result == nil || result.IsError {
			return result, err
		}
		size := 0
		for _, content := range result.Content {
			if text, ok := content.(mcpgo.TextContent); ok {
				size += len(text.Text)
			}
		}
		if size <= maxToolResultBytes {
			return result, nil
		}
		return toolError("Tool result exceeds the safe MCP response bound", map[string]interface{}{
			"tool": tool.Name, "response_bytes": size, "max_response_bytes": maxToolResultBytes, "hint": hint,
		}), nil
	}
}

func resultTooLargeHint(tool mcpgo.Tool) string {
	var names []string
	for _, name := range narrowingArguments {
		if _, ok := tool.InputSchema.Properties[name]; ok {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return "No argument of this tool makes its result smaller."
	}
	hint := "Ask for less with " + strings.Join(names, ", ") + "."
	if _, ok := tool.InputSchema.Properties["event_ids"]; ok {
		hint += " Read an event that is too large on its own with get_event."
	}
	return hint
}
