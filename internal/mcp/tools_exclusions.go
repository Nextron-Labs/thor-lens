package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
)

// add_exclusion_filter saves a pattern that hides a row with at least
// exclusionConfirmScore, or more than exclusionConfirmRows rows, only with
// confirm: true. 60 is the lowest score of THOR's Warning band, the findings
// an analyst reviews. One precise noise pattern stays well below the row
// limit: on the 1.86-million-row Windows test case, the WER report archive
// folder hides 97 rows and the folder of a downloaded tool 415, while
// folder-wide patterns such as C:\Windows\WinSxS (808,320 rows) and
// C:\Windows\System32 (152,882) reach far beyond it.
const (
	exclusionConfirmScore = 60
	exclusionConfirmRows  = 1000
)

// maxMCPClientNameBytes bounds the client name an exclusion filter records.
const maxMCPClientNameBytes = 128

// registerExclusionTools registers exclusion filter management tools
func (h *Handler) registerExclusionTools() {
	// list_exclusion_filters - List all exclusion patterns
	h.addAnnotationTool(mcp.NewTool("list_exclusion_filters",
		mcp.WithDescription("List the saved exclusion filters, their IDs, and who saved each: origin is analyst (the web UI), agent (an MCP client, with its client name and run_id when known), or unknown (saved before THOR Lens recorded it, which counts as the analyst's). A filter hides every event whose entity, title, or raw object contains its pattern (case-insensitive substring, no wildcards). search_events, the web UI timeline, and the read tools that list or count timeline rows (unless respect_exclusions is false) apply saved filters, including find_related_events for its entity and temporal matches; exact lookups by event ID, find_related_events' reference matches, get_log_line_neighborhood and get_process_tree do not."),
	), h.handleListExclusionFilters)

	// add_exclusion_filter - Add an exclusion pattern. It counts the rows the
	// pattern hides, which reads DuckDB, so it takes a generation lease.
	addOptions := []mcp.ToolOption{
		mcp.WithDescription(fmt.Sprintf("Save an exclusion filter for the case. It hides every event whose entity, title, or raw object contains the pattern as a case-insensitive substring, from the analyst's web UI timeline in every tab and later session as well as from you. There are no wildcards, and a short fragment such as a folder name also hides high-score findings that mention it, so use the most specific text that covers only the noise. search_events and the read tools that list or count timeline rows (unless respect_exclusions is false) apply saved filters, including find_related_events for its entity and temporal matches, so the built-in agents do not find the hidden events through them either; exact lookups by event ID, find_related_events' reference matches, get_log_line_neighborhood and get_process_tree still return them. The tool counts the rows first: hidden_events (timeline rows the pattern hides, regardless of other filters), total_events and hidden_max_score. If the pattern hides a row with score %d or more, or more than %d rows, nothing is saved unless confirm is true: the tool error previews those counts instead. The filter records origin agent, your client name and the run_id and scenario_id you pass; the analyst sees them, only the analyst can remove an analyst's filter, and undoing the run withdraws the filter. If the filter hides more than intended, remove it with remove_exclusion_filter and the returned id. A pattern that is already saved is left unchanged and reported with created: false.", exclusionConfirmScore, exclusionConfirmRows)),
		mcp.WithString("pattern", mcp.Required(), mcp.Description("Text to hide, matched as a case-insensitive substring of the event's entity, title, and raw object. '*' and '?' match only themselves.")),
		mcp.WithString("filter_type", mcp.Description("Label stored with the filter: 'entity' (default) or 'path'. It does not change what the pattern matches."), mcp.Enum("entity", "path")),
		mcp.WithBoolean("confirm", mcp.Description(fmt.Sprintf("Save a pattern that hides a row with score %d or more, or more than %d rows. Pass it only after checking the preview the call without it returns.", exclusionConfirmScore, exclusionConfirmRows))),
	}
	addOptions = append(addOptions, annotationProvenanceToolOptions()...)
	h.addTool(mcp.NewTool("add_exclusion_filter", addOptions...), h.handleAddExclusionFilter)

	// remove_exclusion_filter - Remove an exclusion filter
	h.addAnnotationTool(mcp.NewTool("remove_exclusion_filter",
		mcp.WithDescription("Remove an exclusion filter that an agent saved, by ID. A filter the analyst saved, or one whose origin is unknown, is refused with a tool error: only the analyst removes it, in the web UI."),
		mcp.WithNumber("id", mcp.Required(), mcp.Description("The exclusion filter ID to remove"), integerArgument(), mcp.Min(1)),
	), h.handleRemoveExclusionFilter)
}

// ExclusionFilter is re-exported from storage for convenience
type ExclusionFilter = storage.ExclusionFilter

// handleListExclusionFilters handles the list_exclusion_filters tool
func (h *Handler) handleListExclusionFilters(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	filters, err := h.annotations.GetExclusionFilters()
	if err != nil {
		return toolError("Failed to list exclusion filters", map[string]interface{}{"details": err.Error()}), nil
	}

	if filters == nil {
		filters = []ExclusionFilter{}
	}

	return toolResult(map[string]interface{}{
		"filters": filters,
		"count":   len(filters),
	}), nil
}

// handleAddExclusionFilter handles the add_exclusion_filter tool
func (h *Handler) handleAddExclusionFilter(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	pattern, errResult := normalizeTextArgument("pattern", mcp.ParseString(request, "pattern", ""), storage.NormalizeExclusionPattern)
	if errResult != nil {
		return errResult, nil
	}

	filterType := mcp.ParseString(request, "filter_type", "entity")
	if filterType != "entity" && filterType != "path" {
		filterType = "entity"
	}
	provenance, hasProvenance, errResult := h.parseAnnotationProvenance(request)
	if errResult != nil {
		return errResult, nil
	}

	// Count before saving, so a failed count leaves the case unchanged.
	matches, err := h.query.CountExclusionMatchesContext(ctx, pattern)
	if err != nil {
		return toolError("Failed to count the events the pattern hides; the filter was not saved", map[string]interface{}{"details": err.Error()}), nil
	}
	preview := map[string]interface{}{
		"pattern":          pattern,
		"filter_type":      filterType,
		"hidden_events":    matches.HiddenRows,
		"total_events":     matches.TotalRows,
		"hidden_max_score": matches.MaxHiddenScore,
		"count_basis":      "timeline_rows",
	}
	if reasons := exclusionConfirmReasons(matches); len(reasons) > 0 && !mcp.ParseBoolean(request, "confirm", false) {
		preview["confirm_required"] = true
		preview["confirm_reasons"] = reasons
		return toolError(fmt.Sprintf(
			"Not saved: the pattern hides %d of %d timeline rows (%s). The analyst loses them from view in every tab, and later agent runs do not see them either. search_events with the pattern as query lists them. To save the filter anyway, call add_exclusion_filter again with confirm: true; otherwise use a more specific pattern.",
			matches.HiddenRows, matches.TotalRows, strings.Join(reasons, "; ")), preview), nil
	}

	origin := storage.ExclusionFilterOrigin{Origin: storage.ExclusionOriginAgent, Client: mcpClientName(ctx)}
	if hasProvenance {
		origin.RunID, origin.ScenarioID = provenance.RunID, provenance.ScenarioID
	}
	id, created, err := h.annotations.AddExclusionFilterWithOrigin(pattern, filterType, origin)
	if err != nil {
		return toolError("Failed to add exclusion filter", map[string]interface{}{"details": err.Error()}), nil
	}
	message := fmt.Sprintf("Exclusion filter '%s' added with ID %d", pattern, id)
	if !created {
		message = fmt.Sprintf("Exclusion filter '%s' already exists with ID %d and was left unchanged", pattern, id)
	}
	message += fmt.Sprintf("; it hides %d of %d timeline rows", matches.HiddenRows, matches.TotalRows)
	if matches.MaxHiddenScore != nil {
		message += fmt.Sprintf(" (highest score %g)", *matches.MaxHiddenScore)
	}

	preview["success"] = true
	preview["id"] = id
	preview["created"] = created
	preview["message"] = message
	return toolResult(preview), nil
}

// exclusionConfirmReasons says why saving a pattern with these matches needs
// confirm: true; it is empty when it does not.
func exclusionConfirmReasons(matches *storage.ExclusionMatches) []string {
	var reasons []string
	if matches.MaxHiddenScore != nil && *matches.MaxHiddenScore >= exclusionConfirmScore {
		reasons = append(reasons, fmt.Sprintf("it hides rows with score %d or more, the highest %g", exclusionConfirmScore, *matches.MaxHiddenScore))
	}
	if matches.HiddenRows > exclusionConfirmRows {
		reasons = append(reasons, fmt.Sprintf("it hides more than %d rows", exclusionConfirmRows))
	}
	return reasons
}

// mcpClientName returns the name the MCP client gave in initialize, trimmed,
// without control, format or other unprintable characters, and cut to
// maxMCPClientNameBytes bytes. It is empty when the client gave none or the
// transport keeps no session that remembers it: stdio and the legacy SSE
// transport keep one, stateless Streamable HTTP does not.
func mcpClientName(ctx context.Context) string {
	raw := sessionClientName(ctx)
	if session, ok := mcpserver.ClientSessionFromContext(ctx).(mcpserver.SessionWithClientInfo); ok && raw == "" {
		raw = session.GetClientInfo().Name
	}
	name := strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, raw))
	for len(name) > maxMCPClientNameBytes {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return strings.TrimSpace(name)
}

// handleRemoveExclusionFilter handles the remove_exclusion_filter tool
func (h *Handler) handleRemoveExclusionFilter(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	id := mcp.ParseInt64(request, "id", 0)
	if id == 0 {
		return toolError("id is required"), nil
	}

	removed, err := h.annotations.RemoveAgentExclusionFilterIfPresent(id)
	var owner *storage.ExclusionFilterOwnerError
	if errors.As(err, &owner) {
		return toolError(
			fmt.Sprintf("Not removed: %s. MCP clients remove only the filters an agent saved; ask the analyst to remove this one in the web UI.", owner.Error()),
			map[string]interface{}{"id": id, "origin": owner.Origin},
		), nil
	}
	if err != nil {
		return toolError("Failed to remove exclusion filter", map[string]interface{}{"details": err.Error()}), nil
	}

	return removeResult(removed,
		fmt.Sprintf("Exclusion filter %d removed", id),
		fmt.Sprintf("No exclusion filter has ID %d; nothing was removed. list_exclusion_filters returns the saved filters and their IDs.", id),
		map[string]interface{}{"id": id},
	), nil
}
