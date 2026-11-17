package mcp

import (
	"context"
	"sync"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

// slotProbe registers slot_probe on handler. Each call reports on started
// that it runs and then waits for a value on finish.
func slotProbe(handler *Handler) (started chan struct{}, finish chan struct{}) {
	started, finish = make(chan struct{}, 64), make(chan struct{})
	handler.addTool(mcpgo.NewTool("slot_probe"), func(ctx context.Context, _ mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		started <- struct{}{}
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return toolResult(map[string]any{"done": true}), nil
	})
	return started, finish
}

// At most 16 tool calls run at once, whichever transport sends them. A call
// over that waits until one of them has finished, and then runs.
func TestToolCallsOverTheLimitWaitForAFreeSlot(t *testing.T) {
	const limit = 16
	handler := newContractHandler(t)
	started, finish := slotProbe(handler)
	// A failed test lets the calls end instead of waiting for their timeout.
	finishAll := sync.OnceFunc(func() { close(finish) })
	defer finishAll()
	var results []<-chan rpcResult
	for range limit {
		results = append(results, dispatchToolAsync(handler, "slot_probe", nil))
	}
	for range limit {
		waitForMCPHandlerSignal(t, started, "a call within the limit to start")
	}

	waiting := dispatchToolAsync(handler, "slot_probe", nil)
	select {
	case <-started:
		t.Fatalf("call %d started while %d calls ran, want it to wait", limit+1, limit)
	case <-time.After(300 * time.Millisecond):
	}

	finish <- struct{}{}
	waitForMCPHandlerSignal(t, started, "the waiting call to start once a call finished")
	finishAll()
	for _, result := range append(results, waiting) {
		select {
		case got := <-result:
			if got.IsError || got.RPCError != "" || got.Panic != nil || got.Err != nil {
				t.Errorf("slot_probe = %#v, want a result", got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a slot_probe call did not finish")
		}
	}
	if got := handler.ActiveRequestCount(); got != 0 {
		t.Fatalf("active request count after the calls = %d, want 0", got)
	}
}

// A call that finds no free slot within the wait is refused with an error the
// client can retry. Closing the case ends a wait at once.
func TestToolCallOverTheLimitIsRefusedAfterTheWait(t *testing.T) {
	handler := newContractHandler(t)
	handler.toolCalls = make(chan struct{}, 1)
	handler.toolCallWait = 50 * time.Millisecond
	started, finish := slotProbe(handler)
	defer close(finish)
	running := dispatchToolAsync(handler, "slot_probe", nil)
	waitForMCPHandlerSignal(t, started, "the call within the limit to start")

	refused := dispatchTool(t, handler, "slot_probe", nil)
	if !refused.IsError {
		t.Fatalf("call over the limit = %#v, want a tool error", refused)
	}
	assertJSONSubset(t, "refusal", decodeJSONObject(t, refused.Text), map[string]any{
		"error":                     "THOR Lens is busy: 1 MCP tool calls are running and none finished within 50ms; retry the call",
		"retryable":                 true,
		"max_concurrent_tool_calls": 1.0,
	})
	assertJSONSubset(t, "refusal _meta", refused.Meta, map[string]any{"thor_lens_case_activation_id": handler.caseActivationID})

	handler.toolCallWait = time.Minute
	waiting := dispatchToolAsync(handler, "slot_probe", nil)
	deadline := time.Now().Add(2 * time.Second)
	for handler.ActiveRequestCount() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the second call did not start to wait")
		}
		time.Sleep(5 * time.Millisecond)
	}
	handler.BeginClose()
	for _, result := range []<-chan rpcResult{waiting, running} {
		select {
		case got := <-result:
			if got.RPCError != "" || got.Panic != nil || got.Err != nil {
				t.Errorf("call after the close = %#v, want a tool result", got)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("a call did not end when the case closed")
		}
	}
	if got := decodeJSONObject(t, dispatchTool(t, handler, "slot_probe", nil).Text)["error"]; got != "active case is being deactivated" {
		t.Errorf("call after the close = %v, want the deactivation refusal", got)
	}
}
