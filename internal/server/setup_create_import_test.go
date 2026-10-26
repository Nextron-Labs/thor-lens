package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// TestCreateImportRefusals pins the answer to every refusal of a browser
// upload that a client, the cases directory or a stop can cause, and that a
// refused upload stages nothing, starts no import and releases its case name.
func TestCreateImportRefusals(t *testing.T) {
	file := uploadFile("audit.jsonl", setupTestAuditTrailLine+"\n")
	tests := []struct {
		name string
		// prepare changes the host before the upload; request builds the
		// upload and may refer to the host.
		prepare    func(t *testing.T, host *caseHost)
		request    func(t *testing.T, host *caseHost) *http.Request
		wantStatus int
		wantError  string
	}{
		{
			name: "without the setup request header",
			request: func(t *testing.T, _ *caseHost) *http.Request {
				request := newUploadRequest(t, uploadField("case_name", "new-case"), file)
				request.Header.Del(setupRequestHeader)
				return request
			},
			wantStatus: http.StatusForbidden,
			wantError:  "missing setup request header",
		},
		{
			name: "while a case is active",
			prepare: func(t *testing.T, host *caseHost) {
				host.runtimeMu.Lock()
				host.runtime = &caseRuntime{
					caseDir: filepath.Join(host.casesDir, "active-case"),
					meta:    &timeline.CaseMeta{CaseName: "active-case"},
				}
				host.runtimeMu.Unlock()
			},
			request:    uploadOf(uploadField("case_name", "new-case"), file),
			wantStatus: http.StatusConflict,
			wantError:  "a case is already active",
		},
		{
			name: "while an import is running",
			prepare: func(t *testing.T, host *caseHost) {
				host.jobsMu.Lock()
				host.jobs["running"] = &importJobState{job: importJobDTO{ID: "running", Status: "importing", CaseName: "other-case"}}
				host.jobsMu.Unlock()
			},
			request:    uploadOf(uploadField("case_name", "new-case"), file),
			wantStatus: http.StatusConflict,
			wantError:  "a case import is already running",
		},
		{
			name: "not multipart form data",
			request: func(t *testing.T, _ *caseHost) *http.Request {
				request := httptest.NewRequest(http.MethodPost, "/api/imports", strings.NewReader(`{"case_name":"new-case"}`))
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set(setupRequestHeader, "1")
				return request
			},
			wantStatus: http.StatusBadRequest,
			wantError:  "request must be multipart form data",
		},
		{
			name: "malformed multipart framing",
			request: func(t *testing.T, _ *caseHost) *http.Request {
				return newRawUploadRequest(strings.NewReader("--" + rawUploadBoundary + "\r\nnot a header line\r\n\r\nvalue\r\n--" + rawUploadBoundary + "--\r\n"))
			},
			wantStatus: http.StatusBadRequest,
			wantError:  "could not read multipart upload",
		},
		{
			name: "multipart framing cut off by a stop",
			request: func(t *testing.T, host *caseHost) *http.Request {
				return newRawUploadRequest(io.MultiReader(
					strings.NewReader(rawUploadField("case_name", "new-case")+"--"+rawUploadBoundary+"\r\n"),
					stopThenFail(host),
				))
			},
			wantStatus: http.StatusServiceUnavailable,
			wantError:  uploadDiscardedOnShutdown,
		},
		{
			name:       "file before case_name",
			request:    uploadOf(file, uploadField("case_name", "new-case")),
			wantStatus: http.StatusBadRequest,
			wantError:  "case_name must be provided before source files",
		},
		{
			name:       "case_name twice",
			request:    uploadOf(uploadField("case_name", "new-case"), uploadField("case_name", "new-case"), file),
			wantStatus: http.StatusBadRequest,
			wantError:  "case_name must be provided exactly once",
		},
		{
			name:       "no case_name",
			request:    uploadOf(uploadField("log_timezone", "UTC")),
			wantStatus: http.StatusBadRequest,
			wantError:  "case name is required",
		},
		{
			name:       "blank case_name",
			request:    uploadOf(uploadField("case_name", "   "), file),
			wantStatus: http.StatusBadRequest,
			wantError:  "case name is required",
		},
		{
			name:       "case name Windows cannot store",
			request:    uploadOf(uploadField("case_name", "a:b"), file),
			wantStatus: http.StatusBadRequest,
			wantError:  `case name must not contain any of < > : " | ? * (Windows does not allow them in folder names)`,
		},
		{
			name: "case name taken",
			prepare: func(t *testing.T, host *caseHost) {
				writeListedCase(t, host.casesDir, "taken", &timeline.CaseMeta{CaseName: "taken"})
			},
			request:    uploadOf(uploadField("case_name", "taken"), file),
			wantStatus: http.StatusConflict,
			wantError:  "a case with this name already exists",
		},
		{
			name: "case name reserved by network ingestion",
			prepare: func(t *testing.T, host *caseHost) {
				host.ingestion = &ingestionService{
					receiver: &stubNetworkIngestionReceiver{}, caseName: "incoming",
					listenAddress: "127.0.0.1:9443", transport: "tcp",
				}
			},
			request:    uploadOf(uploadField("case_name", "Incoming"), file),
			wantStatus: http.StatusConflict,
			wantError:  "this case name is reserved by the active network ingestion session",
		},
		{
			name:       "form field too large",
			request:    uploadOf(uploadField("case_name", strings.Repeat("a", int(maxSetupFieldBytes)+1)), file),
			wantStatus: http.StatusBadRequest,
			wantError:  "form field is too large",
		},
		{
			name: "form field cut off",
			request: func(t *testing.T, _ *caseHost) *http.Request {
				return newRawUploadRequest(io.MultiReader(
					strings.NewReader("--"+rawUploadBoundary+"\r\nContent-Disposition: form-data; name=\"case_name\"\r\n\r\nnew-ca"),
					iotest.ErrReader(errors.New("connection reset")),
				))
			},
			wantStatus: http.StatusBadRequest,
			wantError:  "could not read form field",
		},
		{
			name: "form field cut off by a stop",
			request: func(t *testing.T, host *caseHost) *http.Request {
				return newRawUploadRequest(io.MultiReader(
					strings.NewReader("--"+rawUploadBoundary+"\r\nContent-Disposition: form-data; name=\"case_name\"\r\n\r\nnew-ca"),
					stopThenFail(host),
				))
			},
			wantStatus: http.StatusServiceUnavailable,
			wantError:  uploadDiscardedOnShutdown,
		},
		{
			name:       "unknown log timezone",
			request:    uploadOf(uploadField("case_name", "new-case"), uploadField("log_timezone", "Mars/Olympus"), file),
			wantStatus: http.StatusBadRequest,
			wantError:  `invalid log timezone "Mars/Olympus"`,
		},
		{
			name:       "no source file",
			request:    uploadOf(uploadField("case_name", "new-case"), uploadField("log_timezone", "UTC")),
			wantStatus: http.StatusBadRequest,
			wantError:  "at least one source file is required",
		},
		{
			name:       "file name that is a parent reference",
			request:    uploadOf(uploadField("case_name", "new-case"), uploadFile("..", "{}\n")),
			wantStatus: http.StatusBadRequest,
			wantError:  "uploaded file name is invalid",
		},
		{
			name:       "file name that is only a compression suffix",
			request:    uploadOf(uploadField("case_name", "new-case"), uploadFile(".gz", "{}\n")),
			wantStatus: http.StatusBadRequest,
			wantError:  "uploaded file name is invalid",
		},
		{
			name: "two copies of one logical source",
			request: uploadOf(
				uploadField("case_name", "new-case"),
				uploadFile("host.jsonl", setupTestAuditTrailLine+"\n"),
				uploadFile("host.jsonl.gz", "compressed placeholder"),
			),
			wantStatus: http.StatusBadRequest,
			wantError:  `source files "host.jsonl" and "host.jsonl.gz" refer to the same logical source; use unique file names and upload only one plain, gzip, or Zstandard copy`,
		},
		{
			name:       "empty file",
			request:    uploadOf(uploadField("case_name", "new-case"), uploadFile("host.jsonl", "")),
			wantStatus: http.StatusBadRequest,
			wantError:  `source file "host.jsonl" is empty`,
		},
		{
			name: "upload directory cannot be created",
			prepare: func(t *testing.T, host *caseHost) {
				if err := os.WriteFile(filepath.Join(host.casesDir, uploadStagingDir), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			},
			request:    uploadOf(uploadField("case_name", "new-case"), file),
			wantStatus: http.StatusInternalServerError,
			wantError:  "could not create upload directory",
		},
		{
			name: "upload staging directory cannot be created",
			prepare: func(t *testing.T, host *caseHost) {
				if runtime.GOOS == "windows" || os.Geteuid() == 0 {
					t.Skip("needs a directory the test process cannot write to")
				}
				uploadRoot := filepath.Join(host.casesDir, uploadStagingDir)
				if err := os.Mkdir(uploadRoot, 0o500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(uploadRoot, 0o700) })
			},
			request:    uploadOf(uploadField("case_name", "new-case"), file),
			wantStatus: http.StatusInternalServerError,
			wantError:  "could not create upload staging directory",
		},
		{
			name:       "file the cases directory cannot store",
			request:    uploadOf(uploadField("case_name", "new-case"), uploadFile(strings.Repeat("a", 300)+".jsonl", "{}\n")),
			wantStatus: http.StatusInternalServerError,
			wantError:  "could not stage uploaded file",
		},
		{
			name: "file cut off",
			request: func(t *testing.T, _ *caseHost) *http.Request {
				return newRawUploadRequest(io.MultiReader(
					strings.NewReader(rawUploadField("case_name", "new-case")+rawUploadFileStart("audit.jsonl")+setupTestAuditTrailLine+"\n"),
					iotest.ErrReader(errors.New("connection reset")),
				))
			},
			wantStatus: http.StatusBadRequest,
			wantError:  "upload was interrupted before the file was complete",
		},
		{
			name: "file cut off by a stop",
			request: func(t *testing.T, host *caseHost) *http.Request {
				return newRawUploadRequest(io.MultiReader(
					strings.NewReader(rawUploadField("case_name", "new-case")+rawUploadFileStart("audit.jsonl")+setupTestAuditTrailLine+"\n"),
					stopThenFail(host),
				))
			},
			wantStatus: http.StatusServiceUnavailable,
			wantError:  uploadDiscardedOnShutdown,
		},
		{
			name:       "complete upload after the stop began",
			prepare:    func(t *testing.T, host *caseHost) { host.beginShutdown() },
			request:    uploadOf(uploadField("case_name", "new-case"), file),
			wantStatus: http.StatusServiceUnavailable,
			wantError:  uploadDiscardedOnShutdown,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			host, handler := newSetupTestHost(t)
			if test.prepare != nil {
				test.prepare(t, host)
			}
			jobsBefore := importJobCount(host)

			response := serveSetupRequest(handler, test.request(t, host))

			assertUploadRefused(t, host, response, test.wantStatus, test.wantError)
			if jobs := importJobCount(host); jobs != jobsBefore {
				t.Fatalf("the refused upload registered %d import jobs", jobs-jobsBefore)
			}
		})
	}
}

// TestCreateImportRefusalsAfterTheFiles changes the host while the files of
// an upload arrive. The upload is admitted for its case name, and refused
// once the form is complete: another process created the case, or a case
// was activated.
func TestCreateImportRefusalsAfterTheFiles(t *testing.T) {
	tests := []struct {
		name       string
		change     func(t *testing.T, host *caseHost)
		wantStatus int
		wantError  string
	}{
		{
			name: "case created",
			change: func(t *testing.T, host *caseHost) {
				if err := os.Mkdir(filepath.Join(host.casesDir, "arriving"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			wantStatus: http.StatusConflict,
			wantError:  "a case with this name already exists",
		},
		{
			name: "case activated",
			change: func(t *testing.T, host *caseHost) {
				host.runtimeMu.Lock()
				host.runtime = &caseRuntime{
					caseDir: filepath.Join(host.casesDir, "active-case"),
					meta:    &timeline.CaseMeta{CaseName: "active-case"},
				}
				host.runtimeMu.Unlock()
			},
			wantStatus: http.StatusConflict,
			wantError:  "a case is already active",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			host, handler := newSetupTestHost(t)
			responses, finish := startUploadToFinish(t, handler, "arriving")
			waitForUploadToBeStaged(t, host.casesDir)
			if !host.hasActiveImport() {
				t.Fatal("the upload being received does not hold its reservation")
			}

			test.change(t, host)
			finish()
			response := <-responses

			assertUploadRefused(t, host, response, test.wantStatus, test.wantError)
			if jobs := importJobCount(host); jobs != 0 {
				t.Fatalf("the refused upload registered %d import jobs", jobs)
			}
		})
	}
}

// TestRefusedUploadPartIsNotReceived sends uploads over a real connection
// whose refused part is far larger than a connection buffers. The service
// answers without receiving the rest of that part, the client receives the
// answer, and the refused upload stages nothing and releases its case name.
func TestRefusedUploadPartIsNotReceived(t *testing.T) {
	const largePart = 256 << 20
	file := rawUploadField("case_name", "new-case")
	tooManyFiles := file
	for index := range maxSetupImportFiles {
		tooManyFiles += rawUploadFileStart(fmt.Sprintf("host-%d.jsonl", index)) + "{}\n\r\n"
	}
	tests := []struct {
		name    string
		prepare func(t *testing.T, host *caseHost)
		// head is the form up to the content of the large part.
		head       string
		wantStatus int
		wantError  string
	}{
		{
			name:       "file before case_name",
			head:       rawUploadFileStart("audit.jsonl"),
			wantStatus: http.StatusBadRequest,
			wantError:  "case_name must be provided before source files",
		},
		{
			name:       "too many files",
			head:       tooManyFiles + rawUploadFileStart("audit.jsonl"),
			wantStatus: http.StatusBadRequest,
			wantError:  fmt.Sprintf("at most %d source files can be imported at a time", maxSetupImportFiles),
		},
		{
			name:       "file name that is a parent reference",
			head:       file + rawUploadFileStart(".."),
			wantStatus: http.StatusBadRequest,
			wantError:  "uploaded file name is invalid",
		},
		{
			name:       "two copies of one logical source",
			head:       file + rawUploadFileStart("host.jsonl") + "{}\n\r\n" + rawUploadFileStart("host.jsonl.gz"),
			wantStatus: http.StatusBadRequest,
			wantError:  `source files "host.jsonl" and "host.jsonl.gz" refer to the same logical source; use unique file names and upload only one plain, gzip, or Zstandard copy`,
		},
		{
			name: "upload directory cannot be created",
			prepare: func(t *testing.T, host *caseHost) {
				if err := os.WriteFile(filepath.Join(host.casesDir, uploadStagingDir), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			},
			head:       file + rawUploadFileStart("audit.jsonl"),
			wantStatus: http.StatusInternalServerError,
			wantError:  "could not create upload directory",
		},
		{
			name:       "form field too large",
			head:       "--" + rawUploadBoundary + "\r\nContent-Disposition: form-data; name=\"case_name\"\r\n\r\n",
			wantStatus: http.StatusBadRequest,
			wantError:  "form field is too large",
		},
		{
			name: "case name taken",
			prepare: func(t *testing.T, host *caseHost) {
				writeListedCase(t, host.casesDir, "new-case", &timeline.CaseMeta{CaseName: "new-case"})
			},
			head:       file + rawUploadFileStart("audit.jsonl"),
			wantStatus: http.StatusConflict,
			wantError:  "a case with this name already exists",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			host, handler := newSetupTestHost(t)
			if test.prepare != nil {
				test.prepare(t, host)
			}
			server := httptest.NewServer(handler)
			t.Cleanup(server.Close)
			tail := "\r\n--" + rawUploadBoundary + "--\r\n"
			body := &countingBody{
				Reader: io.MultiReader(
					strings.NewReader(test.head),
					io.LimitReader(repeatedBytes('a'), largePart),
					strings.NewReader(tail),
				),
				closed: make(chan struct{}),
			}
			request, err := http.NewRequest(http.MethodPost, server.URL+"/api/imports", body)
			if err != nil {
				t.Fatal(err)
			}
			request.ContentLength = int64(len(test.head)) + largePart + int64(len(tail))
			request.Header.Set("Content-Type", "multipart/form-data; boundary="+rawUploadBoundary)
			request.Header.Set(setupRequestHeader, "1")

			response, err := server.Client().Do(request)
			if err != nil {
				t.Fatalf("the client received no answer: %v", err)
			}
			var answer struct {
				Error string `json:"error"`
			}
			decodeErr := json.NewDecoder(response.Body).Decode(&answer)
			_ = response.Body.Close()
			if decodeErr != nil || response.StatusCode != test.wantStatus || answer.Error != test.wantError {
				t.Fatalf("answer = %d %q (%v), want %d %q", response.StatusCode, answer.Error, decodeErr, test.wantStatus, test.wantError)
			}
			// The client stops sending once the service closes the connection.
			waitForCondition(t, "the client to stop sending the upload", func() bool {
				select {
				case <-body.closed:
					return true
				default:
					return false
				}
			})
			if sent := body.read.Load(); sent >= largePart/4 {
				t.Fatalf("the client sent %d bytes of a %d-byte upload before the service stopped receiving it", sent, request.ContentLength)
			}
			assertNoUploadStaged(t, host.casesDir)
			if host.hasActiveImport() {
				t.Fatal("the refused upload kept its case name reserved")
			}
		})
	}
}

// countingBody is a request body that counts the bytes the client read from
// it and reports when the client closed it.
type countingBody struct {
	io.Reader
	read      atomic.Int64
	closed    chan struct{}
	closeOnce sync.Once
}

func (b *countingBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.read.Add(int64(n))
	return n, err
}

func (b *countingBody) Close() error {
	b.closeOnce.Do(func() { close(b.closed) })
	return nil
}

// repeatedBytes is an endless stream of one byte.
type repeatedBytes byte

func (b repeatedBytes) Read(p []byte) (int, error) {
	if len(p) > 0 {
		p[0] = byte(b)
		for filled := 1; filled < len(p); filled *= 2 {
			copy(p[filled:], p[:filled])
		}
	}
	return len(p), nil
}

// TestCreateImportAcceptsUpload pins the answer to an accepted upload and the
// import job it registers.
func TestCreateImportAcceptsUpload(t *testing.T) {
	host, handler := newSetupTestHost(t)
	first := setupTestAuditTrailLine + "\n"
	second := strings.Replace(setupTestAuditTrailLine, "evil.exe", "other.exe", 2) + "\n"

	response := serveSetupRequest(handler, newUploadRequest(t,
		uploadField("case_name", "accepted-case"),
		uploadField("log_timezone", "Europe/Berlin"),
		uploadFile(`C:\Evidence\host-a.jsonl`, first),
		uploadFile("host-b.jsonl", second),
	))

	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body = %s", response.Code, response.Body.String())
	}
	if contentType := response.Header().Get("Content-Type"); contentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", contentType)
	}
	var accepted importJobDTO
	decodeSetupResponse(t, response, &accepted)
	if !regexp.MustCompile(`^[0-9a-f]{24}$`).MatchString(accepted.ID) {
		t.Fatalf("job ID = %q, want 24 lower-case hex digits", accepted.ID)
	}
	// The import starts at once, so the answer may already show it running.
	if accepted.Status != "queued" && accepted.Status != "importing" {
		t.Fatalf("status = %q, want queued or importing", accepted.Status)
	}
	if accepted.CaseName != "accepted-case" || accepted.FileName != "host-a.jsonl" || accepted.FileCount != 2 ||
		strings.Join(accepted.FileNames, ",") != "host-a.jsonl,host-b.jsonl" ||
		accepted.TotalBytes != int64(len(first)+len(second)) || accepted.Error != "" || accepted.Result != nil {
		t.Fatalf("accepted job = %#v, want case accepted-case with host-a.jsonl and host-b.jsonl", accepted)
	}

	job := host.importJob(accepted.ID)
	if job == nil {
		t.Fatalf("job %q is not registered", accepted.ID)
	}
	host.jobsMu.RLock()
	activeImportID, reserved := host.activeImportID, host.uploadReserved
	host.jobsMu.RUnlock()
	if activeImportID != accepted.ID || reserved {
		t.Fatalf("active import = %q, upload reserved = %v; want the job to replace the reservation", activeImportID, reserved)
	}
	if job.caseDir != filepath.Join(host.casesDir, "accepted-case") || job.logTimezone != "Europe/Berlin" ||
		filepath.Dir(job.uploadDir) != filepath.Join(host.casesDir, uploadStagingDir) ||
		strings.Join(job.sourceNames, ",") != "host-a.jsonl,host-b.jsonl" ||
		len(job.sourcePaths) != 2 ||
		job.sourcePaths[0] != filepath.Join(job.uploadDir, "host-a.jsonl") ||
		job.sourcePaths[1] != filepath.Join(job.uploadDir, "host-b.jsonl") {
		t.Fatalf("registered job: case %q, timezone %q, upload %q, names %v, paths %v",
			job.caseDir, job.logTimezone, job.uploadDir, job.sourceNames, job.sourcePaths)
	}

	if completed := waitForSetupImport(t, handler, accepted.ID); completed.Status != "completed" {
		t.Fatalf("import = %#v, want completed", completed)
	}
	waitForUploadStagingCleanup(t, host.casesDir)
}

// TestCreateImportFormFields pins how the form fields are read: case_name is
// trimmed, a blank or missing log_timezone is the default one, log_timezone
// may follow the files, and other fields and file parts without a file name
// are ignored.
func TestCreateImportFormFields(t *testing.T) {
	file := uploadFile("audit.jsonl", setupTestAuditTrailLine+"\n")
	tests := []struct {
		name         string
		parts        []uploadPart
		wantCase     string
		wantTimezone string
	}{
		{
			name:         "padded case name",
			parts:        []uploadPart{uploadField("case_name", "  padded-case \t"), uploadField("log_timezone", "UTC"), file},
			wantCase:     "padded-case",
			wantTimezone: "UTC",
		},
		{
			name:         "no log timezone",
			parts:        []uploadPart{uploadField("case_name", "default-zone"), file},
			wantCase:     "default-zone",
			wantTimezone: importer.DefaultLogTimezone,
		},
		{
			name:         "blank log timezone",
			parts:        []uploadPart{uploadField("case_name", "blank-zone"), uploadField("log_timezone", "  "), file},
			wantCase:     "blank-zone",
			wantTimezone: importer.DefaultLogTimezone,
		},
		{
			name:         "log timezone after the files",
			parts:        []uploadPart{uploadField("case_name", "late-zone"), file, uploadField("log_timezone", "Europe/Berlin")},
			wantCase:     "late-zone",
			wantTimezone: "Europe/Berlin",
		},
		{
			name: "other fields and unnamed file parts",
			parts: []uploadPart{
				uploadField("case_name", "extra-fields"),
				uploadField("comment", "ignored"),
				uploadFile("", "an empty file input"),
				file,
			},
			wantCase:     "extra-fields",
			wantTimezone: importer.DefaultLogTimezone,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			host, handler := newSetupTestHost(t)

			response := serveSetupRequest(handler, newUploadRequest(t, test.parts...))

			if response.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want 202; body = %s", response.Code, response.Body.String())
			}
			var accepted importJobDTO
			decodeSetupResponse(t, response, &accepted)
			job := host.importJob(accepted.ID)
			if accepted.CaseName != test.wantCase || job == nil || job.logTimezone != test.wantTimezone ||
				strings.Join(accepted.FileNames, ",") != "audit.jsonl" {
				t.Fatalf("accepted job = %#v, registered %v; want case %q, timezone %q and audit.jsonl only",
					accepted, job, test.wantCase, test.wantTimezone)
			}
			if completed := waitForSetupImport(t, handler, accepted.ID); completed.Status != "completed" {
				t.Fatalf("import = %#v, want completed", completed)
			}
		})
	}
}

// assertUploadRefused checks a refused upload: its answer, that nothing of it
// is staged, and that its case name is free again.
func assertUploadRefused(t *testing.T, host *caseHost, response *httptest.ResponseRecorder, wantStatus int, wantError string) {
	t.Helper()
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("status = %d, body = %q: %v", response.Code, response.Body.String(), err)
	}
	if response.Code != wantStatus || body.Error != wantError {
		t.Fatalf("answer = %d %q, want %d %q", response.Code, body.Error, wantStatus, wantError)
	}
	if contentType := response.Header().Get("Content-Type"); contentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", contentType)
	}
	assertNoUploadStaged(t, host.casesDir)
	host.jobsMu.RLock()
	reserved := host.uploadReserved
	host.jobsMu.RUnlock()
	if reserved {
		t.Fatal("the refused upload kept its case name reserved")
	}
}

func importJobCount(host *caseHost) int {
	host.jobsMu.RLock()
	defer host.jobsMu.RUnlock()
	return len(host.jobs)
}

// uploadPart is one part of a browser upload's form.
type uploadPart struct {
	name     string
	fileName string
	isFile   bool
	content  string
}

func uploadField(name, value string) uploadPart {
	return uploadPart{name: name, content: value}
}

// uploadFile is a "file" part. An empty fileName is a file input without a
// selected file.
func uploadFile(fileName, content string) uploadPart {
	return uploadPart{name: "file", fileName: fileName, isFile: true, content: content}
}

// uploadOf returns a request builder for newUploadRequest(parts...).
func uploadOf(parts ...uploadPart) func(*testing.T, *caseHost) *http.Request {
	return func(t *testing.T, _ *caseHost) *http.Request { return newUploadRequest(t, parts...) }
}

// newUploadRequest returns a browser upload of the parts in their order.
func newUploadRequest(t *testing.T, parts ...uploadPart) *http.Request {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, part := range parts {
		var writer io.Writer
		var err error
		if part.isFile {
			writer, err = form.CreateFormFile(part.name, part.fileName)
		} else {
			writer, err = form.CreateFormField(part.name)
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(writer, part.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/imports", &body)
	request.Header.Set("Content-Type", form.FormDataContentType())
	request.Header.Set(setupRequestHeader, "1")
	return request
}

const rawUploadBoundary = "upload-boundary"

// newRawUploadRequest returns a browser upload whose multipart body, with
// boundary rawUploadBoundary, is read from body as it is.
func newRawUploadRequest(body io.Reader) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/api/imports", body)
	request.Header.Set("Content-Type", "multipart/form-data; boundary="+rawUploadBoundary)
	request.Header.Set(setupRequestHeader, "1")
	return request
}

// rawUploadField is a complete form field part, up to the next boundary.
func rawUploadField(name, value string) string {
	return "--" + rawUploadBoundary + "\r\nContent-Disposition: form-data; name=\"" + name + "\"\r\n\r\n" + value + "\r\n"
}

// rawUploadFileStart is the boundary and the headers of a file part.
func rawUploadFileStart(fileName string) string {
	return "--" + rawUploadBoundary + "\r\nContent-Disposition: form-data; name=\"file\"; filename=\"" + fileName +
		"\"\r\nContent-Type: application/octet-stream\r\n\r\n"
}

// stopThenFail is a request body that begins the host's stop and then fails,
// as reading the body does once a stop interrupts it.
func stopThenFail(host *caseHost) io.Reader {
	return readerFunc(func([]byte) (int, error) {
		host.beginShutdown()
		return 0, errors.New("read interrupted by the stop")
	})
}

type readerFunc func([]byte) (int, error)

func (read readerFunc) Read(p []byte) (int, error) { return read(p) }

// startUploadToFinish sends a browser upload for caseName whose file is still
// being transferred, like startStreamingUpload, and completes it when finish
// is called: the rest of the file and the end of the form arrive then. The
// returned channel receives the response.
func startUploadToFinish(t *testing.T, handler http.Handler, caseName string) (<-chan *httptest.ResponseRecorder, func()) {
	t.Helper()
	bodyReader, bodyWriter := io.Pipe()
	form := multipart.NewWriter(bodyWriter)
	finishing := make(chan struct{})
	go func() {
		if err := form.WriteField("case_name", caseName); err != nil {
			return
		}
		file, err := form.CreateFormFile("file", "audit.jsonl")
		if err != nil {
			return
		}
		if _, err := file.Write([]byte(setupTestAuditTrailLine + "\n")); err != nil {
			return
		}
		<-finishing
		if _, err := file.Write([]byte(setupTestAuditTrailLine + "\n")); err != nil {
			return
		}
		if err := form.Close(); err != nil {
			return
		}
		_ = bodyWriter.Close()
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
	var finishOnce sync.Once
	finish := func() { finishOnce.Do(func() { close(finishing) }) }
	t.Cleanup(func() {
		_ = bodyWriter.CloseWithError(errors.New("test finished"))
		finish()
		<-served
	})
	return responses, finish
}
