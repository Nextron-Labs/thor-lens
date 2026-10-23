package storage

import (
	"context"
	"time"
)

// Context-free signatures of queries whose implementation takes a request
// context. Each one runs the context-aware method with context.Background(),
// so it can never be interrupted. Callers that serve a request, such as the
// MCP tools, must call the *Context method so cancelling the request stops the
// DuckDB query instead of leaving it to run while it holds a query-generation
// lease.

// GetSchema returns the normalized events view schema.
func (e *DuckDBEngine) GetSchema() ([]ColumnInfo, error) {
	return e.GetSchemaContext(context.Background())
}

// GetTopEntities returns the most common non-empty entities with optional filters.
func (e *DuckDBEngine) GetTopEntities(objectType string, minScore float64, limit int) ([]EntityCount, error) {
	return e.GetTopEntitiesContext(context.Background(), objectType, minScore, limit, nil)
}

// GetObjectTypeCounts returns counts by object type.
func (e *DuckDBEngine) GetObjectTypeCounts() (map[string]int64, error) {
	return e.GetObjectTypeCountsContext(context.Background(), nil)
}

// GetTimeKindCounts returns counts by time_kind.
func (e *DuckDBEngine) GetTimeKindCounts() (map[string]int64, error) {
	return e.GetTimeKindCountsContext(context.Background(), nil)
}

// GetHostnameCounts returns counts by hostname.
func (e *DuckDBEngine) GetHostnameCounts() (map[string]int64, error) {
	return e.GetHostnameCountsContext(context.Background(), nil)
}

// GetEventDetail returns full event detail by ID.
func (e *DuckDBEngine) GetEventDetail(eventID string) (*EventRow, error) {
	return e.GetEventDetailContext(context.Background(), eventID)
}

// EventExists checks if an event with the given ID exists in the Parquet data.
func (e *DuckDBEngine) EventExists(eventID string) (bool, error) {
	return e.EventExistsContext(context.Background(), eventID)
}

// GetLogLineNeighborhood returns the log-line neighborhood of a pivot event.
func (e *DuckDBEngine) GetLogLineNeighborhood(eventID string, radius, limit int, includePivot bool) (*LogLineNeighborhood, error) {
	return e.GetLogLineNeighborhoodContext(context.Background(), eventID, radius, limit, includePivot)
}

// GetEventsMatchingReferenceIDsForCorrelation returns events whose object ID
// or event ID matches one of the supplied reference IDs.
func (e *DuckDBEngine) GetEventsMatchingReferenceIDsForCorrelation(referenceIDs []string, limit int) ([]EventRow, error) {
	return e.GetEventsMatchingReferenceIDsForCorrelationContext(context.Background(), referenceIDs, limit)
}

// GetEventsReferencingIDsForCorrelation returns events whose raw reference
// list contains one of the supplied target IDs.
func (e *DuckDBEngine) GetEventsReferencingIDsForCorrelation(targetIDs []string, limit int) ([]EventRow, error) {
	return e.GetEventsReferencingIDsForCorrelationContext(context.Background(), targetIDs, limit)
}

// GetEventsAroundTimeContext returns the same balanced temporal neighborhood as
// GetEventsAroundTime and stops when its request context is cancelled.
func (e *DuckDBEngine) GetEventsAroundTimeContext(ctx context.Context, center, from, to time.Time, pivotEventID string, limit int) (*EventsAroundTimeResult, error) {
	return e.getEventsAroundTime(ctx, center, from, to, pivotEventID, limit, nil, nil)
}
