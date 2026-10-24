package importer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestFileScanEvidenceTrackerOnlyParsesStandardThorLogs(t *testing.T) {
	const record = `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:00:00Z","hostname":"HOST-A","scan_id":"scan-a","level":"Alert","module":"NamedPipe"},"message":"assessment","score":80,"subject":{"type":"named pipe","pipe":"test"},"reasons":[{"signature":{"score":80}}]}`

	tracker := &fileScanEvidenceTracker{}
	tracker.Record(0, 1, tracker.Envelope(FormatAuditTrail, record))
	tracker.Record(0, 2, tracker.Envelope(FormatUnknown, record))
	if len(tracker.records) != 0 {
		t.Fatalf("non-standard formats produced scan evidence: %#v", tracker.records)
	}

	tracker.Record(0, 3, tracker.Envelope(FormatThorLog, record))
	if len(tracker.records) != 1 {
		t.Fatalf("standard v3 format produced %d scan evidence records, want 1", len(tracker.records))
	}
}

func TestRunPersistsCompletedFileScanPopulationEvidence(t *testing.T) {
	lines := []string{
		`{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:00:00Z","hostname":"HOST-A","scan_id":"scan-a","level":"Alert","module":"NamedPipe"},"message":"assessment","score":80,"subject":{"type":"named pipe","pipe":"test"},"reasons":[{"signature":{"score":80}}]}`,
		`{"log_version":"v3.0.0","type":"THOR message","meta":{"time":"2026-08-22T10:00:01Z","hostname":"HOST-A","scan_id":"scan-a","level":"Info","module":"Init"},"message":"scan activity","fields":{}}`,
		`{"log_version":"v3.0.0","type":"THOR message","meta":{"time":"2026-08-22T10:00:02Z","hostname":"HOST-A","scan_id":"scan-a","level":"Info","module":"Report"},"message":"Assessments","fields":{"assessments":{"alerts":1}}}`,
		`{"log_version":"v3.0.0","type":"THOR message","meta":{"time":"2026-08-22T10:00:03Z","hostname":"HOST-A","scan_id":"scan-a","level":"Info","module":"Report"},"message":"Messages","fields":{"messages":{"infos":1}}}`,
		`{"log_version":"v3.0.0","type":"THOR message","meta":{"time":"2026-08-22T10:00:04Z","hostname":"HOST-A","scan_id":"scan-a","level":"Info","module":"Report"},"message":"Thor Scan finished","fields":{"end_time":"2026-08-22T10:00:03.9000000Z"}}`,
	}
	caseDir := runFileScanEvidenceImport(t, lines)
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Ingestion == nil {
		t.Fatal("file import did not persist scan evidence")
	}
	ingestion := meta.Ingestion
	if ingestion.NetworkReceived || ingestion.Transport != "file" || ingestion.Lifecycle != "published" ||
		ingestion.Health != fileScanHealthHealthy || ingestion.Completeness != fileScanCompletenessReported ||
		ingestion.Coverage != fileScanCoverageConsistent || ingestion.IdentifiedScans != 1 ||
		ingestion.ReportedCompleteScans != 1 || ingestion.PopulationEligibleScans != 1 {
		t.Fatalf("file ingestion evidence = %#v", ingestion)
	}
	if len(ingestion.Scans) != 1 {
		t.Fatalf("scans = %#v", ingestion.Scans)
	}
	scan := ingestion.Scans[0]
	if scan.Hostname != "HOST-A" || scan.ScanID != "scan-a" || scan.Records != int64(len(lines)) ||
		!scan.FinishObserved || scan.CompletionMarkerCount != 1 || scan.Coverage != fileScanCoverageConsistent ||
		!scan.PopulationEligible || scan.Assessments["alerts"] != 1 || scan.Messages["infos"] != 1 {
		t.Fatalf("scan evidence = %#v", scan)
	}
	if scan.FirstReceivedAt != nil || scan.LastReceivedAt != nil {
		t.Fatalf("file import fabricated receiver times: %#v / %#v", scan.FirstReceivedAt, scan.LastReceivedAt)
	}
}

func TestRunDoesNotTreatFileEOFAsScanCompletion(t *testing.T) {
	caseDir := runFileScanEvidenceImport(t, []string{
		`{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:00:00Z","hostname":"HOST-A","scan_id":"scan-a","level":"Notice","module":"NamedPipe"},"message":"assessment","score":20,"subject":{"type":"named pipe","pipe":"test"},"reasons":[]}`,
	})
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Ingestion == nil || meta.Ingestion.Completeness != fileScanCompletenessIncomplete ||
		meta.Ingestion.ReportedCompleteScans != 0 || meta.Ingestion.PopulationEligibleScans != 0 ||
		len(meta.Ingestion.Scans) != 1 || meta.Ingestion.Scans[0].FinishObserved {
		t.Fatalf("EOF was treated as completion: %#v", meta.Ingestion)
	}
}

func TestRunExcludesCompletedFileScanWhenV3RecordsAreUnattributed(t *testing.T) {
	caseDir := runFileScanEvidenceImport(t, []string{
		`{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:00:00Z","hostname":"HOST-A","scan_id":"scan-a","level":"Alert","module":"NamedPipe"},"message":"assessment","score":80,"subject":{"type":"named pipe","pipe":"test"},"reasons":[{"signature":{"score":80}}]}`,
		`{"log_version":"v3.0.0","type":"THOR message","meta":{"time":"2026-08-22T10:00:01Z","hostname":"HOST-A","scan_id":"scan-a","level":"Info","module":"Report"},"message":"Assessments","fields":{"assessments":{"alerts":1}}}`,
		`{"log_version":"v3.0.0","type":"THOR message","meta":{"time":"2026-08-22T10:00:02Z","hostname":"HOST-A","scan_id":"scan-a","level":"Info","module":"Report"},"message":"Messages","fields":{"messages":{"infos":0}}}`,
		`{"log_version":"v3.0.0","type":"THOR message","meta":{"time":"2026-08-22T10:00:03Z","hostname":"HOST-A","scan_id":"scan-a","level":"Info","module":"Report"},"message":"Thor Scan finished","fields":{"end_time":"2026-08-22T10:00:02.9000000Z"}}`,
		`{"log_version":"v3.0.0","type":"THOR message","meta":{"time":"2026-08-22T10:00:04Z","hostname":"","scan_id":"","level":"Info","module":"Other"},"message":"unattributed","fields":{}}`,
	})
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Ingestion == nil || meta.Ingestion.Health != fileScanHealthDegraded ||
		meta.Ingestion.UnidentifiedRecords != 1 || meta.Ingestion.PopulationEligibleScans != 0 ||
		len(meta.Ingestion.Scans) != 1 || meta.Ingestion.Scans[0].PopulationEligible {
		t.Fatalf("unattributed v3 evidence did not fail the population denominator closed: %#v", meta.Ingestion)
	}
}

// Scan evidence is tracked per input position: two audit trails imported
// together must each keep the host and scan they announce in their own Init
// messages, even though their line numbers coincide.
func TestRunKeepsScanEvidenceOfEachAuditInputSeparate(t *testing.T) {
	second := strings.NewReplacer("HOST-A", "HOST-B", "scan-a", "scan-b")
	first := []string{auditV3Startup, auditV3System, auditV3Invocation, auditV3Observed, auditV3File}
	var other []string
	for _, line := range first {
		other = append(other, second.Replace(line))
	}
	root := t.TempDir()
	var inputs []string
	for index, lines := range [][]string{first, other} {
		path := filepath.Join(root, fmt.Sprintf("input-%d.jsonl", index))
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, path)
	}
	caseDir := filepath.Join(root, "case")
	if _, err := Run(Config{
		LogPaths: inputs, CaseName: "two-audit-inputs", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 3,
	}); err != nil {
		t.Fatal(err)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	ingestion := meta.Ingestion
	if ingestion == nil || ingestion.IdentifiedScans != 2 || ingestion.UnidentifiedRecords != 0 ||
		ingestion.Health != fileScanHealthHealthy || len(ingestion.Scans) != 2 {
		t.Fatalf("two-input audit evidence = %#v", ingestion)
	}
	for index, want := range []struct{ hostname, scanID string }{{"HOST-A", "scan-a"}, {"HOST-B", "scan-b"}} {
		scan := ingestion.Scans[index]
		if scan.Hostname != want.hostname || scan.ScanID != want.scanID || scan.Records != 3 {
			t.Errorf("scan %d = %#v, want %s/%s with 3 records", index, scan, want.hostname, want.scanID)
		}
	}
}

// A finish message whose meta.time or end_time parses but lies outside the
// years 0 to 9999 in UTC is not completion evidence, like one with an
// unreadable time. Before, it was, and the import failed because meta.json
// could not encode the time.
func TestRunTreatsFinishTimeOutsideJSONRangeAsUnreadable(t *testing.T) {
	const finish = `{"log_version":"v3.0.0","type":"THOR message","meta":{"time":%q,"hostname":"HOST-A","scan_id":"scan-a","level":"Info","module":"Report"},"message":"Thor Scan finished","fields":{"end_time":%q}}`
	const valid = "2026-08-22T10:00:04Z"
	for _, test := range []struct{ name, observedAt, endTime string }{
		{name: "meta.time in year -1", observedAt: "0000-01-01T00:00:00+01:00", endTime: valid},
		{name: "meta.time in year 10000", observedAt: "9999-12-31T23:59:59-01:00", endTime: valid},
		{name: "end_time in year -1", observedAt: valid, endTime: "0000-01-01T00:00:00+01:00"},
		{name: "end_time in year 10000", observedAt: valid, endTime: "9999-12-31T23:59:59-01:00"},
		{name: "unreadable meta.time", observedAt: "not a time", endTime: valid},
		{name: "unreadable end_time", observedAt: valid, endTime: "not a time"},
	} {
		t.Run(test.name, func(t *testing.T) {
			caseDir := runFileScanEvidenceImport(t, []string{
				`{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:00:00Z","hostname":"HOST-A","scan_id":"scan-a","level":"Alert","module":"NamedPipe"},"message":"assessment","score":80,"subject":{"type":"named pipe","pipe":"test"},"reasons":[{"signature":{"score":80}}]}`,
				`{"log_version":"v3.0.0","type":"THOR message","meta":{"time":"2026-08-22T10:00:02Z","hostname":"HOST-A","scan_id":"scan-a","level":"Info","module":"Report"},"message":"Assessments","fields":{"assessments":{"alerts":1}}}`,
				`{"log_version":"v3.0.0","type":"THOR message","meta":{"time":"2026-08-22T10:00:03Z","hostname":"HOST-A","scan_id":"scan-a","level":"Info","module":"Report"},"message":"Messages","fields":{"messages":{"infos":0}}}`,
				fmt.Sprintf(finish, test.observedAt, test.endTime),
			})
			meta, err := timeline.LoadCaseMeta(caseDir)
			if err != nil {
				t.Fatal(err)
			}
			ingestion := meta.Ingestion
			if ingestion == nil || len(ingestion.Scans) != 1 {
				t.Fatalf("file ingestion evidence = %#v, want one scan", ingestion)
			}
			scan := ingestion.Scans[0]
			if scan.Records != 4 || scan.FinishObserved || scan.CompletionMarkerCount != 0 ||
				scan.FinishObservedAt != nil || scan.FinishEndTime != nil || scan.PopulationEligible {
				t.Errorf("scan evidence = %#v, want 4 records and no completion", scan)
			}
			if ingestion.Completeness != fileScanCompletenessIncomplete || ingestion.ReportedCompleteScans != 0 {
				t.Errorf("completeness = %s with %d complete scans, want %s with none",
					ingestion.Completeness, ingestion.ReportedCompleteScans, fileScanCompletenessIncomplete)
			}
		})
	}
}

func runFileScanEvidenceImport(t *testing.T, lines []string) string {
	t.Helper()
	root := t.TempDir()
	input := filepath.Join(root, "thor.jsonl")
	if err := os.WriteFile(input, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	caseDir := filepath.Join(root, "case")
	if _, err := Run(Config{
		LogPaths: []string{input}, CaseName: "file-scan-evidence", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 3,
	}); err != nil {
		t.Fatal(err)
	}
	return caseDir
}
