package server

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// TestLiveIngestViewAgreesWithTheSealedCaseOnPopulationEligibility follows one
// receive session through the HTTP API. What GET /api/ingest tells the browser
// about each scan while the session is open (the host-coverage verdict in the
// seal dialog is derived from it) must be what the sealed case records.
func TestLiveIngestViewAgreesWithTheSealedCaseOnPopulationEligibility(t *testing.T) {
	cleanA := receivedCompleteScanTestRecords("HOST-A", "scan-a")
	cleanB := receivedCompleteScanTestRecords("HOST-B", "scan-b")
	finishAgain := receivedScanTestRecord("THOR message", "Info", "Report", "HOST-A", "scan-a",
		"Thor Scan finished", `{"end_time":"2026-08-24T12:31:00Z"}`)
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
		allowPartial bool
		want         map[string]bool
	}{
		{"two clean scans", join(cleanA, cleanB), false,
			map[string]bool{"scan-a": true, "scan-b": true}},
		// Host A's only finished scan carries conflicting markers. The browser
		// used to see finish_observed and call the host covered; the sealed
		// case marks that scan ineligible, and the other one eligible.
		{"conflicting finish marker", join(cleanA, []string{finishAgain}, cleanB), true,
			map[string]bool{"scan-a": false, "scan-b": true}},
		// One connection carried both scans and the rejected frame.
		{"rejected frame", join(cleanA, cleanB, []string{"not-json"}), true,
			map[string]bool{"scan-a": false, "scan-b": false}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			casesDir := filepath.Join(t.TempDir(), "cases")
			const caseName = "eligibility-agreement"
			host, err := newCaseHost(Config{
				CasesDir: casesDir, IngestCase: caseName, IngestLogTimezone: "UTC",
				MCPPort: 0, ScenarioDir: filepath.Join(t.TempDir(), "scenarios"),
			})
			if err != nil {
				t.Fatal(err)
			}
			receiver, err := ingest.Open(ingest.Config{
				CasesDir: casesDir, CaseName: caseName, ListenAddress: "127.0.0.1:0",
				Finalize: host.finalizeReceivedCase,
			})
			if err != nil {
				host.Close()
				t.Fatal(err)
			}
			service, err := newIngestionService(host, receiver, caseName, receiver.Snapshot().ListenAddress, "", "tcp")
			if err != nil {
				_ = receiver.Close()
				host.Close()
				t.Fatal(err)
			}
			host.ingestion = service
			ctx, cancel := context.WithCancel(context.Background())
			serveDone := make(chan error, 1)
			go func() { serveDone <- receiver.Serve(ctx) }()
			t.Cleanup(func() {
				cancel()
				host.Close()
				select {
				case <-serveDone:
				case <-time.After(testWaitTimeout):
					t.Error("receiver did not stop")
				}
			})

			sendReceivedScanTestRecords(t, receiver.Snapshot().ListenAddress, scenario.frames)
			waitForReceivedFrames(t, receiver, len(scenario.frames))
			if err := service.projectCommitted(context.Background()); err != nil {
				t.Fatalf("project received scans: %v", err)
			}
			mux := http.NewServeMux()
			host.registerRoutes(mux)

			var live struct {
				Session struct {
					Health                  string `json:"health"`
					PopulationEligibleScans int    `json:"population_eligible_scans"`
					Scans                   []struct {
						ScanID             string `json:"scan_id"`
						FinishObserved     bool   `json:"finish_observed"`
						ConflictingFinish  bool   `json:"conflicting_finish"`
						PopulationEligible *bool  `json:"population_eligible"`
					} `json:"scans"`
				} `json:"session"`
			}
			decodeSetupResponse(t, serveSetupRequest(mux, httptest.NewRequest(http.MethodGet, "/api/ingest", nil)), &live)

			body := `{"allow_partial":false}`
			if scenario.allowPartial {
				body = `{"allow_partial":true}`
			}
			request := httptest.NewRequest(http.MethodPost, "/api/ingest/finalize", bytes.NewBufferString(body))
			request.Header.Set(setupRequestHeader, "1")
			if response := serveSetupRequest(mux, request); response.Code != http.StatusOK {
				t.Fatalf("seal = %d %s", response.Code, response.Body.String())
			}
			meta, err := timeline.LoadCaseMeta(filepath.Join(casesDir, caseName))
			if err != nil || meta.Ingestion == nil {
				t.Fatalf("sealed metadata = %#v, error %v", meta, err)
			}
			sealed := make(map[string]bool, len(meta.Ingestion.Scans))
			sealedEligible := 0
			for _, scan := range meta.Ingestion.Scans {
				sealed[scan.ScanID] = scan.PopulationEligible
				if scan.PopulationEligible {
					sealedEligible++
				}
			}

			if len(live.Session.Scans) != len(scenario.want) {
				t.Fatalf("GET /api/ingest lists %d scans, want %d", len(live.Session.Scans), len(scenario.want))
			}
			for _, scan := range live.Session.Scans {
				if scan.PopulationEligible == nil {
					t.Errorf("scan %s: GET /api/ingest has finish_observed=%v, conflicting_finish=%v and no population_eligible, while the sealed case marks it population_eligible=%v",
						scan.ScanID, scan.FinishObserved, scan.ConflictingFinish, sealed[scan.ScanID])
					continue
				}
				if *scan.PopulationEligible != scenario.want[scan.ScanID] || *scan.PopulationEligible != sealed[scan.ScanID] {
					t.Errorf("scan %s: population_eligible live=%v sealed=%v, want %v",
						scan.ScanID, *scan.PopulationEligible, sealed[scan.ScanID], scenario.want[scan.ScanID])
				}
			}
			if live.Session.PopulationEligibleScans != sealedEligible || meta.Ingestion.PopulationEligibleScans != sealedEligible {
				t.Errorf("eligible scans: live aggregate %d, sealed aggregate %d, sealed scans %d",
					live.Session.PopulationEligibleScans, meta.Ingestion.PopulationEligibleScans, sealedEligible)
			}
		})
	}
}
