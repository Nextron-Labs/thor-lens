package storage

import (
	"fmt"
	"time"
)

// queryTimeLayouts are the forms of a time argument of the web API and the
// MCP tools: RFC 3339 with an optional fraction, the same without an offset
// (UTC), or a date (its midnight UTC).
var queryTimeLayouts = []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02"}

// StorableTimeRange returns the first and the last time that the timeline
// stores, the range TimestampInStorageRange accepts.
func StorableTimeRange() (earliest, latest time.Time) {
	return parquetNanosecondSentinel, parquetNanosecondMax
}

// ParseQueryTime reads value, the time argument called name, in one of the
// forms of queryTimeLayouts.
func ParseQueryTime(name, value string) (time.Time, error) {
	for _, layout := range queryTimeLayouts {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("%s must be an ISO 8601 timestamp", name)
}

// ParseQueryTimeBound reads a time argument that bounds the events a query
// reads. DuckDB compares it with the stored times as TIMESTAMP_NS,
// nanoseconds since 1970 in 64 bits, and fails the query for a time that type
// cannot hold, so the bound must lie in StorableTimeRange. Every time the
// importer stores lies there as well.
func ParseQueryTimeBound(name, value string) (time.Time, error) {
	parsed, err := ParseQueryTime(name, value)
	if err != nil {
		return time.Time{}, err
	}
	if !TimestampInStorageRange(parsed) {
		earliest, latest := StorableTimeRange()
		return time.Time{}, fmt.Errorf("%s must be between %s and %s",
			name, earliest.Format(time.RFC3339), latest.Format(time.RFC3339))
	}
	return parsed, nil
}
