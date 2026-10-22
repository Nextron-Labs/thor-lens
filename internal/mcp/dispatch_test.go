package mcp

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// rpcResult is the decoded response of one JSON-RPC request sent through
// MCPServer.HandleMessage, the entry point shared by every MCP transport.
type rpcResult struct {
	Elapsed time.Duration
	// RPCError is the JSON-RPC error message; it is empty for a result response.
	RPCError string
	IsError  bool
	Text     string
	Meta     map[string]any
	// Panic is a panic that escaped the dispatcher; Err is a transport-level
	// problem with the response itself.
	Panic any
	Err   error
}

// sendRPC sends one request through the real dispatcher so tool and resource
// middleware, argument decoding and result encoding all run, unlike a direct
// handler call. It never fails the test, so it is safe to call from a goroutine.
func sendRPC(ctx context.Context, h *Handler, method string, params any) (result rpcResult) {
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return rpcResult{Err: err}
	}
	start := time.Now()
	var response any
	func() {
		defer func() { result.Panic = recover() }()
		response = h.server.HandleMessage(ctx, payload)
	}()
	result.Elapsed = time.Since(start)
	if result.Panic != nil {
		return result
	}

	encoded, err := json.Marshal(response)
	if err != nil {
		result.Err = err
		return result
	}
	var decoded struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			Meta map[string]any `json:"_meta"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		result.Err = err
		return result
	}
	result.IsError, result.Meta = decoded.Result.IsError, decoded.Result.Meta
	if len(decoded.Result.Content) > 0 {
		result.Text = decoded.Result.Content[0].Text
	}
	if decoded.Error != nil {
		result.RPCError = decoded.Error.Message
	}
	return result
}

// dispatchRPC is sendRPC for the test goroutine. An escaped panic fails the
// test instead of aborting the test binary: the SSE and stdio transports call
// HandleMessage on a bare goroutine, where the same panic would end the whole
// process.
func dispatchRPC(t *testing.T, ctx context.Context, h *Handler, method string, params any) rpcResult {
	t.Helper()
	result := sendRPC(ctx, h, method, params)
	if result.Panic != nil {
		t.Fatalf("panic escaped the MCP dispatcher: %v", result.Panic)
	}
	if result.Err != nil {
		t.Fatalf("JSON-RPC response problem: %v", result.Err)
	}
	return result
}

// dispatchTool calls a tool through HandleMessage with a background context.
func dispatchTool(t *testing.T, h *Handler, name string, arguments map[string]any) rpcResult {
	t.Helper()
	return dispatchToolContext(t, context.Background(), h, name, arguments)
}

// dispatchToolContext calls a tool through HandleMessage on behalf of ctx.
func dispatchToolContext(t *testing.T, ctx context.Context, h *Handler, name string, arguments map[string]any) rpcResult {
	t.Helper()
	return dispatchRPC(t, ctx, h, "tools/call", map[string]any{"name": name, "arguments": arguments})
}

// dispatchToolAsync starts a tool call and returns the channel that delivers
// its result, for tests that must observe whether a call is still waiting.
func dispatchToolAsync(h *Handler, name string, arguments map[string]any) <-chan rpcResult {
	done := make(chan rpcResult, 1)
	go func() {
		done <- sendRPC(context.Background(), h, "tools/call", map[string]any{"name": name, "arguments": arguments})
	}()
	return done
}
