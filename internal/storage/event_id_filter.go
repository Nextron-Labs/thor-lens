package storage

import (
	"context"
	"fmt"
	"strings"
)

const (
	// eventIDLength is the length of every event ID the importer generates: the
	// first 16 hex digits of a SHA-256 digest (see timeline.GenerateEventID).
	eventIDLength = 16

	// packedEventIDMin is the list length from which event IDs are sent as one
	// string parameter instead of one parameter per ID. The go-duckdb driver
	// binds parameters in time quadratic in their number: counting 60k IDs in a
	// 200k-event case took 7.4 s as parameters and 4.5 ms packed. Below a few
	// hundred IDs both forms cost about the same, so short lists (single event
	// lookups, MCP calls) keep the ordinary form and their existing plan.
	packedEventIDMin = 256
)

// isEventID reports whether id has the exact shape of a generated event ID:
// 16 lowercase hexadecimal digits.
func isEventID(id string) bool {
	if len(id) != eventIDLength {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// appendEventIDFilter restricts a query to the given event IDs. An empty list
// adds no restriction.
func appendEventIDFilter(query string, args []interface{}, argNum int, ids []string) (string, []interface{}, int) {
	if len(ids) == 0 {
		return query, args, argNum
	}
	condition, args, argNum := eventIDCondition(args, argNum, ids)
	return query + " AND " + condition, args, argNum
}

// eventIDCondition returns a boolean SQL expression that holds when event_id is
// one of ids (which must not be empty) and appends the values it refers to to
// args, numbered from argNum.
//
// A list of at least packedEventIDMin event IDs is sent as a single parameter:
// the IDs joined by commas, which the expression splits again. Values that do
// not have the shape of an event ID cannot be packed safely (they could contain
// the separator) and stay individual parameters, as does every ID of a shorter
// list. No value from ids is ever written into the SQL text: the expression
// depends only on how many parameters it uses.
func eventIDCondition(args []interface{}, argNum int, ids []string) (string, []interface{}, int) {
	packable := 0
	for _, id := range ids {
		if isEventID(id) {
			packable++
		}
	}

	bound := ids
	var packed strings.Builder
	if packable >= packedEventIDMin {
		bound = nil
		packed.Grow(packable * (eventIDLength + 1))
		for _, id := range ids {
			if !isEventID(id) {
				bound = append(bound, id)
				continue
			}
			if packed.Len() > 0 {
				packed.WriteByte(',')
			}
			packed.WriteString(id)
		}
	}

	terms := make([]string, 0, 2)
	if packed.Len() > 0 {
		terms = append(terms, fmt.Sprintf("event_id IN (SELECT UNNEST(string_split($%d, ',')))", argNum))
		args = append(args, packed.String())
		argNum++
	}
	if len(bound) > 0 {
		var placeholders strings.Builder
		for i, id := range bound {
			if i > 0 {
				placeholders.WriteString(", ")
			}
			fmt.Fprintf(&placeholders, "$%d", argNum)
			args = append(args, id)
			argNum++
		}
		terms = append(terms, "event_id IN ("+placeholders.String()+")")
	}
	if len(terms) == 1 {
		return terms[0], args, argNum
	}
	return "(" + strings.Join(terms, " OR ") + ")", args, argNum
}

// EventScoresContext returns the score of every stored event whose ID is in
// eventIDs. IDs that are not stored are absent from the result. An empty list
// returns an empty map.
func (e *DuckDBEngine) EventScoresContext(ctx context.Context, eventIDs []string) (map[string]float64, error) {
	scores := make(map[string]float64, len(eventIDs))
	if len(eventIDs) == 0 {
		return scores, nil
	}
	query, args, _ := appendEventIDFilter("SELECT event_id, score FROM events WHERE 1=1", nil, 1, eventIDs)
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var eventID string
		var score float64
		if err := rows.Scan(&eventID, &score); err != nil {
			return nil, err
		}
		scores[eventID] = score
	}
	return scores, rows.Err()
}

// ExistingEventIDsContext returns the event_id of every stored event row whose
// ID is in eventIDs. IDs that are not stored are absent from the result, and an
// ID that is stored twice is reported twice. An empty list returns nothing.
func (e *DuckDBEngine) ExistingEventIDsContext(ctx context.Context, eventIDs []string) ([]string, error) {
	if len(eventIDs) == 0 {
		return nil, nil
	}
	query, args, _ := appendEventIDFilter("SELECT event_id FROM events WHERE 1=1", nil, 1, eventIDs)
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	existing := make([]string, 0, len(eventIDs))
	for rows.Next() {
		var eventID string
		if err := rows.Scan(&eventID); err != nil {
			return nil, err
		}
		existing = append(existing, eventID)
	}
	return existing, rows.Err()
}
