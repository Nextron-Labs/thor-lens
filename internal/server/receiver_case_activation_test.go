package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

const receiverActivationTestLine = `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T12:00:00Z","hostname":"HOST-A","level":"Notice","module":"NamedPipe","scan_id":"scan-a"},"message":"Receiver finding","subject":{"type":"named pipe","pipe":"\\\\.\\pipe\\receiver"},"reasons":[]}`

func TestReceiverCaseAutoActivationPolicy(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		want bool
	}{
		{name: "receiver service", cfg: Config{IngestListen: "127.0.0.1:9443"}, want: true},
		{name: "no receiver", cfg: Config{}, want: false},
		{name: "explicit service case", cfg: Config{IngestListen: "127.0.0.1:9443", CaseDir: "/cases/manual"}, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := receiverCaseAutoActivationEnabled(test.cfg); got != test.want {
				t.Fatalf("receiverCaseAutoActivationEnabled() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestReceiverCaseActivatesAfterFirstQueryableBatchAndManualCloseSticks(t *testing.T) {
	host, service, caseDir := newReceiverActivationTestService(t, t.TempDir(), "auto-live", true)

	before := host.appState()
	if before.Mode != "setup" || before.ActiveCase != nil || before.MCP.Available ||
		before.MCP.BindingMode != mcpBindingModeReceiver || before.MCP.StatusReason != mcpStatusWaitingForFirstBatch {
		t.Fatalf("state before first batch = %#v", before)
	}

	if err := service.projectCommittedAndMaybeActivate(context.Background()); err != nil {
		t.Fatalf("project first receiver batch: %v", err)
	}
	host.runtimeMu.RLock()
	runtime := host.runtime
	host.runtimeMu.RUnlock()
	if runtime == nil || !sameCaseDirectory(runtime.caseDir, caseDir) {
		t.Fatalf("active runtime = %#v, want receiver case %q", runtime, caseDir)
	}
	result, err := runtime.query.GetEvents(storage.EventsFilter{Limit: 10, IncludeUntimed: true})
	if err != nil || result.Total != 1 {
		t.Fatalf("receiver case query total = %d, error = %v", result.Total, err)
	}

	ready := host.appState()
	if ready.Mode != "ready" || ready.ActiveCase == nil || ready.ActiveCase.Name != "auto-live" ||
		!ready.MCP.Enabled || !ready.MCP.Available || ready.MCP.ActiveCase != "auto-live" ||
		ready.MCP.BindingMode != mcpBindingModeReceiver || ready.MCP.StatusReason != mcpStatusReady {
		t.Fatalf("state after first batch = %#v", ready)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/case/close", nil)
	request.Header.Set(setupRequestHeader, "1")
	request.Header.Set("If-Match", fmt.Sprintf("%q", ready.MCP.CaseActivationID))
	response := httptest.NewRecorder()
	host.handleCloseCase(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("manual close status = %d, body = %s", response.Code, response.Body.String())
	}
	host.maybeActivateReceiverCase()

	host.runtimeMu.RLock()
	runtime = host.runtime
	host.runtimeMu.RUnlock()
	if runtime != nil {
		t.Fatalf("manual close was immediately undone by receiver activation: %#v", runtime)
	}
	closed := host.appState()
	if closed.Mode != "setup" || closed.MCP.BindingMode != mcpBindingModeReceiver ||
		closed.MCP.StatusReason != mcpStatusDeactivated || closed.MCP.Available {
		t.Fatalf("state after manual close = %#v", closed)
	}
}

func TestRecoveredQueryableReceiverCaseActivatesWhenInstalled(t *testing.T) {
	root := t.TempDir()
	firstHost, firstService, _ := newReceiverActivationTestService(t, root, "recovered-live", false)
	if err := firstService.projectCommitted(context.Background()); err != nil {
		t.Fatalf("materialize initial receiver batch: %v", err)
	}
	if err := firstService.Close(); err != nil {
		t.Fatalf("close initial receiver service: %v", err)
	}
	firstHost.Close()

	casesDir := filepath.Join(root, "cases")
	sourcePath := filepath.Join(root, "receiver.jsonl")
	info, err := os.Stat(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := liveServerTestCheckpoint("recovered-live", sourcePath, info.Size(), 1, ingest.LifecycleOpen)
	receiver := &checkpointIngestionReceiver{
		snapshot:   ingest.Snapshot{Summary: checkpoint.Summary, Transport: ingest.TransportIdle},
		checkpoint: checkpoint,
	}
	recoveredHost, err := newCaseHost(receiverActivationTestConfig(casesDir, "recovered-live", true))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(recoveredHost.Close)
	recoveredService, err := newIngestionService(
		recoveredHost, receiver, "recovered-live", "127.0.0.1:9443", "", "tcp",
	)
	if err != nil {
		t.Fatalf("recover receiver service: %v", err)
	}
	recoveredHost.installIngestionService(recoveredService)

	state := recoveredHost.appState()
	if state.Mode != "ready" || state.ActiveCase == nil || state.ActiveCase.Name != "recovered-live" ||
		state.MCP.BindingMode != mcpBindingModeReceiver || state.MCP.StatusReason != mcpStatusReady {
		t.Fatalf("state immediately after receiver recovery = %#v", state)
	}
}

func TestReceiverCaseDoesNotDisplaceActiveManualCase(t *testing.T) {
	host, service, _ := newReceiverActivationTestService(t, t.TempDir(), "receiver-live", false)
	manual := &caseRuntime{
		caseDir: filepath.Join(host.casesDir, "manual-case"),
		meta:    &timeline.CaseMeta{CaseName: "manual-case"},
	}
	host.runtimeMu.Lock()
	host.runtime = manual
	host.runtimeMu.Unlock()

	if err := service.projectCommittedAndMaybeActivate(context.Background()); err != nil {
		t.Fatalf("project receiver batch: %v", err)
	}
	host.runtimeMu.RLock()
	runtime := host.runtime
	host.runtimeMu.RUnlock()
	if runtime != manual {
		t.Fatalf("receiver activation displaced manual runtime: got %#v, want %#v", runtime, manual)
	}
	state := host.appState()
	if state.ActiveCase == nil || state.ActiveCase.Name != "manual-case" ||
		state.MCP.BindingMode != mcpBindingModeManual || state.MCP.StatusReason != mcpStatusBlockedByActiveCase {
		t.Fatalf("state with active manual case = %#v", state)
	}
}

func TestReceiverActivationDoesNotBlockProjectionWhenCaseAdmissionIsBusy(t *testing.T) {
	host, service, caseDir := newReceiverActivationTestService(t, t.TempDir(), "lock-order-live", false)
	host.importAdmission.Lock()
	admissionLocked := true
	defer func() {
		if admissionLocked {
			host.importAdmission.Unlock()
		}
	}()

	projectionDone := make(chan error, 1)
	go func() {
		projectionDone <- service.projectCommittedAndMaybeActivate(context.Background())
	}()

	materializedDeadline := time.Now().Add(3 * time.Second)
	materialized := false
	for time.Now().Before(materializedDeadline) {
		meta, err := timeline.LoadCaseMeta(caseDir)
		if err == nil && meta.Ingestion != nil && meta.Ingestion.MaterializedRecords == 1 {
			materialized = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	select {
	case err := <-projectionDone:
		if err != nil {
			t.Fatalf("project receiver batch: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("receiver activation did not finish after case admission was released")
	}
	if !materialized {
		t.Fatal("receiver batch was not materialized while case admission was held")
	}
	if !service.projectionMu.TryLock() {
		t.Fatal("receiver activation held projectionMu while waiting for importAdmission")
	}
	service.projectionMu.Unlock()
	if state := host.appState(); state.MCP.StatusReason != mcpStatusBlockedByOperation {
		t.Fatalf("binding status while case admission is busy = %q, want %q", state.MCP.StatusReason, mcpStatusBlockedByOperation)
	}

	host.importAdmission.Unlock()
	admissionLocked = false
	host.maybeActivateReceiverCase()
	state := host.appState()
	if state.Mode != "ready" || state.ActiveCase == nil || state.ActiveCase.Name != "lock-order-live" ||
		state.MCP.StatusReason != mcpStatusReady {
		t.Fatalf("binding state after retry = %#v, want ready receiver case", state)
	}
}

func TestMCPBindingStateReportsSuppressionOverStaleTransientStatus(t *testing.T) {
	host, err := newCaseHost(receiverActivationTestConfig(t.TempDir(), "suppressed-live", false))
	if err != nil {
		t.Fatal(err)
	}
	host.suppressReceiverCaseAutoActivation()
	// Reproduce the observable result of an activation attempt losing TryLock
	// immediately after the close request enabled suppression.
	host.setReceiverBindingStatus(mcpStatusBlockedByOperation)

	mode, statusReason := host.mcpBindingState(nil)
	if mode != mcpBindingModeReceiver || statusReason != mcpStatusDeactivated {
		t.Fatalf("binding state = %q, %q; want receiver, deactivated", mode, statusReason)
	}
}

func TestExplicitServiceCaseStartupKeepsReceiverAsIndependentDestination(t *testing.T) {
	root := t.TempDir()
	casesDir := filepath.Join(root, "cases")
	manualCaseDir := filepath.Join(casesDir, "manual-startup")
	manualSource := filepath.Join(root, "manual.jsonl")
	if err := os.WriteFile(manualSource, []byte(setupTestAuditTrailLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Run(importer.Config{
		LogPaths:  []string{manualSource},
		CaseName:  "manual-startup",
		CaseDir:   manualCaseDir,
		EventsDir: filepath.Join(manualCaseDir, "events"),
		Workers:   1,
	}); err != nil {
		t.Fatalf("create queryable explicit service case: %v", err)
	}

	cfg := receiverActivationTestConfig(casesDir, "receiver-destination", false)
	cfg.CaseDir = manualCaseDir
	host, err := newCaseHost(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(host.Close)

	sourcePath := filepath.Join(root, "receiver.jsonl")
	if err := os.WriteFile(sourcePath, []byte(receiverActivationTestLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := liveServerTestCheckpoint(
		"receiver-destination", sourcePath, info.Size(), 1, ingest.LifecycleOpen,
	)
	receiver := &checkpointIngestionReceiver{
		snapshot:   ingest.Snapshot{Summary: checkpoint.Summary, Transport: ingest.TransportIdle},
		checkpoint: checkpoint,
	}
	service, err := newIngestionService(
		host, receiver, "receiver-destination", "127.0.0.1:9443", "", "tcp",
	)
	if err != nil {
		t.Fatalf("newIngestionService() error = %v", err)
	}

	// Match run(): install the receiver first, then activate the explicit case.
	host.installIngestionService(service)
	if err := host.activateCase(manualCaseDir); err != nil {
		t.Fatalf("activate explicit service case: %v", err)
	}
	if err := service.projectCommittedAndMaybeActivate(context.Background()); err != nil {
		t.Fatalf("project receiver batch: %v", err)
	}

	state := host.appState()
	if state.ActiveCase == nil || state.ActiveCase.Name != "manual-startup" ||
		state.MCP.BindingMode != mcpBindingModeManual || state.MCP.StatusReason != mcpStatusReady {
		t.Fatalf("service state = %#v, want explicit case to remain active", state)
	}
	receiverMeta, err := timeline.LoadCaseMeta(filepath.Join(casesDir, "receiver-destination"))
	if err != nil {
		t.Fatalf("load receiver destination metadata: %v", err)
	}
	if receiverMeta.Ingestion == nil || receiverMeta.Ingestion.MaterializedRecords != 1 {
		t.Fatalf("receiver ingestion = %#v, want one independently projected record", receiverMeta.Ingestion)
	}
}

func newReceiverActivationTestService(
	t *testing.T,
	root, caseName string,
	mcpEnabled bool,
) (*caseHost, *ingestionService, string) {
	t.Helper()
	casesDir := filepath.Join(root, "cases")
	host, err := newCaseHost(receiverActivationTestConfig(casesDir, caseName, mcpEnabled))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(host.Close)

	sourcePath := filepath.Join(root, "receiver.jsonl")
	if err := os.WriteFile(sourcePath, []byte(receiverActivationTestLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := liveServerTestCheckpoint(caseName, sourcePath, info.Size(), 1, ingest.LifecycleOpen)
	receiver := &checkpointIngestionReceiver{
		snapshot:   ingest.Snapshot{Summary: checkpoint.Summary, Transport: ingest.TransportIdle},
		checkpoint: checkpoint,
	}
	service, err := newIngestionService(host, receiver, caseName, "127.0.0.1:9443", "", "tcp")
	if err != nil {
		t.Fatalf("newIngestionService() error = %v", err)
	}
	host.installIngestionService(service)
	return host, service, filepath.Join(casesDir, caseName)
}

func receiverActivationTestConfig(casesDir, caseName string, mcpEnabled bool) Config {
	mcpPort := 0
	if mcpEnabled {
		mcpPort = -1
	}
	return Config{
		CasesDir: casesDir, Port: 8080, MCPPort: mcpPort,
		IngestListen: "127.0.0.1:9443", IngestCase: caseName,
		IngestLogTimezone: "UTC", ScenarioDir: filepath.Join(filepath.Dir(casesDir), "scenarios"),
	}
}
