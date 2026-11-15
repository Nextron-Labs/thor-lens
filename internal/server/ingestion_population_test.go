package server

import (
	"context"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
)

// waitForReceivedFrames blocks until the receiver has processed count frames
// (accepted or rejected) and no connection is left.
func waitForReceivedFrames(t *testing.T, receiver *ingest.Receiver, count int) ingest.Snapshot {
	t.Helper()
	deadline := time.Now().Add(testWaitTimeout)
	for {
		snapshot := receiver.Snapshot()
		if snapshot.ActiveConnections == 0 && snapshot.Records+snapshot.Rejected == int64(count) {
			return snapshot
		}
		if time.Now().After(deadline) {
			t.Fatalf("receiver did not process %d frames: %#v", count, snapshot)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// receivedSessionAfter sends every record, one frame each, to a real receiver
// over TCP and returns its snapshot once all frames were processed.
func receivedSessionAfter(t *testing.T, frames []string) ingest.Snapshot {
	t.Helper()
	receiver, err := ingest.Open(ingest.Config{
		CasesDir: t.TempDir(), CaseName: "population-eligibility", ListenAddress: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() { serveDone <- receiver.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		_ = receiver.Close()
		<-serveDone
	})
	sendReceivedScanTestRecords(t, receiver.Snapshot().ListenAddress, frames)
	return waitForReceivedFrames(t, receiver, len(frames))
}

// TestIngestionMetaKeepsPopulationEligibilityOfReceivedSessions maps the
// summaries of real receiver sessions into case metadata. Live batch IDs are
// SHA-256 digests of this metadata, so the verdicts it carries must not change
// for the same evidence.
func TestIngestionMetaKeepsPopulationEligibilityOfReceivedSessions(t *testing.T) {
	cleanA := receivedCompleteScanTestRecords("HOST-A", "scan-a")
	cleanB := receivedCompleteScanTestRecords("HOST-B", "scan-b")
	finishAgain := receivedScanTestRecord("THOR message", "Info", "Report", "HOST-A", "scan-a",
		"Thor Scan finished", `{"end_time":"2026-08-24T12:31:00Z"}`)
	afterFinish := receivedScanTestRecord("THOR message", "Info", "After", "HOST-A", "scan-a", "later", `{}`)
	overReportedA := append([]string(nil), cleanA...)
	overReportedA[2] = receivedScanTestRecord("THOR message", "Info", "Report", "HOST-A", "scan-a", "Assessments",
		`{"assessments":{"alerts":2,"warnings":0,"notices":0,"infos":0}}`)
	// Finished, but THOR printed no Report totals to compare against.
	withoutTotalsA := []string{cleanA[0], cleanA[1], cleanA[4]}
	join := func(parts ...[]string) []string {
		var all []string
		for _, part := range parts {
			all = append(all, part...)
		}
		return all
	}

	for _, scenario := range []struct {
		name         string
		frames       []string
		health       ingest.HealthState
		wantEligible map[string]bool
	}{
		{"two clean scans", join(cleanA, cleanB), ingest.HealthHealthy,
			map[string]bool{"scan-a": true, "scan-b": true}},
		{"scan without a finish marker", join(cleanA, cleanB[:4]), ingest.HealthHealthy,
			map[string]bool{"scan-a": true, "scan-b": false}},
		{"record after the finish marker", join(cleanA, []string{afterFinish}, cleanB), ingest.HealthHealthy,
			map[string]bool{"scan-a": false, "scan-b": true}},
		{"finish marker without Report totals", join(withoutTotalsA, cleanB), ingest.HealthHealthy,
			map[string]bool{"scan-a": false, "scan-b": true}},
		// Conflicting markers and Report totals are evidence about their own
		// scan, and a rejected frame about the scans its connection carried,
		// here both: none of them degrades the session.
		{"conflicting finish marker", join(cleanA, []string{finishAgain}, cleanB), ingest.HealthHealthy,
			map[string]bool{"scan-a": false, "scan-b": true}},
		{"Report totals that do not match", join(overReportedA, cleanB), ingest.HealthHealthy,
			map[string]bool{"scan-a": false, "scan-b": true}},
		{"rejected frame", join(cleanA, cleanB, []string{"not-json"}), ingest.HealthHealthy,
			map[string]bool{"scan-a": false, "scan-b": false}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			snapshot := receivedSessionAfter(t, scenario.frames)
			if snapshot.Health != scenario.health {
				t.Fatalf("receiver health = %q, want %q", snapshot.Health, scenario.health)
			}
			meta := ingestionMetaFromSummary(snapshot.Summary, false)
			wantCount := 0
			for _, eligible := range scenario.wantEligible {
				if eligible {
					wantCount++
				}
			}
			if meta.Health != string(scenario.health) || meta.PopulationEligibleScans != wantCount ||
				len(meta.Scans) != len(scenario.wantEligible) {
				t.Fatalf("case metadata = health %q, eligible %d, scans %d; want %q, %d, %d",
					meta.Health, meta.PopulationEligibleScans, len(meta.Scans),
					scenario.health, wantCount, len(scenario.wantEligible))
			}
			for _, scan := range meta.Scans {
				want, known := scenario.wantEligible[scan.ScanID]
				if !known || scan.PopulationEligible != want {
					t.Errorf("scan %s: PopulationEligible = %v, want %v (known=%v)", scan.ScanID, scan.PopulationEligible, want, known)
				}
			}
		})
	}
}
