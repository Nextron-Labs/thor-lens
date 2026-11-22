package mcp

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

const (
	processTreeScopeLineage = "lineage"
	processTreeScopeAll     = "all"

	// maxProcessCommandBytes cuts the command line of a process in a tree. A
	// browser helper's runs to more than a kilobyte, and a tree lists many.
	maxProcessCommandBytes = 512
)

// registerProcessTreeTool registers get_process_tree.
func (h *Handler) registerProcessTreeTool() {
	h.addTool(mcp.NewTool("get_process_tree",
		mcp.WithDescription("Get the process tree around a process event from the processes THOR logged in the same scan: ancestors, descendants and siblings in tree order (parent_id names the parent's id). It is the scan's snapshot, not a history of process starts. A node without event_id is an ancestor THOR did not log; parent_inferred marks a parent link that rests on THOR's ancestor chain, not a PID. Saved exclusion filters are not applied."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("Event ID of a process event to use as the pivot")),
		mcp.WithString("scope", mcp.Description("lineage (default): the pivot, its ancestors, descendants and siblings; all: every process of the scan"), mcp.Enum(processTreeScopeLineage, processTreeScopeAll)),
		mcp.WithNumber("limit", mcp.Description("Maximum processes (default 50, max 500); the pivot and its ancestors are kept first"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
	), h.handleGetProcessTree)
}

// handleGetProcessTree handles the get_process_tree tool.
func (h *Handler) handleGetProcessTree(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventID := strings.TrimSpace(mcp.ParseString(request, "event_id", ""))
	if eventID == "" {
		return toolError("event_id is required"), nil
	}
	scope := strings.ToLower(strings.TrimSpace(mcp.ParseString(request, "scope", processTreeScopeLineage)))
	if scope != processTreeScopeLineage && scope != processTreeScopeAll {
		return toolError("scope must be lineage or all"), nil
	}
	limit, errResult := parsePositiveBoundedArgument(request, "limit", 50, MaxLimit)
	if errResult != nil {
		return errResult, nil
	}

	tree, err := h.query.GetProcessTreeContext(ctx, eventID)
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return toolError("Event not found", map[string]interface{}{"event_id": eventID}), nil
		case errors.Is(err, storage.ErrProcessTreePivotNotProcess):
			return toolError("Event is not a process event", map[string]interface{}{"event_id": eventID}), nil
		case errors.Is(err, storage.ErrProcessTreePivotMissingPID):
			return toolError("Event has no valid object.pid", map[string]interface{}{"event_id": eventID}), nil
		default:
			return toolError("Failed to get process tree", map[string]interface{}{"event_id": eventID, "details": err.Error()}), nil
		}
	}

	processes, total := tree.Select(scope == processTreeScopeAll, limit)
	for index := range processes {
		processes[index].Command, _ = truncateWithMarker(processes[index].Command, maxProcessCommandBytes)
	}
	return toolResult(map[string]interface{}{
		"event_id":      tree.Pivot.EventID,
		"pivot_node_id": tree.PivotNodeID,
		"scope":         scope,
		"processes":     processes,
		"count":         len(processes),
		"total":         total,
		"has_more":      total > len(processes),
		// The processes THOR logged in the scan, whatever the scope.
		"scan_process_count": tree.ProcessCount,
		"scan_truncated":     tree.Truncated,
		"ordering":           "tree order: parent before children, siblings by start time and PID",
	}), nil
}
