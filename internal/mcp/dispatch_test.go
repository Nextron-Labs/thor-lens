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
}

// dispatchRPC sends one request through the real dispatcher so tool and
// resource middleware, argument decoding and result encoding all run, unlike a
// direct handler call. An escaped panic fails the test instead of aborting the
// test binary: the SSE and stdio transports call HandleMessage on a bare
// goroutine, where the same panic would end the whole process.
func dispatchRPC(t *testing.T, ctx context.Context, h *Handler, method string, params any) rpcResult {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	response := func() (response any) {
		defer func() {
			if recovered := recover(); recovered != nil {
				t.Fatalf("panic escaped the MCP dispatcher: %v", recovered)
			}
		}()
		return h.server.HandleMessage(ctx, payload)
	}()
	elapsed := time.Since(start)

	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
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
		t.Fatalf("decode JSON-RPC response %s: %v", encoded, err)
	}
	result := rpcResult{Elapsed: elapsed, IsError: decoded.Result.IsError, Meta: decoded.Result.Meta}
	if len(decoded.Result.Content) > 0 {
		result.Text = decoded.Result.Content[0].Text
	}
	if decoded.Error != nil {
		result.RPCError = decoded.Error.Message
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
