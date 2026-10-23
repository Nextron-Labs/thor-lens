package server

import (
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// uploadAnswerTimeout bounds how long a request may take while a browser
// upload is still being received. Every answer below needs milliseconds; a
// request that waits for the upload to end never returns within it.
const uploadAnswerTimeout = 5 * time.Second

// TestUploadToTakenCaseNameIsRejectedBeforeTheFile names an existing case and
// sends a file that is still being transferred. The name is refused at once,
// and nothing of the file is staged.
func TestUploadToTakenCaseNameIsRejectedBeforeTheFile(t *testing.T) {
	host, handler := newSetupTestHost(t)
	writeListedCase(t, host.casesDir, "existing-case", &timeline.CaseMeta{CaseName: "existing-case"})

	responses, endUpload := startStreamingUpload(t, handler, "existing-case", "UTC")
	response := answerDuringUpload(t, endUpload, func() *httptest.ResponseRecorder { return <-responses })

	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "already exists") {
		t.Fatalf("upload to a taken name: status = %d, body = %s; want 409 already exists", response.Code, response.Body.String())
	}
	assertNoUploadStaged(t, host.casesDir)
}

// TestUploadWithInvalidSettingsIsRejectedBeforeTheFile sends a non-portable
// case name and an unknown log timezone with a file that is still being
// transferred. Both are refused at once.
func TestUploadWithInvalidSettingsIsRejectedBeforeTheFile(t *testing.T) {
	tests := []struct {
		name, caseName, logTimezone, want string
	}{
		{name: "non-portable case name", caseName: "a:b", logTimezone: "UTC", want: "case name"},
		{name: "unknown log timezone", caseName: "new-case", logTimezone: "Mars/Olympus", want: "invalid log timezone"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			host, handler := newSetupTestHost(t)

			responses, endUpload := startStreamingUpload(t, handler, test.caseName, test.logTimezone)
			response := answerDuringUpload(t, endUpload, func() *httptest.ResponseRecorder { return <-responses })

			if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), test.want) {
				t.Fatalf("status = %d, body = %s; want 400 %q", response.Code, response.Body.String(), test.want)
			}
			assertNoUploadStaged(t, host.casesDir)
		})
	}
}

// TestUploadRejectsCaseNamesWindowsCannotStore covers the names that are valid
// folder names on Linux and macOS but not on Windows. A case created with one
// could not be copied to, or opened on, a Windows analyst system.
func TestUploadRejectsCaseNamesWindowsCannotStore(t *testing.T) {
	names := []string{
		"a:b", "a*b", "a?b", "a<b", "a>b", "a|b", `a"b`,
		"CON", "nul", "Aux", "PRN", "com1", "LPT9", "COM¹", "con.audit", "NUL .case",
		"report.",
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			host, handler := newSetupTestHost(t)

			response := serveSetupRequest(handler, newMultipartImportRequest(t, name, "audit.jsonl", setupTestAuditTrailLine+"\n", true))

			if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "case name") {
				t.Fatalf("upload as %q: status = %d, body = %s; want 400 for the case name", name, response.Code, response.Body.String())
			}
			if running := host.runningImports(); len(running) != 0 {
				t.Fatalf("an import was started for %q", name)
			}
		})
	}
}

// TestExistingCaseWithNonPortableNameStaysAvailable keeps a case that an
// older version created under a name new imports refuse. It is listed and
// can still be removed.
func TestExistingCaseWithNonPortableNameStaysAvailable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot create these case folders")
	}
	host, handler := newSetupTestHost(t)
	for _, name := range []string{"a:b", "CON", "report."} {
		writeListedCase(t, host.casesDir, name, &timeline.CaseMeta{CaseName: name})
	}

	listed := map[string]bool{}
	var cases []caseSummary
	decodeSetupResponse(t, serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/cases", nil)), &cases)
	for _, summary := range cases {
		listed[summary.Name] = true
	}
	for _, name := range []string{"a:b", "CON", "report."} {
		if !listed[name] {
			t.Errorf("existing case %q is not listed; listed: %v", name, listed)
		}
	}

	response := serveSetupRequest(handler, newRemoveCaseRequest(t, host, "a:b", true))
	if response.Code != http.StatusOK {
		t.Fatalf("remove existing case a:b: status = %d, body = %s; want 200", response.Code, response.Body.String())
	}
}

func TestValidateNewCaseName(t *testing.T) {
	valid := []string{
		"incident-42", "Incident 42", "host.audit.jsonl", "report.v2", "Ärger-日本",
		"console", "CON-2026", "nul-host", "COM10", "LPT", "auxiliary.case",
	}
	for _, name := range valid {
		if err := validateNewCaseName(name); err != nil {
			t.Errorf("validateNewCaseName(%q) = %v, want nil", name, err)
		}
	}
	invalid := []string{
		"", ".hidden", "nested/case", "trailing ",
		"a:b", "a*b", "a?b", "a<b", "a>b", "a|b", `a"b`,
		"CON", "con", "Con.audit", "NUL .case", "COM0", "COM9", "COM²", "LPT1", "lpt³.log",
		"report.", "report..",
	}
	for _, name := range invalid {
		if err := validateNewCaseName(name); err == nil {
			t.Errorf("validateNewCaseName(%q) = nil, want an error", name)
		}
	}
	// Existing cases are resolved with the platform-independent rules only.
	for _, name := range []string{"a:b", "CON", "report."} {
		if err := validateCaseName(name); err != nil {
			t.Errorf("validateCaseName(%q) = %v; an existing case with this name must stay available", name, err)
		}
	}
}

// TestUploadStorageErrorsAreNotReportedAsInterruptedUploads keeps a failed
// write to the cases directory apart from a failed read of the upload and
// names a full disk.
func TestUploadStorageErrorsAreNotReportedAsInterruptedUploads(t *testing.T) {
	t.Run("write and read failures stay apart", func(t *testing.T) {
		if _, writeErr, readErr := copyUpload(io.Discard, iotest.ErrReader(errors.New("connection reset"))); writeErr != nil || readErr == nil {
			t.Fatalf("failed read: write error = %v, read error = %v; want only a read error", writeErr, readErr)
		}
		if _, writeErr, readErr := copyUpload(failingWriter{err: errors.New("device error")}, strings.NewReader("data")); writeErr == nil || readErr != nil {
			t.Fatalf("failed write: write error = %v, read error = %v; want only a write error", writeErr, readErr)
		}
		if written, writeErr, readErr := copyUpload(io.Discard, strings.NewReader("data")); written != 4 || writeErr != nil || readErr != nil {
			t.Fatalf("copy = %d, %v, %v; want 4 bytes and no error", written, writeErr, readErr)
		}
	})

	t.Run("full device", func(t *testing.T) {
		device, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
		if err != nil {
			t.Skip("no /dev/full on this system")
		}
		defer device.Close()
		if _, writeErr, _ := copyUpload(device, strings.NewReader("data")); !isDiskFull(writeErr) {
			t.Fatalf("write to /dev/full failed with %v, want it recognized as a full disk", writeErr)
		}
	})

	t.Run("answers", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows reports a full disk as ERROR_DISK_FULL")
		}
		host, _ := newSetupTestHost(t)
		tests := []struct {
			name       string
			err        error
			wantStatus int
			want       string
		}{
			{"full disk", &os.PathError{Op: "write", Path: "audit.jsonl", Err: syscall.ENOSPC}, http.StatusInsufficientStorage, uploadDiskFull},
			{"full disk on close", errors.Join(nil, &os.PathError{Op: "close", Path: "audit.jsonl", Err: syscall.ENOSPC}), http.StatusInsufficientStorage, uploadDiskFull},
			{"other failure", &os.PathError{Op: "write", Path: "audit.jsonl", Err: syscall.EIO}, http.StatusInternalServerError, "could not stage uploaded file"},
		}
		for _, test := range tests {
			response := httptest.NewRecorder()
			host.writeUploadStorageError(response, test.err, "could not stage uploaded file")
			if response.Code != test.wantStatus || !strings.Contains(response.Body.String(), test.want) {
				t.Errorf("%s: status = %d, body = %s; want %d %q", test.name, response.Code, response.Body.String(), test.wantStatus, test.want)
			}
		}
	})
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

// TestLauncherActionsDuringUploadAnswerAtOnce sends each launcher action while
// a browser upload is still being received. None of them waits for the upload
// to end: actions that would conflict with the import are refused with the
// reason, and closing an empty slot succeeds.
func TestLauncherActionsDuringUploadAnswerAtOnce(t *testing.T) {
	setupRequest := func(method, target string) *http.Request {
		request := httptest.NewRequest(method, target, nil)
		request.Header.Set(setupRequestHeader, "1")
		return request
	}
	tests := []struct {
		name       string
		request    func(*testing.T, *caseHost) *http.Request
		wantStatus int
		want       string
	}{
		{
			name: "activate",
			request: func(*testing.T, *caseHost) *http.Request {
				return setupRequest(http.MethodPost, "/api/cases/existing-case/activate")
			},
			wantStatus: http.StatusConflict,
			want:       "import",
		},
		{
			name: "remove",
			request: func(t *testing.T, host *caseHost) *http.Request {
				return newRemoveCaseRequest(t, host, "existing-case", true)
			},
			wantStatus: http.StatusConflict,
			want:       "import",
		},
		{
			name:       "close",
			request:    func(*testing.T, *caseHost) *http.Request { return setupRequest(http.MethodPost, "/api/case/close") },
			wantStatus: http.StatusOK,
			want:       `"mode":"setup"`,
		},
		{
			name: "second upload",
			request: func(t *testing.T, _ *caseHost) *http.Request {
				return newMultipartImportRequest(t, "second-case", "audit.jsonl", setupTestAuditTrailLine+"\n", true)
			},
			wantStatus: http.StatusConflict,
			want:       "import",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			host, handler := newSetupTestHost(t)
			writeListedCase(t, host.casesDir, "existing-case", &timeline.CaseMeta{CaseName: "existing-case"})
			request := test.request(t, host)
			_, endUpload := startStreamingUpload(t, handler, "uploading-case", "UTC")
			waitForUploadToBeStaged(t, host.casesDir)

			response := answerDuringUpload(t, endUpload, func() *httptest.ResponseRecorder { return serveSetupRequest(handler, request) })

			if response.Code != test.wantStatus || !strings.Contains(response.Body.String(), test.want) {
				t.Fatalf("%s during an upload: status = %d, body = %s; want %d %s", test.name, response.Code, response.Body.String(), test.wantStatus, test.want)
			}
			if _, err := timeline.LoadCaseMeta(filepath.Join(host.casesDir, "existing-case")); err != nil {
				t.Fatalf("existing case changed during the upload: %v", err)
			}
		})
	}

	t.Run("finalize received case", func(t *testing.T) {
		host, handler := newSetupTestHost(t)
		host.cfg.IngestCase = "received-case"
		_, endUpload := startStreamingUpload(t, handler, "uploading-case", "UTC")
		waitForUploadToBeStaged(t, host.casesDir)

		err := answerDuringUpload(t, endUpload, func() error {
			return host.finalizeReceivedCase(context.Background(), ingest.FinalizeRequest{CaseName: "received-case"})
		})

		if !errors.Is(err, errIngestionSetupConflict) {
			t.Fatalf("finalize during an upload = %v, want %v", err, errIngestionSetupConflict)
		}
	})
}

// TestCancelledUploadIsRemovedAndReleasesItsName cancels a browser upload
// while its file is still being transferred, as the setup page's Cancel
// button does: the client closes the connection. The service starts no
// import, removes what was staged, and admits the next upload of that name.
func TestCancelledUploadIsRemovedAndReleasesItsName(t *testing.T) {
	host, handler := newSetupTestHost(t)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	// A client that keeps sending the file until it gives up.
	bodyReader, bodyWriter := io.Pipe()
	t.Cleanup(func() { _ = bodyWriter.CloseWithError(errors.New("test finished")) })
	form := multipart.NewWriter(bodyWriter)
	go func() {
		if err := form.WriteField("case_name", "cancelled"); err != nil {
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
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/api/imports", bodyReader)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", form.FormDataContentType())
	request.Header.Set(setupRequestHeader, "1")
	sent := make(chan error, 1)
	go func() {
		response, err := server.Client().Do(request)
		if err == nil {
			_ = response.Body.Close()
		}
		sent <- err
	}()
	waitForUploadToBeStaged(t, host.casesDir)

	cancel()
	if err := <-sent; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled upload returned %v, want %v", err, context.Canceled)
	}
	waitForCondition(t, "the cancelled upload to release its case name", func() bool { return !host.hasActiveImport() })
	waitForUploadStagingCleanup(t, host.casesDir)
	host.jobsMu.RLock()
	jobs := len(host.jobs)
	host.jobsMu.RUnlock()
	if jobs != 0 {
		t.Fatalf("a cancelled upload registered %d import jobs, want none", jobs)
	}

	response := serveSetupRequest(handler, newMultipartImportRequest(t, "cancelled", "audit.jsonl", setupTestAuditTrailLine+"\n", true))
	if response.Code != http.StatusAccepted {
		t.Fatalf("upload after a cancelled one: status = %d, body = %s; want 202", response.Code, response.Body.String())
	}
	var accepted importJobDTO
	decodeSetupResponse(t, response, &accepted)
	if job := waitForSetupImport(t, handler, accepted.ID); job.Status != "completed" {
		t.Fatalf("import after a cancelled upload = %#v, want completed", job)
	}
}

// startStreamingUpload sends a browser upload whose file is still being
// transferred: the form fields and the start of the file arrive, the rest
// does not until endUpload is called or the test ends. The returned channel
// receives the response.
func startStreamingUpload(t *testing.T, handler http.Handler, caseName, logTimezone string) (<-chan *httptest.ResponseRecorder, func()) {
	t.Helper()
	bodyReader, bodyWriter := io.Pipe()
	form := multipart.NewWriter(bodyWriter)
	go func() {
		if err := form.WriteField("case_name", caseName); err != nil {
			return
		}
		if err := form.WriteField("log_timezone", logTimezone); err != nil {
			return
		}
		file, err := form.CreateFormFile("file", "audit.jsonl")
		if err != nil {
			return
		}
		_, _ = file.Write([]byte(setupTestAuditTrailLine + "\n"))
	}()
	request := httptest.NewRequest(http.MethodPost, "/api/imports", bodyReader)
	request.Header.Set("Content-Type", form.FormDataContentType())
	request.Header.Set(setupRequestHeader, "1")

	responses := make(chan *httptest.ResponseRecorder, 1)
	served := make(chan struct{})
	go func() {
		defer close(served)
		responses <- serveSetupRequest(handler, request)
	}()
	var endOnce sync.Once
	endUpload := func() {
		endOnce.Do(func() { _ = bodyWriter.CloseWithError(errors.New("upload ended by the test")) })
	}
	t.Cleanup(func() {
		endUpload()
		<-served
	})
	return responses, endUpload
}

// answerDuringUpload runs call while an upload is being received and returns
// its result. The test fails if call does not return within
// uploadAnswerTimeout; the upload is then ended so that call can finish
// before the test does.
func answerDuringUpload[T any](t *testing.T, endUpload func(), call func() T) T {
	t.Helper()
	answer := make(chan T, 1)
	go func() { answer <- call() }()
	select {
	case value := <-answer:
		return value
	case <-time.After(uploadAnswerTimeout):
		endUpload()
		<-answer
		t.Fatalf("no answer within %s while an upload was being received; the request waited for the upload to end", uploadAnswerTimeout)
		var zero T
		return zero
	}
}

func waitForUploadToBeStaged(t *testing.T, casesDir string) {
	t.Helper()
	waitForCondition(t, "the upload to be staged", func() bool {
		staged, _ := filepath.Glob(filepath.Join(casesDir, uploadStagingDir, "upload-*", "audit.jsonl"))
		if len(staged) == 0 {
			return false
		}
		info, err := os.Stat(staged[0])
		return err == nil && info.Size() > 0
	})
}

func assertNoUploadStaged(t *testing.T, casesDir string) {
	t.Helper()
	staged, err := filepath.Glob(filepath.Join(casesDir, uploadStagingDir, "upload-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(staged) != 0 {
		t.Fatalf("a rejected upload was staged: %v", staged)
	}
}
