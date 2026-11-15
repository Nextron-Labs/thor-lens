package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// receiverWithoutScans completes networkIngestionReceiver for a test receiver
// that holds no received scans: it has no committed checkpoint and no scan
// to remove.
type receiverWithoutScans struct{}

var errNoCommittedCheckpoint = errors.New("test receiver has no committed checkpoint")

func (receiverWithoutScans) CommittedCheckpoint() (ingest.Checkpoint, error) {
	return ingest.Checkpoint{}, errNoCommittedCheckpoint
}
func (receiverWithoutScans) PreviewScanRemoval(string) (ingest.ScanRemoval, error) {
	return ingest.ScanRemoval{}, ingest.ErrScanNotFound
}
func (receiverWithoutScans) CheckFinalize(bool, []ingest.ScanRemoval) error {
	return ingest.ErrScanNotFound
}
func (receiverWithoutScans) PauseReceipt() func() { return func() {} }
func (receiverWithoutScans) RemoveScansIfUnchanged([]ingest.ScanRemoval) ([]ingest.ScanRemoval, error) {
	return nil, ingest.ErrScanNotFound
}
func (receiverWithoutScans) RestoreScans([]ingest.ScanRemoval) error  { return ingest.ErrScanNotFound }
func (receiverWithoutScans) DiscardRemovedScanSources([]string) error { return ingest.ErrScanNotFound }
func (receiverWithoutScans) DiscardPendingRemovedScanSources() error  { return nil }
func (receiverWithoutScans) StopReceipt() error                       { return nil }

type stubNetworkIngestionReceiver struct {
	receiverWithoutScans
	snapshot      ingest.Snapshot
	finalizeErr   error
	finalizeCalls []bool
	closed        bool
}

type supervisedIngestionReceiver struct {
	receiverWithoutScans
	mu           sync.Mutex
	snapshot     ingest.Snapshot
	serveStarted chan struct{}
	serveRelease chan struct{}
	inspected    chan struct{}
	serveCalls   int
	closeCalls   int
	inspectOnce  sync.Once
}

type checkpointIngestionReceiver struct {
	receiverWithoutScans
	mu         sync.Mutex
	snapshot   ingest.Snapshot
	checkpoint ingest.Checkpoint
	closed     bool
}

func (s *checkpointIngestionReceiver) Serve(context.Context) error { return nil }
func (s *checkpointIngestionReceiver) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	return nil
}
func (s *checkpointIngestionReceiver) Snapshot() ingest.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshot
}
func (s *checkpointIngestionReceiver) CommittedCheckpoint() (ingest.Checkpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkpoint, nil
}
func (s *checkpointIngestionReceiver) Finalize(context.Context, bool) error { return nil }

func (s *checkpointIngestionReceiver) setCheckpoint(checkpoint ingest.Checkpoint) {
	s.mu.Lock()
	s.checkpoint = checkpoint
	s.snapshot.Summary = checkpoint.Summary
	s.mu.Unlock()
}

func (s *supervisedIngestionReceiver) Serve(context.Context) error {
	s.mu.Lock()
	s.serveCalls++
	s.mu.Unlock()
	close(s.serveStarted)
	<-s.serveRelease
	s.mu.Lock()
	s.snapshot.Lifecycle = ingest.LifecyclePublished
	s.snapshot.Transport = ingest.TransportClosed
	s.mu.Unlock()
	return nil
}

func (s *supervisedIngestionReceiver) Close() error {
	s.mu.Lock()
	s.closeCalls++
	s.mu.Unlock()
	return nil
}

func (s *supervisedIngestionReceiver) Snapshot() ingest.Snapshot {
	s.mu.Lock()
	snapshot := s.snapshot
	s.mu.Unlock()
	if snapshot.Lifecycle == ingest.LifecyclePublished && s.inspected != nil {
		s.inspectOnce.Do(func() { close(s.inspected) })
	}
	return snapshot
}

func (s *supervisedIngestionReceiver) Finalize(context.Context, bool) error { return nil }

func (s *stubNetworkIngestionReceiver) Serve(context.Context) error { return nil }
func (s *stubNetworkIngestionReceiver) Close() error {
	s.closed = true
	return nil
}
func (s *stubNetworkIngestionReceiver) Snapshot() ingest.Snapshot { return s.snapshot }
func (s *stubNetworkIngestionReceiver) Finalize(_ context.Context, allowPartial bool) error {
	s.finalizeCalls = append(s.finalizeCalls, allowPartial)
	return s.finalizeErr
}

func TestIngestionAPIDisabledContractAndSetupProtection(t *testing.T) {
	_, handler := newSetupTestHost(t)

	response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/ingest", nil))
	if response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != `{"enabled":false,"accepting":false}` {
		t.Fatalf("disabled ingestion response = %d %q", response.Code, response.Body.String())
	}

	unauthorized := serveSetupRequest(handler, httptest.NewRequest(http.MethodPost, "/api/ingest/finalize", bytes.NewBufferString(`{"allow_partial":true}`)))
	if unauthorized.Code != http.StatusForbidden {
		t.Fatalf("finalize without setup header = %d, want 403", unauthorized.Code)
	}
	authorized := httptest.NewRequest(http.MethodPost, "/api/ingest/finalize", bytes.NewBufferString(`{"allow_partial":true}`))
	authorized.Header.Set(setupRequestHeader, "1")
	notFound := serveSetupRequest(handler, authorized)
	if notFound.Code != http.StatusNotFound || !strings.Contains(notFound.Body.String(), "not enabled") {
		t.Fatalf("disabled finalize response = %d %q", notFound.Code, notFound.Body.String())
	}
}

func TestIngestionAPIExposesSafeSessionAndMapsFinalizeConflicts(t *testing.T) {
	host, handler := newSetupTestHost(t)
	host.cfg.IngestCase = "incoming"
	host.cfg.IngestAllowCIDRs = []string{"192.168.178.0/24", "10.20.0.0/16"}
	host.cfg.IngestLogTimezone = "Europe/Berlin"
	host.cfg.IngestMaxConnections = 37
	host.cfg.IngestTLSCert = "/run/secrets/receiver.crt"
	host.cfg.IngestTLSKey = "/run/secrets/receiver.key"
	receiver := &stubNetworkIngestionReceiver{
		snapshot: ingest.Snapshot{
			Summary: ingest.Summary{
				SessionID: "safe-session", CaseName: "incoming", Lifecycle: ingest.LifecycleOpen,
				Health: ingest.HealthHealthy, Completeness: ingest.CompletenessPartialUnknown,
				Coverage: ingest.CoverageUnknown,
			},
			Transport: ingest.TransportIdle, ListenAddress: "127.0.0.1:9443",
		},
		finalizeErr: ingest.ErrIncomplete,
	}
	host.ingestion = &ingestionService{
		receiver: receiver, host: host, caseName: "incoming", listenAddress: "127.0.0.1:9443",
		senderAddress: "lens.example.org:9443", transport: "tls",
	}

	response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/ingest", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("ingestion state status = %d body=%s", response.Code, response.Body.String())
	}
	var state ingestionServiceDTO
	decodeSetupResponse(t, response, &state)
	if !state.Enabled || !state.Accepting || state.CaseName != "incoming" || state.Transport != "tls" ||
		state.ListenAddress != "127.0.0.1:9443" || state.SenderAddress != "lens.example.org:9443" ||
		state.DisplayAddress != "tls://lens.example.org:9443" ||
		!reflect.DeepEqual(state.AllowedSenderCIDRs, []string{"192.168.178.0/24", "10.20.0.0/16"}) ||
		state.LogTimezone != "Europe/Berlin" || state.MaxConnections != 37 ||
		state.Session == nil || state.Session.SessionID != "safe-session" {
		t.Fatalf("ingestion state = %#v", state)
	}
	for _, expected := range []string{
		`"allowed_sender_cidrs":["192.168.178.0/24","10.20.0.0/16"]`,
		`"log_timezone":"Europe/Berlin"`,
		`"max_connections":37`,
	} {
		if !strings.Contains(response.Body.String(), expected) {
			t.Fatalf("safe state missing %q: %s", expected, response.Body.String())
		}
	}
	for _, forbidden := range []string{"spool", "certificate", "private_key", "remote_address", "tls_cert", "tls_key", "/run/secrets"} {
		if strings.Contains(strings.ToLower(response.Body.String()), forbidden) {
			t.Fatalf("safe state contains %q: %s", forbidden, response.Body.String())
		}
	}
	appStateResponse := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/app-state", nil))
	var appState serverAppState
	decodeSetupResponse(t, appStateResponse, &appState)
	if !appState.Ingestion.Enabled || appState.Ingestion.Session == nil ||
		appState.Ingestion.Session.SessionID != "safe-session" ||
		!reflect.DeepEqual(appState.Ingestion.AllowedSenderCIDRs, []string{"192.168.178.0/24", "10.20.0.0/16"}) ||
		appState.Ingestion.LogTimezone != "Europe/Berlin" || appState.Ingestion.MaxConnections != 37 {
		t.Fatalf("app-state ingestion summary = %#v", appState.Ingestion)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/ingest/finalize", bytes.NewBufferString(`{"allow_partial":false}`))
	request.Header.Set(setupRequestHeader, "1")
	conflict := serveSetupRequest(handler, request)
	if conflict.Code != http.StatusConflict || !strings.Contains(conflict.Body.String(), "explicitly allow partial") {
		t.Fatalf("incomplete finalize response = %d %q", conflict.Code, conflict.Body.String())
	}
	if len(receiver.finalizeCalls) != 1 || receiver.finalizeCalls[0] {
		t.Fatalf("finalize calls = %#v, want false", receiver.finalizeCalls)
	}

	receiver.finalizeErr = nil
	receiver.snapshot.Lifecycle = ingest.LifecyclePublished
	receiver.snapshot.Transport = ingest.TransportClosed
	partialRequest := httptest.NewRequest(http.MethodPost, "/api/ingest/finalize", bytes.NewBufferString(`{"allow_partial":true}`))
	partialRequest.Header.Set(setupRequestHeader, "1")
	finalized := serveSetupRequest(handler, partialRequest)
	if finalized.Code != http.StatusOK {
		t.Fatalf("partial finalize response = %d %q", finalized.Code, finalized.Body.String())
	}
	decodeSetupResponse(t, finalized, &state)
	if state.Accepting || state.Session == nil || state.Session.Lifecycle != ingest.LifecyclePublished ||
		len(receiver.finalizeCalls) != 2 || !receiver.finalizeCalls[1] {
		t.Fatalf("finalized state=%#v calls=%#v", state, receiver.finalizeCalls)
	}
}

func TestIngestionStateFallsBackToListenerAsSenderAddress(t *testing.T) {
	receiver := &stubNetworkIngestionReceiver{snapshot: ingest.Snapshot{
		Summary:   ingest.Summary{Lifecycle: ingest.LifecycleOpen},
		Transport: ingest.TransportIdle, ListenAddress: "127.0.0.1:9555",
	}}
	service := &ingestionService{
		receiver: receiver, caseName: "incoming", listenAddress: "127.0.0.1:9443", transport: "tcp",
	}

	state := service.state()
	if state.CaseName != "incoming" || state.Transport != "tcp" ||
		state.ListenAddress != "127.0.0.1:9555" || state.SenderAddress != "127.0.0.1:9555" ||
		state.DisplayAddress != "tcp://127.0.0.1:9555" {
		t.Fatalf("fallback ingestion state = %#v", state)
	}
}

func TestIngestionAPIExposesAutomaticSessionResume(t *testing.T) {
	host, handler := newSetupTestHost(t)
	receiver := &stubNetworkIngestionReceiver{snapshot: ingest.Snapshot{
		Summary: ingest.Summary{
			SessionID: "resumed-session", CaseName: "live-thor-network-2026-08-24-2",
			Lifecycle: ingest.LifecycleOpen,
		},
		Transport: ingest.TransportIdle, ListenAddress: "127.0.0.1:9443",
		AutoManaged: true, Resumed: true,
	}}
	host.ingestion = &ingestionService{
		receiver: receiver, host: host, caseName: "live-thor-network-2026-08-24-2",
		listenAddress: "127.0.0.1:9443", transport: "tcp",
	}

	for _, path := range []string{"/api/ingest", "/api/app-state"} {
		response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d body=%s", path, response.Code, response.Body.String())
		}
		if !strings.Contains(response.Body.String(), `"case_automatic":true`) ||
			!strings.Contains(response.Body.String(), `"session_resumed":true`) {
			t.Fatalf("GET %s does not expose automatic resume state: %s", path, response.Body.String())
		}
	}
}

func TestIngestionFinalizeMapsActiveConnectionConflict(t *testing.T) {
	host, handler := newSetupTestHost(t)
	receiver := &stubNetworkIngestionReceiver{finalizeErr: ingest.ErrActiveConnections}
	host.ingestion = &ingestionService{
		receiver: receiver, caseName: "incoming", listenAddress: "127.0.0.1:9443", transport: "tcp",
	}

	request := httptest.NewRequest(http.MethodPost, "/api/ingest/finalize", bytes.NewBufferString(`{"allow_partial":false}`))
	request.Header.Set(setupRequestHeader, "1")
	response := serveSetupRequest(handler, request)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "still connected") {
		t.Fatalf("active-connection response = %d %q", response.Code, response.Body.String())
	}
}

func TestNetworkIngestionCaseNameIsReservedBeforeBrowserUploadStaging(t *testing.T) {
	host, handler := newSetupTestHost(t)
	host.ingestion = &ingestionService{
		receiver: &stubNetworkIngestionReceiver{}, caseName: "Incoming-Population",
		listenAddress: "127.0.0.1:9443", transport: "tcp",
	}

	request := newMultipartImportRequest(
		t, "incoming-population", "host.jsonl", setupTestAuditTrailLine+"\n", true,
	)
	response := serveSetupRequest(handler, request)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "reserved") {
		t.Fatalf("reserved browser import response = %d %q", response.Code, response.Body.String())
	}
	if host.hasActiveImport() {
		t.Fatal("reserved network case created a browser import job")
	}
	if _, err := os.Lstat(filepath.Join(host.casesDir, ".uploads")); !os.IsNotExist(err) {
		t.Fatalf("reserved network case created upload staging: err=%v", err)
	}
}

func TestBrowserImportRequiresCaseAdmissionBeforeFileParts(t *testing.T) {
	host, handler := newSetupTestHost(t)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	file, err := writer.CreateFormFile("file", "host.jsonl")
	if err != nil {
		t.Fatalf("create file part: %v", err)
	}
	if _, err := file.Write([]byte(setupTestAuditTrailLine + "\n")); err != nil {
		t.Fatalf("write file part: %v", err)
	}
	if err := writer.WriteField("case_name", "late-case-name"); err != nil {
		t.Fatalf("write late case name: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart body: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/imports", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set(setupRequestHeader, "1")

	response := serveSetupRequest(handler, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "before source files") {
		t.Fatalf("file-before-case response = %d %q", response.Code, response.Body.String())
	}
	if _, err := os.Lstat(filepath.Join(host.casesDir, ".uploads")); !os.IsNotExist(err) {
		t.Fatalf("file-before-case request created upload staging: err=%v", err)
	}
}

func TestNetworkIngestionBoundCaseCannotBeRemoved(t *testing.T) {
	host, handler := newSetupTestHost(t)
	writeListedCase(t, host.casesDir, "Incoming-Population", &timeline.CaseMeta{
		CaseName: "Incoming-Population",
		Ingestion: &timeline.IngestionMeta{
			NetworkReceived: true, SessionID: "session-a",
		},
	})
	host.ingestion = &ingestionService{
		receiver: &stubNetworkIngestionReceiver{}, caseName: "incoming-population",
		listenAddress: "127.0.0.1:9443", transport: "tcp",
	}

	response := serveSetupRequest(handler, newRemoveCaseRequest(t, host, "Incoming-Population", true))
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "bound") {
		t.Fatalf("bound case removal response = %d %q", response.Code, response.Body.String())
	}
	if _, err := timeline.LoadCaseMeta(filepath.Join(host.casesDir, "Incoming-Population")); err != nil {
		t.Fatalf("bound network case was removed: %v", err)
	}
}

// newBoundTestServer pairs a server for handler with a bound loopback listener,
// the form superviseServers takes.
func newBoundTestServer(t *testing.T, handler http.Handler) boundHTTPServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return boundHTTPServer{server: &http.Server{Handler: handler}, listener: listener}
}

func TestSuperviseServersKeepsWebAvailableAfterExpectedReceiverFinalization(t *testing.T) {
	receiver := &supervisedIngestionReceiver{
		snapshot: ingest.Snapshot{
			Summary:   ingest.Summary{Lifecycle: ingest.LifecycleOpen},
			Transport: ingest.TransportIdle,
		},
		serveStarted: make(chan struct{}),
		serveRelease: make(chan struct{}),
		inspected:    make(chan struct{}),
	}
	service := &ingestionService{receiver: receiver, listenAddress: "127.0.0.1:0", transport: "tcp"}
	web := newBoundTestServer(t, http.NewServeMux())
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		result <- superviseServers(ctx, web, service, nil, nil)
	}()

	<-receiver.serveStarted
	close(receiver.serveRelease)
	<-receiver.inspected
	select {
	case err := <-result:
		t.Fatalf("supervisor stopped the web service after finalization: %v", err)
	default:
	}

	cancel()
	if err := <-result; err != nil {
		t.Fatalf("superviseServers() shutdown error = %v", err)
	}
	receiver.mu.Lock()
	serveCalls, closeCalls := receiver.serveCalls, receiver.closeCalls
	receiver.mu.Unlock()
	if serveCalls != 1 || closeCalls != 1 {
		t.Fatalf("receiver lifecycle calls: serve=%d close=%d, want 1 each", serveCalls, closeCalls)
	}
}

func TestSuperviseServersDoesNotServeRecoveredPublishedSession(t *testing.T) {
	receiver := &supervisedIngestionReceiver{
		snapshot: ingest.Snapshot{
			Summary:   ingest.Summary{Lifecycle: ingest.LifecyclePublished},
			Transport: ingest.TransportClosed,
		},
		serveStarted: make(chan struct{}),
		serveRelease: make(chan struct{}),
	}
	service := &ingestionService{receiver: receiver, listenAddress: "127.0.0.1:0", transport: "tcp"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := superviseServers(ctx, newBoundTestServer(t, http.NewServeMux()), service, nil, nil); err != nil {
		t.Fatalf("superviseServers() recovered-published error = %v", err)
	}
	receiver.mu.Lock()
	serveCalls, closeCalls := receiver.serveCalls, receiver.closeCalls
	receiver.mu.Unlock()
	if serveCalls != 0 || closeCalls != 1 {
		t.Fatalf("recovered receiver lifecycle calls: serve=%d close=%d, want serve=0 close=1", serveCalls, closeCalls)
	}
}

func TestSuperviseServersCancelsCaseRuntimeBeforeHTTPShutdown(t *testing.T) {
	requestStarted := make(chan struct{})
	requestDone := make(chan struct{})
	persistentHandler := http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		close(requestStarted)
		<-request.Context().Done()
		close(requestDone)
	})
	runtime := &caseRuntime{
		caseDir: t.TempDir(),
		meta:    &timeline.CaseMeta{CaseName: "shutdown-case"},
		mcpHTTP: persistentHandler,
		mcpSSE:  persistentHandler,
	}
	host := &caseHost{cfg: Config{MCPLegacySSE: true}, serviceCase: serviceCase{runtime: runtime}}
	t.Cleanup(host.Close)
	mux := http.NewServeMux()
	host.registerMCPRoutes(mux)
	web := newBoundTestServer(t, mux)
	address := web.listener.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	supervisorDone := make(chan error, 1)
	go func() {
		supervisorDone <- superviseServers(ctx, web, nil, host, nil)
	}()

	requestResult := make(chan error, 1)
	go func() {
		response, err := (&http.Client{Timeout: 3 * time.Second}).Get("http://" + address + "/mcp/sse")
		if response != nil {
			_ = response.Body.Close()
		}
		requestResult <- err
	}()
	waitForLifecycleSignal(t, requestStarted, "persistent MCP HTTP request to start")

	cancel()
	select {
	case err := <-supervisorDone:
		if err != nil {
			t.Fatalf("superviseServers() shutdown error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("HTTP shutdown waited for the persistent MCP request instead of cancelling it")
	}
	waitForLifecycleSignal(t, requestDone, "persistent MCP HTTP request cancellation")
	select {
	case <-requestResult:
	case <-time.After(2 * time.Second):
		t.Fatal("persistent MCP client request did not return")
	}

	host.runtimeMu.RLock()
	activeRuntime := host.runtime
	host.runtimeMu.RUnlock()
	if activeRuntime != runtime {
		t.Fatal("request cancellation unexpectedly deactivated the case runtime")
	}
	if _, _, acquired := runtime.acquireRequest(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/meta", nil)); acquired {
		t.Fatal("case runtime still admitted requests after shutdown began")
	}
}

func TestDeactivateCaseCancelsQueryBlockingReceiverPublication(t *testing.T) {
	host, service, caseDir := newReceiverActivationTestService(t, t.TempDir(), "close-during-publish", false)
	if err := service.projectCommittedAndMaybeActivate(context.Background()); err != nil {
		t.Fatalf("project initial receiver batch: %v", err)
	}
	host.runtimeMu.RLock()
	runtime := host.runtime
	host.runtimeMu.RUnlock()
	if runtime == nil || runtime.query == nil {
		t.Fatal("receiver case did not activate a query runtime")
	}

	request, releaseRequest, acquired := runtime.acquireRequest(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/events", nil))
	if !acquired {
		t.Fatal("failed to acquire synthetic query request")
	}
	lease, err := runtime.query.AcquireQueryGeneration(0)
	if err != nil {
		releaseRequest()
		t.Fatalf("acquire query generation: %v", err)
	}
	t.Cleanup(func() {
		// Unblock publication and lifecycle cleanup even if a regression stops
		// deactivation from reaching the request cancellation below.
		lease.Release()
		releaseRequest()
	})
	requestCancelled := make(chan struct{})
	go func() {
		<-request.Context().Done()
		lease.Release()
		releaseRequest()
		close(requestCancelled)
	}()

	publicationDone := make(chan error, 1)
	go func() {
		publicationDone <- host.commitCaseData(caseDir, func() error { return nil })
	}()
	select {
	case err := <-publicationDone:
		t.Fatalf("publication did not wait for the query lease: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	// App-state polling also needs a query lease. It must not hold runtimeMu
	// while queued behind the publication, because deactivation needs that
	// lock to cancel the older request that the publication is waiting for.
	appStateDone := make(chan serverAppState, 1)
	go func() { appStateDone <- host.appState() }()
	select {
	case <-appStateDone:
		t.Fatal("app-state read did not wait for the pending publication")
	case <-time.After(50 * time.Millisecond):
	}

	deactivationDone := make(chan bool, 1)
	go func() { deactivationDone <- host.deactivateCase(false) }()
	waitForLifecycleSignal(t, requestCancelled, "blocking query request cancellation")
	select {
	case err := <-publicationDone:
		if err != nil {
			t.Fatalf("receiver publication after query cancellation: %v", err)
		}
	case <-time.After(testWaitTimeout):
		t.Fatal("receiver publication remained blocked after query cancellation")
	}
	select {
	case deactivated := <-deactivationDone:
		if !deactivated {
			t.Fatal("deactivateCase returned false")
		}
	case <-time.After(testWaitTimeout):
		t.Fatal("deactivateCase deadlocked with receiver publication")
	}
	select {
	case <-appStateDone:
	case <-time.After(testWaitTimeout):
		t.Fatal("app-state read remained blocked after publication and deactivation")
	}
	if state := host.appState(); state.Mode != "setup" || state.ActiveCase != nil || state.MCP.Available {
		t.Fatalf("app-state after deactivation = %#v", state)
	}
}

func TestIngestionFinalizeRejectsInvalidBodyAndHidesInternalErrors(t *testing.T) {
	host, handler := newSetupTestHost(t)
	receiver := &stubNetworkIngestionReceiver{finalizeErr: errors.New("/secret/spool/host.jsonl failed")}
	host.ingestion = &ingestionService{receiver: receiver, caseName: "incoming", listenAddress: "127.0.0.1:9443", transport: "tcp"}

	invalid := httptest.NewRequest(http.MethodPost, "/api/ingest/finalize", bytes.NewBufferString(`{"allow_partial":true,"extra":1}`))
	invalid.Header.Set(setupRequestHeader, "1")
	invalidResponse := serveSetupRequest(handler, invalid)
	if invalidResponse.Code != http.StatusBadRequest {
		t.Fatalf("invalid body status = %d body=%s", invalidResponse.Code, invalidResponse.Body.String())
	}
	missing := httptest.NewRequest(http.MethodPost, "/api/ingest/finalize", bytes.NewBufferString(`{}`))
	missing.Header.Set(setupRequestHeader, "1")
	missingResponse := serveSetupRequest(handler, missing)
	if missingResponse.Code != http.StatusBadRequest {
		t.Fatalf("missing allow_partial status = %d body=%s", missingResponse.Code, missingResponse.Body.String())
	}

	request := httptest.NewRequest(http.MethodPost, "/api/ingest/finalize", bytes.NewBufferString(`{"allow_partial":true}`))
	request.Header.Set(setupRequestHeader, "1")
	response := serveSetupRequest(handler, request)
	if response.Code != http.StatusInternalServerError || strings.Contains(response.Body.String(), "/secret/spool") {
		t.Fatalf("internal finalize response = %d %q", response.Code, response.Body.String())
	}
}

func TestLiveIngestionIsQueryableBeforeCompletionAndFinalizesInPlace(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	host, err := newCaseHost(Config{
		CasesDir: casesDir, IngestCase: "live-population", IngestLogTimezone: "UTC", MCPPort: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()

	sourceDir := t.TempDir()
	sourcePath := filepath.Join(sourceDir, "host-a.jsonl")
	firstLine := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T12:00:00Z","hostname":"HOST-A","level":"Notice","module":"NamedPipe","scan_id":"scan-a"},"message":"First live finding","subject":{"type":"named pipe","pipe":"\\\\.\\pipe\\first-live"},"reasons":[]}`
	secondLine := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T12:01:00Z","hostname":"HOST-A","level":"Warning","module":"NamedPipe","scan_id":"scan-a"},"message":"Second live finding","subject":{"type":"named pipe","pipe":"\\\\.\\pipe\\second-live"},"reasons":[]}`
	thirdLine := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T12:02:00Z","hostname":"HOST-A","level":"Alert","module":"NamedPipe","scan_id":"scan-a"},"message":"Third live finding","subject":{"type":"named pipe","pipe":"\\\\.\\pipe\\third-live"},"reasons":[]}`
	if err := os.WriteFile(sourcePath, []byte(firstLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	firstInfo, err := os.Stat(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	firstCheckpoint := liveServerTestCheckpoint("live-population", sourcePath, firstInfo.Size(), 1, ingest.LifecycleOpen)
	receiver := &checkpointIngestionReceiver{
		snapshot:   ingest.Snapshot{Summary: firstCheckpoint.Summary, Transport: ingest.TransportIdle},
		checkpoint: firstCheckpoint,
	}
	service, err := newIngestionService(host, receiver, "live-population", "127.0.0.1:9443", "", "tcp")
	if err != nil {
		t.Fatalf("newIngestionService() error = %v", err)
	}
	host.ingestion = service
	projectionContext, stopProjection := context.WithCancel(context.Background())
	service.startProjection(projectionContext)
	caseDir := filepath.Join(casesDir, "live-population")
	deadline := time.Now().Add(testWaitTimeout)
	for {
		meta, loadErr := timeline.LoadCaseMeta(caseDir)
		if loadErr == nil && meta.Ingestion != nil && meta.Ingestion.DataRevision == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("first committed record did not become queryable: %v", loadErr)
		}
		time.Sleep(10 * time.Millisecond)
	}
	stopProjection()
	service.runMu.Lock()
	projectionDone := service.runDone
	service.runMu.Unlock()
	<-projectionDone
	state := service.state()
	if state.Session == nil || !state.Session.CaseAvailable || state.Session.DataRevision != 1 ||
		state.Session.MaterializedRecords != 1 {
		t.Fatalf("live ingestion state = %#v", state)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Ingestion == nil || meta.Ingestion.Lifecycle != "open" ||
		meta.Ingestion.DataRevision != 1 || meta.Ingestion.MaterializedRecords != 1 ||
		len(meta.Ingestion.Scans) != 1 || meta.Ingestion.Scans[0].FirstReceivedAt == nil ||
		meta.Ingestion.Scans[0].LastReceivedAt == nil {
		t.Fatalf("first live metadata = %#v", meta.Ingestion)
	}
	listed, err := host.listCases()
	if err != nil || len(listed) != 1 || listed[0].Ingestion == nil ||
		listed[0].Ingestion.DataRevision != 1 {
		t.Fatalf("live case list = %#v error=%v", listed, err)
	}

	file, err := os.OpenFile(sourcePath, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(secondLine + "\n"); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	secondInfo, err := os.Stat(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	secondCheckpoint := liveServerTestCheckpoint("live-population", sourcePath, secondInfo.Size(), 2, ingest.LifecycleOpen)
	receiver.setCheckpoint(secondCheckpoint)

	// Publication holds runtimeMu for the complete Parquet + metadata commit.
	// An activation may construct its DuckDB view concurrently, but it cannot
	// become reachable by requests until that generation is complete.
	entered := make(chan struct{})
	release := make(chan struct{})
	publishDone := make(chan error, 1)
	var projected importer.LiveSnapshot
	go func() {
		service.projectionMu.Lock()
		defer service.projectionMu.Unlock()
		publishDone <- service.publish(func() error {
			close(entered)
			<-release
			var applyErr error
			projected, applyErr = service.live.Apply(
				context.Background(), liveCheckpointFromReceiver(secondCheckpoint, false),
			)
			return applyErr
		})
	}()
	<-entered
	activateDone := make(chan error, 1)
	go func() { activateDone <- host.activateCase(caseDir) }()
	select {
	case err := <-activateDone:
		t.Fatalf("activation escaped a half-published generation: %v", err)
	case <-time.After(75 * time.Millisecond):
	}
	close(release)
	if err := <-publishDone; err != nil {
		t.Fatalf("publish second generation: %v", err)
	}
	if err := <-activateDone; err != nil {
		t.Fatalf("activate live case: %v", err)
	}
	service.statusMu.Lock()
	service.liveSnapshot = projected
	service.checkpointID, _ = liveCheckpointIdentity(secondCheckpoint)
	service.statusMu.Unlock()

	host.runtimeMu.RLock()
	runtime := host.runtime
	host.runtimeMu.RUnlock()
	if runtime == nil {
		t.Fatal("live case was not activated")
	}
	result, err := runtime.query.GetEvents(storage.EventsFilter{Limit: 10, IncludeUntimed: true})
	if err != nil || result.Total < 2 {
		t.Fatalf("active live events total=%v error=%v", result, err)
	}
	file, err = os.OpenFile(sourcePath, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(thirdLine + "\n"); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	thirdInfo, err := os.Stat(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	thirdCheckpoint := liveServerTestCheckpoint("live-population", sourcePath, thirdInfo.Size(), 3, ingest.LifecycleOpen)
	receiver.setCheckpoint(thirdCheckpoint)
	generationBeforeAppend := runtime.query.CurrentQueryGeneration()
	if err := service.projectCommitted(context.Background()); err != nil {
		t.Fatalf("project into active runtime: %v", err)
	}
	if runtime.query.CurrentQueryGeneration() != generationBeforeAppend+1 {
		t.Fatalf("active generation did not advance: before=%d after=%d", generationBeforeAppend, runtime.query.CurrentQueryGeneration())
	}
	result, err = runtime.query.GetEvents(storage.EventsFilter{Limit: 10, IncludeUntimed: true})
	if err != nil || result.Total < 3 {
		t.Fatalf("active runtime did not see appended event: total=%v error=%v", result, err)
	}
	appState := host.appState()
	if appState.ActiveCase == nil || appState.ActiveCase.Ingestion == nil ||
		appState.ActiveCase.Ingestion.DataRevision != 3 ||
		appState.ActiveCase.Ingestion.MaterializedRecords != 3 {
		t.Fatalf("fresh active case summary = %#v", appState.ActiveCase)
	}
	runtimeBeforeFinalize := runtime
	finalizedAt := time.Now().UTC()
	finalSummary := thirdCheckpoint.Summary
	finalSummary.Lifecycle = ingest.LifecycleFinalizing
	finalSummary.FinalizedAt = &finalizedAt
	if err := host.finalizeReceivedCase(context.Background(), ingest.FinalizeRequest{
		CaseName: "live-population", Sources: thirdCheckpoint.Sources, IngestionSummary: finalSummary,
	}); err != nil {
		t.Fatalf("finalize active live case: %v", err)
	}
	host.runtimeMu.RLock()
	runtimeAfterFinalize := host.runtime
	host.runtimeMu.RUnlock()
	if runtimeAfterFinalize != runtimeBeforeFinalize {
		t.Fatal("finalization replaced or closed the active runtime")
	}
	meta, err = timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	// The seal compacted the three batches into one.
	if meta.Ingestion == nil || meta.Ingestion.Lifecycle != "published" ||
		meta.Ingestion.Finalization.Status != "published" || meta.Ingestion.DataRevision != 1 ||
		meta.Ingestion.MaterializedRecords != 3 {
		t.Fatalf("final live metadata = %#v", meta.Ingestion)
	}
	result, err = runtime.query.GetEvents(storage.EventsFilter{Limit: 10, IncludeUntimed: true})
	if err != nil || result.Total != 3 {
		t.Fatalf("sealed runtime events total=%v error=%v", result.Total, err)
	}
}

func TestLiveProjectionFailureRecoveryIsAtomicForActivationAndQueries(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	host, err := newCaseHost(Config{
		CasesDir: casesDir, IngestCase: "atomic-recovery", IngestLogTimezone: "UTC", MCPPort: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()

	sourcePath := filepath.Join(t.TempDir(), "host-a.jsonl")
	lines := []string{
		`{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T12:00:00Z","hostname":"HOST-A","level":"Notice","module":"NamedPipe","scan_id":"scan-a"},"message":"First finding","subject":{"type":"named pipe","pipe":"\\\\.\\pipe\\first"},"reasons":[]}`,
		`{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T12:01:00Z","hostname":"HOST-A","level":"Warning","module":"NamedPipe","scan_id":"scan-a"},"message":"Second finding","subject":{"type":"named pipe","pipe":"\\\\.\\pipe\\second"},"reasons":[]}`,
		`{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T12:02:00Z","hostname":"HOST-A","level":"Alert","module":"NamedPipe","scan_id":"scan-a"},"message":"Third finding","subject":{"type":"named pipe","pipe":"\\\\.\\pipe\\third"},"reasons":[]}`,
	}
	if err := os.WriteFile(sourcePath, []byte(lines[0]+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	first := liveServerTestCheckpoint("atomic-recovery", sourcePath, info.Size(), 1, ingest.LifecycleOpen)
	receiver := &checkpointIngestionReceiver{
		snapshot: ingest.Snapshot{Summary: first.Summary, Transport: ingest.TransportIdle}, checkpoint: first,
	}
	service, err := newIngestionService(host, receiver, "atomic-recovery", "127.0.0.1:9443", "", "tcp")
	if err != nil {
		t.Fatal(err)
	}
	host.ingestion = service
	if err := service.projectCommitted(context.Background()); err != nil {
		t.Fatalf("project first batch: %v", err)
	}
	caseDir := filepath.Join(casesDir, "atomic-recovery")
	metaPath := filepath.Join(caseDir, "meta.json")

	appendCheckpoint := func(line string, records int64) ingest.Checkpoint {
		t.Helper()
		file, openErr := os.OpenFile(sourcePath, os.O_APPEND|os.O_WRONLY, 0)
		if openErr != nil {
			t.Fatal(openErr)
		}
		if _, writeErr := file.WriteString(line + "\n"); writeErr != nil {
			_ = file.Close()
			t.Fatal(writeErr)
		}
		if closeErr := file.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		current, statErr := os.Stat(sourcePath)
		if statErr != nil {
			t.Fatal(statErr)
		}
		return liveServerTestCheckpoint("atomic-recovery", sourcePath, current.Size(), records, ingest.LifecycleOpen)
	}

	second := appendCheckpoint(lines[1], 2)
	oldMeta, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	halfPublished := make(chan struct{})
	releaseFailure := make(chan struct{})
	publishDone := make(chan error, 1)
	go func() {
		service.projectionMu.Lock()
		defer service.projectionMu.Unlock()
		publishDone <- service.publishRecovering(func() error {
			if _, applyErr := service.live.Apply(context.Background(), liveCheckpointFromReceiver(second, false)); applyErr != nil {
				return applyErr
			}
			// Model a batch commit followed by failed meta publication. Recovery
			// must adopt the committed batch before activation can observe it.
			if writeErr := os.WriteFile(metaPath, oldMeta, 0o644); writeErr != nil {
				return writeErr
			}
			close(halfPublished)
			<-releaseFailure
			return errors.New("injected meta publication failure")
		})
	}()
	<-halfPublished
	activateDone := make(chan error, 1)
	go func() { activateDone <- host.activateCase(caseDir) }()
	select {
	case activateErr := <-activateDone:
		t.Fatalf("activation observed a half-published failed generation: %v", activateErr)
	case <-time.After(75 * time.Millisecond):
	}
	close(releaseFailure)
	if publishErr := <-publishDone; publishErr == nil || !strings.Contains(publishErr.Error(), "injected meta publication failure") {
		t.Fatalf("publish failure = %v", publishErr)
	}
	if activateErr := <-activateDone; activateErr != nil {
		t.Fatalf("activate recovered case: %v", activateErr)
	}

	host.runtimeMu.RLock()
	runtime := host.runtime
	host.runtimeMu.RUnlock()
	if runtime == nil || runtime.meta.Ingestion == nil || runtime.meta.Ingestion.DataRevision != 2 {
		t.Fatalf("activated runtime did not use recovered metadata: %#v", runtime)
	}
	result, err := runtime.query.GetEvents(storage.EventsFilter{Limit: 10, IncludeUntimed: true})
	if err != nil || result.Total != 2 {
		t.Fatalf("recovered activation events total=%v error=%v", result.Total, err)
	}

	third := appendCheckpoint(lines[2], 3)
	oldMeta, err = os.ReadFile(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	halfPublished = make(chan struct{})
	releaseFailure = make(chan struct{})
	publishDone = make(chan error, 1)
	generationBefore := runtime.query.CurrentQueryGeneration()
	go func() {
		service.projectionMu.Lock()
		defer service.projectionMu.Unlock()
		publishDone <- service.publishRecovering(func() error {
			if _, applyErr := service.live.Apply(context.Background(), liveCheckpointFromReceiver(third, false)); applyErr != nil {
				return applyErr
			}
			if writeErr := os.WriteFile(metaPath, oldMeta, 0o644); writeErr != nil {
				return writeErr
			}
			close(halfPublished)
			<-releaseFailure
			return errors.New("injected meta publication failure")
		})
	}()
	<-halfPublished
	queryDone := make(chan error, 1)
	go func() {
		lease, leaseErr := runtime.query.AcquireQueryGeneration(generationBefore)
		if lease != nil {
			lease.Release()
		}
		queryDone <- leaseErr
	}()
	select {
	case queryErr := <-queryDone:
		t.Fatalf("query escaped a half-published failed generation: %v", queryErr)
	case <-time.After(75 * time.Millisecond):
	}
	close(releaseFailure)
	if publishErr := <-publishDone; publishErr == nil || !strings.Contains(publishErr.Error(), "injected meta publication failure") {
		t.Fatalf("active publish failure = %v", publishErr)
	}
	if queryErr := <-queryDone; !errors.Is(queryErr, storage.ErrQueryGenerationChanged) {
		t.Fatalf("old generation query error = %v, want generation changed", queryErr)
	}
	if current := runtime.query.CurrentQueryGeneration(); current != generationBefore+1 {
		t.Fatalf("recovered generation=%d, want %d", current, generationBefore+1)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil || meta.Ingestion == nil || meta.Ingestion.DataRevision != 3 {
		t.Fatalf("recovered metadata=%#v error=%v", meta, err)
	}
	result, err = runtime.query.GetEvents(storage.EventsFilter{Limit: 10, IncludeUntimed: true})
	if err != nil || result.Total != 3 {
		t.Fatalf("recovered active events total=%v error=%v", result.Total, err)
	}
}

func TestNewIngestionServiceRecoversOpenLiveCase(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	host, err := newCaseHost(Config{
		CasesDir: casesDir, IngestCase: "recover-live", IngestLogTimezone: "UTC", MCPPort: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	sourcePath := filepath.Join(t.TempDir(), "recover.jsonl")
	line := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T12:00:00Z","hostname":"HOST-A","level":"Notice","module":"NamedPipe","scan_id":"scan-a"},"message":"Recovered finding","subject":{"type":"named pipe","pipe":"\\\\.\\pipe\\recovered"},"reasons":[]}`
	if err := os.WriteFile(sourcePath, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(sourcePath)
	checkpoint := liveServerTestCheckpoint("recover-live", sourcePath, info.Size(), 1, ingest.LifecycleOpen)
	firstReceiver := &checkpointIngestionReceiver{
		snapshot: ingest.Snapshot{Summary: checkpoint.Summary, Transport: ingest.TransportIdle}, checkpoint: checkpoint,
	}
	first, err := newIngestionService(host, firstReceiver, "recover-live", "127.0.0.1:9443", "", "tcp")
	if err != nil {
		t.Fatal(err)
	}
	if err := first.projectCommitted(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	recoveredReceiver := &checkpointIngestionReceiver{
		snapshot: ingest.Snapshot{Summary: checkpoint.Summary, Transport: ingest.TransportIdle}, checkpoint: checkpoint,
	}
	recovered, err := newIngestionService(host, recoveredReceiver, "recover-live", "127.0.0.1:9443", "", "tcp")
	if err != nil {
		t.Fatalf("recover live service: %v", err)
	}
	defer recovered.Close()
	state := recovered.state()
	if state.Session == nil || !state.Session.CaseAvailable || state.Session.DataRevision != 1 ||
		state.Session.MaterializedRecords != 1 {
		t.Fatalf("recovered state = %#v", state)
	}
	if err := recovered.projectCommitted(context.Background()); err != nil {
		t.Fatalf("adopt committed checkpoint: %v", err)
	}
	meta, err := timeline.LoadCaseMeta(filepath.Join(casesDir, "recover-live"))
	if err != nil || meta.SourceRecords != 1 || meta.Ingestion == nil || meta.Ingestion.DataRevision != 1 {
		t.Fatalf("recovered metadata=%#v error=%v", meta, err)
	}
}

func TestLiveProjectionFailureIsSanitizedAndRetriedWithoutLosingCheckpoint(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	host, err := newCaseHost(Config{
		CasesDir: casesDir, IngestCase: "retry-live", IngestLogTimezone: "UTC", MCPPort: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	sourcePath := filepath.Join(t.TempDir(), "retry.jsonl")
	line := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T12:00:00Z","hostname":"HOST-A","level":"Notice","module":"NamedPipe","scan_id":"scan-a"},"message":"Retried finding","subject":{"type":"named pipe","pipe":"\\\\.\\pipe\\retried"},"reasons":[]}`
	if err := os.WriteFile(sourcePath, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(sourcePath)
	checkpoint := liveServerTestCheckpoint("retry-live", sourcePath, info.Size(), 1, ingest.LifecycleOpen)
	receiver := &checkpointIngestionReceiver{
		snapshot: ingest.Snapshot{Summary: checkpoint.Summary, Transport: ingest.TransportIdle}, checkpoint: checkpoint,
	}
	blockedCasePath := filepath.Join(casesDir, "retry-live")
	if err := os.WriteFile(blockedCasePath, []byte("temporary obstruction"), 0o600); err != nil {
		t.Fatal(err)
	}
	service, err := newIngestionService(host, receiver, "retry-live", "127.0.0.1:9443", "", "tcp")
	if err != nil {
		t.Fatalf("temporary projection failure stopped service setup: %v", err)
	}
	host.ingestion = service
	state := service.state()
	if state.Session == nil || state.Session.ProjectionStatus != "retrying" ||
		state.Session.ProjectionError != liveProjectionRetryMessage ||
		strings.Contains(state.Session.ProjectionError, sourcePath) || state.Session.CaseAvailable {
		t.Fatalf("sanitized retry state = %#v", state.Session)
	}
	if err := os.Remove(blockedCasePath); err != nil {
		t.Fatal(err)
	}
	if err := service.projectCommitted(context.Background()); err != nil {
		t.Fatalf("retry committed checkpoint: %v", err)
	}
	state = service.state()
	if state.Session == nil || !state.Session.CaseAvailable || state.Session.DataRevision != 1 ||
		state.Session.MaterializedRecords != 1 || state.Session.ProjectionError != "" {
		t.Fatalf("recovered retry state = %#v", state.Session)
	}
}

func liveServerTestCheckpoint(caseName, path string, bytes, records int64, lifecycle ingest.LifecycleState) ingest.Checkpoint {
	now := time.Now().UTC()
	name := filepath.Base(path)
	summary := ingest.Summary{
		SessionID: "live-session", CaseName: caseName,
		Sessions: 1, Lifecycle: lifecycle, Health: ingest.HealthHealthy,
		Completeness: ingest.CompletenessPartialUnknown, Coverage: ingest.CoverageUnknown,
		Records: records, Bytes: bytes, IdentifiedScans: 1,
		FirstReceivedAt: &now, LastReceivedAt: &now,
		Sources: []ingest.SourceSummary{{SourceEvidence: timeline.SourceEvidence{
			Name: name, Hostname: "HOST-A", ScanID: "scan-a", Records: records, Bytes: bytes,
		}}},
		Scans: []ingest.ScanSummary{{
			ScanEvidence: timeline.ScanEvidence{
				Hostname: "HOST-A", ScanID: "scan-a", Records: records,
				FirstReceivedAt: &now, LastReceivedAt: &now,
			},
			Coverage: ingest.CoverageUnknown,
		}},
	}
	return ingest.Checkpoint{
		Summary: summary,
		Sources: []ingest.Source{{Path: path, SourceEvidence: timeline.SourceEvidence{
			Name: name, Hostname: "HOST-A", ScanID: "scan-a", Records: records, Bytes: bytes,
		}}},
	}
}

func TestFinalizeReceivedCasePublishesWithoutActivationAndPropagatesMetadata(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	host, err := newCaseHost(Config{
		CasesDir: casesDir, IngestCase: "received-population", IngestTLSCert: "receiver.crt",
		IngestLogTimezone: "Europe/Berlin", MCPPort: 0,
	})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	defer host.Close()

	sourceDir := t.TempDir()
	sourcePathA := filepath.Join(sourceDir, "host-a.jsonl")
	sourcePathB := filepath.Join(sourceDir, "host-b.jsonl")
	lineA := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T12:00:00Z","hostname":"HOST-A","level":"Info","module":"Logscan","scan_id":"scan-a"},"message":"Embedded log-line assessment","subject":{"type":"log line","line_index":1,"line":"2026-07-20 11:41:18, Info CBS Starting TrustedInstaller initialization."},"reasons":[]}`
	lineB := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T12:01:00Z","hostname":"HOST-B","level":"Notice","module":"NamedPipe","scan_id":"scan-b"},"message":"Named pipe assessment","subject":{"type":"named pipe","pipe":"\\\\.\\pipe\\example"},"reasons":[]}`
	if err := os.WriteFile(sourcePathA, []byte(lineA+"\n"), 0o600); err != nil {
		t.Fatalf("write source A: %v", err)
	}
	if err := os.WriteFile(sourcePathB, []byte(lineB+"\n"), 0o600); err != nil {
		t.Fatalf("write source B: %v", err)
	}
	infoA, err := os.Stat(sourcePathA)
	if err != nil {
		t.Fatalf("stat source A: %v", err)
	}
	infoB, err := os.Stat(sourcePathB)
	if err != nil {
		t.Fatalf("stat source B: %v", err)
	}
	totalBytes := infoA.Size() + infoB.Size()
	finalizedAt := time.Date(2026, 8, 22, 19, 20, 0, 0, time.UTC)
	request := ingest.FinalizeRequest{
		CaseName: "received-population",
		Sources: []ingest.Source{
			{Path: sourcePathA, SourceEvidence: timeline.SourceEvidence{
				Name: filepath.Base(sourcePathA), Records: 1, Bytes: infoA.Size(), Hostname: "HOST-A", ScanID: "scan-a",
			}},
			{Path: sourcePathB, SourceEvidence: timeline.SourceEvidence{
				Name: filepath.Base(sourcePathB), Records: 1, Bytes: infoB.Size(), Hostname: "HOST-B", ScanID: "scan-b",
			}},
		},
		IngestionSummary: ingest.Summary{
			SessionID: "session-a", CaseName: "received-population", Sessions: 1, ConnectionsAccepted: 2,
			DeniedConnections: 3, TransportErrors: 4,
			Lifecycle: ingest.LifecycleFinalizing, Health: ingest.HealthHealthy,
			Completeness: ingest.CompletenessReportedComplete, Coverage: ingest.CoverageConsistent,
			Records: 2, Bytes: totalBytes, IdentifiedScans: 2, ReportedCompleteScans: 2,
			PopulationEligibleScans: 2, FinalizedAt: &finalizedAt, AllowPartial: false,
			Sources: []ingest.SourceSummary{
				{SourceEvidence: timeline.SourceEvidence{
					Name: filepath.Base(sourcePathA), Records: 1, Bytes: infoA.Size(), Hostname: "HOST-A", ScanID: "scan-a",
				}},
				{SourceEvidence: timeline.SourceEvidence{
					Name: filepath.Base(sourcePathB), Records: 1, Bytes: infoB.Size(), Hostname: "HOST-B", ScanID: "scan-b",
				}},
			},
			Scans: []ingest.ScanSummary{
				{
					ScanEvidence: timeline.ScanEvidence{
						Hostname: "HOST-A", ScanID: "scan-a", Records: 1, FinishObserved: true, CompletionMarkerCount: 1,
						Assessments: map[string]int64{"infos": 1},
					},
					Coverage: ingest.CoverageConsistent, PopulationEligible: true,
				},
				{
					ScanEvidence: timeline.ScanEvidence{
						Hostname: "HOST-B", ScanID: "scan-b", Records: 1, FinishObserved: true, CompletionMarkerCount: 1,
						Assessments: map[string]int64{"notices": 1},
					},
					Coverage: ingest.CoverageConsistent, PopulationEligible: true,
				},
			},
		},
	}
	if err := host.finalizeReceivedCase(context.Background(), request); err != nil {
		t.Fatalf("finalizeReceivedCase() error = %v", err)
	}
	caseDir := filepath.Join(casesDir, "received-population")
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatalf("LoadCaseMeta() error = %v", err)
	}
	if meta.LogTimezone != "Europe/Berlin" || meta.ExtractedLogTimes != 1 ||
		meta.Ingestion == nil || meta.Ingestion.Transport != "tls" ||
		meta.Ingestion.SessionID != "session-a" || meta.Ingestion.ConnectionsAccepted != 2 ||
		meta.Ingestion.DeniedConnections != 3 || meta.Ingestion.TransportErrors != 4 ||
		meta.Ingestion.Finalization.Status != "published" || meta.Ingestion.Finalization.AllowPartial ||
		!meta.Ingestion.Finalization.FinalizedAt.Equal(finalizedAt) || len(meta.Ingestion.Scans) != 2 ||
		meta.Ingestion.PopulationEligibleScans != 2 || meta.Ingestion.Scans[0].CompletionMarkerCount != 1 ||
		!meta.Ingestion.Scans[0].PopulationEligible || !meta.Ingestion.Scans[1].PopulationEligible ||
		strings.Join(meta.SourceFiles, ",") != "host-a.jsonl,host-b.jsonl" ||
		strings.Join(meta.Hostnames, ",") != "HOST-A,HOST-B" {
		t.Fatalf("published metadata = %#v", meta)
	}
	host.runtimeMu.RLock()
	active := host.runtime != nil
	host.runtimeMu.RUnlock()
	if active {
		t.Fatal("network finalization auto-activated the published case")
	}
	cases, err := host.listCases()
	if err != nil || len(cases) != 1 || cases[0].Name != "received-population" || cases[0].Ingestion == nil {
		t.Fatalf("listed cases = %#v error=%v", cases, err)
	}
	if err := host.finalizeReceivedCase(context.Background(), request); err != nil {
		t.Fatalf("idempotent same-session finalization error = %v", err)
	}
	request.IngestionSummary.SessionID = "different-session"
	if err := host.finalizeReceivedCase(context.Background(), request); !errors.Is(err, errIngestionCaseExists) {
		t.Fatalf("different-session finalization error = %v, want case-exists conflict", err)
	}

	encoded, err := json.Marshal(cases[0])
	if err != nil {
		t.Fatalf("marshal case summary: %v", err)
	}
	if !bytes.Contains(encoded, []byte(`"ingestion"`)) {
		t.Fatalf("case summary omits ingestion metadata: %s", encoded)
	}
}

// The receiver decides eligibility once, with the session health in hand. The
// case metadata carries that verdict and counts it; it neither re-derives it
// from the scan's other fields nor trusts the summary's aggregate counter.
func TestIngestionMetaCarriesTheReceiversPopulationVerdicts(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		summary ingest.Summary
		want    []bool
	}{
		{
			name: "verdicts are copied and counted",
			summary: ingest.Summary{
				Health: ingest.HealthHealthy, PopulationEligibleScans: 99,
				Scans: []ingest.ScanSummary{
					{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-A", ScanID: "scan-a", FinishObserved: true}, Coverage: ingest.CoverageConsistent, PopulationEligible: true},
					// Finished and consistent, but the receiver did not clear it.
					{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-B", ScanID: "scan-b", FinishObserved: true}, Coverage: ingest.CoverageConsistent},
				},
			},
			want: []bool{true, false},
		},
		{
			name: "a scan without a verdict is not eligible",
			summary: ingest.Summary{
				Health: ingest.HealthDegraded, PopulationEligibleScans: 99,
				Scans: []ingest.ScanSummary{{
					ScanEvidence: timeline.ScanEvidence{
						Hostname: "HOST-A", ScanID: "scan-a", FinishObserved: true,
						CompletionMarkerCount: 1,
					},
					Coverage: ingest.CoverageConsistent,
				}},
			},
			want: []bool{false},
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			meta := ingestionMetaFromSummary(scenario.summary, false)
			wantCount := 0
			if len(meta.Scans) != len(scenario.want) {
				t.Fatalf("scans = %#v, want %d", meta.Scans, len(scenario.want))
			}
			for index, want := range scenario.want {
				if meta.Scans[index].PopulationEligible != want {
					t.Errorf("scan %s: PopulationEligible = %v, want %v", meta.Scans[index].ScanID, meta.Scans[index].PopulationEligible, want)
				}
				if want {
					wantCount++
				}
			}
			if meta.PopulationEligibleScans != wantCount {
				t.Errorf("PopulationEligibleScans = %d, want %d", meta.PopulationEligibleScans, wantCount)
			}
		})
	}
}
