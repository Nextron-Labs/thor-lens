package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/importer"
)

// TestCancelRunningImportLeavesNothingBehind cancels an import while the
// service reads its first file. The import stops, publishes no case, removes
// its staging and its upload, and frees the case name for another import.
func TestCancelRunningImportLeavesNothingBehind(t *testing.T) {
	host, handler := newSetupTestHost(t)
	const caseName = "cancel-me"
	waiting, goOn := holdImport(t, host)

	accepted := startSetupImport(t, handler, caseName)
	waitForSignal(t, waiting, "the import to read its first file")

	// A cancel is asked for once; asking again while it is pending changes
	// nothing.
	for attempt := 1; attempt <= 2; attempt++ {
		response := serveSetupRequest(handler, newCancelImportRequest(accepted.ID, true))
		if response.Code != http.StatusAccepted {
			t.Fatalf("cancel %d: status = %d, body = %s; want 202", attempt, response.Code, response.Body.String())
		}
		var pending cancelImportAnswer
		decodeSetupResponse(t, response, &pending)
		if pending.ID != accepted.ID || pending.Status != "importing" || !pending.CancelRequested {
			t.Fatalf("cancel %d answered %+v, want the running job with its cancel requested", attempt, pending)
		}
	}

	goOn()
	ended := waitForSetupImport(t, handler, accepted.ID)
	if ended.Status != "cancelled" || ended.Phase != "cancelled" || ended.Error != "" {
		t.Fatalf("import after the cancel = %#v, want cancelled without an error", ended)
	}
	response := serveSetupRequest(handler, newCancelImportRequest(accepted.ID, true))
	if response.Code != http.StatusOK {
		t.Fatalf("cancel of a cancelled import: status = %d, body = %s; want 200", response.Code, response.Body.String())
	}

	entries, err := os.ReadDir(host.casesDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != uploadStagingDir {
			t.Errorf("the cancelled import left %q in the cases directory", entry.Name())
		}
	}
	waitForUploadStagingCleanup(t, host.casesDir)

	var state serverAppState
	decodeSetupResponse(t, serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/app-state", nil)), &state)
	if state.Mode != "setup" || state.ActiveCase != nil {
		t.Fatalf("app state after the cancelled import = %#v, want setup without a case", state)
	}

	again := startSetupImport(t, handler, caseName)
	if job := waitForSetupImport(t, handler, again.ID); job.Status != "completed" {
		t.Fatalf("import of the same name after a cancelled one = %#v, want completed", job)
	}
}

// TestCancelAfterPublicationCompletesTheImport sends a cancel that arrives
// after the importer last checked for one: the case is published by then, so
// the import goes on to open it instead of reporting a cancel that did not
// happen.
func TestCancelAfterPublicationCompletesTheImport(t *testing.T) {
	host, handler := newSetupTestHost(t)
	const caseName = "too-late"
	published := make(chan struct{})
	goOn := make(chan struct{})
	t.Cleanup(sync.OnceFunc(func() { close(goOn) }))
	run := host.runImporter
	host.runImporter = func(cfg importer.Config) (*importer.Result, error) {
		cancelled := cfg.Context
		cfg.Context = nil
		result, err := run(cfg)
		close(published)
		var done <-chan struct{}
		if cancelled != nil {
			done = cancelled.Done()
		}
		select {
		case <-done:
		case <-goOn:
		}
		return result, err
	}

	accepted := startSetupImport(t, handler, caseName)
	waitForSignal(t, published, "the import to publish its case")
	response := serveSetupRequest(handler, newCancelImportRequest(accepted.ID, true))
	if response.Code != http.StatusAccepted {
		t.Fatalf("cancel: status = %d, body = %s; want 202", response.Code, response.Body.String())
	}

	ended := waitForSetupImport(t, handler, accepted.ID)
	if ended.Status != "completed" || ended.Result == nil {
		t.Fatalf("import cancelled after publication = %#v, want completed with its result", ended)
	}
	var state serverAppState
	decodeSetupResponse(t, serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/app-state", nil)), &state)
	if state.Mode != "ready" || state.ActiveCase == nil || state.ActiveCase.Name != caseName {
		t.Fatalf("app state = %#v, want the imported case active", state)
	}
}

// TestCancelImportRefusals asks to cancel imports that cannot be cancelled.
// Each refusal leaves the job as it was.
func TestCancelImportRefusals(t *testing.T) {
	for _, test := range []struct {
		name          string
		status        string
		jobID         string
		setupHeader   bool
		wantStatus    int
		wantErrorText string
	}{
		{name: "unknown job", status: "importing", jobID: "unknown", setupHeader: true, wantStatus: http.StatusNotFound, wantErrorText: "import job not found"},
		{name: "no setup header", status: "importing", setupHeader: false, wantStatus: http.StatusForbidden, wantErrorText: "missing setup request header"},
		{name: "case being opened", status: "activating", setupHeader: true, wantStatus: http.StatusConflict, wantErrorText: "the import has already created its case"},
		{name: "completed", status: "completed", setupHeader: true, wantStatus: http.StatusConflict, wantErrorText: "the import has already created its case"},
		{name: "failed", status: "failed", setupHeader: true, wantStatus: http.StatusConflict, wantErrorText: "the import has already failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			host, handler := newSetupTestHost(t)
			job := &importJobState{job: importJobDTO{ID: "job-1", Status: test.status, Phase: test.status, CaseName: "case"}}
			host.jobsMu.Lock()
			host.jobs[job.job.ID] = job
			host.jobsMu.Unlock()
			jobID := test.jobID
			if jobID == "" {
				jobID = job.job.ID
			}

			response := serveSetupRequest(handler, newCancelImportRequest(jobID, test.setupHeader))
			if response.Code != test.wantStatus {
				t.Fatalf("status = %d, body = %s; want %d", response.Code, response.Body.String(), test.wantStatus)
			}
			var refusal struct {
				Error string `json:"error"`
			}
			decodeSetupResponse(t, response, &refusal)
			if refusal.Error != test.wantErrorText {
				t.Fatalf("error = %q, want %q", refusal.Error, test.wantErrorText)
			}
			after := job.snapshot()
			encoded, err := json.Marshal(after)
			if err != nil {
				t.Fatal(err)
			}
			if after.Status != test.status || strings.Contains(string(encoded), "cancel_requested") {
				t.Fatalf("job after the refusal = %s, want it unchanged", encoded)
			}
		})
	}
}

// cancelImportAnswer is the part of a job that a cancel is answered with.
type cancelImportAnswer struct {
	ID              string `json:"id"`
	Status          string `json:"status"`
	CancelRequested bool   `json:"cancel_requested"`
}

func newCancelImportRequest(jobID string, withSetupHeader bool) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/api/imports/"+jobID+"/cancel", nil)
	if withSetupHeader {
		request.Header.Set(setupRequestHeader, "1")
	}
	return request
}

// startSetupImport uploads one small audit log as caseName and returns the
// accepted job.
func startSetupImport(t *testing.T, handler http.Handler, caseName string) importJobDTO {
	t.Helper()
	response := serveSetupRequest(handler, newMultipartImportRequest(t, caseName, "audit.jsonl", setupTestAuditTrailLine+"\n", true))
	if response.Code != http.StatusAccepted {
		t.Fatalf("upload: status = %d, body = %s; want 202", response.Code, response.Body.String())
	}
	var accepted importJobDTO
	decodeSetupResponse(t, response, &accepted)
	return accepted
}

// holdImport makes the next browser import of host wait when it starts to
// read its first file. The returned channel is closed once it waits; it goes
// on when the returned function is called, or when the test ends.
func holdImport(t *testing.T, host *caseHost) (<-chan struct{}, func()) {
	t.Helper()
	waiting := make(chan struct{})
	proceed := make(chan struct{})
	goOn := sync.OnceFunc(func() { close(proceed) })
	t.Cleanup(goOn)
	var held atomic.Bool
	run := host.runImporter
	host.runImporter = func(cfg importer.Config) (*importer.Result, error) {
		if held.Swap(true) {
			return run(cfg)
		}
		report := cfg.Progress
		var hold sync.Once
		cfg.Progress = func(progress importer.Progress) {
			report(progress)
			if progress.Phase == importer.ProgressPhaseProcessing {
				hold.Do(func() {
					close(waiting)
					<-proceed
				})
			}
		}
		return run(cfg)
	}
	return waiting, goOn
}
