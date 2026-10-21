package engine

import (
	"fmt"
	"testing"
)

func TestExtractRuleSignatureHandlesRuleTitles(t *testing.T) {
	tests := []struct {
		name  string
		event Event
		want  string
	}{
		{name: "empty rule falls back to the title", event: Event{Title: "Rule:"}, want: "Rule:"},
		{name: "blank rule falls back to the title", event: Event{Title: "Rule:   "}, want: "Rule:   "},
		{
			name:  "blank rule falls back to the raw rule field",
			event: Event{Title: "Rule:   ", RawObject: map[string]interface{}{"rule_name": "APT_Dropper"}},
			want:  "APT_Dropper",
		},
		{name: "rule with a suffix keeps the name", event: Event{Title: "Rule: Foo matched"}, want: "Foo"},
		{name: "rule without a suffix keeps the first word", event: Event{Title: "Rule: Foo bar"}, want: "Foo"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("extractRuleSignature(%q) panicked: %v", tt.event.Title, r)
				}
			}()
			if got := NewPatternTracker(5).extractRuleSignature(tt.event); got != tt.want {
				t.Fatalf("extractRuleSignature(%q) = %q, want %q", tt.event.Title, got, tt.want)
			}
		})
	}
}

func TestPatternTrackerCountsRepeatedEmptyRuleTitles(t *testing.T) {
	// THOR copies log messages verbatim into event titles, so a bare "Rule:"
	// message must be tracked like any other repeated finding.
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("CheckAndTrack() panicked: %v", r)
		}
	}()
	tracker := NewPatternTracker(2)
	for occurrence := 1; occurrence <= 3; occurrence++ {
		skip, reason := tracker.CheckAndTrack(Event{
			EventID:    fmt.Sprintf("event-%d", occurrence),
			ObjectType: "File",
			Title:      "Rule:   ",
			Entity:     "/tmp/x",
		})
		if wantSkip := occurrence > 2; skip != wantSkip {
			t.Fatalf("occurrence %d: skip = %v (%q), want %v", occurrence, skip, reason, wantSkip)
		}
	}
	if got := tracker.GetSkippedCount(); got != 1 {
		t.Fatalf("GetSkippedCount() = %d, want 1", got)
	}
}
