package mcp

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	mcpprotocol "github.com/NextronSystems/thor-lens/internal/mcp/protocol"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

func TestHandlerCloseCancelsAndWaitsForDetachedToolInvocation(t *testing.T) {
	lifecycleCtx, cancelLifecycle := context.WithCancel(context.Background())
	handler := &Handler{
		lifecycleCtx:    lifecycleCtx,
		cancelLifecycle: cancelLifecycle,
	}
	started := make(chan struct{})
	cancelled := make(chan struct{})
	allowReturn := make(chan struct{})
	callReturned := make(chan struct{})

	wrapped := handler.withToolLifecycle(func(ctx context.Context, _ mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		<-allowReturn
		return mcpgo.NewToolResultText("done"), nil
	})
	go func() {
		defer close(callReturned)
		_, _ = wrapped(context.WithoutCancel(context.Background()), mcpgo.CallToolRequest{})
	}()

	waitForMCPHandlerSignal(t, started, "detached tool invocation to start")
	if got := handler.ActiveRequestCount(); got != 1 {
		t.Fatalf("active request count = %d, want 1", got)
	}
	closeReturned := make(chan struct{})
	go func() {
		handler.Close()
		close(closeReturned)
	}()
	waitForMCPHandlerSignal(t, cancelled, "detached tool invocation cancellation")
	select {
	case <-closeReturned:
		t.Fatal("Close returned before the detached tool invocation released the runtime")
	case <-time.After(50 * time.Millisecond):
	}

	close(allowReturn)
	waitForMCPHandlerSignal(t, callReturned, "detached tool invocation to return")
	waitForMCPHandlerSignal(t, closeReturned, "handler close to return")
	if got := handler.ActiveRequestCount(); got != 0 {
		t.Fatalf("active request count after close = %d, want 0", got)
	}
}

func TestHandlerBeginCloseCancelsDetachedToolWithoutWaiting(t *testing.T) {
	lifecycleCtx, cancelLifecycle := context.WithCancel(context.Background())
	handler := &Handler{
		lifecycleCtx:    lifecycleCtx,
		cancelLifecycle: cancelLifecycle,
	}
	started := make(chan struct{})
	cancelled := make(chan struct{})
	allowReturn := make(chan struct{})
	callReturned := make(chan struct{})

	wrapped := handler.withToolLifecycle(func(ctx context.Context, _ mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		<-allowReturn
		return mcpgo.NewToolResultText("done"), nil
	})
	go func() {
		defer close(callReturned)
		_, _ = wrapped(context.WithoutCancel(context.Background()), mcpgo.CallToolRequest{})
	}()

	waitForMCPHandlerSignal(t, started, "detached tool invocation to start")
	handler.BeginClose()
	waitForMCPHandlerSignal(t, cancelled, "detached tool invocation cancellation")
	select {
	case <-callReturned:
		t.Fatal("detached tool returned before the test released it")
	default:
	}
	if _, _, acquired := handler.acquireRequest(context.Background()); acquired {
		t.Fatal("BeginClose accepted new MCP work")
	}

	close(allowReturn)
	handler.Close()
	waitForMCPHandlerSignal(t, callReturned, "detached tool invocation to return")
}

func TestResourceLifecycleRejectsStaleCaseActivationBeforeExecution(t *testing.T) {
	lifecycleCtx, cancelLifecycle := context.WithCancel(context.Background())
	handler := &Handler{
		caseActivationID: "current-activation",
		lifecycleCtx:     lifecycleCtx,
		cancelLifecycle:  cancelLifecycle,
	}
	t.Cleanup(handler.Close)

	called := 0
	wrapped := handler.withResourceLifecycle(func(_ context.Context, _ mcpgo.ReadResourceRequest) ([]mcpgo.ResourceContents, error) {
		called++
		return []mcpgo.ResourceContents{mcpgo.TextResourceContents{URI: "case://info", Text: "ok"}}, nil
	})
	request := mcpgo.ReadResourceRequest{Header: make(http.Header)}
	request.Header.Set(mcpprotocol.CaseActivationIDHeader, "previous-activation")

	_, err := wrapped(context.Background(), request)
	if err == nil || !strings.Contains(err.Error(), "active case changed") {
		t.Fatalf("stale resource error = %v, want active-case change", err)
	}
	if called != 0 {
		t.Fatalf("resource executed for stale activation; calls = %d", called)
	}

	request.Header.Set(mcpprotocol.CaseActivationIDHeader, handler.caseActivationID)
	if _, err := wrapped(context.Background(), request); err != nil {
		t.Fatalf("bound resource error = %v", err)
	}
	if called != 1 {
		t.Fatalf("bound resource calls = %d, want 1", called)
	}
}

func waitForMCPHandlerSignal(t *testing.T, signal <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", description)
	}
}
