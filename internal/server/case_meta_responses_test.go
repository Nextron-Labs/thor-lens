package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// newFleetCaseHost activates a case whose meta.json describes a receiver case
// with the given number of scans and sources, the shape of a fleet collection.
func newFleetCaseHost(tb testing.TB, scans int) http.Handler {
	tb.Helper()
	root := tb.TempDir()
	casesDir := filepath.Join(root, "cases")
	caseDir := filepath.Join(casesDir, "fleet")
	logPath := filepath.Join(root, "audit.jsonl")
	if err := os.WriteFile(logPath, []byte(setupTestAuditTrailLine+"\n"), 0o600); err != nil {
		tb.Fatal(err)
	}
	if _, err := importer.Run(importer.Config{
		LogPaths: []string{logPath}, CaseName: "fleet", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
	}); err != nil {
		tb.Fatalf("import fixture: %v", err)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		tb.Fatal(err)
	}
	received := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	meta.Ingestion = &timeline.IngestionMeta{
		NetworkReceived: true, Lifecycle: "open", Records: int64(scans) * 1000, MaterializedRecords: int64(scans) * 1000,
		IdentifiedScans: scans, ReportedCompleteScans: scans, PopulationEligibleScans: scans,
	}
	for i := range scans {
		hostname := fmt.Sprintf("host-%05d", i)
		scanID := fmt.Sprintf("scan-%08d", i)
		meta.Hostnames = append(meta.Hostnames, hostname)
		meta.Ingestion.Sources = append(meta.Ingestion.Sources, timeline.IngestionSourceMeta{
			Name: fmt.Sprintf("%s/%s.jsonl", hostname, scanID), Hostname: hostname, ScanID: scanID, Records: 1000, Bytes: 1 << 20,
		})
		meta.Ingestion.Scans = append(meta.Ingestion.Scans, timeline.IngestionScanMeta{
			ScanRef: fmt.Sprintf("ref-%d", i), Hostname: hostname, ScanID: scanID, Records: 1000,
			FirstReceivedAt: &received, LastReceivedAt: &received, StartupObservedAt: &received,
			Assessments: map[string]int64{"alert": 3, "warning": 5, "notice": 7}, Messages: map[string]int64{"info": 100, "error": 2},
			ReportedAssessments: map[string]int64{"alert": 3, "warning": 5, "notice": 7}, ReportedMessages: map[string]int64{"info": 100},
			FinishObserved: true, FinishObservedAt: &received, FinishEndTime: &received, Coverage: "complete", PopulationEligible: true,
		})
	}
	if err := meta.Save(caseDir); err != nil {
		tb.Fatal(err)
	}
	host, err := newCaseHost(Config{CasesDir: casesDir, Port: 8080, ScenarioDir: filepath.Join(root, "scenarios")})
	if err != nil {
		tb.Fatalf("newCaseHost() error = %v", err)
	}
	tb.Cleanup(host.Close)
	if err := host.activateCase(caseDir); err != nil {
		tb.Fatalf("activateCase() error = %v", err)
	}
	mux := http.NewServeMux()
	host.registerRoutes(mux)
	return mux
}

// BenchmarkPolledCaseRequests times one cheap case API request and the three
// summaries the web UI polls, for a receiver case with many scans. The numbers
// in the change that introduced this benchmark used:
//
//	THOR_LENS_BENCH_SCANS=10000 go test ./internal/server -run '^$' -bench PolledCaseRequests -benchtime=20x
func BenchmarkPolledCaseRequests(b *testing.B) {
	scans := benchSize(b, "THOR_LENS_BENCH_SCANS", 2000)
	mux := newFleetCaseHost(b, scans)
	for _, request := range []struct{ name, target string }{
		{"time_kinds", "/api/time-kinds"},
		{"meta", "/api/meta"},
		{"app_state", "/api/app-state"},
		{"cases", "/api/cases"},
	} {
		b.Run(request.name, func(b *testing.B) {
			var size int
			for b.Loop() {
				res := httptest.NewRecorder()
				mux.ServeHTTP(res, httptest.NewRequest(http.MethodGet, request.target, nil))
				if res.Code != http.StatusOK {
					b.Fatalf("GET %s: status = %d body=%.300s", request.target, res.Code, res.Body.String())
				}
				size = res.Body.Len()
			}
			b.ReportMetric(float64(size), "response-bytes")
		})
	}
}
