package storage

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

// GetEventsMatchingReferenceIDsForCorrelationContext returns events whose
// original object ID (or generated event ID) matches one of the supplied
// reference IDs. Comparisons are case-insensitive because many THOR object IDs
// contain Windows paths whose casing varies between collectors. The query stops
// when its request context is cancelled.
func (e *DuckDBEngine) GetEventsMatchingReferenceIDsForCorrelationContext(ctx context.Context, referenceIDs []string, limit int) ([]EventRow, error) {
	ids := normalizeCorrelationIDs(referenceIDs)
	if len(ids) == 0 || limit <= 0 {
		return []EventRow{}, nil
	}

	args := make([]interface{}, 0, len(ids)+1)
	placeholders := make([]string, 0, len(ids))
	for i, id := range ids {
		placeholders = append(placeholders, fmt.Sprintf("$%d", i+1))
		args = append(args, id)
	}
	args = append(args, limit)

	query := `
		SELECT event_id, object_id, ts, ts_precision, time_kind, object_type,
		       title, entity, score, hostname, level, observed_at, time_basis,
		       module, scan_id, record_kind, source_file, source_line,
		       COALESCE(raw_object, ''), COALESCE(raw_reasons, ''), COALESCE(raw_references, '')
		FROM events
		WHERE LOWER(TRIM(object_id)) IN (` + strings.Join(placeholders, ", ") + `)
		   OR LOWER(TRIM(event_id)) IN (` + strings.Join(placeholders, ", ") + `)
		ORDER BY CASE WHEN ` + timedEventsPredicate + ` THEN 0 ELSE 1 END,
		         ts, event_id
		LIMIT $` + fmt.Sprintf("%d", len(ids)+1)

	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanCorrelationEvents(rows)
}

// GetEventsReferencingIDsForCorrelationContext returns events whose raw
// reference list contains one of the supplied target IDs. It supports the
// normal THOR array-of-objects representation, a single reference object, and
// string-only reference arrays retained by older or third-party importers. The
// query stops when its request context is cancelled.
func (e *DuckDBEngine) GetEventsReferencingIDsForCorrelationContext(ctx context.Context, targetIDs []string, limit int) ([]EventRow, error) {
	ids := normalizeCorrelationIDs(targetIDs)
	if len(ids) == 0 || limit <= 0 {
		return []EventRow{}, nil
	}

	args := make([]interface{}, 0, len(ids)+1)
	placeholders := make([]string, 0, len(ids))
	for i, id := range ids {
		placeholders = append(placeholders, fmt.Sprintf("$%d", i+1))
		args = append(args, id)
	}
	args = append(args, limit)

	// Each row's references are lowered and parsed once into one list of
	// candidate targets, which is probed for all IDs at once. Repeating the
	// extraction per ID grew DuckDB's time and memory with the number of IDs.
	//
	// THOR normally stores an array of objects. The scalar and string-array
	// alternatives support legacy importers without accepting matches from
	// unrelated fields such as relation_name. Lowering the whole document also
	// matches keys case-insensitively; each value is lowered again after
	// decoding because JSON escapes such as \u0041 survive the first LOWER.
	query := `
		SELECT e.event_id, e.object_id, e.ts, e.ts_precision, e.time_kind,
		       e.object_type, e.title, e.entity, e.score, e.hostname, e.level,
		       e.observed_at, e.time_basis, e.module, e.scan_id, e.record_kind,
		       e.source_file, e.source_line,
		       COALESCE(e.raw_object, ''), COALESCE(e.raw_reasons, ''), COALESCE(e.raw_references, '')
		FROM (
			SELECT *,
			       CASE
			           WHEN json_valid(raw_references) THEN LOWER(raw_references)
			           ELSE '[]'
			       END AS reference_json
			FROM events
			WHERE raw_references <> ''
		) AS e
		WHERE list_has_any(
			list_transform(
				list_concat(
					list_concat(
						[json_extract_string(e.reference_json, '$.target_id')],
						json_extract_string(e.reference_json, '$[*].target_id')
					),
					json_extract_string(e.reference_json, '$[*]')
				),
				target -> LOWER(TRIM(target))
			),
			[` + strings.Join(placeholders, ", ") + `]
		)
		ORDER BY CASE WHEN ` + timedEventsPredicate + ` THEN 0 ELSE 1 END,
		         e.ts, e.event_id
		LIMIT $` + fmt.Sprintf("%d", len(ids)+1)

	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanCorrelationEvents(rows)
}

func normalizeCorrelationIDs(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	normalized := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.ToLower(strings.TrimSpace(id))
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		normalized = append(normalized, id)
	}
	sort.Strings(normalized)
	return normalized
}

func scanCorrelationEvents(rows *sql.Rows) ([]EventRow, error) {
	events := make([]EventRow, 0)
	for rows.Next() {
		var event EventRow
		var observedAt sql.NullTime
		var rawObject, rawReasons string
		if err := rows.Scan(
			&event.EventID,
			&event.ObjectID,
			&event.Ts,
			&event.TsPrecision,
			&event.TimeKind,
			&event.ObjectType,
			&event.Title,
			&event.Entity,
			&event.Score,
			&event.Hostname,
			&event.Level,
			&observedAt,
			&event.TimeBasis,
			&event.Module,
			&event.ScanID,
			&event.RecordKind,
			&event.SourceFile,
			&event.SourceLine,
			&rawObject,
			&rawReasons,
			&event.RawReferences,
		); err != nil {
			return nil, err
		}
		event.RawReasons = rawReasons
		setObservedAt(&event, observedAt)
		event.Entity = canonicalEntity(event.Entity, event.ObjectType, rawObject, rawReasons)
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return events, nil
}
