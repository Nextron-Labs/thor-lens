package mcp

import (
	"context"
	"net/http"
	"testing"
	"time"

	mcpprotocol "github.com/NextronSystems/thor-lens/internal/mcp/protocol"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

func TestMCPToolSnapshotReadsFreshMetadataAndReturnsVersion(t *testing.T) {
	handler := newContractHandler(t)
	meta, err := timeline.LoadCaseMeta(handler.caseDir)
	if err != nil {
		t.Fatal(err)
	}
	meta.CaseName = "fresh-mcp-name"
	meta.SourceFiles = []string{"host1.jsonl", "host2.jsonl"}
	meta.SourceFormat = "thor-jsonlog-v3"
	meta.Hostnames = []string{"HOST1", "HOST2"}
	if err := meta.Save(handler.caseDir); err != nil {
		t.Fatal(err)
	}

	tool := handler.server.GetTool("get_case_info")
	if tool == nil {
		t.Fatal("get_case_info tool is not registered")
	}
	result, err := tool.Handler(context.Background(), callArgs(nil))
	var info CaseInfoResponse
	decodeToolResult(t, mustCall(t, result, err), &info)
	if info.CaseName != "fresh-mcp-name" || info.DataVersion != 1 || info.SourceFormat != "thor-jsonlog-v3" || len(info.SourceFiles) != 2 || len(info.Hostnames) != 2 || info.Hostnames[1] != "HOST2" {
		t.Fatalf("fresh MCP metadata = %#v", info)
	}
	if result.Meta == nil || result.Meta.AdditionalFields[mcpDataVersionField] != uint64(1) ||
		result.Meta.AdditionalFields[mcpprotocol.CaseActivationIDMetaField] != handler.caseActivationID {
		t.Fatalf("MCP result metadata = %#v", result.Meta)
	}

	if _, err := handler.query.CommitQueryGeneration(nil); err != nil {
		t.Fatal(err)
	}
	request := callArgs(nil)
	request.Params.Meta = &mcpgo.Meta{AdditionalFields: map[string]any{mcpDataVersionField: uint64(1)}}
	result, err = tool.Handler(context.Background(), request)
	if err != nil || result == nil || !result.IsError {
		t.Fatalf("stale MCP request result/error = %#v / %v", result, err)
	}
}

func TestMCPToolCaseActivationBindingRejectsSwitchBeforeExecution(t *testing.T) {
	handler := newContractHandler(t)
	if len(handler.caseActivationID) != 32 {
		t.Fatalf("case activation ID length = %d, want 32", len(handler.caseActivationID))
	}

	called := 0
	handler.addTool(mcpgo.NewTool("case_activation_probe"), func(_ context.Context, _ mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		called++
		return toolResult(map[string]bool{"called": true}), nil
	})
	tool := handler.server.GetTool("case_activation_probe")
	if tool == nil {
		t.Fatal("case activation probe tool is not registered")
	}

	// Clients that do not implement the optional binding extension remain
	// compatible and receive the activation ID in standard result metadata.
	result, err := tool.Handler(context.Background(), callArgs(nil))
	if err != nil || result == nil || result.IsError || called != 1 {
		t.Fatalf("unbound call result/error/calls = %#v / %v / %d", result, err, called)
	}
	if got := result.Meta.AdditionalFields[mcpprotocol.CaseActivationIDMetaField]; got != handler.caseActivationID {
		t.Fatalf("activation metadata = %#v, want %q", got, handler.caseActivationID)
	}

	stale := callArgs(nil)
	stale.Header = make(http.Header)
	stale.Header.Set(mcpprotocol.CaseActivationIDHeader, "previous-case-activation")
	result, err = tool.Handler(context.Background(), stale)
	if err != nil || result == nil || !result.IsError {
		t.Fatalf("stale activation result/error = %#v / %v", result, err)
	}
	if called != 1 {
		t.Fatalf("tool executed for stale case activation; calls = %d, want 1", called)
	}
	if got := result.Meta.AdditionalFields[mcpprotocol.CaseActivationIDMetaField]; got != handler.caseActivationID {
		t.Fatalf("stale response activation metadata = %#v, want %q", got, handler.caseActivationID)
	}

	bound := callArgs(nil)
	bound.Params.Meta = &mcpgo.Meta{AdditionalFields: map[string]any{
		mcpprotocol.CaseActivationIDMetaField: handler.caseActivationID,
	}}
	result, err = tool.Handler(context.Background(), bound)
	if err != nil || result == nil || result.IsError || called != 2 {
		t.Fatalf("bound call result/error/calls = %#v / %v / %d", result, err, called)
	}
}

func TestMCPSearchEventsFiltersAndEnrichesScanState(t *testing.T) {
	handler := newContractHandler(t)
	meta, err := timeline.LoadCaseMeta(handler.caseDir)
	if err != nil {
		t.Fatal(err)
	}
	first := time.Date(2026, 8, 23, 11, 0, 0, 0, time.UTC)
	last := first.Add(time.Minute)
	meta.Ingestion = &timeline.IngestionMeta{
		Lifecycle: "open",
		Scans: []timeline.IngestionScanMeta{{
			Hostname: "HOST1", ScanID: "scan-1", Coverage: "unknown",
			FirstReceivedAt: &first, LastReceivedAt: &last,
		}},
	}
	if err := meta.Save(handler.caseDir); err != nil {
		t.Fatal(err)
	}

	result, err := handler.handleSearchEvents(context.Background(), callArgs(map[string]any{
		"scan_states": "receiving", "include_untimed": true,
	}))
	var response struct {
		Events []EventResponse `json:"events"`
	}
	decodeToolResult(t, mustCall(t, result, err), &response)
	if len(response.Events) != 1 {
		t.Fatalf("receiving scan events = %d, want 1", len(response.Events))
	}
	event := response.Events[0]
	if event.ScanState != string(storage.ScanStateReceiving) || event.ScanCompletionEvidence != storage.ScanCompletionNotObserved ||
		event.ScanPopulationEligible == nil || *event.ScanPopulationEligible || event.ScanFirstReceivedAt == nil || event.ScanLastReceivedAt == nil {
		t.Fatalf("scan-enriched event = %#v", event)
	}

	aggregateResult, aggregateErr := handler.handleGetHostnameCounts(context.Background(), callArgs(nil))
	var aggregate struct {
		PopulationContext populationContext `json:"population_context"`
	}
	decodeToolResult(t, mustCall(t, aggregateResult, aggregateErr), &aggregate)
	if aggregate.PopulationContext.ScanStates[string(storage.ScanStateReceiving)] != 1 ||
		aggregate.PopulationContext.PopulationEligibleScans != 0 ||
		aggregate.PopulationContext.PopulationIneligibleScans != 1 ||
		aggregate.PopulationContext.Warning == "" {
		t.Fatalf("aggregate population context = %#v", aggregate.PopulationContext)
	}
}
