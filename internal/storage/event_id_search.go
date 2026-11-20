package storage

import "context"

// SearchEventIDsContext returns the IDs among eventIDs of the events that the
// event list's search for search matches (the same columns and rules as
// EventsFilter.Search). It reads the rows of those events first and searches
// only them: a Case lane holds a few hundred events, and searching the text
// columns of the whole timeline for them took seconds on a case of 1.8 million
// rows.
func (e *DuckDBEngine) SearchEventIDsContext(ctx context.Context, eventIDs []string, search string) ([]string, error) {
	if len(eventIDs) == 0 || search == "" {
		return eventIDs, nil
	}
	condition, args, argNum := eventIDCondition(nil, 1, eventIDs)
	query := `
		WITH candidates AS MATERIALIZED (
			SELECT event_id, object_id, title, entity, scan_id, raw_object, raw_reasons, raw_references
			FROM events
			WHERE ` + condition + `
		)
		SELECT DISTINCT event_id FROM candidates WHERE 1=1`
	query, args, _ = appendSearchFilter(query, args, argNum, search)
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	matched := make([]string, 0, len(eventIDs))
	for rows.Next() {
		var eventID string
		if err := rows.Scan(&eventID); err != nil {
			return nil, err
		}
		matched = append(matched, eventID)
	}
	return matched, rows.Err()
}
