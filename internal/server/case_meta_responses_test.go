package server

import (
	"encoding/json"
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
		meta.Ingestion.Sources = append(meta.Ingestion.Sources, timeline.IngestionSourceMeta{SourceEvidence: timeline.SourceEvidence{
			Name: fmt.Sprintf("%s/%s.jsonl", hostname, scanID), Hostname: hostname, ScanID: scanID, Records: 1000, Bytes: 1 << 20,
		}})
		meta.Ingestion.Scans = append(meta.Ingestion.Scans, timeline.IngestionScanMeta{
			ScanRef: fmt.Sprintf("ref-%d", i),
			ScanEvidence: timeline.ScanEvidence{
				Hostname: hostname, ScanID: scanID, Records: 1000,
				FirstReceivedAt: &received, LastReceivedAt: &received, StartupObservedAt: &received,
				Assessments: map[string]int64{"alert": 3, "warning": 5, "notice": 7}, Messages: map[string]int64{"info": 100, "error": 2},
				ReportedAssessments: map[string]int64{"alert": 3, "warning": 5, "notice": 7}, ReportedMessages: map[string]int64{"info": 100},
				FinishObserved: true, FinishObservedAt: &received, FinishEndTime: &received,
			},
			Coverage: "complete", PopulationEligible: true,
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

// The web UI reads ingestion.scans from /api/meta and /api/cases, and never
// reads active_case.ingestion from /api/app-state or ingestion.sources from
// any of them. The polled responses leave out what it does not read.
func TestPolledCaseSummariesCarryIngestionListsOnlyWhereTheUIReadsThem(t *testing.T) {
	mux := newFleetCaseHost(t, 3)
	activeCase := func(body []byte) (json.RawMessage, error) {
		var state struct {
			ActiveCase struct {
				Ingestion json.RawMessage `json:"ingestion"`
			} `json:"active_case"`
		}
		err := json.Unmarshal(body, &state)
		return state.ActiveCase.Ingestion, err
	}
	listedCase := func(body []byte) (json.RawMessage, error) {
		var cases []struct {
			Ingestion json.RawMessage `json:"ingestion"`
		}
		if err := json.Unmarshal(body, &cases); err != nil || len(cases) != 1 {
			return nil, fmt.Errorf("want one listed case, got %d (%v)", len(cases), err)
		}
		return cases[0].Ingestion, nil
	}
	caseMeta := func(body []byte) (json.RawMessage, error) {
		var meta struct {
			Ingestion json.RawMessage `json:"ingestion"`
		}
		err := json.Unmarshal(body, &meta)
		return meta.Ingestion, err
	}
	tests := []struct {
		path        string
		ingestion   func([]byte) (json.RawMessage, error)
		wantScans   bool
		wantSources bool
	}{
		{"/api/app-state", activeCase, false, false},
		{"/api/app-state?include=scans", activeCase, true, false},
		{"/api/app-state?include=scans,sources", activeCase, true, true},
		{"/api/cases", listedCase, true, false},
		{"/api/cases?include=sources", listedCase, true, true},
		{"/api/meta", caseMeta, true, false},
		{"/api/meta?include=sources", caseMeta, true, true},
	}
	for _, test := range tests {
		t.Run(test.path, func(t *testing.T) {
			response := serveSetupRequest(mux, httptest.NewRequest(http.MethodGet, test.path, nil))
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", response.Code, response.Body.String())
			}
			raw, err := test.ingestion(response.Body.Bytes())
			if err != nil {
				t.Fatalf("decode response: %v", err)
			}
			var ingestion struct {
				IdentifiedScans int               `json:"identified_scans"`
				Lifecycle       string            `json:"lifecycle"`
				Scans           []json.RawMessage `json:"scans"`
				Sources         []json.RawMessage `json:"sources"`
			}
			if err := json.Unmarshal(raw, &ingestion); err != nil {
				t.Fatalf("decode ingestion %s: %v", raw, err)
			}
			if ingestion.IdentifiedScans != 3 || ingestion.Lifecycle != "open" {
				t.Fatalf("ingestion counters = %s, want identified_scans 3 and lifecycle open", raw)
			}
			checkList := func(name string, list []json.RawMessage, want bool) {
				if (want && len(list) != 3) || (!want && list != nil) {
					t.Errorf("%s has %d entries, want the list included=%v", name, len(list), want)
				}
			}
			checkList("scans", ingestion.Scans, test.wantScans)
			checkList("sources", ingestion.Sources, test.wantSources)
		})
	}
}

// The setup page and the case workspace read only the name of the active case
// from /api/app-state. Its hostnames and source files, an entry per host and
// per received scan, are left out unless include asks for them; the case list
// and the case metadata, which the web UI reads them from, keep them.
func TestAppStateLeavesTheActiveCaseListsOut(t *testing.T) {
	mux := newFleetCaseHost(t, 3)
	activeCase := func(body []byte) (map[string]json.RawMessage, error) {
		var state struct {
			ActiveCase map[string]json.RawMessage `json:"active_case"`
		}
		err := json.Unmarshal(body, &state)
		return state.ActiveCase, err
	}
	listedCase := func(body []byte) (map[string]json.RawMessage, error) {
		var cases []map[string]json.RawMessage
		if err := json.Unmarshal(body, &cases); err != nil || len(cases) != 1 {
			return nil, fmt.Errorf("want one listed case, got %d (%v)", len(cases), err)
		}
		return cases[0], nil
	}
	caseMeta := func(body []byte) (map[string]json.RawMessage, error) {
		var meta map[string]json.RawMessage
		err := json.Unmarshal(body, &meta)
		return meta, err
	}
	tests := []struct {
		path            string
		summary         func([]byte) (map[string]json.RawMessage, error)
		wantHostnames   bool
		wantSourceFiles bool
	}{
		{"/api/app-state", activeCase, false, false},
		{"/api/app-state?include=hostnames", activeCase, true, false},
		{"/api/app-state?include=source_files", activeCase, false, true},
		{"/api/app-state?include=scans,hostnames,source_files", activeCase, true, true},
		{"/api/cases", listedCase, true, true},
		{"/api/cases?include=hostnames", listedCase, true, true},
		{"/api/meta", caseMeta, true, true},
	}
	for _, test := range tests {
		t.Run(test.path, func(t *testing.T) {
			response := serveSetupRequest(mux, httptest.NewRequest(http.MethodGet, test.path, nil))
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", response.Code, response.Body.String())
			}
			summary, err := test.summary(response.Body.Bytes())
			if err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if string(summary["timeline_rows"]) == "" || string(summary["ingestion"]) == "" {
				t.Fatalf("summary without its counters: %s", response.Body.String())
			}
			checkList := func(key string, minimum int, want bool) {
				var list []string
				encoded, sent := summary[key]
				if sent {
					if err := json.Unmarshal(encoded, &list); err != nil {
						t.Fatalf("decode %s %s: %v", key, encoded, err)
					}
				}
				if sent != want || (want && len(list) < minimum) {
					t.Errorf("%s sent = %v (%.60s), want sent = %v, with at least %d entries when sent",
						key, sent, encoded, want, minimum)
				}
			}
			checkList("hostnames", 3, test.wantHostnames)
			checkList("source_files", 1, test.wantSourceFiles)
		})
	}
}

func TestPolledCaseSummariesRejectUnknownIncludeValues(t *testing.T) {
	mux := newFleetCaseHost(t, 1)
	for _, path := range []string{"/api/app-state?include=hosts", "/api/cases?include=scans,hosts", "/api/meta?include=hosts"} {
		response := serveSetupRequest(mux, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400: %.200s", path, response.Code, response.Body.String())
		}
	}
}

// BenchmarkPolledCaseRequests times one cheap case API request, the three
// summaries the web UI polls and the Operations metrics, for a receiver case
// with many scans. The numbers in the change that introduced this benchmark
// used:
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
		{"operations", "/api/operations"},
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
