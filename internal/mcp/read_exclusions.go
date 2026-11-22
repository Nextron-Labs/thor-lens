package mcp

import "github.com/mark3labs/mcp-go/mcp"

// The read tools that list or count timeline rows apply the analyst's saved
// exclusion filters, as search_events and the web UI's event list, facet
// counts and histograms do, so an agent sees the evidence and the numbers the
// analyst sees. respect_exclusions false opts out; exclusions_applied in the
// result says whether a saved filter was applied. Exact lookups (get_event,
// get_events_by_ids), get_log_line_neighborhood, which reconstructs the
// source file, and get_process_tree, which reconstructs a scan's process
// list, do not apply them.

// respectExclusionsArgument declares the opt-out of those tools.
func respectExclusionsArgument() mcp.ToolOption {
	return mcp.WithBoolean("respect_exclusions", mcp.Description("Apply the saved case exclusion filters (default true); false also returns and counts the events they hide"))
}

// readExclusionPatterns returns the saved exclusion patterns a read tool
// applies: none when the caller passed respect_exclusions false. The tool
// reports len(patterns) > 0 as exclusions_applied.
func (h *Handler) readExclusionPatterns(request mcp.CallToolRequest) ([]string, *mcp.CallToolResult) {
	if !mcp.ParseBoolean(request, "respect_exclusions", true) {
		return nil, nil
	}
	patterns, err := h.annotations.GetExclusionPatterns()
	if err != nil {
		return nil, toolError("Failed to load exclusion filters", map[string]interface{}{"details": err.Error()})
	}
	return patterns, nil
}
