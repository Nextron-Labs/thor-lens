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
