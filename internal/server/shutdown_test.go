package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// TestShutdownDuringUploadRemovesStaging stops the service while a browser
// upload is still streaming in. The stop ends the upload, removes what was
// staged of it and is a clean exit.
func TestShutdownDuringUploadRemovesStaging(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	port := freeLoopbackPort(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	runDone := make(chan error, 1)
	go func() {
		runDone <- run(ctx, Config{
			CasesDir: casesDir, Port: port, MCPPort: 0,
			ScenarioDir: filepath.Join(t.TempDir(), "scenarios"),
		})
	}()
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitForServiceToAccept(t, baseURL, runDone)

	// A client that keeps sending the file, as a browser does over loopback.
	bodyReader, bodyWriter := io.Pipe()
	t.Cleanup(func() { _ = bodyWriter.CloseWithError(errors.New("test finished")) })
	form := multipart.NewWriter(bodyWriter)
	go func() {
		if err := form.WriteField("case_name", "interrupted"); err != nil {
			return
		}
		file, err := form.CreateFormFile("file", "audit.jsonl")
		if err != nil {
			return
		}
		chunk := []byte(strings.Repeat(setupTestAuditTrailLine+"\n", 128))
		for {
			if _, err := file.Write(chunk); err != nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	request, err := http.NewRequest(http.MethodPost, baseURL+"/api/imports", bodyReader)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", form.FormDataContentType())
	request.Header.Set(setupRequestHeader, "1")
	go func() {
		response, err := http.DefaultClient.Do(request)
		if err == nil {
			_ = response.Body.Close()
		}
	}()

	uploadRoot := filepath.Join(casesDir, ".uploads")
	waitForCondition(t, "the upload to be staged", func() bool {
		staged, _ := filepath.Glob(filepath.Join(uploadRoot, "upload-*", "audit.jsonl"))
		if len(staged) == 0 {
			return false
		}
		info, err := os.Stat(staged[0])
		return err == nil && info.Size() > 0
	})

	cancel()
	select {
	case err := <-runDone:
		if err != nil {
			t.Errorf("run() after a stop during an upload = %v, want nil", err)
		}
	case <-time.After(testWaitTimeout):
		t.Fatal("the service did not stop")
	}
	entries, err := os.ReadDir(uploadRoot)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("upload staging left behind after the service stopped: %v", entries)
	}
}

// TestShutdownTimeoutIsNotAnError stops the service while a request does not
// finish within the shutdown timeout. A stop ends such a request by closing
// its connection; that is not a failure of the stop.
func TestShutdownTimeoutIsNotAnError(t *testing.T) {
	requestStarted := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	web := newBoundTestServer(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(requestStarted)
		<-release
	}))
	address := web.listener.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	supervisorDone := make(chan error, 1)
	go func() {
		supervisorDone <- superviseServers(ctx, web, nil, nil, nil)
	}()

	requestResult := make(chan error, 1)
	go func() {
		response, err := http.Get("http://" + address + "/")
		if err == nil {
			_ = response.Body.Close()
		}
		requestResult <- err
	}()
	waitForLifecycleSignal(t, requestStarted, "the request to start")

	cancel()
	select {
	case err := <-supervisorDone:
		if err != nil {
			t.Errorf("superviseServers() after the shutdown timeout = %v, want nil", err)
		}
	case <-time.After(testWaitTimeout):
		t.Fatal("the service did not stop")
	}
	select {
	case err := <-requestResult:
		if err == nil {
			t.Error("the request that outlived the shutdown timeout completed instead of being cut off")
		}
	case <-time.After(testWaitTimeout):
		t.Error("the request that outlived the shutdown timeout was left running")
	}
}

// TestStoppingServiceStartsNoImport sends a complete upload after the stop
// began. It is refused and nothing of it is kept.
func TestStoppingServiceStartsNoImport(t *testing.T) {
	host, handler := newSetupTestHost(t)
	host.beginShutdown()

	response := serveSetupRequest(handler, newMultipartImportRequest(t, "late", "audit.jsonl", setupTestAuditTrailLine+"\n", true))

	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), uploadDiscardedOnShutdown) {
		t.Fatalf("upload during the stop: status = %d, body = %s; want 503 %q", response.Code, response.Body.String(), uploadDiscardedOnShutdown)
	}
	if running := host.runningImports(); len(running) != 0 {
		t.Fatalf("an import was started during the stop: %d running", len(running))
	}
	entries, err := os.ReadDir(filepath.Join(host.casesDir, uploadStagingDir))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("upload staging kept after the refused import: %v", entries)
	}
}

// TestWaitForImportsRemovesUploadOfInterruptedImport stops the service while
// an import that cannot be cancelled is still running. The stop does not wait
// for it beyond the grace period and removes the upload it was reading.
func TestWaitForImportsRemovesUploadOfInterruptedImport(t *testing.T) {
	host, _ := newSetupTestHost(t)
	uploadDir := filepath.Join(host.casesDir, uploadStagingDir, "upload-1")
	if err := os.MkdirAll(uploadDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uploadDir, "audit.jsonl"), []byte(setupTestAuditTrailLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	host.jobsMu.Lock()
	host.jobs["slow"] = &importJobState{
		job:       importJobDTO{ID: "slow", Status: "importing", Phase: "processing", CaseName: "slow"},
		uploadDir: uploadDir,
	}
	host.importWorkers.Add(1)
	host.jobsMu.Unlock()
	t.Cleanup(host.importWorkers.Done)

	started := time.Now()
	host.waitForImports(50 * time.Millisecond)

	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("waitForImports() waited %s for an import that does not finish", elapsed)
	}
	if _, err := os.Stat(uploadDir); !os.IsNotExist(err) {
		t.Fatalf("upload of the interrupted import was kept: stat error = %v", err)
	}
}

// importStopWait stands in for importShutdownGrace in tests, on machines that
// can be slower than the grace. An import that is not cancelled is held for as
// long as the test waits.
const importStopWait = 10 * time.Second

// TestStopCancelsARunningImport stops the service while an import reads its
// first file. The stop cancels the import, which removes its staging and its
// upload, publishes no case and says why it ended.
func TestStopCancelsARunningImport(t *testing.T) {
	host, handler := newSetupTestHost(t)
	const caseName = "stopped"
	waiting, goOn := holdImportUntilItsContextEnds(t, host)

	accepted := startSetupImport(t, handler, caseName)
	waitForSignal(t, waiting, "the import to read its first file")
	if staged := importStaging(t, host, caseName); len(staged) == 0 {
		t.Fatal("the running import has no staging; the test does not measure anything")
	}

	host.beginShutdown()
	host.waitForImports(importStopWait)
	afterTheStop := host.importJob(accepted.ID).snapshot()
	stagedAfterTheStop := importStaging(t, host, caseName)
	goOn()

	if afterTheStop.Status != "failed" || !strings.Contains(afterTheStop.Error, "THOR Lens is stopping") {
		t.Errorf("import after the stop: status %q, phase %q, error %q; want it failed because THOR Lens is stopping",
			afterTheStop.Status, afterTheStop.Phase, afterTheStop.Error)
	}
	if len(stagedAfterTheStop) != 0 {
		t.Errorf("staging left after the stop: %v", stagedAfterTheStop)
	}
	if _, err := os.Lstat(filepath.Join(host.casesDir, caseName)); !os.IsNotExist(err) {
		t.Errorf("the stopped import created its case: stat error = %v", err)
	}
	requireNoUploads(t, host)
}

// TestStopDuringPublication stops the service on either side of the importer's
// last check of its context. Before it, the import ends without a case. After
// it, the case is published and stays, whole: a stop never undoes a published
// case, and it does not open it either.
func TestStopDuringPublication(t *testing.T) {
	for _, test := range []struct {
		phase     importer.ProgressPhase
		published bool
	}{
		{phase: importer.ProgressPhaseFinalizing, published: false},
		{phase: importer.ProgressPhasePersisting, published: false},
		{phase: importer.ProgressPhasePublishing, published: true},
		{phase: importer.ProgressPhaseCompleted, published: true},
	} {
		t.Run(string(test.phase), func(t *testing.T) {
			host, handler := newSetupTestHost(t)
			const caseName = "publishing"
			stopServiceAtPhase(host, test.phase)

			accepted := startSetupImport(t, handler, caseName)
			ended := waitForSetupImport(t, handler, accepted.ID)
			host.waitForImports(importStopWait)

			if staged := importStaging(t, host, caseName); len(staged) != 0 {
				t.Errorf("staging left after the stop: %v", staged)
			}
			requireNoUploads(t, host)
			host.runtimeMu.RLock()
			opened := host.runtime != nil
			host.runtimeMu.RUnlock()
			if opened {
				t.Error("the stopping service opened the case")
			}
			caseDir := filepath.Join(host.casesDir, caseName)
			if !test.published {
				if ended.Status != "failed" || !strings.Contains(ended.Error, "THOR Lens is stopping") {
					t.Errorf("import after the stop: status %q, error %q; want it failed because THOR Lens is stopping", ended.Status, ended.Error)
				}
				if _, err := os.Lstat(caseDir); !os.IsNotExist(err) {
					t.Errorf("the stopped import created its case: stat error = %v", err)
				}
				return
			}
			if ended.Status != "completed" || ended.Result == nil || ended.Result.TimelineRows == 0 {
				t.Fatalf("import after the stop = %#v, want it completed with its result", ended)
			}
			host.deactivateCase(false)
			requireCaseOpensAfterRestart(t, host.casesDir, caseName, ended.Result.TimelineRows)
		})
	}
}

// TestStopDuringASealWaitsForTheSeal stops the service while a seal runs.
// Unlike a browser import, a seal is not cancelled: it has stopped receipt
// already, so the stop waits for it and the case ends up sealed.
func TestStopDuringASealWaitsForTheSeal(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	host, err := newCaseHost(Config{
		CasesDir: casesDir, IngestCase: projectionReconcileCase, IngestLogTimezone: "UTC",
		MCPPort: 0, ScenarioDir: filepath.Join(t.TempDir(), "scenarios"),
	})
	if err != nil {
		t.Fatal(err)
	}
	sealing := make(chan context.Context, 1)
	release := make(chan struct{})
	finishSeal := sync.OnceFunc(func() { close(release) })
	t.Cleanup(finishSeal)
	receiver, err := ingest.Open(ingest.Config{
		CasesDir: casesDir, CaseName: projectionReconcileCase, ListenAddress: "127.0.0.1:0",
		Finalize: func(ctx context.Context, request ingest.FinalizeRequest) error {
			sealing <- ctx
			<-release
			return host.finalizeReceivedCase(ctx, request)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := newIngestionService(host, receiver, projectionReconcileCase, receiver.Snapshot().ListenAddress, "", "tcp")
	if err != nil {
		_ = receiver.Close()
		t.Fatal(err)
	}
	host.ingestion = service
	serveContext, stopServe := context.WithCancel(context.Background())
	t.Cleanup(stopServe)
	go func() { _ = receiver.Serve(serveContext) }()
	stack := &projectionReconcileStack{host: host, receiver: receiver, service: service}
	sendReceivedScanTestRecords(t, receiver.Snapshot().ListenAddress, receivedCompleteScanTestRecords("HOST-A", "scan-a"))
	stack.waitForCommittedRecords(t, 5)

	answers := make(chan *httptest.ResponseRecorder, 1)
	go func() { answers <- sealReceivedCase(host, true, nil) }()
	var sealContext context.Context
	select {
	case sealContext = <-sealing:
	case <-time.After(testWaitTimeout):
		t.Fatal("the seal did not reach the host")
	}

	stopped := make(chan struct{})
	go func() {
		host.Close()
		close(stopped)
	}()
	waitForCondition(t, "the stop to begin", func() bool { return host.shutdownContext().Err() != nil })
	select {
	case <-stopped:
		t.Fatal("the stop did not wait for the seal")
	case <-time.After(100 * time.Millisecond):
	}
	if err := sealContext.Err(); err != nil {
		t.Fatalf("the stop cancelled the seal: %v", err)
	}

	finishSeal()
	select {
	case response := <-answers:
		if response.Code != http.StatusOK {
			t.Errorf("seal during a stop = %d %s, want 200", response.Code, response.Body.String())
		}
	case <-time.After(testWaitTimeout):
		t.Fatal("the seal did not end")
	}
	select {
	case <-stopped:
	case <-time.After(testWaitTimeout):
		t.Fatal("the stop did not end after the seal")
	}
	if lifecycle := receiver.Snapshot().Lifecycle; lifecycle != ingest.LifecyclePublished {
		t.Errorf("receiver lifecycle after the stop = %s, want published", lifecycle)
	}
	meta, err := timeline.LoadCaseMeta(service.caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Ingestion == nil || meta.Ingestion.Lifecycle != string(ingest.LifecyclePublished) {
		t.Errorf("case after the stop = %#v, want it sealed", meta.Ingestion)
	}
}

// holdImportUntilItsContextEnds makes the next browser import of host wait
// when it starts to read its first file, until its context ends. The returned
// channel is closed once it waits. The returned function lets it go on anyway,
// as does the end of the test.
func holdImportUntilItsContextEnds(t *testing.T, host *caseHost) (<-chan struct{}, func()) {
	t.Helper()
	waiting := make(chan struct{})
	proceed := make(chan struct{})
	goOn := sync.OnceFunc(func() { close(proceed) })
	t.Cleanup(goOn)
	run := host.runImporter
	host.runImporter = func(cfg importer.Config) (*importer.Result, error) {
		report := cfg.Progress
		var hold sync.Once
		cfg.Progress = func(progress importer.Progress) {
			report(progress)
			if progress.Phase == importer.ProgressPhaseProcessing {
				hold.Do(func() {
					close(waiting)
					select {
					case <-cfg.Context.Done():
					case <-proceed:
					}
				})
			}
		}
		return run(cfg)
	}
	return waiting, goOn
}

// stopServiceAtPhase makes the service begin to stop when the next browser
// import of host reports phase.
func stopServiceAtPhase(host *caseHost, phase importer.ProgressPhase) {
	run := host.runImporter
	host.runImporter = func(cfg importer.Config) (*importer.Result, error) {
		report := cfg.Progress
		cfg.Progress = func(progress importer.Progress) {
			report(progress)
			if progress.Phase == phase {
				host.beginShutdown()
			}
		}
		return run(cfg)
	}
}

// importStaging returns the staging directories of an import of caseName.
func importStaging(t *testing.T, host *caseHost, caseName string) []string {
	t.Helper()
	staged, err := filepath.Glob(filepath.Join(host.casesDir, "."+caseName+".import-*"))
	if err != nil {
		t.Fatal(err)
	}
	return staged
}

func requireNoUploads(t *testing.T, host *caseHost) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(host.casesDir, uploadStagingDir))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("uploads left after the stop: %v", entries)
	}
}

// requireCaseOpensAfterRestart opens caseName with a new service on casesDir,
// as a restart would, and checks that it holds timelineRows rows.
func requireCaseOpensAfterRestart(t *testing.T, casesDir, caseName string, timelineRows int64) {
	t.Helper()
	restarted, err := newCaseHost(Config{
		CasesDir: casesDir, MCPPort: 0, ScenarioDir: filepath.Join(t.TempDir(), "scenarios"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restarted.Close)
	if err := restarted.activateCase(filepath.Join(casesDir, caseName)); err != nil {
		t.Fatalf("open the case after a restart: %v", err)
	}
	meta, err := timeline.LoadCaseMeta(filepath.Join(casesDir, caseName))
	if err != nil {
		t.Fatal(err)
	}
	if meta.TimelineRows != timelineRows {
		t.Errorf("case holds %d timeline rows, want %d", meta.TimelineRows, timelineRows)
	}
}

// waitForServiceToAccept waits until the service answers on baseURL.
func waitForServiceToAccept(t *testing.T, baseURL string, runDone <-chan error) {
	t.Helper()
	waitForCondition(t, "the service to accept requests", func() bool {
		select {
		case err := <-runDone:
			t.Fatalf("run() returned before serving: %v", err)
		default:
		}
		response, err := http.Get(baseURL + "/api/app-state")
		if err != nil {
			return false
		}
		_ = response.Body.Close()
		return response.StatusCode == http.StatusOK
	})
}

func waitForCondition(t *testing.T, description string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(testWaitTimeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", description)
}
