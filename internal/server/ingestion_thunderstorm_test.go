package server

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// TestThunderstormStreamBecomesCollectionsInTheCase follows the stream of a
// THOR 11 Thunderstorm service from the receiver into the sealed case. The
// service logs each sample under its scan ID with a counter appended; the
// case holds one collection per submitting host, its events carry the scan ID
// of that collection, and the scan list names the kinds, none of them
// population eligible.
func TestThunderstormStreamBecomesCollectionsInTheCase(t *testing.T) {
	const caseName, serviceScan = "thunderstorm-case", "S-e6Zf4XwENfo"
	frames := []string{
		receivedScanTestRecord("THOR message", "Info", "Startup", "storm.example", serviceScan, "Thor Version: 11.0.0", `{}`),
		receivedScanTestRecord("THOR message", "Info", "HTTPServer", "storm.example", serviceScan, "Starting module", `{}`),
	}
	for sample := 1; sample <= 6; sample++ {
		source := "web-01"
		if sample%3 == 0 {
			source = "db-03"
		}
		frames = append(frames, receivedScanTestRecord("THOR assessment", "Warning", "Filescan", source,
			fmt.Sprintf("%s-%d", serviceScan, sample), "Suspicious file found", `{}`))
	}
	frames = append(frames, receivedCompleteScanTestRecords("HOST-A", "scan-a")...)

	casesDir := filepath.Join(t.TempDir(), "cases")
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
	closed := false
	closeHost := func() {
		if closed {
			return
		}
		closed = true
		cancel()
		host.Close()
		select {
		case <-serveDone:
		case <-time.After(testWaitTimeout):
			t.Error("receiver did not stop")
		}
	}
	t.Cleanup(closeHost)

	sendReceivedScanTestRecords(t, receiver.Snapshot().ListenAddress, frames)
	waitForReceivedFrames(t, receiver, len(frames))
	if err := service.projectCommitted(context.Background()); err != nil {
		t.Fatalf("project the received records: %v", err)
	}
	mux := http.NewServeMux()
	host.registerRoutes(mux)
	request := httptest.NewRequest(http.MethodPost, "/api/ingest/finalize", bytes.NewBufferString(`{"allow_partial":true}`))
	request.Header.Set(setupRequestHeader, "1")
	if response := serveSetupRequest(mux, request); response.Code != http.StatusOK {
		t.Fatalf("seal = %d %s", response.Code, response.Body.String())
	}
	closeHost()

	caseDir := filepath.Join(casesDir, caseName)
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil || meta.Ingestion == nil {
		t.Fatalf("sealed metadata = %#v, error %v", meta, err)
	}
	type scanFacts struct {
		kind, service, completion string
		eligible                  bool
		records                   int64
	}
	want := map[string]scanFacts{
		"storm.example/" + serviceScan: {timeline.ScanKindThunderstormService, "", storage.ScanCompletionNotObservable, false, 2},
		"web-01/" + serviceScan:        {timeline.ScanKindThunderstormCollection, "storm.example", storage.ScanCompletionNotObservable, false, 4},
		"db-03/" + serviceScan:         {timeline.ScanKindThunderstormCollection, "storm.example", storage.ScanCompletionNotObservable, false, 2},
		"HOST-A/scan-a":                {"", "", storage.ScanCompletionReported, true, 5},
	}
	scans := storage.ListPopulationScans(meta.Ingestion)
	if len(scans) != len(want) {
		t.Fatalf("the case lists %d scans, want %d: %+v", len(scans), len(want), scans)
	}
	for _, scan := range scans {
		got := scanFacts{scan.Kind, scan.ServiceHostname, scan.CompletionEvidence, scan.PopulationEligible, scan.ReceivedRecords}
		if got != want[scan.Hostname+"/"+scan.ScanID] {
			t.Errorf("scan %s/%s = %+v, want %+v", scan.Hostname, scan.ScanID, got, want[scan.Hostname+"/"+scan.ScanID])
		}
	}

	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	events, err := engine.GetEvents(storage.EventsFilter{Limit: 100, IncludeUntimed: true})
	if err != nil {
		t.Fatal(err)
	}
	byScan := make(map[string]int)
	for _, event := range events.Events {
		byScan[event.Hostname+"/"+event.ScanID]++
	}
	for identity, facts := range want {
		if int64(byScan[identity]) != facts.records {
			t.Errorf("events of %s = %d, want %d (all: %v)", identity, byScan[identity], facts.records, byScan)
		}
	}
	if len(byScan) != len(want) {
		t.Errorf("the events name the scans %v, want those of %d scans", byScan, len(want))
	}
}
