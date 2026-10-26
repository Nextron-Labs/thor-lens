package storage

import (
	"context"
	"time"
)

// CaseInitRecord is the provenance needed to associate one system snapshot
// with the invocation from the same source run. Startup markers delimit runs
// even when a later run has no system information of its own.
type CaseInitRecord struct {
	ObjectType string
	RawObject  string
	Hostname   string
	ScanID     string
	Module     string
	SourceFile string
	SourceLine int64
	ObservedAt *time.Time
}

// GetCaseInitRecordsContext only reads the evidence view. Callers can use a
// short-lived engine without activating a case or opening its annotations.
func (e *DuckDBEngine) GetCaseInitRecordsContext(ctx context.Context) ([]string, []CaseInitRecord, error) {
	hostRows, err := e.db.QueryContext(ctx, `
		SELECT DISTINCT `+scanIdentityHostnameSQL+` FROM events
		WHERE `+scanIdentityHostnameSQL+` <> ''
		ORDER BY 1`)
	if err != nil {
		return nil, nil, err
	}
	var hostnames []string
	for hostRows.Next() {
		var hostname string
		if err := hostRows.Scan(&hostname); err != nil {
			_ = hostRows.Close()
			return nil, nil, err
		}
		hostnames = append(hostnames, hostname)
	}
	err = hostRows.Err()
	_ = hostRows.Close()
	if err != nil {
		return nil, nil, err
	}

	rows, err := e.db.QueryContext(ctx, `
		SELECT object_type, COALESCE(raw_object, ''), hostname,
		       scan_id, module, source_file, source_line, observed_at
		FROM events
		WHERE (module = 'Init' AND object_type IN ('system information', 'THOR invocation information'))
		   OR (module = 'Startup' AND title LIKE 'Thor Version:%')
		ORDER BY source_file, source_line, observed_at NULLS FIRST, event_id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var records []CaseInitRecord
	for rows.Next() {
		var record CaseInitRecord
		if err := rows.Scan(&record.ObjectType, &record.RawObject,
			&record.Hostname, &record.ScanID, &record.Module, &record.SourceFile,
			&record.SourceLine, &record.ObservedAt); err != nil {
			return nil, nil, err
		}
		records = append(records, record)
	}
	return hostnames, records, rows.Err()
}
