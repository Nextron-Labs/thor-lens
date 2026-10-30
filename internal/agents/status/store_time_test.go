package status

import (
	"testing"
	"time"
)

// parseTimeString reads every form the status database holds: RFC 3339 with a
// UTC or a local offset (the writers), with nanoseconds (trace entries), and
// SQLite's CURRENT_TIMESTAMP, which is UTC without a zone.
func TestParseTimeStringReadsEveryStoredForm(t *testing.T) {
	want := time.Date(2026, 10, 27, 10, 11, 12, 0, time.UTC)
	tests := []struct {
		stored string
		want   time.Time
	}{
		{"2026-10-27T10:11:12Z", want},
		{"2026-10-27T11:11:12+01:00", want},
		{"2026-10-27T10:11:12.123456789Z", want.Add(123456789 * time.Nanosecond)},
		{"2026-10-27T11:11:12.5+01:00", want.Add(500 * time.Millisecond)},
		{"2026-10-27 10:11:12", want},
		{"2026-10-27T10:11:12", want},
	}
	for _, test := range tests {
		if got := parseTimeString(test.stored); !got.Equal(test.want) {
			t.Errorf("parseTimeString(%q) = %v, want %v", test.stored, got, test.want)
		}
	}
}
