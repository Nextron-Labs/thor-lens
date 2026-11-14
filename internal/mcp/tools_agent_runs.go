package mcp

import (
	"context"
	"errors"
	"strings"

	mcpprotocol "github.com/NextronSystems/thor-lens/internal/mcp/protocol"
	"github.com/mark3labs/mcp-go/mcp"
)

// AgentRuns is the registry of the agent runs that may attribute annotations
// to themselves. The service keeps it, in memory, for the active case; a
// handler without one accepts no run provenance.
type AgentRuns interface {
	// Begin registers a new run of scenarioID and returns its ID and secret
	// token.
	Begin(scenarioID string) (runID, token string, err error)
	// Verify returns nil when token is the secret of runID and the run is
	// registered for scenarioID and still running, and otherwise an error that
	// says why it is not.
	Verify(runID, scenarioID, token string) error
	// End ends the registration of runID, whose token must be token.
	End(runID, token string) error
}

// SetAgentRuns gives the handler the registry its annotation write tools
// check run provenance against. It must be called before the handler serves.
func (h *Handler) SetAgentRuns(runs AgentRuns) {
	h.agentRuns = runs
}

// verifyRunProvenance refuses provenance that names a run the request cannot
// prove it belongs to: the run must be registered and running, and the request
// must carry its token in the AgentRunTokenHeader header.
func (h *Handler) verifyRunProvenance(request mcp.CallToolRequest, runID, scenarioID string) *mcp.CallToolResult {
	err := errNoAgentRuns
	if h.agentRuns != nil {
		err = h.agentRuns.Verify(runID, scenarioID, strings.TrimSpace(request.Header.Get(mcpprotocol.AgentRunTokenHeader)))
	}
	if err == nil {
		return nil
	}
	return toolError("Run provenance refused: "+err.Error(), map[string]interface{}{
		"run_id": runID,
		"hint": "Annotations are attributed only to a run registered with begin_agent_run, with the run's token in the " +
			mcpprotocol.AgentRunTokenHeader + " HTTP header, until end_agent_run. Leave out run_id and scenario_id to annotate without attribution.",
	})
}

// errNoAgentRuns is the refusal of a handler that has no run registry.
var errNoAgentRuns = errors.New("this server registers no agent runs (MCP over stdio)")

// registerAgentRunTools registers begin_agent_run and end_agent_run.
func (h *Handler) registerAgentRunTools() {
	h.addTool(mcp.NewTool("begin_agent_run",
		mcp.WithDescription("For agent harnesses: register a run of a scenario so that its tags, comments and bookmarks can be attributed to it and undone with it. "+
			"Returns the run_id and a secret run_token. Send the token in the "+mcpprotocol.AgentRunTokenHeader+" HTTP header of every later call, pass run_id and scenario_id with each annotation, and call end_agent_run when the run ends. "+
			"A registration expires after 30 minutes without a call that carries its token, and when the case closes or the service restarts."),
		mcp.WithString("scenario_id", mcp.Required(), mcp.Description("ID of the scenario the run executes")),
	), h.handleBeginAgentRun)
	h.addTool(mcp.NewTool("end_agent_run",
		mcp.WithDescription("End a run registered with begin_agent_run; its token must be in the "+mcpprotocol.AgentRunTokenHeader+" HTTP header. Annotations can no longer be attributed to the run."),
		mcp.WithString("run_id", mcp.Required(), mcp.Description("The run_id begin_agent_run returned")),
	), h.handleEndAgentRun)
}

func (h *Handler) handleBeginAgentRun(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	scenarioID, errResult := normalizeProvenanceID("scenario_id", mcp.ParseString(request, "scenario_id", ""))
	if errResult != nil {
		return errResult, nil
	}
	if scenarioID == "" {
		return toolError("scenario_id is required"), nil
	}
	if h.agentRuns == nil {
		return toolError("Run not registered: " + errNoAgentRuns.Error()), nil
	}
	runID, token, err := h.agentRuns.Begin(scenarioID)
	if err != nil {
		return toolError("Run not registered", map[string]interface{}{"details": err.Error()}), nil
	}
	return toolResult(map[string]interface{}{
		"run_id":       runID,
		"scenario_id":  scenarioID,
		"run_token":    token,
		"token_header": mcpprotocol.AgentRunTokenHeader,
	}), nil
}

func (h *Handler) handleEndAgentRun(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	runID := strings.TrimSpace(mcp.ParseString(request, "run_id", ""))
	if runID == "" {
		return toolError("run_id is required"), nil
	}
	if h.agentRuns == nil {
		return toolError("Run not ended: " + errNoAgentRuns.Error()), nil
	}
	if err := h.agentRuns.End(runID, strings.TrimSpace(request.Header.Get(mcpprotocol.AgentRunTokenHeader))); err != nil {
		return toolError("Run not ended: "+err.Error(), map[string]interface{}{"run_id": runID}), nil
	}
	return toolResult(map[string]interface{}{"run_id": runID, "ended": true}), nil
}
