package mcp

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// Default limits
const (
	DefaultLimit = 100
	MaxLimit     = 500
	MaxBulkItems = 100
	MaxEventIDs  = 50
)

// toJSON converts a value to a JSON string
func toJSON(v interface{}) string {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf(`{"error": "failed to marshal response: %v"}`, err)
	}
	return string(data)
}

// toolResult creates a successful tool result from any value
func toolResult(v interface{}) *mcp.CallToolResult {
	return mcp.NewToolResultText(toJSON(v))
}

// toolError creates an error tool result
func toolError(message string, details ...map[string]interface{}) *mcp.CallToolResult {
	resp := map[string]interface{}{
		"error": message,
	}
	if len(details) > 0 && details[0] != nil {
		for k, v := range details[0] {
			resp[k] = v
		}
	}
	return mcp.NewToolResultText(toJSON(resp))
}

// parseStringArray extracts a string array argument from the request
func parseStringArray(request mcp.CallToolRequest, key string) []string {
	val := mcp.ParseArgument(request, key, nil)
	if val == nil {
		return nil
	}
	switch arr := val.(type) {
	case []interface{}:
		result := make([]string, 0, len(arr))
		for _, item := range arr {
			if s, ok := item.(string); ok {
				result = append(result, s)
			}
		}
		return result
	case []string:
		return arr
	}
	return nil
}

// clampLimit ensures limit is within bounds
func clampLimit(limit, maxLimit int) int {
	if limit <= 0 {
		return DefaultLimit
	}
	if limit > maxLimit {
		return maxLimit
	}
	return limit
}

// EventResponse represents an event in API responses (simplified for list views)
type EventResponse struct {
	EventID      string         `json:"event_id"`
	ObjectID     string         `json:"object_id"`
	Ts           time.Time      `json:"ts"`
	TsPrecision  string         `json:"ts_precision"`
	TimeKind     string         `json:"time_kind"`
	ObjectType   string         `json:"object_type"`
	Title        string         `json:"title"`
	Entity       string         `json:"entity"`
	Score        float64        `json:"score"`
	Tags         []storage.Tag  `json:"tags,omitempty"` // Changed to Tag struct to include category
	Bookmarked   bool           `json:"bookmarked,omitempty"`
	CommentCount int            `json:"comment_count,omitempty"`
}

// EventDetailResponse represents a full event detail
type EventDetailResponse struct {
	EventResponse
	RawObject     string            `json:"raw_object,omitempty"`
	RawReasons    string            `json:"raw_reasons,omitempty"`
	RawReferences string            `json:"raw_references,omitempty"`
	Comments      []storage.Comment `json:"comments,omitempty"`
}

// toEventResponse converts a storage.EventRow to an EventResponse
// Note: Tags in EventResponse will have full category info, but EventRow.Tags is []string for backward compatibility
func toEventResponse(row *storage.EventRow) EventResponse {
	// For now, convert []string to []Tag with default "human" category
	// In the future, we could store full Tag structs in EventRow
	tags := make([]storage.Tag, len(row.Tags))
	for i, tagName := range row.Tags {
		tags[i] = storage.Tag{Name: tagName, Category: "human"}
	}
	
	return EventResponse{
		EventID:      row.EventID,
		ObjectID:     row.ObjectID,
		Ts:           row.Ts,
		TsPrecision:  row.TsPrecision,
		TimeKind:     row.TimeKind,
		ObjectType:   row.ObjectType,
		Title:        row.Title,
		Entity:       row.Entity,
		Score:        row.Score,
		Tags:         tags,
		Bookmarked:   row.Bookmarked,
		CommentCount: row.CommentCount,
	}
}

// toEventResponseWithTags converts a storage.EventRow to an EventResponse with full tag details
func toEventResponseWithTags(row *storage.EventRow, tags []storage.Tag) EventResponse {
	return EventResponse{
		EventID:      row.EventID,
		ObjectID:     row.ObjectID,
		Ts:           row.Ts,
		TsPrecision:  row.TsPrecision,
		TimeKind:     row.TimeKind,
		ObjectType:   row.ObjectType,
		Title:        row.Title,
		Entity:       row.Entity,
		Score:        row.Score,
		Tags:         tags,
		Bookmarked:   row.Bookmarked,
		CommentCount: row.CommentCount,
	}
}

// toEventDetailResponse converts a storage.EventRow to a full EventDetailResponse
func toEventDetailResponse(row *storage.EventRow) EventDetailResponse {
	return EventDetailResponse{
		EventResponse: toEventResponse(row),
		RawObject:     row.RawObject,
		RawReasons:    row.RawReasons,
		RawReferences: row.RawReferences,
		Comments:      row.Comments,
	}
}

// enrichWithAnnotations adds annotation data to an event
func (h *Handler) enrichWithAnnotations(event *storage.EventRow) {
	annotations, err := h.annotations.GetEventAnnotations(event.EventID)
	if err != nil {
		return
	}
	// Convert []Tag to []string for EventRow (backward compatibility)
	// The full Tag structs will be available in EventResponse
	tagNames := make([]string, len(annotations.Tags))
	for i, tag := range annotations.Tags {
		tagNames[i] = tag.Name
	}
	event.Tags = tagNames
	event.Bookmarked = annotations.Bookmarked
	event.CommentCount = annotations.CommentCount
}

// enrichWithTagDetails adds full tag details (with categories) to an event response
func enrichWithTagDetails(event *EventResponse, annotations *storage.EventAnnotations) {
	event.Tags = annotations.Tags
}

// enrichWithComments adds full comment data to an event
func (h *Handler) enrichWithComments(event *storage.EventRow) {
	comments, err := h.annotations.GetComments(event.EventID)
	if err != nil {
		return
	}
	event.Comments = comments
}
