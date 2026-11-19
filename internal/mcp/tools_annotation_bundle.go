package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// registerAnnotationBundleTools registers the fail-closed mutation path used
// by score-shadow workers. Tag, comment, bookmark, and provenance writes are
// committed together by the annotations store.
func (h *Handler) registerAnnotationBundleTools() {
	options := []mcp.ToolOption{
		mcp.WithDescription("Atomically apply a score-shadow agent tag/comment pair and optional bookmark with complete structured provenance. " + canonicalTagReference + " The reply's tags are the stored tags, each once, and requested_tags the tags as sent when the two differ."),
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

	requestedTags, errResult := parseStrictStringArray(request, "tags")
	if errResult != nil {
		return errResult, nil
	}
	tags := make([]string, 0, len(requestedTags))
	for index, value := range requestedTags {
		tag, requested, errResult := normalizeTagArgument(fmt.Sprintf("tags[%d]", index), value)
		if errResult != nil {
			return errResult, nil
		}
		requestedTags[index] = requested
		if !slices.Contains(tags, tag) {
			tags = append(tags, tag)
		}
	}
	comment, errResult := normalizeTextArgument("comment", mcp.ParseString(request, "comment", ""), storage.NormalizeComment)
	if errResult != nil {
		return errResult, nil
	}
	bookmark := mcp.ParseBoolean(request, "bookmark", false)
	bookmarkLabel, errResult := normalizeTextArgument("bookmark_label", mcp.ParseString(request, "bookmark_label", ""), storage.NormalizeBookmarkLabel)
	if errResult != nil {
		return errResult, nil
	}

	provenance, hasProvenance, provenanceError := h.parseAnnotationProvenance(request)
	if provenanceError != nil {
		return provenanceError, nil
	}
	if !hasProvenance {
		return toolError("complete score-shadow-v1 provenance is required"), nil
	}
	if errResult := h.validateEventIDs(ctx, "evidence_event_ids", provenance.EvidenceEventIDs); errResult != nil {
		return errResult, nil
	}

	created, err := h.annotations.ApplyAgentAnnotationBundleIfMissing(
		eventID,
		tags,
		comment,
		bookmark,
		bookmarkLabel,
		provenance,
	)
	if errors.Is(err, storage.ErrAgentAnnotationConflict) {
		return sameRunCommentConflict(eventID, provenance.RunID, err), nil
	}
	if err != nil {
		return toolError("Failed to apply agent annotation bundle", map[string]interface{}{"details": err.Error()}), nil
	}

	status, message := "applied", fmt.Sprintf("Agent annotation bundle applied to event %s", eventID)
	if !created {
		status, message = "already_applied", fmt.Sprintf("Run %s already applied this bundle to event %s; nothing changed", provenance.RunID, eventID)
	}
	response := map[string]interface{}{
		"success":       true,
		"event_id":      eventID,
		"tags":          tags,
		"comment_added": created,
		"bookmarked":    bookmark,
		"status":        status,
		"provenance":    provenance,
		"message":       message,
	}
	if !slices.Equal(tags, requestedTags) {
		response["requested_tags"] = requestedTags
	}
	return toolResult(response), nil
}
