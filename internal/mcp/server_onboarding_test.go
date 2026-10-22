package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

func TestMCPInitializeProvidesAnalystWorkflowInstructions(t *testing.T) {
	handler := newContractHandler(t)
	request := mcpgo.JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      mcpgo.NewRequestId(int64(1)),
		Request: mcpgo.Request{Method: "initialize"},
	}
	payload, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	responsePayload, err := json.Marshal(handler.server.HandleMessage(t.Context(), payload))
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		Result struct {
			Instructions string `json:"instructions"`
		} `json:"result"`
	}
	if err := json.Unmarshal(responsePayload, &response); err != nil {
		t.Fatalf("decode initialize response %q: %v", responsePayload, err)
	}
	for _, want := range []string{
		"Start with get_case_info",
		"absence from a receiving, partial",
		"not negative evidence",
		"get_event_statistics, find_hosts, get_host, and list_scans",
		"not automatically forensic relationships",
		"preserve human-versus-AI attribution",
	} {
		if !strings.Contains(response.Result.Instructions, want) {
			t.Fatalf("initialize instructions do not contain %q:\n%s", want, response.Result.Instructions)
		}
	}
}

func TestRegisteredCatalogueCountsMatchSetupMetadataConstants(t *testing.T) {
	handler := newContractHandler(t)
	if got := len(handler.server.ListTools()); got != RegisteredToolCount {
		t.Fatalf("registered tool count = %d, setup metadata constant = %d", got, RegisteredToolCount)
	}

	request := mcpgo.JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      mcpgo.NewRequestId(int64(1)),
		Request: mcpgo.Request{Method: "resources/list"},
	}
	payload, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	responsePayload, err := json.Marshal(handler.server.HandleMessage(t.Context(), payload))
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		Result struct {
			Resources []json.RawMessage `json:"resources"`
		} `json:"result"`
	}
	if err := json.Unmarshal(responsePayload, &response); err != nil {
		t.Fatalf("decode resources/list response %q: %v", responsePayload, err)
	}
	if got := len(response.Result.Resources); got != RegisteredResourceCount {
		t.Fatalf("registered resource count = %d, setup metadata constant = %d", got, RegisteredResourceCount)
	}
}
