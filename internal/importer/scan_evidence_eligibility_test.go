package importer

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// fileScanLine is one standard THOR v3 log line for the scan evidence tracker.
func fileScanLine(recordType, level, module, hostname, scanID, message, fields string) string {
	return fmt.Sprintf(`{"log_version":"v3.0.0","type":%q,"meta":{"time":"2026-08-22T12:00:00Z","level":%q,"module":%q,"hostname":%q,"scan_id":%q},"message":%q,"fields":%s}`,
		recordType, level, module, hostname, scanID, message, fields)
}

func fileScanFinishLine(hostname, scanID, endTime string) string {
	return fileScanLine("THOR message", "Info", "Report", hostname, scanID, "Thor Scan finished", `{"end_time":"`+endTime+`"}`)
}

func completeFileScanLines(hostname, scanID string) []string {
	return []string{
		fileScanLine("THOR message", "Info", "Startup", hostname, scanID, "started", `{}`),
		fileScanLine("THOR assessment", "Alert", "Files", hostname, scanID, "finding", `{}`),
		fileScanLine("THOR message", "Info", "Report", hostname, scanID, "Assessments", `{"assessments":{"alerts":1,"warnings":0,"notices":0,"infos":0}}`),
		fileScanLine("THOR message", "Info", "Report", hostname, scanID, "Messages", `{"messages":{"errors":0,"notices":0,"infos":1}}`),
		fileScanFinishLine(hostname, scanID, "2026-08-22T12:00:00Z"),
	}
}

// TestFileScanPopulationEligibilityFollowsTheRule pins the forensic rule for
// finite file imports. It is the same rule the network receiver applies, so the
// rows mirror the receiver's scenarios: eligibility needs a clean session, one
// finish marker, matching Report totals and no later records.
func TestFileScanPopulationEligibilityFollowsTheRule(t *testing.T) {
	cleanA := completeFileScanLines("HOST-A", "scan-a")
	cleanB := completeFileScanLines("HOST-B", "scan-b")
	afterFinish := fileScanLine("THOR message", "Info", "After", "HOST-A", "scan-a", "later", `{}`)
	secondFinish := fileScanFinishLine("HOST-A", "scan-a", "2026-08-22T12:00:01Z")
	mismatchA := slices.Clone(cleanA)
	mismatchA[2] = fileScanLine("THOR message", "Info", "Report", "HOST-A", "scan-a", "Assessments",
		`{"assessments":{"alerts":2,"warnings":0,"notices":0,"infos":0}}`)
	withoutTotalsA := []string{cleanA[0], cleanA[1], cleanA[4]}

	for _, scenario := range []struct {
		name        string
		lines       []string
		diagnostics int64 // importer diagnostics for the whole import
		localTimes  int64 // how many of them are ambiguous_local_time
		health      string
		eligible    []string
	}{
		{name: "two clean scans", lines: slices.Concat(cleanA, cleanB),
			health: fileScanHealthHealthy, eligible: []string{"scan-a", "scan-b"}},
		{name: "scan without a finish marker", lines: slices.Concat(cleanA, cleanB[:len(cleanB)-1]),
			health: fileScanHealthHealthy, eligible: []string{"scan-a"}},
		{name: "record after the finish marker", lines: slices.Concat(cleanA, []string{afterFinish}, cleanB),
			health: fileScanHealthHealthy, eligible: []string{"scan-b"}},
		{name: "finish marker without Report totals", lines: slices.Concat(withoutTotalsA, cleanB),
			health: fileScanHealthHealthy, eligible: []string{"scan-b"}},
		{name: "conflicting finish marker", lines: slices.Concat(cleanA, []string{secondFinish}, cleanB),
			health: fileScanHealthDegraded},
		{name: "Report totals that do not match", lines: slices.Concat(mismatchA, cleanB),
			health: fileScanHealthDegraded},
		{name: "record without scan identity",
			lines:  slices.Concat(cleanA, cleanB, []string{fileScanLine("THOR assessment", "Info", "Module", "", "", "ambiguous", `{}`)}),
			health: fileScanHealthDegraded},
		{name: "importer diagnostics", lines: slices.Concat(cleanA, cleanB), diagnostics: 1,
			health: fileScanHealthDegraded},
		{name: "only ambiguous local times", lines: slices.Concat(cleanA, cleanB), diagnostics: 2, localTimes: 2,
			health: fileScanHealthHealthy, eligible: []string{"scan-a", "scan-b"}},
		{name: "ambiguous local times and another diagnostic", lines: slices.Concat(cleanA, cleanB), diagnostics: 3, localTimes: 2,
			health: fileScanHealthDegraded},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			tracker := &fileScanEvidenceTracker{}
			for index, line := range scenario.lines {
				tracker.Record(0, int64(index+1), tracker.Envelope(FormatThorLog, line))
			}
			for index := range scenario.diagnostics {
				kind := diagnosticInvalidTimestamp
				if index < scenario.localTimes {
					kind = diagnosticAmbiguousLocalTime
				}
				tracker.RecordDiagnostic(kind)
			}
			result := &Result{}
			result.Diagnostics = scenario.diagnostics
			meta := tracker.Build(result, time.Date(2026, 8, 22, 13, 0, 0, 0, time.UTC))
			if meta == nil {
				t.Fatal("Build returned no scan evidence")
			}
			if meta.Health != scenario.health {
				t.Fatalf("health = %q, want %q", meta.Health, scenario.health)
			}
			var eligible []string
			for _, scan := range meta.Scans {
				if scan.PopulationEligible {
					eligible = append(eligible, scan.ScanID)
				}
			}
			slices.Sort(eligible)
			if !slices.Equal(eligible, scenario.eligible) {
				t.Fatalf("eligible scans = %v, want %v (scans %#v)", eligible, scenario.eligible, meta.Scans)
			}
			if meta.PopulationEligibleScans != len(scenario.eligible) {
				t.Fatalf("PopulationEligibleScans = %d, want %d", meta.PopulationEligibleScans, len(scenario.eligible))
			}
		})
	}
}
