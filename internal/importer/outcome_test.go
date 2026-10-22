package importer

import "testing"

func TestCalculateOutcomeCounts(t *testing.T) {
	result := &Result{Counters: Counters{
		InputLines:      3,
		NormalizedLines: 2,
		FallbackLines:   1,
		Diagnostics:     2,
	}}

	got := CalculateOutcomeCounts(result)
	want := OutcomeSummary{
		ImportedNormally:     1,
		ImportedWithWarnings: 1,
		Unparsed:             1,
		Lost:                 0,
		NeedsReview:          2,
	}
	if got != want {
		t.Fatalf("CalculateOutcomeCounts() = %#v, want %#v", got, want)
	}
}

func TestCalculateOutcomeCountsClampsInconsistentInput(t *testing.T) {
	tests := []struct {
		name   string
		result *Result
		want   OutcomeSummary
	}{
		{
			name:   "nil result",
			result: nil,
			want:   OutcomeSummary{},
		},
		{
			name: "diagnostics below fallback count",
			result: &Result{Counters: Counters{
				InputLines:      2,
				NormalizedLines: 1,
				FallbackLines:   1,
				Diagnostics:     0,
			}},
			want: OutcomeSummary{
				ImportedNormally: 1,
				Unparsed:         1,
			},
		},
		{
			name: "accounted records exceed input",
			result: &Result{Counters: Counters{
				InputLines:      1,
				NormalizedLines: 2,
				FallbackLines:   1,
			}},
			want: OutcomeSummary{
				ImportedNormally: 2,
				Unparsed:         1,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CalculateOutcomeCounts(tt.result); got != tt.want {
				t.Fatalf("CalculateOutcomeCounts() = %#v, want %#v", got, tt.want)
			}
		})
	}
}
