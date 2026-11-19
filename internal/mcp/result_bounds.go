package mcp

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"unicode/utf8"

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
// context of every analyzed event), and it decodes raw fields as JSON, so it
// asks get_event and get_log_line_neighborhood for complete raw fields
// (max_raw_bytes 0). They stay unbounded until they can return less without
// losing rows or cutting the raw fields the engine decodes.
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
	"limit", "event_ids", "max_raw_bytes", "detail", "distribution_limit", "sample_limit", "finding_limit", "reference_limit",
	"tags", "from", "to", "window_minutes", "time_window_minutes", "radius", "bucket",
	"object_type", "min_score", "hostname", "scan_id", "query", "condition",
}

// defaultMaxRawBytes bounds each raw_* field of get_event, get_events_by_ids
// and get_log_line_neighborhood unless a call sets max_raw_bytes: one event
// can carry megabytes of raw evidence (a YARA match on a rules file made one
// get_event result 743 KB).
const defaultMaxRawBytes = 32 * 1024

// withMaxRawBytes declares the max_raw_bytes argument of the tools that return
// raw_* fields.
func withMaxRawBytes() mcpgo.ToolOption {
	return mcpgo.WithNumber("max_raw_bytes",
		mcpgo.Description("Maximum bytes of each raw_* field (default 32768). A longer field keeps its first bytes and ends with ...[truncated sha256=<hex> bytes=<length>], the SHA-256 and length of the complete field. 0 returns the complete fields."),
		integerArgument(), mcpgo.Min(0))
}

// maxRawBytes returns the max_raw_bytes argument of a call: the default when
// it is not given, 0 for complete fields.
func maxRawBytes(request mcpgo.CallToolRequest) int {
	return mcpgo.ParseInt(request, "max_raw_bytes", defaultMaxRawBytes)
}

// boundRawField cuts a raw field to maxBytes with truncateWithMarker; 0 keeps
// it complete.
func boundRawField(value string, maxBytes int) string {
	if maxBytes == 0 {
		return value
	}
	bounded, _ := truncateWithMarker(value, maxBytes)
	return bounded
}

// truncateWithMarker cuts a value longer than maxBytes to maxBytes: its
// longest valid UTF-8 prefix that leaves room for a marker with the SHA-256
// and byte length of the complete value, then the marker. A maxBytes smaller
// than the marker leaves the marker alone. It reports whether it cut.
func truncateWithMarker(value string, maxBytes int) (string, bool) {
	if len(value) <= maxBytes {
		return value, false
	}
	digest := sha256.Sum256([]byte(value))
	marker := fmt.Sprintf("...[truncated sha256=%x bytes=%d]", digest, len(value))
	prefixBytes := max(maxBytes-len(marker), 0)
	for prefixBytes > 0 && !utf8.ValidString(value[:prefixBytes]) {
		prefixBytes--
	}
	return value[:prefixBytes] + marker, true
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

// pagedAlternatives names, for a tool whose result grows with the case and
// that has no argument to return less of it, the tool that pages through the
// same information.
var pagedAlternatives = map[string]string{
	"get_hostname_counts": "list_scans pages through every host and its scans (limit, offset).",
}

func resultTooLargeHint(tool mcpgo.Tool) string {
	var names []string
	for _, name := range narrowingArguments {
		if _, ok := tool.InputSchema.Properties[name]; ok {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		hint := "No argument of this tool makes its result smaller."
		if alternative := pagedAlternatives[tool.Name]; alternative != "" {
			hint += " " + alternative
		}
		return hint
	}
	hint := "Ask for less with " + strings.Join(names, ", ") + "."
	if _, ok := tool.InputSchema.Properties["event_ids"]; ok {
		hint += " Read an event that is too large on its own with get_event."
	}
	return hint
}
