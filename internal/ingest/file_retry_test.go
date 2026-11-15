package ingest

import (
	"errors"
	"time"
)

var (
	errHeldByAnotherHandle = errors.New("held by another handle")
	errNotTransient        = errors.New("permission denied")
)

func transientForTest(err error) bool { return errors.Is(err, errHeldByAnotherHandle) }

// recordSleeps returns a sleep function that records the delays instead of
// sleeping.
func recordSleeps(delays *[]time.Duration) func(time.Duration) {
	return func(delay time.Duration) { *delays = append(*delays, delay) }
}
