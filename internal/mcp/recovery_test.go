package mcp

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

func TestToolPanicBecomesErrorAndReleasesRuntime(t *testing.T) {
	handler := newContractHandler(t)
	handler.addTool(mcpgo.NewTool("panic_probe"), func(context.Context, mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		runtimePanic()
		return nil, nil
	})

	result := dispatchTool(t, handler, "panic_probe", nil)
	if !strings.Contains(result.RPCError, "panic recovered in panic_probe tool handler") {
		t.Fatalf("panic response = %#v, want a JSON-RPC error naming the recovered panic", result)
	}
	if got := handler.ActiveRequestCount(); got != 0 {
		t.Fatalf("active request count after a panicking tool = %d, want 0", got)
	}
	// The unwound call must have released its query-generation lease, otherwise
	// the next live publication would wait for it forever.
	assertPublicationCompletes(t, handler)

	if followUp := dispatchTool(t, handler, "get_case_info", nil); followUp.IsError || followUp.RPCError != "" {
		t.Fatalf("tool call after a recovered panic failed: %#v", followUp)
	}
}

func TestResourcePanicBecomesErrorAndReleasesRuntime(t *testing.T) {
	handler := newContractHandler(t)
	handler.server.AddResource(mcpgo.NewResource("probe://panic", "panic probe"), func(context.Context, mcpgo.ReadResourceRequest) ([]mcpgo.ResourceContents, error) {
		runtimePanic()
		return nil, nil
	})

	result := dispatchRPC(t, context.Background(), handler, "resources/read", map[string]any{"uri": "probe://panic"})
	if !strings.Contains(result.RPCError, "panic recovered in probe://panic resource handler") {
		t.Fatalf("panic response = %#v, want a JSON-RPC error naming the recovered panic", result)
	}
	if got := handler.ActiveRequestCount(); got != 0 {
		t.Fatalf("active request count after a panicking resource = %d, want 0", got)
	}
}

// runtimePanic raises a runtime error, like the nil-map writes and bad indexes
// that real handler bugs produce, rather than an explicit panic call.
func runtimePanic() {
	var items []int
	_ = items[len(os.Args)] // out of range for every process: os.Args is never empty
}

// assertPublicationCompletes fails when a live publication cannot take the
// exclusive query-generation lock because a reader never released its lease.
func assertPublicationCompletes(t *testing.T, handler *Handler) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := handler.query.CommitQueryGeneration(nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("publication failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("publication is still blocked: a finished tool call leaked its query-generation lease")
	}
}
