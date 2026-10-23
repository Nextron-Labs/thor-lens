package mcp

import (
	"context"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"
)

// Statuses of one event ID in a bulk write.
const (
	itemApplied   = "applied"   // this call wrote the annotation
	itemUnchanged = "unchanged" // the event already carried it
	itemInvalid   = "invalid"   // not a well-formed event ID
	itemNotFound  = "not_found" // no event has this ID
	itemFailed    = "failed"    // the store refused or failed the write; see error
)

const eventIDHint = "Event IDs are 16-character lowercase hex strings. Use the exact event_id values returned by search_events, get_high_score_events, or other query tools."

// bulkItemResult is the outcome for one distinct event ID of a bulk write.
type bulkItemResult struct {
	EventID string `json:"event_id"`
	Status  string `json:"status"`
	Error   string `json:"error,omitempty"`
}

// bulkOutcome is the outcome of a bulk write, one result per distinct ID in
// request order.
type bulkOutcome struct {
	results    []bulkItemResult
	duplicates []string
}

// existingEventIDs reports which of eventIDs are stored, with one query.
func (h *Handler) existingEventIDs(ctx context.Context, eventIDs []string) (map[string]bool, error) {
	stored, err := h.query.ExistingEventIDsContext(ctx, eventIDs)
	if err != nil {
		return nil, err
	}
	exists := make(map[string]bool, len(stored))
	for _, eventID := range stored {
		exists[eventID] = true
	}
	return exists, nil
}

// writeEach calls write once for every distinct stored event ID in eventIDs.
// All IDs are checked with one query first; if that check fails, nothing is
// written and its error is returned. write reports whether it changed
// anything.
func (h *Handler) writeEach(ctx context.Context, eventIDs []string, write func(eventID string) (bool, error)) (*bulkOutcome, error) {
	outcome := &bulkOutcome{results: make([]bulkItemResult, 0, len(eventIDs))}
	seen := make(map[string]bool, len(eventIDs))
	lookup := make([]string, 0, len(eventIDs))
	for _, eventID := range eventIDs {
		if seen[eventID] {
			outcome.duplicates = append(outcome.duplicates, eventID)
			continue
		}
		seen[eventID] = true
		result := bulkItemResult{EventID: eventID}
		if validEventIDPattern.MatchString(eventID) {
			lookup = append(lookup, eventID)
		} else {
			result.Status = itemInvalid
		}
		outcome.results = append(outcome.results, result)
	}

	exists, err := h.existingEventIDs(ctx, lookup)
	if err != nil {
		return nil, err
	}
	for i := range outcome.results {
		result := &outcome.results[i]
		switch {
		case result.Status != "":
		case !exists[result.EventID]:
			result.Status = itemNotFound
		default:
			changed, err := write(result.EventID)
			switch {
			case err != nil:
				result.Status, result.Error = itemFailed, err.Error()
			case changed:
				result.Status = itemApplied
			default:
				result.Status = itemUnchanged
			}
		}
	}
	return outcome, nil
}

// toolResult adds the per-ID results and the summary fields to response. It
// is an error result, with failure as its message, when no event carries the
// annotation afterwards. success_count and the ID lists keep their earlier
// meaning: events that carry the annotation, and the IDs of each failure.
func (o *bulkOutcome) toolResult(failure string, response map[string]interface{}) *mcp.CallToolResult {
	ids := make(map[string][]string)
	for _, result := range o.results {
		ids[result.Status] = append(ids[result.Status], result.EventID)
	}
	succeeded := len(ids[itemApplied]) + len(ids[itemUnchanged])
	response["results"] = o.results
	response["total"] = len(o.results)
	response["success_count"] = succeeded
	response["applied_count"] = len(ids[itemApplied])
	response["unchanged_count"] = len(ids[itemUnchanged])
	for status, key := range map[string]string{itemFailed: "failed_ids", itemInvalid: "invalid_ids", itemNotFound: "not_found_ids"} {
		if len(ids[status]) > 0 {
			response[key] = ids[status]
		}
	}
	if len(ids[itemInvalid]) > 0 || len(ids[itemNotFound]) > 0 {
		response["hint"] = eventIDHint
	}
	if len(o.duplicates) > 0 {
		response["duplicate_ids"] = o.duplicates
	}
	if succeeded == 0 {
		return toolError(failure, response)
	}
	return toolResult(response)
}

// validateEventIDs is validateEventID for a list of IDs: it checks all of them
// with one query and names every ID that is malformed or not stored.
func (h *Handler) validateEventIDs(ctx context.Context, argument string, eventIDs []string) *mcp.CallToolResult {
	var invalid, lookup []string
	for _, eventID := range eventIDs {
		if validEventIDPattern.MatchString(eventID) {
			lookup = append(lookup, eventID)
		} else {
			invalid = append(invalid, eventID)
		}
	}
	if len(invalid) > 0 {
		return toolError(fmt.Sprintf("%s contains invalid event IDs", argument), map[string]interface{}{"invalid_ids": invalid, "hint": eventIDHint})
	}
	exists, err := h.existingEventIDs(ctx, lookup)
	if err != nil {
		return toolError(fmt.Sprintf("Failed to verify %s", argument), map[string]interface{}{"details": err.Error()})
	}
	var missing []string
	for _, eventID := range lookup {
		if !exists[eventID] {
			missing = append(missing, eventID)
			exists[eventID] = true // name a repeated ID once
		}
	}
	if len(missing) > 0 {
		return toolError(fmt.Sprintf("%s contains IDs that match no event", argument), map[string]interface{}{"not_found_ids": missing, "hint": eventIDHint})
	}
	return nil
}
