package cli

import (
	"strings"
	"testing"
)

func TestPartialOutcomeMessage(t *testing.T) {
	tests := []struct {
		name         string
		failed       int
		pending      int
		limitReached bool
		reason       string
		want         []string
	}{
		{name: "failed and pending", failed: 2, pending: 3, want: []string{"2 todo(s) failed", "3 todo(s) remain pending"}},
		{name: "configured limit", limitReached: true, reason: "max LLM calls (10)", want: []string{"max LLM calls (10)"}},
		{name: "unnamed limit", limitReached: true, want: []string{"configured investigation limit"}},
		{name: "generic incomplete", want: []string{"work remains incomplete"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			message := partialOutcomeMessage(tt.failed, tt.pending, tt.limitReached, tt.reason)
			for _, fragment := range tt.want {
				if !strings.Contains(message, fragment) {
					t.Fatalf("partialOutcomeMessage() = %q, want fragment %q", message, fragment)
				}
			}
		})
	}
}
