package storage

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// appendEntityFilter keeps the events whose entity equals one of values. Both
// sides are trimmed and lower-cased by DuckDB, so a Windows path matches
// whatever casing the collector recorded.
func appendEntityFilter(query string, args []interface{}, argNum int, values []string) (string, []interface{}, int) {
	if len(values) == 0 {
		return query, args, argNum
	}
	placeholders := make([]string, 0, len(values))
	for _, value := range values {
		placeholders = append(placeholders, fmt.Sprintf("LOWER(TRIM($%d))", argNum))
		args = append(args, value)
		argNum++
	}
	return query + " AND LOWER(TRIM(COALESCE(entity, ''))) IN (" + strings.Join(placeholders, ", ") + ")", args, argNum
}

// NearestEvents holds the events GetNearestEventsContext selected, each group
// ordered nearest to the center first.
type NearestEvents struct {
	// Before holds timed events before the center, latest first; At holds
	// timed events at the center; After holds timed events after the center,
	// earliest first, followed by untimed events when the filter admits them.
	// Events with the same time are ordered by event ID.
	Before []EventRow
	At     []EventRow
	After  []EventRow
	// HasMore reports that at least one group had more matching events than
	// the limit.
	HasMore bool
}

// GetNearestEventsContext returns, for each side of center, the limit events
// matching f that are nearest to it: before center, at center, and after
// center. Only the filter conditions of f apply; its sort, paging and anchor
// fields are ignored. A zero center has no position in time, and every
// matching event counts as after it, timed events in time order first.
//
// The matching rows are collected once and each group takes its nearest rows
// from them. Unlike GetEventsContext, nothing counts all matching rows, which
// DuckDB does far more slowly than it finds the nearest few under a text
// search.
func (e *DuckDBEngine) GetNearestEventsContext(ctx context.Context, f EventsFilter, center time.Time, limit int) (*NearestEvents, error) {
	if limit <= 0 {
		limit = 100
	}
	matching := "SELECT event_id, ts, " + timedEventsPredicate + " AS timed FROM events WHERE 1=1"
	args := []interface{}{}
	argNum := 1
	matching, args, argNum = appendConfiguredTimeBounds(matching, args, argNum, f.MinDate, f.MaxDate, f.IncludeUntimed)
	matching, args, argNum = appendExplicitTimeBounds(matching, args, argNum, f.From, f.To, f.IncludeUntimedInRange)
	matching, args, argNum = appendNonTemporalEventFilters(matching, args, argNum, f)

	limitArg, centerArg := argNum, fmt.Sprintf("CAST($%d AS TIMESTAMP_NS)", argNum+1)
	args = append(args, limit+1)
	const before, at, after = 0, 1, 2
	group := func(side int, condition, order string) string {
		return fmt.Sprintf(
			"SELECT event_id, ts, timed, %d AS side FROM (SELECT * FROM matching WHERE %s ORDER BY %s LIMIT $%d)",
			side, condition, order, limitArg,
		)
	}
	timedFirst := "NOT timed, ts, event_id"
	groups := []string{group(after, "TRUE", timedFirst)}
	if !center.IsZero() {
		groups = []string{
			group(before, "timed AND ts < "+centerArg, "ts DESC, event_id"),
			group(at, "timed AND ts = "+centerArg, "event_id"),
			group(after, "NOT timed OR ts > "+centerArg, timedFirst),
		}
		args = append(args, center.UTC().Format(time.RFC3339Nano))
	}
	// The outer ORDER BY keeps each group in its own order: latest first
	// before the center, earliest first at and after it.
	query := "WITH matching AS MATERIALIZED (" + matching + ") " +
		"SELECT event_id, ts, side FROM (" + strings.Join(groups, " UNION ALL ") + ") " +
		"ORDER BY side, CASE WHEN side = 0 THEN ts END DESC, " + timedFirst

	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := &NearestEvents{}
	keys := make([]eventPageKey, 0, len(groups)*limit)
	sides := make([]int, 0, len(groups)*limit)
	groupSizes := [3]int{}
	for rows.Next() {
		var key eventPageKey
		var side int
		if err := rows.Scan(&key.eventID, &key.ts, &side); err != nil {
			return nil, err
		}
		// Each group asks for limit+1 rows; the last one only says it continues.
		if groupSizes[side] == limit {
			result.HasMore = true
			continue
		}
		groupSizes[side]++
		keys = append(keys, key)
		sides = append(sides, side)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	events, err := e.loadEventSummaries(ctx, keys)
	if err != nil {
		return nil, err
	}
	targets := [3]*[]EventRow{&result.Before, &result.At, &result.After}
	for i, event := range events {
		*targets[sides[i]] = append(*targets[sides[i]], event)
	}
	return result, nil
}

// ExclusionPatternsHidingEventContext returns those of patterns that hide the
// event eventID from the event queries, in the given order. Each pattern is
// tested with the same predicate the event queries apply.
func (e *DuckDBEngine) ExclusionPatternsHidingEventContext(ctx context.Context, eventID string, patterns []string) ([]string, error) {
	hiding := []string{}
	if len(patterns) == 0 {
		return hiding, nil
	}
	args := []interface{}{eventID}
	argNum := 2
	columns := make([]string, 0, len(patterns))
	for _, pattern := range patterns {
		var kept string
		kept, args, argNum = appendNonTemporalEventFilters("TRUE", args, argNum, EventsFilter{ExclusionPatterns: []string{pattern}})
		// A NULL predicate hides the row as well, as a WHERE clause drops it.
		columns = append(columns, "NOT COALESCE("+kept+", FALSE)")
	}
	query := "SELECT " + strings.Join(columns, ", ") + " FROM events WHERE event_id = $1 LIMIT 1"
	hidden := make([]bool, len(patterns))
	targets := make([]interface{}, len(patterns))
	for i := range hidden {
		targets[i] = &hidden[i]
	}
	if err := e.db.QueryRowContext(ctx, query, args...).Scan(targets...); err != nil {
		return nil, err
	}
	for i, pattern := range patterns {
		if hidden[i] {
			hiding = append(hiding, pattern)
		}
	}
	return hiding, nil
}
