package ingest

import "testing"

// TestScanPopulationEligibleTruthTable checks all 72 combinations of the five
// inputs against the rule spelled out as a decision list, so every clause is
// pinned on its own (a conflicting marker, for one, always degrades the session
// in the receiver and is only observable here).
func TestScanPopulationEligibleTruthTable(t *testing.T) {
	healths := []HealthState{HealthHealthy, HealthDegraded, HealthFailed}
	coverages := []CoverageState{CoverageConsistent, CoverageUnknown, CoverageMismatch}
	for _, health := range healths {
		for _, coverage := range coverages {
			for _, finishObserved := range []bool{true, false} {
				for _, postFinishRecords := range []int64{0, 1} {
					for _, conflictingFinish := range []bool{false, true} {
						want := true
						switch {
						case health != HealthHealthy,
							!finishObserved,
							coverage != CoverageConsistent,
							postFinishRecords != 0,
							conflictingFinish:
							want = false
						}
						got := ScanPopulationEligible(health, coverage, finishObserved, postFinishRecords, conflictingFinish)
						if got != want {
							t.Errorf("ScanPopulationEligible(%s, %s, finish=%v, post=%d, conflicting=%v) = %v, want %v",
								health, coverage, finishObserved, postFinishRecords, conflictingFinish, got, want)
						}
					}
				}
			}
		}
	}
}
