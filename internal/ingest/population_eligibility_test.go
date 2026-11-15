package ingest

import (
	"slices"
	"testing"
)

// populationScenario drives a real receiver with hand-written THOR v3 frames
// and names the scans that may count toward a population denominator
// afterwards. The expectations are the forensic rule, not an echo of the code:
// a scan is eligible only while the session health is clean, and only when it
// reported its finish marker exactly once, with Report totals that match the
// records received, and nothing after the marker, when its connection carried
// no rejected frame, and when one sender sent it. One sender sends every
// frame of a scenario, over one connection.
type populationScenario struct {
	name     string
	frames   []string
	health   HealthState
	eligible []string
}

func populationScenarios() []populationScenario {
	cleanA := completeScan("HOST-A", "scan-a")
	cleanB := completeScan("HOST-B", "scan-b")
	afterFinish := v3Record("THOR message", "Info", "After", "HOST-A", "scan-a", "later", `{}`)
	secondFinish := finishRecord("HOST-A", "scan-a", "2026-08-22T12:00:01Z")
	// Reports two alerts while the receiver saw one.
	mismatchA := slices.Clone(cleanA)
	mismatchA[2] = v3Record("THOR message", "Info", "Report", "HOST-A", "scan-a", "Assessments",
		`{"assessments":{"alerts":2,"warnings":0,"notices":0,"infos":0}}`)
	// Finished, but THOR reported no Report totals to compare against.
	withoutTotalsA := []string{cleanA[0], cleanA[1], cleanA[4]}
	noFinishB := cleanB[:len(cleanB)-1]

	return []populationScenario{
		{
			name: "two clean scans", frames: slices.Concat(cleanA, cleanB),
			health: HealthHealthy, eligible: []string{"scan-a", "scan-b"},
		},
		{
			name: "scan without a finish marker", frames: slices.Concat(cleanA, noFinishB),
			health: HealthHealthy, eligible: []string{"scan-a"},
		},
		{
			name: "record after the finish marker", frames: slices.Concat(cleanA, []string{afterFinish}, cleanB),
			health: HealthHealthy, eligible: []string{"scan-b"},
		},
		{
			name: "finish marker without Report totals", frames: slices.Concat(withoutTotalsA, cleanB),
			health: HealthHealthy, eligible: []string{"scan-b"},
		},
		{
			// A conflicting marker is evidence about its own scan: the
			// untouched scan of the other host still counts.
			name: "conflicting finish marker", frames: slices.Concat(cleanA, []string{secondFinish}, cleanB),
			health: HealthHealthy, eligible: []string{"scan-b"},
		},
		{
			// So are Report totals.
			name: "Report totals that do not match", frames: slices.Concat(mismatchA, cleanB),
			health: HealthHealthy, eligible: []string{"scan-b"},
		},
		{
			// The rejected frame may hold evidence of either scan its
			// connection carried, and of no other.
			name: "rejected frame", frames: slices.Concat(cleanA, cleanB, []string{"not-json"}),
			health: HealthHealthy,
		},
		{
			name: "rejected frame before the other scan", frames: slices.Concat(cleanA, []string{"not-json"}, cleanB),
			health: HealthHealthy, eligible: []string{"scan-b"},
		},
		{
			// A record that names no scan may belong to any: the session
			// carries it.
			name: "record without scan identity",
			frames: slices.Concat(cleanA, cleanB, []string{
				v3Record("THOR assessment", "Info", "Module", "", "", "ambiguous", `{}`),
			}),
			health: HealthDegraded,
		},
	}
}

// receiverAfterFrames feeds frames to a fresh receiver without any network.
func receiverAfterFrames(t *testing.T, frames []string) *Receiver {
	t.Helper()
	receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: "eligibility", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = receiver.Close() })
	sendOverOneConnection(t, receiver, frames)
	return receiver
}

// sendOverOneConnection sends frames over one connection of one sender, which
// ends afterwards.
func sendOverOneConnection(t *testing.T, receiver *Receiver, frames []string) {
	t.Helper()
	connection, end := connectPeer(t, receiver, "192.0.2.10:40000")
	sendFrames(receiver, connection, frames...)
	end()
}

// ruleEligibleScanIDs applies the documented rule to the evidence a snapshot
// already exposes. It deliberately does not use the receiver's own verdict.
func ruleEligibleScanIDs(snapshot Snapshot) []string {
	var ids []string
	for _, scan := range snapshot.Scans {
		if snapshot.Health == HealthHealthy && scan.FinishObserved && scan.Coverage == CoverageConsistent &&
			scan.PostFinishRecords == 0 && !scan.ConflictingFinish && scan.RejectedFrames == 0 && !scan.SeveralPeers {
			ids = append(ids, scan.ScanID)
		}
	}
	slices.Sort(ids)
	return ids
}

func TestSnapshotPopulationEligibleScansFollowTheRule(t *testing.T) {
	for _, scenario := range populationScenarios() {
		t.Run(scenario.name, func(t *testing.T) {
			snapshot := receiverAfterFrames(t, scenario.frames).Snapshot()
			if snapshot.Health != scenario.health {
				t.Fatalf("health = %q, want %q", snapshot.Health, scenario.health)
			}
			if got := ruleEligibleScanIDs(snapshot); !slices.Equal(got, scenario.eligible) {
				t.Fatalf("scans the rule makes eligible = %v, want %v (scans %#v)", got, scenario.eligible, snapshot.Scans)
			}
			if snapshot.PopulationEligibleScans != len(scenario.eligible) {
				t.Fatalf("PopulationEligibleScans = %d, want %d", snapshot.PopulationEligibleScans, len(scenario.eligible))
			}
		})
	}
}
