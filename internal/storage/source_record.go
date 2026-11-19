package storage

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// sourceRecordKey identifies the source record of a timeline point.
type sourceRecordKey struct {
	hostname   string
	sourceFile string
	sourceLine int64
	objectID   string
}

// SourceRecordPointsContext returns, for each stored event among eventIDs, the
// IDs of every timeline point of its source record, itself included, in event
// ID order. The points of one source record share their host, the source file
// and line the importer recorded for the record, and their object ID; the Case
// view groups its items by the same key (sourceRecordKey in
// web/src/components/CaseView.tsx). Cases imported before source lines were
// recorded group by host, source file and object ID. An event without an
// object ID is a record of its own. IDs that are not stored are absent.
//
// It reads the requested events' keys first and then the events of their
// object IDs: one query that joined the events with themselves scanned the
// whole timeline three times as long.
func (e *DuckDBEngine) SourceRecordPointsContext(ctx context.Context, eventIDs []string) (map[string][]string, error) {
	points := make(map[string][]string, len(eventIDs))
	if len(eventIDs) == 0 {
		return points, nil
	}
	const keyColumns = `COALESCE(hostname, ''), COALESCE(source_file, ''), COALESCE(source_line, 0), COALESCE(object_id, '')`
	condition, args, _ := eventIDCondition(nil, 1, eventIDs)
	seeds := make(map[string]sourceRecordKey, len(eventIDs))
	if err := e.scanSourceRecordKeys(ctx, `SELECT event_id, `+keyColumns+` FROM events WHERE `+condition, args,
		func(eventID string, key sourceRecordKey) { seeds[eventID] = key },
	); err != nil {
		return nil, err
	}

	var objectIDs []any
	seen := make(map[string]bool)
	for _, key := range seeds {
		if key.objectID != "" && !seen[key.objectID] {
			seen[key.objectID] = true
			objectIDs = append(objectIDs, key.objectID)
		}
	}
	byRecord := make(map[sourceRecordKey][]string)
	if len(objectIDs) > 0 {
		placeholders := make([]string, len(objectIDs))
		for i := range objectIDs {
			placeholders[i] = fmt.Sprintf("$%d", i+1)
		}
		if err := e.scanSourceRecordKeys(ctx,
			`SELECT event_id, `+keyColumns+` FROM events WHERE object_id IN (`+strings.Join(placeholders, ", ")+`)`,
			objectIDs,
			func(eventID string, key sourceRecordKey) { byRecord[key] = append(byRecord[key], eventID) },
		); err != nil {
			return nil, err
		}
	}
	for seed, key := range seeds {
		if key.objectID == "" {
			points[seed] = []string{seed}
			continue
		}
		record := slices.Clone(byRecord[key])
		slices.Sort(record)
		points[seed] = slices.Compact(record)
	}
	return points, nil
}

// scanSourceRecordKeys runs query and passes each row's event ID and source
// record key to add.
func (e *DuckDBEngine) scanSourceRecordKeys(ctx context.Context, query string, args []any, add func(string, sourceRecordKey)) error {
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var eventID string
		var key sourceRecordKey
		if err := rows.Scan(&eventID, &key.hostname, &key.sourceFile, &key.sourceLine, &key.objectID); err != nil {
			return err
		}
		add(eventID, key)
	}
	return rows.Err()
}
