package status

import (
	"fmt"
	"sync"
	"testing"
)

// Runs write the status database at the same time: trace entries are appended
// while the workers update their stats. An append without a sequence reads the
// next one before it inserts the entry. In a deferred transaction that read
// pins a snapshot, and once another connection commits, SQLite refuses the
// append's write at once with "database is locked" instead of waiting for the
// busy timeout.
func TestConcurrentRunsWriteTheStatusDatabaseWithoutLockErrors(t *testing.T) {
	store, err := NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	defer store.Close()

	const runs, writes = 4, 40
	for run := range runs {
		if err := store.CreateRunWithLimits(fmt.Sprintf("run-%d", run), "scenario", "Scenario", "scenario.yaml", false, AgentRunLimits{}); err != nil {
			t.Fatalf("CreateRunWithLimits() error = %v", err)
		}
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2*runs)
	for run := range runs {
		runID := fmt.Sprintf("run-%d", run)
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range writes {
				// No sequence: the store assigns the next one.
				if _, err := store.AppendInvestigationTrace(runID, InvestigationTraceEntry{Phase: "querying", Summary: "search"}); err != nil {
					errs <- fmt.Errorf("append trace of %s: %w", runID, err)
					return
				}
			}
		}()
		go func() {
			defer wg.Done()
			for write := range writes {
				if err := store.UpdateStats(runID, AgentStats{EventsAnalyzed: write + 1}); err != nil {
					errs <- fmt.Errorf("update stats of %s: %w", runID, err)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	for run := range runs {
		runID := fmt.Sprintf("run-%d", run)
		entries, err := store.GetInvestigationTrace(runID, writes)
		if err != nil {
			t.Fatalf("GetInvestigationTrace(%s) error = %v", runID, err)
		}
		if len(entries) != writes || entries[0].Sequence != 1 || entries[writes-1].Sequence != writes {
			t.Errorf("%s trace holds %d entries, want sequences 1 to %d", runID, len(entries), writes)
		}
	}
}
