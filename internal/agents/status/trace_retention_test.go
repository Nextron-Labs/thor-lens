package status

import (
	"fmt"
	"reflect"
	"testing"
)

// storedSequences lists a run's stored trace sequences in order.
func storedSequences(t *testing.T, store *StatusStore, runID string) []int64 {
	t.Helper()
	after := int64(0)
	page, err := store.QueryInvestigationTrace(runID, InvestigationTraceQuery{After: &after, Limit: TracePageMax})
	if err != nil {
		t.Fatalf("QueryInvestigationTrace() error = %v", err)
	}
	sequences := make([]int64, 0, len(page.Entries))
	for _, entry := range page.Entries {
		sequences = append(sequences, entry.Sequence)
	}
	return sequences
}

func trimmedEntries(t *testing.T, store *StatusStore, runID string) int64 {
	t.Helper()
	run, err := store.GetRun(runID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	return run.TraceEntriesTrimmed
}

// Over the bound, each append removes the oldest retrieval step outside the
// protected head and tail; once none is left, the oldest entry of any kind.
// A marker of entries lost while the run was active stays.
func TestTraceRetentionTrimsRetrievalStepsFirst(t *testing.T) {
	store := newRunTestStore(t)
	store.traceRetention = TraceRetention{MaxEntries: 8, KeepFirst: 2, KeepLast: 3}
	if err := store.CreateRun("run", "Run", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	// Sequences 2, 4 and 6 are retrieval steps; 3 marks lost entries.
	for sequence := int64(1); sequence <= 8; sequence++ {
		entry := InvestigationTraceEntry{Sequence: sequence, Phase: "analyzing", Kind: "analysis", Summary: fmt.Sprint(sequence)}
		switch sequence {
		case 2, 4, 6:
			entry.Phase, entry.Kind = "querying", "retrieval"
		case 3:
			entry.Phase, entry.Kind = "error", "trace_entries_dropped"
		}
		if _, err := store.AppendInvestigationTrace("run", entry); err != nil {
			t.Fatal(err)
		}
	}
	if got := storedSequences(t, store, "run"); len(got) != 8 || trimmedEntries(t, store, "run") != 0 {
		t.Fatalf("at the bound: %v, trimmed %d; want all 8, none trimmed", got, trimmedEntries(t, store, "run"))
	}

	for _, step := range []struct {
		append int64
		want   []int64
	}{
		// The head is 1 and 2, the tail the three highest sequences.
		{9, []int64{1, 2, 3, 5, 6, 7, 8, 9}},     // retrieval step 4
		{10, []int64{1, 2, 3, 5, 7, 8, 9, 10}},   // retrieval step 6
		{11, []int64{1, 2, 3, 7, 8, 9, 10, 11}},  // no retrieval step left: 5
		{12, []int64{1, 2, 3, 8, 9, 10, 11, 12}}, // then 7
	} {
		if _, err := store.AppendInvestigationTrace("run", InvestigationTraceEntry{
			Sequence: step.append, Phase: "deciding", Kind: "decision", Summary: fmt.Sprint(step.append),
		}); err != nil {
			t.Fatal(err)
		}
		if got := storedSequences(t, store, "run"); !reflect.DeepEqual(got, step.want) {
			t.Fatalf("after appending %d: %v, want %v", step.append, got, step.want)
		}
	}
	if got := trimmedEntries(t, store, "run"); got != 4 {
		t.Fatalf("trimmed = %d, want 4", got)
	}
}

// Saving a whole trace trims it once, after every entry is stored; another
// run's trace is not touched. The protected head and tail can leave a trace
// over a bound smaller than both.
func TestTraceRetentionTrimsASavedTrace(t *testing.T) {
	store := newRunTestStore(t)
	store.traceRetention = TraceRetention{MaxEntries: 5, KeepFirst: 1, KeepLast: 2}
	for _, runID := range []string{"run", "other"} {
		if err := store.CreateRun(runID, runID, "scenario.yaml", false); err != nil {
			t.Fatal(err)
		}
	}
	entries := make([]InvestigationTraceEntry, 9)
	for i := range entries {
		entries[i] = InvestigationTraceEntry{Phase: "analyzing", Kind: "analysis", Summary: fmt.Sprint(i + 1)}
	}
	if err := store.SaveInvestigationTrace("other", entries[:5]); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveInvestigationTrace("run", entries); err != nil {
		t.Fatal(err)
	}
	if got, want := storedSequences(t, store, "run"), []int64{1, 6, 7, 8, 9}; !reflect.DeepEqual(got, want) {
		t.Fatalf("saved trace = %v, want %v", got, want)
	}
	if got := trimmedEntries(t, store, "run"); got != 4 {
		t.Fatalf("trimmed = %d, want 4", got)
	}
	if got := storedSequences(t, store, "other"); len(got) != 5 || trimmedEntries(t, store, "other") != 0 {
		t.Fatalf("other run: %v, trimmed %d; want untouched", got, trimmedEntries(t, store, "other"))
	}

	store.traceRetention = TraceRetention{MaxEntries: 1, KeepFirst: 1, KeepLast: 2}
	if err := store.SaveInvestigationTrace("other", entries[:5]); err != nil {
		t.Fatal(err)
	}
	if got, want := storedSequences(t, store, "other"), []int64{1, 4, 5}; !reflect.DeepEqual(got, want) {
		t.Fatalf("trace under a bound below its protected entries = %v, want %v", got, want)
	}
}
