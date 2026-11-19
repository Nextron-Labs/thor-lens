package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"runtime/debug"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/rs/zerolog/log"
)

// mcpSessionID is the ID of the MCP session that ctx belongs to: the
// Mcp-Session-Id of a Streamable HTTP session, the session of the legacy SSE
// stream, or "stdio".
func mcpSessionID(ctx context.Context) string {
	if session := mcpserver.ClientSessionFromContext(ctx); session != nil {
		return session.SessionID()
	}
	return ""
}

// withLoggedToolRecovery turns a panic in a tool call into a JSON-RPC error,
// as mcp-go's WithRecovery does, and logs it with its stack.
func withLoggedToolRecovery(next mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
	return func(ctx context.Context, request mcpgo.CallToolRequest) (result *mcpgo.CallToolResult, err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Error().Str("tool", request.Params.Name).Str("session", mcpSessionID(ctx)).
					Str("panic", fmt.Sprint(recovered)).Bytes("stack", debug.Stack()).Msg("MCP tool call panicked")
				result, err = nil, fmt.Errorf("panic recovered in %s tool handler: %v", request.Params.Name, recovered)
			}
		}()
		return next(ctx, request)
	}
}

// withLoggedResourceRecovery is withLoggedToolRecovery for resource reads.
func withLoggedResourceRecovery(next mcpserver.ResourceHandlerFunc) mcpserver.ResourceHandlerFunc {
	return func(ctx context.Context, request mcpgo.ReadResourceRequest) (contents []mcpgo.ResourceContents, err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Error().Str("resource", request.Params.URI).Str("session", mcpSessionID(ctx)).
					Str("panic", fmt.Sprint(recovered)).Bytes("stack", debug.Stack()).Msg("MCP resource read panicked")
				contents, err = nil, fmt.Errorf("panic recovered in %s resource handler: %v", request.Params.URI, recovered)
			}
		}()
		return next(ctx, request)
	}
}

// withMutationLog logs one info line for every call of a tool that writes
// (see toolClassByName), whether it changed something or failed: the tool,
// the MCP session and client, the agent run when the call names one, how
// many events it named, how many annotations it added, changed or removed,
// and the result. Arguments other than event counts and the run ID stay out
// of the log: tags, comments, labels and patterns are the analyst's or the
// agent's text, and evidence. A call that panics is logged as such here and
// with its stack by withLoggedToolRecovery.
func (h *Handler) withMutationLog(next mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
	return func(ctx context.Context, request mcpgo.CallToolRequest) (result *mcpgo.CallToolResult, err error) {
		if class, ok := toolClassByName[request.Params.Name]; !ok || class == readClass {
			return next(ctx, request)
		}
		started := time.Now()
		returned := false
		defer func() {
			outcome := mutationOutcomeOf(request, result, err, !returned)
			event := log.Info().Str("tool", request.Params.Name).Str("session", mcpSessionID(ctx))
			if client := mcpClientName(ctx); client != "" {
				event = event.Str("client", client)
			}
			if outcome.runID != "" {
				event = event.Str("run_id", outcome.runID)
			}
			if outcome.hiddenEvents != nil {
				event = event.Int64("hidden_events", *outcome.hiddenEvents)
			}
			elapsed := float64(time.Since(started)) / float64(time.Millisecond)
			event.Int("events", outcome.events).Int("changed", outcome.changed).Str("result", outcome.result).
				Float64("duration_ms", math.Round(elapsed*1000)/1000).Msg("MCP write tool call")
		}()
		result, err = next(ctx, request)
		returned = true
		return result, err
	}
}

// mutationOutcome is what the mutation log says about one call.
type mutationOutcome struct {
	runID        string
	events       int    // event IDs the call named
	changed      int    // annotations, filters or runs it added, changed or removed
	result       string // applied, unchanged, error or panic
	hiddenEvents *int64 // rows a saved exclusion filter hides
}

// mutationOutcomeOf reads the outcome of a write tool's call from its
// arguments and its JSON result.
func mutationOutcomeOf(request mcpgo.CallToolRequest, result *mcpgo.CallToolResult, err error, panicked bool) mutationOutcome {
	var outcome mutationOutcome
	arguments := request.GetArguments()
	if eventIDs, ok := arguments["event_ids"].([]any); ok {
		outcome.events = len(eventIDs)
	} else if eventID, ok := arguments["event_id"].(string); ok && eventID != "" {
		outcome.events = 1
	}
	if runID, ok := arguments["run_id"].(string); ok {
		// Only an ID that the provenance rules accept: the log line stays one
		// line of bounded size.
		if normalized, invalid := normalizeProvenanceID("run_id", runID); invalid == nil {
			outcome.runID = normalized
		}
	}
	switch {
	case panicked:
		outcome.result = "panic"
		return outcome
	case err != nil || result == nil || result.IsError:
		outcome.result = "error"
		return outcome
	}

	var reply struct {
		RunID        string `json:"run_id"`
		Status       string `json:"status"`
		AppliedCount *int   `json:"applied_count"`
		Added        bool   `json:"added"`
		Removed      bool   `json:"removed"`
		Created      bool   `json:"created"`
		Ended        bool   `json:"ended"`
		HiddenEvents *int64 `json:"hidden_events"`
	}
	if len(result.Content) > 0 {
		if text, ok := mcpgo.AsTextContent(result.Content[0]); ok {
			_ = json.Unmarshal([]byte(text.Text), &reply)
		}
	}
	if outcome.runID == "" {
		// begin_agent_run names the run it registered only in its reply.
		if normalized, invalid := normalizeProvenanceID("run_id", reply.RunID); invalid == nil {
			outcome.runID = normalized
		}
	}
	outcome.hiddenEvents = reply.HiddenEvents
	switch {
	case request.Params.Name == "begin_agent_run" || request.Params.Name == "create_selection":
		// Each call that succeeds registers a run or creates a selection.
		outcome.changed = 1
	case reply.AppliedCount != nil:
		outcome.changed = *reply.AppliedCount
	case reply.Status == itemApplied || reply.Status == "removed" || reply.Status == "relabeled",
		reply.Added, reply.Removed, reply.Created, reply.Ended:
		outcome.changed = 1
	}
	outcome.result = "unchanged"
	if outcome.changed > 0 {
		outcome.result = "applied"
	}
	return outcome
}
