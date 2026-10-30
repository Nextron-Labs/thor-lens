package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/ingest"
)

// BenchmarkIngestionStatePoll times GET /api/ingest for a receiver with many
// scans, as the Receiver panel polls it: without a validator, and with the
// ETag of the previous answer in If-None-Match. Every scan and source copies
// the golden one, so the numbers cover the handler and its answer, not the
// receiver snapshot (BenchmarkReceiverSnapshot in internal/ingest):
//
//	THOR_LENS_BENCH_SCANS=10000 go test ./internal/server -run '^$' -bench IngestionStatePoll -benchtime=20x
func BenchmarkIngestionStatePoll(b *testing.B) {
	scans := benchSize(b, "THOR_LENS_BENCH_SCANS", 2000)
	host, err := newCaseHost(Config{
		CasesDir: filepath.Join(b.TempDir(), "cases"), Port: 8080,
		ScenarioDir: filepath.Join(b.TempDir(), "scenarios"),
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(host.Close)
	snapshot := goldenIngestionSnapshot()
	scan, source := snapshot.Scans[0], snapshot.Sources[0]
	snapshot.Scans = make([]ingest.ScanSummary, scans)
	snapshot.Sources = make([]ingest.SourceSummary, scans)
	for index := range scans {
		hostname, scanID := fmt.Sprintf("HOST-%05d", index), fmt.Sprintf("scan-%08d", index)
		snapshot.Scans[index], snapshot.Sources[index] = scan, source
		snapshot.Scans[index].ScanRef = fmt.Sprintf("scan-ref-%08d", index)
		snapshot.Scans[index].Hostname, snapshot.Scans[index].ScanID = hostname, scanID
		snapshot.Sources[index].Name = fmt.Sprintf("%s_%s.jsonl", hostname, scanID)
		snapshot.Sources[index].Hostname, snapshot.Sources[index].ScanID = hostname, scanID
	}
	host.ingestion = &ingestionService{
		receiver: &stubNetworkIngestionReceiver{snapshot: snapshot}, host: host,
		caseName: "incoming", listenAddress: "127.0.0.1:9443", transport: "tls",
	}
	mux := http.NewServeMux()
	host.registerRoutes(mux)
	get := func(etag string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/api/ingest", nil)
		if etag != "" {
			request.Header.Set("If-None-Match", etag)
		}
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		return response
	}
	for _, poll := range []struct {
		name        string
		conditional bool
	}{{"plain", false}, {"if_none_match", true}} {
		b.Run(poll.name, func(b *testing.B) {
			etag := ""
			if poll.conditional {
				etag = get("").Header().Get("ETag")
			}
			var response *httptest.ResponseRecorder
			for b.Loop() {
				response = get(etag)
				if response.Code != http.StatusOK && response.Code != http.StatusNotModified {
					b.Fatalf("GET /api/ingest: status = %d", response.Code)
				}
			}
			b.ReportMetric(float64(response.Code), "status")
			b.ReportMetric(float64(response.Body.Len()), "response-bytes")
		})
	}
}
