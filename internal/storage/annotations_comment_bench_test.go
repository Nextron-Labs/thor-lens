package storage

import (
	"fmt"
	"testing"
)

// BenchmarkAddAgentCommentToLargeRun times one agent comment on a new event
// from a run that has already commented on many other events. Before writing,
// the store checks whether the run already commented on that event, so the
// cost should not depend on how many records the run has elsewhere.
//
// Each size is seeded once through the store's own writer. Every iteration
// removes the comment it added outside the timer, so the run keeps its size,
// for example:
//
//	go test -run '^$' -bench BenchmarkAddAgentCommentToLargeRun ./internal/storage/
func BenchmarkAddAgentCommentToLargeRun(b *testing.B) {
	run := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario"}
	for _, runComments := range []int{1000, 5000, 20000} {
		var store *AnnotationsStore
		b.Run(fmt.Sprintf("run_comments=%d", runComments), func(sub *testing.B) {
			// b.Run calls this function once per iteration count and runs the
			// sub-benchmark's cleanups after each call, so the store belongs
			// to the parent benchmark.
			if store == nil {
				store = seedAgentCommentBenchmarkStore(sub, b.TempDir(), runComments, run)
				b.Cleanup(func() { _ = store.Close() })
			}
			sub.ResetTimer()
			for i := 0; i < sub.N; i++ {
				created, err := store.AddCommentWithProvenanceIfMissing("event-new", "agent note", run)
				if err != nil || !created {
					sub.Fatalf("AddCommentWithProvenanceIfMissing() = %v, %v; want true, nil", created, err)
				}
				sub.StopTimer()
				for _, statement := range []string{
					"DELETE FROM annotation_provenance WHERE event_id = 'event-new'",
					"DELETE FROM comments WHERE event_id = 'event-new'",
				} {
					if _, err := store.db.Exec(statement); err != nil {
						sub.Fatalf("remove the benchmark comment: %v", err)
					}
				}
				sub.StartTimer()
			}
		})
	}
}

// seedAgentCommentBenchmarkStore opens a store in dir in which the run has
// commented on the given number of events.
func seedAgentCommentBenchmarkStore(b *testing.B, dir string, runComments int, run AnnotationProvenance) *AnnotationsStore {
	b.Helper()
	store, err := NewAnnotationsStore(dir)
	if err != nil {
		b.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	for i := 0; i < runComments; i++ {
		if err := store.AddCommentWithProvenance(fmt.Sprintf("event-%06d", i), "agent note", run); err != nil {
			_ = store.Close()
			b.Fatalf("AddCommentWithProvenance() error = %v", err)
		}
	}
	return store
}
