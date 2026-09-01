package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestFinalizeCleanupPrevalidatesEveryScanThenRemovesAndSeals(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	host, err := newCaseHost(Config{
		CasesDir: casesDir, IngestCase: "cleanup-and-seal", IngestLogTimezone: "UTC",
		MCPPort: 0, ScenarioDir: filepath.Join(t.TempDir(), "scenarios"),
	})
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := ingest.Open(ingest.Config{
		CasesDir: casesDir, CaseName: "cleanup-and-seal", ListenAddress: "127.0.0.1:0",
		Finalize: host.finalizeReceivedCase,
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := newIngestionService(host, receiver, "cleanup-and-seal", receiver.Snapshot().ListenAddress, "", "tcp")
	if err != nil {
		_ = receiver.Close()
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
		case <-time.After(3 * time.Second):
			t.Error("receiver did not stop")
		}
	})

	failedA := []string{
		receivedScanTestRecord("THOR message", "Info", "Startup", "HOST-A", "failed-a", "THOR startup", `{}`),
		receivedScanTestRecord("THOR message", "Error", "Init", "HOST-A", "failed-a", "startup failed", `{}`),
	}
	failedB := []string{
		receivedScanTestRecord("THOR message", "Info", "Startup", "HOST-B", "failed-b", "THOR startup", `{}`),
		receivedScanTestRecord("THOR message", "Error", "Init", "HOST-B", "failed-b", "startup failed", `{}`),
	}
	success := receivedCompleteScanTestRecords("HOST-A", "successful-retry")
	sendReceivedScanTestRecords(t, receiver.Snapshot().ListenAddress, failedA)
	sendReceivedScanTestRecords(t, receiver.Snapshot().ListenAddress, failedB)
	sendReceivedScanTestRecords(t, receiver.Snapshot().ListenAddress, success)

	var snapshot ingest.Snapshot
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snapshot = receiver.Snapshot()
		if snapshot.ActiveConnections == 0 && len(snapshot.Scans) == 3 && snapshot.Records == 9 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if snapshot.ActiveConnections != 0 || len(snapshot.Scans) != 3 || snapshot.Records != 9 {
		t.Fatalf("receiver before cleanup = %#v", snapshot)
	}
	if err := service.projectCommitted(context.Background()); err != nil {
		t.Fatalf("project received scans: %v", err)
	}

	mux := http.NewServeMux()
	host.registerRoutes(mux)
	preview := func(scanID string) scanRemovalPreviewDTO {
		t.Helper()
		var scanRef string
		for _, scan := range receiver.Snapshot().Scans {
			if scan.ScanID == scanID {
				scanRef = scan.ScanRef
				break
			}
		}
		if scanRef == "" {
			t.Fatalf("scan %s has no reference", scanID)
		}
		request := httptest.NewRequest(http.MethodPost,
			"/api/ingest/scans/"+url.PathEscape(scanRef)+"/removal-preview", nil)
		request.Header.Set(setupRequestHeader, "1")
		response := serveSetupRequest(mux, request)
		if response.Code != http.StatusOK {
			t.Fatalf("preview %s = %d %s", scanID, response.Code, response.Body.String())
		}
		var result scanRemovalPreviewDTO
		decodeSetupResponse(t, response, &result)
		if !result.Removable || result.ConfirmationToken == "" {
			t.Fatalf("preview %s = %#v", scanID, result)
		}
		return result
	}
	previewA := preview("failed-a")
	previewB := preview("failed-b")

	// A later invalid confirmation must prevent both the earlier valid cleanup
	// and finalization. This proves the complete selection is checked before the
	// receiver manifest is changed.
	invalidBody, _ := json.Marshal(finalizeIngestionRequest{
		AllowPartial: boolPointer(false),
		CleanupScans: []finalizeScanCleanupRequest{
			{ScanRef: previewA.Scan.ScanRef, ConfirmationToken: previewA.ConfirmationToken},
			{ScanRef: previewB.Scan.ScanRef, ConfirmationToken: "stale-token"},
		},
	})
	invalidRequest := httptest.NewRequest(http.MethodPost, "/api/ingest/finalize", bytes.NewReader(invalidBody))
	invalidRequest.Header.Set(setupRequestHeader, "1")
	invalidResponse := serveSetupRequest(mux, invalidRequest)
	if invalidResponse.Code != http.StatusPreconditionFailed || !strings.Contains(invalidResponse.Body.String(), previewB.Scan.ScanRef) {
		t.Fatalf("invalid cleanup response = %d %s", invalidResponse.Code, invalidResponse.Body.String())
	}
	afterInvalid := receiver.Snapshot()
	if afterInvalid.Lifecycle != ingest.LifecycleOpen || len(afterInvalid.Scans) != 3 || afterInvalid.Records != 9 {
		t.Fatalf("invalid cleanup mutated or finalized receiver = %#v", afterInvalid)
	}

	validBody, _ := json.Marshal(finalizeIngestionRequest{
		AllowPartial: boolPointer(false),
		CleanupScans: []finalizeScanCleanupRequest{
			{ScanRef: previewA.Scan.ScanRef, ConfirmationToken: previewA.ConfirmationToken},
			{ScanRef: previewB.Scan.ScanRef, ConfirmationToken: previewB.ConfirmationToken},
		},
	})
	validRequest := httptest.NewRequest(http.MethodPost, "/api/ingest/finalize", bytes.NewReader(validBody))
	validRequest.Header.Set(setupRequestHeader, "1")
	validResponse := serveSetupRequest(mux, validRequest)
	if validResponse.Code != http.StatusOK {
		t.Fatalf("cleanup finalize = %d %s", validResponse.Code, validResponse.Body.String())
	}
	after := receiver.Snapshot()
	if after.Lifecycle != ingest.LifecyclePublished || len(after.Scans) != 1 ||
		after.Scans[0].ScanID != "successful-retry" || after.Records != 5 ||
		after.ReportedCompleteScans != 1 || after.PopulationEligibleScans != 1 {
		t.Fatalf("receiver after cleanup finalize = %#v", after)
	}
	meta, err := timeline.LoadCaseMeta(filepath.Join(casesDir, "cleanup-and-seal"))
	if err != nil {
		t.Fatal(err)
	}
	if meta.Ingestion == nil || meta.Ingestion.Lifecycle != string(ingest.LifecyclePublished) ||
		len(meta.Ingestion.Scans) != 1 || meta.Ingestion.Scans[0].ScanID != "successful-retry" {
		t.Fatalf("sealed cleanup metadata = %#v", meta.Ingestion)
	}
}

func boolPointer(value bool) *bool { return &value }

func TestReceivedCompletedScanRemovalRebuildsActiveLiveCaseAndKeepsOtherScan(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	host, err := newCaseHost(Config{
		CasesDir: casesDir, IngestCase: "managed-live", IngestLogTimezone: "UTC",
		MCPPort: 0, ScenarioDir: filepath.Join(t.TempDir(), "scenarios"),
	})
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := ingest.Open(ingest.Config{
		CasesDir: casesDir, CaseName: "managed-live", ListenAddress: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := newIngestionService(host, receiver, "managed-live", receiver.Snapshot().ListenAddress, "", "tcp")
	if err != nil {
		_ = receiver.Close()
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
		case <-time.After(3 * time.Second):
			t.Error("receiver did not stop")
		}
	})

	droppedScan := receivedCompleteScanTestRecords("RUNE", "scan-complete")
	keptScan := []string{
		receivedScanTestRecord("THOR message", "Info", "Startup", "COLOSSUS", "scan-kept", "THOR startup", `{}`),
		`{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-24T12:22:31Z","hostname":"COLOSSUS","level":"Warning","module":"FileScan","scan_id":"scan-kept"},"message":"Kept finding","score":65,"subject":{"type":"file","path":"/tmp/kept"},"reasons":[]}`,
	}
	sendReceivedScanTestRecords(t, receiver.Snapshot().ListenAddress, droppedScan)
	sendReceivedScanTestRecords(t, receiver.Snapshot().ListenAddress, keptScan)

	var before ingest.Snapshot
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		before = receiver.Snapshot()
		checkpoint, checkpointErr := receiver.CommittedCheckpoint()
		if checkpointErr == nil && before.ActiveConnections == 0 && len(before.Scans) == 2 && checkpoint.Summary.Records == 7 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if before.ActiveConnections != 0 || len(before.Scans) != 2 {
		t.Fatalf("receiver state before projection = %#v", before)
	}
	if before.ReportedCompleteScans != 1 || before.PopulationEligibleScans != 1 {
		t.Fatalf("completed population before removal = %#v", before)
	}
	if err := service.projectCommitted(context.Background()); err != nil {
		t.Fatalf("project received scans: %v", err)
	}
	caseDir := filepath.Join(casesDir, "managed-live")
	if err := host.activateCase(caseDir); err != nil {
		t.Fatalf("activate live case: %v", err)
	}

	host.runtimeMu.RLock()
	runtime := host.runtime
	host.runtimeMu.RUnlock()
	if runtime == nil {
		t.Fatal("live case runtime is missing")
	}
	allBefore, err := runtime.query.GetEvents(storage.EventsFilter{Limit: 100, IncludeUntimed: true})
	if err != nil {
		t.Fatal(err)
	}
	var droppedEventID string
	for _, event := range allBefore.Events {
		if event.Hostname == "RUNE" && event.ScanID == "scan-complete" {
			droppedEventID = event.EventID
			break
		}
	}
	if droppedEventID == "" {
		t.Fatalf("projected events do not contain completed scan: %#v", allBefore.Events)
	}
	if err := runtime.annotations.AddTag(droppedEventID, "needs-review", storage.AnnotationCategoryHuman); err != nil {
		t.Fatal(err)
	}

	var droppedRef string
	for _, scan := range before.Scans {
		if scan.Hostname == "RUNE" && scan.ScanID == "scan-complete" {
			droppedRef = scan.ScanRef
		}
	}
	if droppedRef == "" {
		t.Fatal("completed scan has no opaque scan_ref")
	}
	mux := http.NewServeMux()
	host.registerRoutes(mux)
	previewPath := "/api/ingest/scans/" + url.PathEscape(droppedRef) + "/removal-preview"
	blockedRequest := httptest.NewRequest(http.MethodPost, previewPath, nil)
	blockedRequest.Header.Set(setupRequestHeader, "1")
	blockedResponse := serveSetupRequest(mux, blockedRequest)
	if blockedResponse.Code != http.StatusOK {
		t.Fatalf("blocked preview = %d %s", blockedResponse.Code, blockedResponse.Body.String())
	}
	var blocked scanRemovalPreviewDTO
	decodeSetupResponse(t, blockedResponse, &blocked)
	if blocked.Removable || blocked.AnnotationReferences != 1 || blocked.ConfirmationToken != "" ||
		!strings.Contains(blocked.BlockingReason, "reference") {
		t.Fatalf("blocked removal preview = %#v", blocked)
	}
	if err := runtime.annotations.DeleteTag(droppedEventID, "needs-review"); err != nil {
		t.Fatal(err)
	}

	previewRequest := httptest.NewRequest(http.MethodPost, previewPath, nil)
	previewRequest.Header.Set(setupRequestHeader, "1")
	previewResponse := serveSetupRequest(mux, previewRequest)
	if previewResponse.Code != http.StatusOK {
		t.Fatalf("preview = %d %s", previewResponse.Code, previewResponse.Body.String())
	}
	var preview scanRemovalPreviewDTO
	decodeSetupResponse(t, previewResponse, &preview)
	if !preview.Removable || preview.ConfirmationToken == "" || preview.AffectedEvents == 0 ||
		!preview.Scan.FinishObserved || preview.Scan.StartupObservedAt == nil {
		t.Fatalf("removal preview = %#v", preview)
	}

	generationBefore := runtime.query.CurrentQueryGeneration()
	removeRequest := httptest.NewRequest(http.MethodDelete, "/api/ingest/scans/"+url.PathEscape(droppedRef), nil)
	removeRequest.Header.Set(setupRequestHeader, "1")
	removeRequest.Header.Set("If-Match", fmt.Sprintf("%q", preview.ConfirmationToken))
	removeResponse := serveSetupRequest(mux, removeRequest)
	if removeResponse.Code != http.StatusOK {
		t.Fatalf("remove = %d %s", removeResponse.Code, removeResponse.Body.String())
	}
	if runtime.query.CurrentQueryGeneration() != generationBefore+1 {
		t.Fatalf("query generation did not advance: before=%d after=%d", generationBefore, runtime.query.CurrentQueryGeneration())
	}

	after := receiver.Snapshot()
	if len(after.Scans) != 1 || after.Scans[0].Hostname != "COLOSSUS" || after.Scans[0].ScanID != "scan-kept" ||
		after.Records != 2 {
		t.Fatalf("receiver after removal = %#v", after)
	}
	if after.ReportedCompleteScans != 0 || after.PopulationEligibleScans != 0 {
		t.Fatalf("completed population after removal = %#v", after)
	}
	allAfter, err := runtime.query.GetEvents(storage.EventsFilter{Limit: 100, IncludeUntimed: true})
	if err != nil {
		t.Fatal(err)
	}
	if allAfter.Total == 0 {
		t.Fatal("kept scan disappeared during rebuild")
	}
	for _, event := range allAfter.Events {
		if event.Hostname == "RUNE" || event.ScanID == "scan-complete" {
			t.Fatalf("removed scan event remains queryable: %#v", event)
		}
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Ingestion == nil || len(meta.Ingestion.Scans) != 1 || meta.Ingestion.Scans[0].ScanID != "scan-kept" ||
		meta.Ingestion.Records != 2 || meta.Ingestion.ReportedCompleteScans != 0 ||
		meta.Ingestion.PopulationEligibleScans != 0 {
		t.Fatalf("rebuilt ingestion metadata = %#v", meta.Ingestion)
	}

	// A removed identity stays tombstoned. A sender retry cannot recreate the
	// deleted source or make its events visible again.
	sendReceivedScanTestRecords(t, receiver.Snapshot().ListenAddress, droppedScan[:1])
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && receiver.Snapshot().ActiveConnections != 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if replayed := receiver.Snapshot(); len(replayed.Scans) != 1 || replayed.Records != 2 {
		t.Fatalf("tombstoned scan was recreated: %#v", replayed)
	}
}

func sendReceivedScanTestRecords(t *testing.T, address string, records []string) {
	t.Helper()
	connection, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := connection.Write([]byte(strings.Join(records, "\n") + "\n")); err != nil {
		_ = connection.Close()
		t.Fatal(err)
	}
	if err := connection.Close(); err != nil {
		t.Fatal(err)
	}
}

func receivedScanTestRecord(recordType, level, module, hostname, scanID, message, fields string) string {
	value := map[string]any{
		"log_version": "v3.0.0", "type": recordType,
		"meta": map[string]any{
			"time": "2026-08-24T12:22:00Z", "level": level, "module": module,
			"hostname": hostname, "scan_id": scanID,
		},
		"message": message,
	}
	var decodedFields any
	if json.Unmarshal([]byte(fields), &decodedFields) == nil {
		value["fields"] = decodedFields
	}
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func receivedCompleteScanTestRecords(hostname, scanID string) []string {
	return []string{
		receivedScanTestRecord("THOR message", "Info", "Startup", hostname, scanID, "THOR startup", `{}`),
		receivedScanTestRecord("THOR assessment", "Alert", "Files", hostname, scanID, "Completed scan finding", `{}`),
		receivedScanTestRecord("THOR message", "Info", "Report", hostname, scanID, "Assessments", `{"assessments":{"alerts":1,"warnings":0,"notices":0,"infos":0}}`),
		receivedScanTestRecord("THOR message", "Info", "Report", hostname, scanID, "Messages", `{"messages":{"errors":0,"notices":0,"infos":1}}`),
		receivedScanTestRecord("THOR message", "Info", "Report", hostname, scanID, "Thor Scan finished", `{"end_time":"2026-08-24T12:30:00Z"}`),
	}
}
