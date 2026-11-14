package storage

import (
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// StorableTimeRange returns the first and the last time that the timeline
// stores, the range TimestampInStorageRange accepts.
func StorableTimeRange() (earliest, latest time.Time) {
	return timeline.StorableTimeRange()
}

// ParseQueryTime reads value, the time argument called name; see
// timeline.ParseQueryTime.
func ParseQueryTime(name, value string) (time.Time, error) {
	return timeline.ParseQueryTime(name, value)
}

// ParseQueryTimeBound reads a time argument that bounds the events a query
// reads; see timeline.ParseQueryTimeBound.
func ParseQueryTimeBound(name, value string) (time.Time, error) {
	return timeline.ParseQueryTimeBound(name, value)
}
