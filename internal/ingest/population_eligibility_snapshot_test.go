package ingest

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
)

// scanEligibilityOf encodes a Snapshot or Summary and returns each scan's
// population_eligible the way the browser reads it, keyed by scan ID. A scan
// whose JSON carries no such key maps to nil: the browser then decides from
// finish_observed alone, which ignores session health, count mismatches and
// conflicting markers.
func scanEligibilityOf(t *testing.T, value any) map[string]*bool {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	var decoded struct {
		Scans []struct {
			ScanID             string `json:"scan_id"`
			PopulationEligible *bool  `json:"population_eligible"`
		} `json:"scans"`
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode %s: %v", encoded, err)
	}
	verdicts := make(map[string]*bool, len(decoded.Scans))
	for _, scan := range decoded.Scans {
		verdicts[scan.ScanID] = scan.PopulationEligible
	}
	return verdicts
}

// requireVerdicts checks every scan of the scenario against its expected
// verdict and returns how many scans were reported eligible.
func requireVerdicts(t *testing.T, scenario populationScenario, scans []ScanSummary, verdicts map[string]*bool) int {
	t.Helper()
	eligible := 0
	for _, scan := range scans {
		verdict := verdicts[scan.ScanID]
		if verdict == nil {
			t.Errorf("scan %s (finish_observed=%v, conflicting_finish=%v): the JSON has no population_eligible, so the browser falls back to finish_observed",
				scan.ScanID, scan.FinishObserved, scan.ConflictingFinish)
			continue
		}
		if want := slices.Contains(scenario.eligible, scan.ScanID); *verdict != want {
			t.Errorf("scan %s: population_eligible = %v, want %v", scan.ScanID, *verdict, want)
		}
		if *verdict {
			eligible++
		}
	}
	return eligible
}

func TestSnapshotReportsPopulationEligibilityOfEachScan(t *testing.T) {
	for _, scenario := range populationScenarios() {
		t.Run(scenario.name, func(t *testing.T) {
			snapshot := receiverAfterFrames(t, scenario.frames).Snapshot()
			eligible := requireVerdicts(t, scenario, snapshot.Scans, scanEligibilityOf(t, snapshot))
			if eligible != snapshot.PopulationEligibleScans {
				t.Errorf("snapshot counts %d eligible scans, its scans say %d", snapshot.PopulationEligibleScans, eligible)
			}
		})
	}
}

// The summary that seals a case must carry the verdicts the browser saw while
// the session was open.
func TestFinalizeRequestCarriesTheVerdictsOfTheLiveSnapshot(t *testing.T) {
	for _, scenario := range populationScenarios() {
		t.Run(scenario.name, func(t *testing.T) {
			var sealed FinalizeRequest
			receiver, err := Open(Config{
				CasesDir: t.TempDir(), CaseName: "sealed-eligibility", ListenAddress: "127.0.0.1:0",
				Finalize: func(_ context.Context, request FinalizeRequest) error { sealed = request; return nil },
			})
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			t.Cleanup(func() { _ = receiver.Close() })
			for _, frame := range scenario.frames {
				receiver.processFrame([]byte(frame))
			}
			live := receiver.Snapshot()
			if err := receiver.Finalize(context.Background(), true); err != nil {
				t.Fatalf("Finalize: %v", err)
			}
			eligible := requireVerdicts(t, scenario, sealed.IngestionSummary.Scans, scanEligibilityOf(t, sealed.IngestionSummary))
			if eligible != sealed.IngestionSummary.PopulationEligibleScans || eligible != live.PopulationEligibleScans {
				t.Errorf("eligible scans: sealed scans say %d, sealed summary counts %d, live snapshot counts %d",
					eligible, sealed.IngestionSummary.PopulationEligibleScans, live.PopulationEligibleScans)
			}
		})
	}
}
