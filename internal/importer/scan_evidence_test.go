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
	tracker.Record(FormatAuditTrail, 0, 1, record)
	tracker.Record(FormatUnknown, 0, 2, record)
	if len(tracker.records) != 0 {
		t.Fatalf("non-standard formats produced scan evidence: %#v", tracker.records)
	}

	tracker.Record(FormatThorLog, 0, 3, record)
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
