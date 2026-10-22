package mcp

import (
	"context"
	"fmt"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

// blockingProbe waits for the call's context to end and then reports what the
// handler would: a storage failure for the first probe, a finished result for
// the second. The wait is bounded so a regression fails instead of hanging.
func blockingProbe(finish func(ctx context.Context) *mcpgo.CallToolResult) func(context.Context, mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	return func(ctx context.Context, _ mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
		return finish(ctx), nil
	}
}

func TestToolTimeoutReturnsNarrowingHint(t *testing.T) {
	handler := newContractHandler(t)
	if got := handler.toolCallTimeout(); got != 120*time.Second {
		t.Fatalf("default tool timeout = %s, want 120s", got)
	}
	handler.toolTimeout = 50 * time.Millisecond
	handler.addTool(mcpgo.NewTool("timeout_probe"), blockingProbe(func(ctx context.Context) *mcpgo.CallToolResult {
		// What a handler reports when its DuckDB query is interrupted.
		return toolError("Failed to run the probe query", map[string]interface{}{"details": fmt.Sprint(ctx.Err())})
	}))

	result := dispatchTool(t, handler, "timeout_probe", nil)
	if !result.IsError {
		t.Fatalf("timed-out tool returned a success result: %#v", result)
	}
	const want = "tool call exceeded 50ms; narrow the query (time range, min_score, object_type, smaller limit)"
	if got := decodeJSONObject(t, result.Text)["error"]; got != want {
		t.Fatalf("timeout error = %v, want %q", got, want)
	}
	if result.Elapsed > 2*time.Second {
		t.Fatalf("timed-out tool took %s, want it to stop near its 50ms deadline", result.Elapsed)
	}
	assertJSONSubset(t, "timeout _meta", result.Meta, map[string]any{
		"thor_lens_case_activation_id": handler.caseActivationID,
		"thor_lens_data_version":       1.0,
	})

	// The call must release its lease and runtime reference like any other.
	if got := handler.ActiveRequestCount(); got != 0 {
		t.Fatalf("active request count after a timeout = %d, want 0", got)
	}
	assertPublicationCompletes(t, handler)
}

func TestToolTimeoutKeepsAFinishedResult(t *testing.T) {
	handler := newContractHandler(t)
	handler.toolTimeout = 20 * time.Millisecond
	handler.addTool(mcpgo.NewTool("late_success_probe"), blockingProbe(func(context.Context) *mcpgo.CallToolResult {
		// A write that was already committed when the deadline passed.
		return toolResult(map[string]bool{"committed": true})
	}))

	result := dispatchTool(t, handler, "late_success_probe", nil)
	if result.IsError {
		t.Fatalf("finished result was replaced by a timeout error: %#v", result)
	}
	assertJSONSubset(t, "late result", decodeJSONObject(t, result.Text), map[string]any{"committed": true})
}

func TestToolTimeoutIgnoresDeadlinesSetByTheCaller(t *testing.T) {
	handler := newContractHandler(t)
	handler.addTool(mcpgo.NewTool("caller_deadline_probe"), blockingProbe(func(ctx context.Context) *mcpgo.CallToolResult {
		return toolError("probe failed", map[string]interface{}{"details": fmt.Sprint(ctx.Err())})
	}))

	caller, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	result := dispatchToolContext(t, caller, handler, "caller_deadline_probe", nil)
	if !result.IsError {
		t.Fatalf("expected the probe's own error, got %#v", result)
	}
	if got := decodeJSONObject(t, result.Text)["error"]; got != "probe failed" {
		t.Fatalf("error = %v, want the handler's own error rather than the tool timeout hint", got)
	}
}

func TestToolTimeoutMessageNamesTheDefaultLimit(t *testing.T) {
	expired, expire := context.WithCancelCause(context.Background())
	expire(errToolTimeout)

	result, err := toolTimeoutResult(expired, defaultToolTimeout, toolError("Failed to run the probe query"), nil)
	if err != nil || result == nil || !result.IsError {
		t.Fatalf("toolTimeoutResult() = %#v, %v", result, err)
	}
	var response struct {
		Error string `json:"error"`
	}
	decodeToolError(t, result, &response)
	const want = "tool call exceeded 120s; narrow the query (time range, min_score, object_type, smaller limit)"
	if response.Error != want {
		t.Fatalf("error = %q, want %q", response.Error, want)
	}
}
