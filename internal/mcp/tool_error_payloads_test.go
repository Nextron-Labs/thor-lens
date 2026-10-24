package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"testing"

	mcpprotocol "github.com/NextronSystems/thor-lens/internal/mcp/protocol"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

// jsonToolErrorProblem returns what is wrong with a failed tool call's result,
// or "" when it is what docs/MCP.md ("Errors") promises: a tool error whose
// text is a JSON object with a non-empty "error" string, and whose _meta names
// the case activation.
func jsonToolErrorProblem(handler *Handler, result rpcResult) string {
	var payload map[string]any
	if result.RPCError != "" || !result.IsError || json.Unmarshal([]byte(result.Text), &payload) != nil {
		return fmt.Sprintf("isError %v %q (JSON-RPC error %q), want a tool error whose text is a JSON object", result.IsError, result.Text, result.RPCError)
	}
	if message, _ := payload["error"].(string); message == "" {
		return fmt.Sprintf("%s, want a non-empty error string", result.Text)
	}
	if result.Meta[mcpprotocol.CaseActivationIDMetaField] != handler.caseActivationID {
		return fmt.Sprintf("_meta %v, want %s %q", result.Meta, mcpprotocol.CaseActivationIDMetaField, handler.caseActivationID)
	}
	return ""
}

func TestFailedResultsAlwaysJSONWithError(t *testing.T) {
	handler := newContractHandler(t)

	// A result that cannot be encoded: JSON has no NaN.
	unencodable := map[string]any{"score": math.NaN()}
	probes := map[string]func() *mcpgo.CallToolResult{
		"unencodable_result_probe":            func() *mcpgo.CallToolResult { return toolResult(unencodable) },
		"unencodable_error_details_probe":     func() *mcpgo.CallToolResult { return toolError("probe failed", unencodable) },
		"unencodable_population_result_probe": func() *mcpgo.CallToolResult { return populationToolResult(unencodable) },
	}
	for name, probe := range probes {
		handler.addTool(mcpgo.NewTool(name), func(context.Context, mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
			return probe(), nil
		})
	}
	for name := range probes {
		if problem := jsonToolErrorProblem(handler, dispatchTool(t, handler, name, map[string]any{})); problem != "" {
			t.Errorf("%s: %s", name, problem)
		}
	}

	// Once the case is being deactivated, every tool refuses the call.
	tools := listToolsOverRPC(t, handler)
	handler.BeginClose()
	failing, example := 0, ""
	for _, tool := range tools {
		if problem := jsonToolErrorProblem(handler, dispatchTool(t, handler, tool.Name, map[string]any{})); problem != "" {
			failing++
			example = tool.Name + ": " + problem
		}
	}
	if failing > 0 {
		t.Errorf("%d of %d tools answer a call during deactivation with a result that is not a JSON tool error; for example %s", failing, len(tools), example)
	}
}
