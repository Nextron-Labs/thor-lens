package storage

import (
	"context"
	"sort"
	"strings"
)

// GetAuditEnvironmentHostnamesContext infers one source host for every file in
// an audit-trail case. Audit-trail envelopes do not carry a hostname, but the
// collected environment commonly contains COMPUTERNAME (Windows) or HOSTNAME
// (Unix). A source is considered attributable only when all matching records
// agree after trimming and case normalization.
//
// The caller must hold a query-generation lease for the duration of this
// query. resolved is false when the case has no sources or any source has zero
// or multiple distinct host values.
func (e *DuckDBEngine) GetAuditEnvironmentHostnamesContext(ctx context.Context) (hostnames []string, resolved bool, err error) {
	rows, err := e.db.QueryContext(ctx, `
		WITH scoped_events AS (
			SELECT
				COALESCE(source_file, '') AS source_file,
				LOWER(TRIM(COALESCE(object_type, ''))) AS object_type,
				CASE
					WHEN json_valid(COALESCE(raw_object, '')) THEN raw_object
					ELSE '{}'
				END AS safe_object
			FROM events
		),
		sources AS (
			SELECT DISTINCT source_file
			FROM scoped_events
		),
		candidates AS (
			SELECT DISTINCT
				source_file,
				LOWER(TRIM(json_extract_string(safe_object, '$.value'))) AS hostname
			FROM scoped_events
			WHERE object_type = 'environment variable'
			  AND LOWER(TRIM(COALESCE(json_extract_string(safe_object, '$.variable'), '')))
				  IN ('computername', 'hostname')
			  AND TRIM(COALESCE(json_extract_string(safe_object, '$.value'), '')) <> ''
		)
		SELECT sources.source_file, candidates.hostname
		FROM sources
		LEFT JOIN candidates USING (source_file)
		ORDER BY sources.source_file, candidates.hostname
	`)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	bySource := make(map[string]map[string]struct{})
	for rows.Next() {
		var sourceFile string
		var hostname *string
		if err := rows.Scan(&sourceFile, &hostname); err != nil {
			return nil, false, err
		}
		candidates := bySource[sourceFile]
		if candidates == nil {
			candidates = make(map[string]struct{})
			bySource[sourceFile] = candidates
		}
		if hostname == nil {
			continue
		}
		normalized := strings.ToLower(strings.TrimSpace(*hostname))
		if normalized != "" {
			candidates[normalized] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(bySource) == 0 {
		return nil, false, nil
	}

	unique := make(map[string]struct{}, len(bySource))
	for _, candidates := range bySource {
		if len(candidates) != 1 {
			return nil, false, nil
		}
		for hostname := range candidates {
			unique[hostname] = struct{}{}
		}
	}
	hostnames = make([]string, 0, len(unique))
	for hostname := range unique {
		hostnames = append(hostnames, hostname)
	}
	sort.Strings(hostnames)
	return hostnames, true, nil
}
