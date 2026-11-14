package mcp

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	mcpprotocol "github.com/NextronSystems/thor-lens/internal/mcp/protocol"
	"github.com/NextronSystems/thor-lens/internal/storage"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

// acceptAnyAgentRun is the run registry of the tests of what the annotation
// tools write: it accepts the provenance of any run. The registry itself is
// tested in internal/server, where the service keeps it.
type acceptAnyAgentRun struct{}

func (acceptAnyAgentRun) Begin(string) (string, string, error) { return "run-test", "token-test", nil }
func (acceptAnyAgentRun) Verify(string, string, string) error  { return nil }
func (acceptAnyAgentRun) End(string, string) error             { return nil }

// oneAgentRun accepts only run-1 of scenario s1 with token secret.
type oneAgentRun struct{}

func (oneAgentRun) Begin(string) (string, string, error) { return "", "", errors.New("unused") }
func (oneAgentRun) End(string, string) error             { return errors.New("unused") }
func (oneAgentRun) Verify(runID, scenarioID, token string) error {
	if runID != "run-1" || scenarioID != "s1" || token != "secret" {
		return errors.New("run " + runID + " is not registered with this token")
	}
	return nil
}

// Every annotation write tool asks the registry before it records run
// provenance, refuses with the registry's reason and writes nothing; a
// handler without a registry (MCP over stdio) accepts no run provenance.
func TestAnnotationToolsVerifyRunProvenance(t *testing.T) {
	handler := newContractHandler(t)
	eventID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	call := func(token, tool string, arguments map[string]any) (bool, string) {
		registered := handler.server.GetTool(tool)
		request := callArgs(arguments)
		request.Header = http.Header{}
		if token != "" {
			request.Header.Set(mcpprotocol.AgentRunTokenHeader, token)
		}
		ctx, release := leasedContext(t, handler, context.Background())
		defer release()
		result, err := registered.Handler(ctx, request)
		if err != nil {
			t.Fatal(err)
		}
		text, _ := result.Content[0].(mcpgo.TextContent)
		return result.IsError, text.Text
	}
	provenance := func(arguments map[string]any) map[string]any {
		arguments["event_id"], arguments["run_id"], arguments["scenario_id"] = eventID, "run-1", "s1"
		return arguments
	}
	writes := map[string]func() map[string]any{
		"add_tag":      func() map[string]any { return provenance(map[string]any{"tag": "probe"}) },
		"add_comment":  func() map[string]any { return provenance(map[string]any{"comment": "probe"}) },
		"set_bookmark": func() map[string]any { return provenance(map[string]any{"label": "probe"}) },
		"apply_agent_annotation_bundle": func() map[string]any {
			return provenance(map[string]any{"tags": []any{"probe"}, "comment": "probe", "gate_version": storage.AnnotationGateScoreShadowV1})
		},
	}

	handler.SetAgentRuns(nil)
	if refused, text := call("secret", "add_tag", writes["add_tag"]()); !refused || !strings.Contains(text, "registers no agent runs") {
		t.Fatalf("add_tag without a registry = %v %s, want a refusal", refused, text)
	}

	handler.SetAgentRuns(oneAgentRun{})
	for tool, arguments := range writes {
		if refused, text := call("wrong", tool, arguments()); !refused || !strings.Contains(text, "Run provenance refused: run run-1 is not registered with this token") {
			t.Errorf("%s with a wrong token = %v %s, want the registry's refusal", tool, refused, text)
		}
	}
	if tags, err := handler.annotations.GetTags(eventID); err != nil || len(tags) != 0 {
		t.Fatalf("tags after refused calls = %v (%v), want none", tags, err)
	}
	if provenanceRecords, err := handler.annotations.GetAnnotationProvenance(storage.AnnotationProvenanceFilter{RunID: "run-1"}); err != nil || len(provenanceRecords) != 0 {
		t.Fatalf("provenance after refused calls = %v (%v), want none", provenanceRecords, err)
	}
	// The bundle's own checks need a seed and a related child; its accepted
	// calls are covered by the bundle tests.
	delete(writes, "apply_agent_annotation_bundle")
	for tool, arguments := range writes {
		if refused, text := call("secret", tool, arguments()); refused {
			t.Errorf("%s with the run's token = %s, want it applied", tool, text)
		}
	}
}
