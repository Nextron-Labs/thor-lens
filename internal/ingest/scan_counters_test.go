package ingest

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// scanCountCase is a scan whose first record leaves one of its two per-scan
// count maps empty. The manifest omits an empty map, so that map is nil in any
// receiver state that went through JSON: after Open on an existing manifest and
// after every cloneManifest. The records that follow must still be counted.
type scanCountCase struct {
	name        string
	first       string   // the only record received before the state is rebuilt
	counted     []string // records received afterwards that must be counted
	footer      []string // the scan's own report of its counts, then its finish marker
	assessments map[string]int64
	messages    map[string]int64
}

func scanCountCases() []scanCountCase {
	const host, scan = "HOST", "scan"
	return []scanCountCase{
		{
			// Only a startup message so far: the Assessments map is empty.
			name:  "assessments",
			first: v3Record("THOR message", "Info", "Startup", host, scan, "started", `{}`),
			counted: []string{
				v3Record("THOR assessment", "Alert", "Files", host, scan, "finding", `{}`),
				v3Record("THOR assessment", "Alert", "Files", host, scan, "finding", `{}`),
				v3Record("THOR assessment", "Alert", "Files", host, scan, "finding", `{}`),
			},
			footer: []string{
				v3Record("THOR message", "Info", "Report", host, scan, "Assessments", `{"assessments":{"alerts":3,"warnings":0,"notices":0,"infos":0}}`),
				v3Record("THOR message", "Info", "Report", host, scan, "Messages", `{"messages":{"errors":0,"notices":0,"infos":1}}`),
				finishRecord(host, scan, "2026-08-22T12:00:00Z"),
			},
			assessments: map[string]int64{"alerts": 3},
			messages:    map[string]int64{"infos": 1},
		},
		{
			// Only a finding so far: the Messages map is empty.
			name:  "messages",
			first: v3Record("THOR assessment", "Alert", "Files", host, scan, "finding", `{}`),
			counted: []string{
				v3Record("THOR message", "Info", "Startup", host, scan, "started", `{}`),
				v3Record("THOR message", "Notice", "Init", host, scan, "slow module", `{}`),
			},
			footer: []string{
				v3Record("THOR message", "Info", "Report", host, scan, "Assessments", `{"assessments":{"alerts":1,"warnings":0,"notices":0,"infos":0}}`),
				v3Record("THOR message", "Info", "Report", host, scan, "Messages", `{"messages":{"errors":0,"notices":1,"infos":1}}`),
				finishRecord(host, scan, "2026-08-22T12:00:00Z"),
			},
			assessments: map[string]int64{"alerts": 1},
			messages:    map[string]int64{"infos": 1, "notices": 1},
		},
	}
}

// requireScanCounts checks that every record of the scan was counted, so the
// receiver agrees with the scan's footer, the session stays healthy, and a
// normal finalization is not refused.
func requireScanCounts(t *testing.T, receiver *Receiver, assessments, messages map[string]int64) {
	t.Helper()
	snapshot := receiver.Snapshot()
	scan := scanByID(snapshot, "scan")
	if scan == nil {
		t.Fatalf("scan missing from snapshot: %#v", snapshot.Scans)
	}
	if !mapsEqual(scan.Assessments, assessments) || !mapsEqual(scan.Messages, messages) {
		t.Errorf("counted assessments=%v messages=%v, want assessments=%v messages=%v",
			scan.Assessments, scan.Messages, assessments, messages)
	}
	if scan.Coverage != CoverageConsistent || snapshot.Coverage != CoverageConsistent ||
		snapshot.Health != HealthHealthy || snapshot.PopulationEligibleScans != 1 {
		t.Errorf("scan coverage=%s session coverage=%s health=%s populationEligible=%d/%d, want consistent consistent healthy 1/1",
			scan.Coverage, snapshot.Coverage, snapshot.Health, snapshot.PopulationEligibleScans, snapshot.IdentifiedScans)
	}
	if err := receiver.Finalize(context.Background(), false); err != nil {
		t.Errorf("normal Finalize: %v", err)
	}
}

func TestScanCountersSurviveRestart(t *testing.T) {
	for _, tc := range scanCountCases() {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{
				CasesDir: t.TempDir(), CaseName: "counters-restart", ListenAddress: "127.0.0.1:0",
				Finalize: func(context.Context, FinalizeRequest) error { return nil },
			}
			receiver, err := Open(cfg)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			receiver.processFrame([]byte(tc.first))
			if err := receiver.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			// The receiver restarts in the middle of the scan and the sender
			// carries on with the rest of it.
			recovered, err := Open(cfg)
			if err != nil {
				t.Fatalf("Open recovered: %v", err)
			}
			defer recovered.Close()
			for _, record := range slices.Concat(tc.counted, tc.footer) {
				recovered.processFrame([]byte(record))
			}
			requireScanCounts(t, recovered, tc.assessments, tc.messages)
		})
	}
}

func TestScanCountersSurviveRecoveryReplay(t *testing.T) {
	for _, tc := range scanCountCases() {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{
				CasesDir: t.TempDir(), CaseName: "counters-replay", ListenAddress: "127.0.0.1:0",
				Finalize: func(context.Context, FinalizeRequest) error { return nil },
			}
			receiver, err := Open(cfg)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			receiver.processFrame([]byte(tc.first))
			receiver.mu.RLock()
			source := *receiver.state.Sources[strings.ToLower("HOST")+"\x00scan"]
			receiver.mu.RUnlock()
			path, err := receiver.sourcePath(source.RelativePath)
			if err != nil {
				t.Fatalf("sourcePath: %v", err)
			}
			if err := receiver.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			// A crash after the last checkpoint leaves the next records only in
			// the spool, and Open replays them into the scan.
			file, err := openAppendNoFollow(path, 0o600)
			if err != nil {
				t.Fatalf("open simulated tail: %v", err)
			}
			if _, err := file.WriteString(strings.Join(tc.counted, "\n") + "\n"); err != nil {
				t.Fatalf("write simulated tail: %v", err)
			}
			if err := file.Sync(); err != nil {
				t.Fatalf("sync simulated tail: %v", err)
			}
			_ = file.Close()

			recovered, err := Open(cfg)
			if err != nil {
				t.Fatalf("Open recovered: %v", err)
			}
			defer recovered.Close()
			for _, record := range tc.footer {
				recovered.processFrame([]byte(record))
			}
			requireScanCounts(t, recovered, tc.assessments, tc.messages)
		})
	}
}

func TestScanCountersSurviveScanRemoval(t *testing.T) {
	for _, tc := range scanCountCases() {
		t.Run(tc.name, func(t *testing.T) {
			receiver, err := Open(Config{
				CasesDir: t.TempDir(), CaseName: "counters-removal", ListenAddress: "127.0.0.1:0",
				Finalize: func(context.Context, FinalizeRequest) error { return nil },
			})
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer receiver.Close()
			receiver.processFrame([]byte(tc.first))
			receiver.processFrame([]byte(v3Record("THOR message", "Error", "Init", "FAILED", "scan-failed", "lock failed", `{}`)))

			// Removing a different scan replaces the receiver state with a JSON
			// copy while the first scan is still running.
			if _, err := removeScan(receiver, scanRefByID(t, receiver.Snapshot(), "scan-failed")); err != nil {
				t.Fatalf("removeScan: %v", err)
			}
			for _, record := range slices.Concat(tc.counted, tc.footer) {
				receiver.processFrame([]byte(record))
			}
			requireScanCounts(t, receiver, tc.assessments, tc.messages)
		})
	}
}
