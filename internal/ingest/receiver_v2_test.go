package ingest

import (
	"fmt"
	"testing"
)

// completeV2Scan is a THOR 10 scan as --jsonv2 sends it: no record type, the
// envelope fields at the top level, and one report with the totals of the
// alerts, warnings, notices and errors. A warning or notice without a score
// counts in THOR's totals like one with a score.
func completeV2Scan(hostname, scanID string, alerts int) []string {
	records := []string{
		v2TestRecord("Info", "Startup", hostname, scanID, "Thor Version: 10.7.20", ""),
		v2TestRecord("Warning", "Startup", hostname, scanID, "32 bit THOR was executed on 64 bit system", ""),
		v2TestRecord("Info", "Filescan", hostname, scanID, "Scanning /tmp", ""),
		v2TestRecord("Notice", "Filescan", hostname, scanID, "Suspicious file found", `"score":40,"file":{"path":"/tmp/a"}`),
		v2TestRecord("Error", "Filescan", hostname, scanID, "Could not open file", `"file":"/tmp/locked"`),
	}
	for index := range alerts {
		records = append(records, v2TestRecord("Alert", "Filescan", hostname, scanID, "Malware file found",
			fmt.Sprintf(`"score":91,"file":{"path":"/tmp/malware-%d"}`, index)))
	}
	totals := fmt.Sprintf(`"alerts":%d,"warnings":1,"notices":1,"errors":1`, alerts)
	return append(records,
		v2TestRecord("Info", "Report", hostname, scanID, "Results", totals),
		v2TestRecord("Info", "Report", hostname, scanID, "Begin Time: Sat Aug 22 13:58:00 2026", ""),
		v2TestRecord("Info", "Report", hostname, scanID, "Thor Scan finished", `"end_time":"2026-08-22T14:00:00.5+02:00",`+totals),
	)
}

func TestReceiverTracksAJSONLogV2ScanToCompletion(t *testing.T) {
	frames := completeV2Scan("HOST-V2", "S-v2", 2)
	snapshot := receiverAfterFrames(t, frames).Snapshot()

	if snapshot.Rejected != 0 || snapshot.Records != int64(len(frames)) || snapshot.UnidentifiedRecords != 0 {
		t.Fatalf("records/rejected/unidentified = %d/%d/%d, want %d/0/0", snapshot.Records, snapshot.Rejected, snapshot.UnidentifiedRecords, len(frames))
	}
	if snapshot.Completeness != CompletenessReportedComplete || snapshot.Coverage != CoverageConsistent ||
		snapshot.IdentifiedScans != 1 || snapshot.ReportedCompleteScans != 1 || snapshot.PopulationEligibleScans != 1 {
		t.Fatalf("snapshot = completeness %s coverage %s scans %d complete %d eligible %d",
			snapshot.Completeness, snapshot.Coverage, snapshot.IdentifiedScans, snapshot.ReportedCompleteScans, snapshot.PopulationEligibleScans)
	}
	if len(snapshot.Scans) != 1 {
		t.Fatalf("scans = %d, want 1", len(snapshot.Scans))
	}
	scan := snapshot.Scans[0]
	if scan.Hostname != "HOST-V2" || scan.ScanID != "S-v2" || !scan.FinishObserved || scan.StartupObservedAt == nil ||
		scan.Records != int64(len(frames)) || !scan.PopulationEligible {
		t.Fatalf("scan = %+v", scan)
	}
}

func TestReceiverJSONLogV2CoverageFollowsTheReportedTotals(t *testing.T) {
	// One alert was lost on the way: THOR reports two and one arrives.
	lost := completeV2Scan("HOST-V2", "S-v2", 2)
	lost = append(lost[:5], lost[6:]...)

	// The totals of the report cannot be read.
	unreadable := completeV2Scan("HOST-V2", "S-v2", 1)
	unreadable[len(unreadable)-3] = v2TestRecord("Info", "Report", "HOST-V2", "S-v2", "Results", "")
	unreadable[len(unreadable)-1] = v2TestRecord("Info", "Report", "HOST-V2", "S-v2", "Thor Scan finished",
		`"end_time":"2026-08-22T14:00:00Z","alerts":"one","warnings":1,"notices":1,"errors":1`)

	// The scan is still running, or its sender was cut off.
	running := completeV2Scan("HOST-V2", "S-v2", 1)
	running = running[:len(running)-3]

	// The finish record names no end time, or one that is no time.
	noEnd := completeV2Scan("HOST-V2", "S-v2", 1)
	noEnd[len(noEnd)-1] = v2TestRecord("Info", "Report", "HOST-V2", "S-v2", "Thor Scan finished", `"alerts":1,"warnings":1,"notices":1,"errors":1`)
	badEnd := completeV2Scan("HOST-V2", "S-v2", 1)
	badEnd[len(badEnd)-1] = v2TestRecord("Info", "Report", "HOST-V2", "S-v2", "Thor Scan finished",
		`"end_time":"Sat Aug 22 14:00:00 2026","alerts":1,"warnings":1,"notices":1,"errors":1`)

	for _, test := range []struct {
		name         string
		frames       []string
		completeness CompletenessState
		coverage     CoverageState
		eligible     int
	}{
		{"a lost alert", lost, CompletenessReportedComplete, CoverageMismatch, 0},
		{"unreadable totals", unreadable, CompletenessReportedComplete, CoverageUnknown, 0},
		{"no report yet", running, CompletenessPartialUnknown, CoverageUnknown, 0},
		{"no end time", noEnd, CompletenessPartialUnknown, CoverageConsistent, 0},
		{"an end time that is no time", badEnd, CompletenessPartialUnknown, CoverageConsistent, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			snapshot := receiverAfterFrames(t, test.frames).Snapshot()
			if snapshot.Rejected != 0 || snapshot.Records != int64(len(test.frames)) {
				t.Fatalf("records/rejected = %d/%d, want %d/0", snapshot.Records, snapshot.Rejected, len(test.frames))
			}
			if snapshot.Completeness != test.completeness || snapshot.Coverage != test.coverage ||
				snapshot.PopulationEligibleScans != test.eligible {
				t.Fatalf("completeness %s coverage %s eligible %d, want %s %s %d", snapshot.Completeness, snapshot.Coverage,
					snapshot.PopulationEligibleScans, test.completeness, test.coverage, test.eligible)
			}
		})
	}
}

// One receiver takes THOR 10 and THOR 11 scans side by side.
func TestReceiverTakesJSONLogV2AndV3ScansInOneSession(t *testing.T) {
	frames := append(completeV2Scan("HOST-V2", "S-v2", 1), completeScan("HOST-V3", "scan-v3")...)
	snapshot := receiverAfterFrames(t, frames).Snapshot()
	if snapshot.Rejected != 0 || snapshot.IdentifiedScans != 2 || snapshot.ReportedCompleteScans != 2 ||
		snapshot.PopulationEligibleScans != 2 || snapshot.Coverage != CoverageConsistent {
		t.Fatalf("snapshot = rejected %d scans %d complete %d eligible %d coverage %s", snapshot.Rejected,
			snapshot.IdentifiedScans, snapshot.ReportedCompleteScans, snapshot.PopulationEligibleScans, snapshot.Coverage)
	}
}

// JSON log v1, a v2 record without a module and a record of no version are
// kept as rejected frames, not as evidence.
func TestReceiverRefusesJSONLogV1AndShapelessV2Records(t *testing.T) {
	frames := []string{
		`{"time":"2026-08-22T12:00:00Z","hostname":"OLD","level":"Alert","module":"Filescan","message":"Malware file found","scanid":"S-1","score":91,"file":"/tmp/a","reason_1":"YARA rule X","log_version":"v1.0.0"}`,
		`{"time":"2026-08-22T12:00:00Z","hostname":"OLD","level":"Info","module":"Startup","message":"no version","scanid":"S-1"}`,
		`{"log_version":"v2.0.0","hostname":"OLD","scanid":"S-1","message":"no module"}`,
		v2TestRecord("Info", "Startup", "HOST-V2", "S-v2", "Thor Version: 10.7.20", ""),
	}
	snapshot := receiverAfterFrames(t, frames).Snapshot()
	if snapshot.Rejected != 3 || snapshot.Records != 1 || snapshot.IdentifiedScans != 1 {
		t.Fatalf("rejected/records/scans = %d/%d/%d, want 3/1/1", snapshot.Rejected, snapshot.Records, snapshot.IdentifiedScans)
	}
}
