package storage

import (
	"context"
	"database/sql"
)

// eventDetailColumns are the columns of a full event detail, in the order
// scanEventDetail reads them.
const eventDetailColumns = `event_id, object_id, ts, ts_precision, time_kind, object_type,
	title, entity, raw_object, raw_reasons, raw_references, raw_record,
	score, hostname, level, observed_at, time_basis, module, scan_id,
	record_kind, source_file, source_line, thor_score`

// scanEventDetail reads one row of eventDetailColumns.
func scanEventDetail(row interface{ Scan(...any) error }) (*EventRow, error) {
	var evt EventRow
	var rawReasons, rawReferences, rawRecord sql.NullString
	var observedAt sql.NullTime
	var thorScore float64

	err := row.Scan(
		&evt.EventID,
		&evt.ObjectID,
		&evt.Ts,
		&evt.TsPrecision,
		&evt.TimeKind,
		&evt.ObjectType,
		&evt.Title,
		&evt.Entity,
		&evt.RawObject,
		&rawReasons,
		&rawReferences,
		&rawRecord,
		&evt.Score,
		&evt.Hostname,
		&evt.Level,
		&observedAt,
		&evt.TimeBasis,
		&evt.Module,
		&evt.ScanID,
		&evt.RecordKind,
		&evt.SourceFile,
		&evt.SourceLine,
		&thorScore,
	)
	if err != nil {
		return nil, err
	}
	// A muted reason took part of the score away.
	if thorScore != evt.Score {
		evt.ThorScore = &thorScore
	}

	if rawReasons.Valid {
		evt.RawReasons = rawReasons.String
	}
	if rawReferences.Valid {
		evt.RawReferences = rawReferences.String
	}
	if rawRecord.Valid {
		evt.RawRecord = rawRecord.String
	}
	setObservedAt(&evt, observedAt)
	evt.StoredEntity = evt.Entity
	evt.Entity = canonicalEntity(evt.Entity, evt.ObjectType, evt.RawObject, evt.RawReasons)

	return &evt, nil
}

// GetEventDetailsContext returns the full detail of every stored event whose
// ID is in eventIDs, keyed by event ID, as GetEventDetailContext returns it.
// One statement reads them all instead of one scan of the events per ID: on a
// case with two million events, 50 IDs took 0.5 s instead of 5 s. The list is
// not split, because each statement reads every column of every row (DuckDB
// 1.1 pushes only a single-value event_id filter into the Parquet scan), and
// eventIDCondition already binds a long list as one parameter. IDs that are
// not stored are absent from the map, and an ID stored in more than one row
// maps to one of them, as GetEventDetailContext returns one.
func (e *DuckDBEngine) GetEventDetailsContext(ctx context.Context, eventIDs []string) (map[string]*EventRow, error) {
	details := make(map[string]*EventRow, len(eventIDs))
	if len(eventIDs) == 0 {
		return details, nil
	}
	condition, args, _ := eventIDCondition(nil, 1, eventIDs)
	rows, err := e.db.QueryContext(ctx, "SELECT "+eventDetailColumns+" FROM events WHERE "+condition, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		event, err := scanEventDetail(rows)
		if err != nil {
			return nil, err
		}
		if _, ok := details[event.EventID]; !ok {
			details[event.EventID] = event
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return details, nil
}
