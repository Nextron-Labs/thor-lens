package mcp

import (
	"context"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"
)

// registerAnnotationBundleTools registers the fail-closed mutation path used
// by score-shadow workers. Tag, comment, bookmark, and provenance writes are
// committed together by the annotations store.
func (h *Handler) registerAnnotationBundleTools() {
	options := []mcp.ToolOption{
		mcp.WithDescription("Atomically apply a score-shadow agent tag/comment pair and optional bookmark with complete structured provenance."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("Exact child event ID to annotate")),
		mcp.WithArray("tags", mcp.Required(), mcp.Description("One or more agent tags"), mcp.WithStringItems()),
		mcp.WithString("comment", mcp.Required(), mcp.Description("Factual comment linking the child to its evidence")),
		mcp.WithBoolean("bookmark", mcp.Description("Also bookmark the event (default false)")),
		mcp.WithString("bookmark_label", mcp.Description("Optional bookmark label")),
	}
	options = append(options, annotationProvenanceToolOptions()...)
	h.addTool(mcp.NewTool("apply_agent_annotation_bundle", options...), h.handleApplyAgentAnnotationBundle)
}

func (h *Handler) handleApplyAgentAnnotationBundle(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventID := mcp.ParseString(request, "event_id", "")
	if eventID == "" {
		return toolError("event_id is required"), nil
	}
	if errResult := h.validateEventID(ctx, eventID); errResult != nil {
		return errResult, nil
	}

	tags, tagsError := parseAnnotationStringArray(request, "tags")
	if tagsError != "" {
		return toolError(tagsError), nil
	}
	comment := mcp.ParseString(request, "comment", "")
	bookmark := mcp.ParseBoolean(request, "bookmark", false)
	bookmarkLabel := mcp.ParseString(request, "bookmark_label", "")

	provenance, hasProvenance, provenanceError := parseAnnotationProvenance(request)
	if provenanceError != "" {
		return toolError(provenanceError), nil
	}
	if !hasProvenance {
		return toolError("complete score-shadow-v1 provenance is required"), nil
	}
	for _, evidenceEventID := range provenance.EvidenceEventIDs {
		if errResult := h.validateEventID(ctx, evidenceEventID); errResult != nil {
			return errResult, nil
		}
	}

	if err := h.annotations.ApplyAgentAnnotationBundle(
		eventID,
		tags,
		comment,
		bookmark,
		bookmarkLabel,
		provenance,
	); err != nil {
		return toolError("Failed to apply agent annotation bundle", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(map[string]interface{}{
		"success":       true,
		"event_id":      eventID,
		"tags":          tags,
		"comment_added": true,
		"bookmarked":    bookmark,
		"provenance":    provenance,
		"message":       fmt.Sprintf("Agent annotation bundle applied to event %s", eventID),
	}), nil
}
