package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	case <-time.After(20 * time.Second):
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
	case <-time.After(20 * time.Second):
		t.Fatal("the service did not stop")
	}
	select {
	case err := <-requestResult:
		if err == nil {
			t.Error("the request that outlived the shutdown timeout completed instead of being cut off")
		}
	case <-time.After(2 * time.Second):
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
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", description)
}
