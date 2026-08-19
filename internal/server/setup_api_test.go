package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

const setupTestAuditTrailLine = `{"id":"file:C:\\Temp\\evil.exe","object":{"type":"file","path":"C:\\Temp\\evil.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:05:07.123456789Z"},"reasons":[{"signature":{"score":80}}],"references":null}`

func TestCaseHostStartsInSetupModeWithoutCase(t *testing.T) {
	_, handler := newSetupTestHost(t)

	response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/app-state", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}

	var state serverAppState
	decodeSetupResponse(t, response, &state)
	if state.Mode != "setup" {
		t.Fatalf("mode = %q, want setup", state.Mode)
	}
	if state.ActiveCase != nil || state.ActiveImport != nil {
		t.Fatalf("unexpected active state: case=%#v import=%#v", state.ActiveCase, state.ActiveImport)
	}
}

func TestEmbeddedUIContainsCaseImporter(t *testing.T) {
	t.Helper()
	found := false
	err := fs.WalkDir(staticFS, "static", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || filepath.Ext(path) != ".js" {
			return walkErr
		}
		data, err := staticFS.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(data, []byte("Import an audit trail")) && bytes.Contains(data, []byte("/imports")) {
			found = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("inspect embedded UI: %v", err)
	}
	if !found {
		t.Fatal("embedded UI does not contain the browser case importer")
	}
}

func TestNewCaseHostWithExplicitCaseDoesNotCreateCasesDirectory(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "not-needed", "cases")
	host, err := newCaseHost(Config{CaseDir: "/an/explicit/case", CasesDir: casesDir})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	host.Close()
	if _, err := os.Lstat(casesDir); !os.IsNotExist(err) {
		t.Fatalf("explicit-case host created unused cases directory: err=%v", err)
	}
}

func TestCaseHostRejectsCaseAPIWithoutActiveCase(t *testing.T) {
	_, handler := newSetupTestHost(t)

	response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
	if response.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body=%s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "no case is active") {
		t.Fatalf("body = %q, want no-active-case error", response.Body.String())
	}
}

func TestValidateCaseName(t *testing.T) {
	valid := []string{
		"incident-42",
		"Incident 42",
		"host.audit.jsonl",
	}
	for _, name := range valid {
		t.Run("valid_"+name, func(t *testing.T) {
			if err := validateCaseName(name); err != nil {
				t.Fatalf("validateCaseName(%q) error = %v", name, err)
			}
		})
	}

	invalid := []string{
		"",
		" ",
		".",
		"..",
		".hidden",
		"../escape",
		"nested/case",
		`nested\case`,
		" leading",
		"trailing ",
		"control\x1fcharacter",
	}
	for _, name := range invalid {
		t.Run(fmt.Sprintf("invalid_%q", name), func(t *testing.T) {
			if err := validateCaseName(name); err == nil {
				t.Fatalf("validateCaseName(%q) succeeded, want error", name)
			}
		})
	}
}

func TestCaseHostSetupMutationsRequireRequestHeader(t *testing.T) {
	_, handler := newSetupTestHost(t)

	tests := []struct {
		name    string
		request *http.Request
	}{
		{
			name:    "activate case",
			request: httptest.NewRequest(http.MethodPost, "/api/cases/example/activate", nil),
		},
		{
			name:    "close case",
			request: httptest.NewRequest(http.MethodPost, "/api/case/close", nil),
		},
		{
			name:    "create import",
			request: httptest.NewRequest(http.MethodPost, "/api/imports", nil),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := serveSetupRequest(handler, test.request)
			if response.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body=%s", response.Code, response.Body.String())
			}
			if !strings.Contains(response.Body.String(), "missing setup request header") {
				t.Fatalf("body = %q, want missing-header error", response.Body.String())
			}
		})
	}
}

func TestCaseHostListCasesIgnoresInvalidDirectories(t *testing.T) {
	host, handler := newSetupTestHost(t)

	validImportTime := time.Date(2026, time.August, 18, 12, 0, 0, 0, time.UTC)
	writeListedCase(t, host.casesDir, "valid-case", &timeline.CaseMeta{
		CaseName:     "metadata-name-different-from-folder",
		ImportTime:   validImportTime,
		InputLines:   2,
		TimelineRows: 2,
		SourceFiles:  []string{"audit.jsonl"},
	})
	writeListedCase(t, host.casesDir, " leading-space", &timeline.CaseMeta{CaseName: "invalid-name"})
	writeListedCase(t, host.casesDir, ".hidden-case", &timeline.CaseMeta{CaseName: "hidden"})

	if err := os.MkdirAll(filepath.Join(host.casesDir, "missing-meta", "events"), 0o755); err != nil {
		t.Fatalf("create missing-meta fixture: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(host.casesDir, "invalid-meta", "events"), 0o755); err != nil {
		t.Fatalf("create invalid-meta fixture: %v", err)
	}
	if err := os.WriteFile(filepath.Join(host.casesDir, "invalid-meta", "meta.json"), []byte("not json"), 0o600); err != nil {
		t.Fatalf("write invalid metadata: %v", err)
	}
	if err := os.Mkdir(filepath.Join(host.casesDir, "missing-events"), 0o755); err != nil {
		t.Fatalf("create missing-events fixture: %v", err)
	}
	if err := os.WriteFile(filepath.Join(host.casesDir, "regular-file"), []byte("not a case"), 0o600); err != nil {
		t.Fatalf("write regular-file fixture: %v", err)
	}

	response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/cases", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var cases []caseSummary
	decodeSetupResponse(t, response, &cases)
	if len(cases) != 1 {
		t.Fatalf("cases = %#v, want only valid-case", cases)
	}
	if cases[0].Name != "valid-case" || !cases[0].ImportTime.Equal(validImportTime) || cases[0].TimelineRows != 2 {
		t.Fatalf("case summary = %#v, want directory-backed identifier and valid fixture metadata", cases[0])
	}
}

func TestCaseActivationWaitsForImportAdmission(t *testing.T) {
	host, handler := newSetupTestHost(t)
	writeListedCase(t, host.casesDir, "existing-case", &timeline.CaseMeta{CaseName: "existing-case"})

	host.importAdmission.Lock()
	responseChannel := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		request := httptest.NewRequest(http.MethodPost, "/api/cases/existing-case/activate", nil)
		request.Header.Set(setupRequestHeader, "1")
		responseChannel <- serveSetupRequest(handler, request)
	}()

	select {
	case response := <-responseChannel:
		host.importAdmission.Unlock()
		t.Fatalf("activation completed during import admission with status %d", response.Code)
	case <-time.After(50 * time.Millisecond):
	}
	host.importAdmission.Unlock()

	select {
	case response := <-responseChannel:
		// This fixture has no Parquet event files, so opening it may fail, but the
		// request must only proceed after import admission has been released.
		if response.Code != http.StatusInternalServerError {
			t.Fatalf("activation status = %d, want 500 for incomplete fixture; body=%s", response.Code, response.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("activation did not resume after import admission was released")
	}
}

func TestCaseHostImportsAndActivatesCase(t *testing.T) {
	host, handler := newSetupTestHost(t)
	const caseName = "browser-import"

	request := newMultipartImportRequest(
		t,
		caseName,
		"tiny-audit.jsonl",
		setupTestAuditTrailLine+"\n",
		true,
	)
	response := serveSetupRequest(handler, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", response.Code, response.Body.String())
	}
	var accepted importJobDTO
	decodeSetupResponse(t, response, &accepted)
	if accepted.ID == "" {
		t.Fatal("accepted import has empty job ID")
	}

	completed := waitForSetupImport(t, handler, accepted.ID)
	if completed.Status != "completed" || completed.Phase != "completed" {
		t.Fatalf("terminal import = %#v, want completed", completed)
	}
	if completed.Result == nil || completed.Result.InputLines != 1 || completed.Result.TimelineRows != 1 {
		t.Fatalf("import result = %#v, want one input and timeline row", completed.Result)
	}

	caseDir := filepath.Join(host.casesDir, caseName)
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatalf("LoadCaseMeta(%q) error = %v", caseDir, err)
	}
	if meta.CaseName != caseName || meta.InputLines != 1 || meta.TimelineRows != 1 {
		t.Fatalf("persisted metadata = %#v, want imported case", meta)
	}
	if info, err := os.Stat(filepath.Join(caseDir, "events")); err != nil || !info.IsDir() {
		t.Fatalf("persistent events directory: info=%v err=%v", info, err)
	}

	stateResponse := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/app-state", nil))
	var state serverAppState
	decodeSetupResponse(t, stateResponse, &state)
	if state.Mode != "ready" || state.ActiveCase == nil || state.ActiveCase.Name != caseName {
		t.Fatalf("app state = %#v, want ready case %q", state, caseName)
	}

	metaResponse := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
	if metaResponse.Code != http.StatusOK {
		t.Fatalf("meta status = %d, want 200; body=%s", metaResponse.Code, metaResponse.Body.String())
	}
	var apiMeta struct {
		CaseName     string `json:"case_name"`
		TimelineRows int64  `json:"timeline_rows"`
	}
	decodeSetupResponse(t, metaResponse, &apiMeta)
	if apiMeta.CaseName != caseName || apiMeta.TimelineRows != 1 {
		t.Fatalf("API metadata = %#v, want activated imported case", apiMeta)
	}
}

func TestCaseHostCloseCaseTransitionsToSetupAndPreservesCase(t *testing.T) {
	host, handler := newSetupTestHost(t)
	const caseName = "case-to-close"

	request := newMultipartImportRequest(
		t,
		caseName,
		"tiny-audit.jsonl",
		setupTestAuditTrailLine+"\n",
		true,
	)
	response := serveSetupRequest(handler, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("import status = %d, want 202; body=%s", response.Code, response.Body.String())
	}
	var accepted importJobDTO
	decodeSetupResponse(t, response, &accepted)
	completed := waitForSetupImport(t, handler, accepted.ID)
	if completed.Status != "completed" {
		t.Fatalf("terminal import = %#v, want completed", completed)
	}

	unauthorized := serveSetupRequest(handler, httptest.NewRequest(http.MethodPost, "/api/case/close", nil))
	if unauthorized.Code != http.StatusForbidden {
		t.Fatalf("close without header status = %d, want 403; body=%s", unauthorized.Code, unauthorized.Body.String())
	}
	readyResponse := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/app-state", nil))
	var readyState serverAppState
	decodeSetupResponse(t, readyResponse, &readyState)
	if readyState.Mode != "ready" || readyState.ActiveCase == nil || readyState.ActiveCase.Name != caseName {
		t.Fatalf("state after rejected close = %#v, want ready case %q", readyState, caseName)
	}

	closeRequest := httptest.NewRequest(http.MethodPost, "/api/case/close", nil)
	closeRequest.Header.Set(setupRequestHeader, "1")
	closedResponse := serveSetupRequest(handler, closeRequest)
	if closedResponse.Code != http.StatusOK {
		t.Fatalf("close status = %d, want 200; body=%s", closedResponse.Code, closedResponse.Body.String())
	}
	var closedState serverAppState
	decodeSetupResponse(t, closedResponse, &closedState)
	if closedState.Mode != "setup" || closedState.ActiveCase != nil || closedState.ActiveImport != nil {
		t.Fatalf("close response = %#v, want clean setup state", closedState)
	}
	if strings.TrimSpace(closedResponse.Body.String()) != `{"mode":"setup"}` {
		t.Fatalf("close response body = %q, want exact setup contract", closedResponse.Body.String())
	}

	stateResponse := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/app-state", nil))
	var state serverAppState
	decodeSetupResponse(t, stateResponse, &state)
	if state.Mode != "setup" || state.ActiveCase != nil || state.ActiveImport != nil {
		t.Fatalf("app state after close = %#v, want clean setup state", state)
	}

	metaResponse := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
	if metaResponse.Code != http.StatusConflict || !strings.Contains(metaResponse.Body.String(), "no case is active") {
		t.Fatalf("meta after close status = %d, want 409 no-active-case; body=%s", metaResponse.Code, metaResponse.Body.String())
	}

	caseDir := filepath.Join(host.casesDir, caseName)
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatalf("closed case was not preserved: %v", err)
	}
	if meta.CaseName != caseName || meta.TimelineRows != 1 {
		t.Fatalf("preserved metadata = %#v, want closed case data", meta)
	}
}

func TestCaseHostCloseCaseIsIdempotentWithoutActiveCase(t *testing.T) {
	host, handler := newSetupTestHost(t)

	jobID := "still-importing"
	host.jobsMu.Lock()
	host.jobs[jobID] = &importJobState{job: importJobDTO{
		ID:       jobID,
		Status:   "importing",
		Phase:    "reading",
		CaseName: "pending-case",
	}}
	host.activeImportID = jobID
	host.jobsMu.Unlock()

	request := httptest.NewRequest(http.MethodPost, "/api/case/close", nil)
	request.Header.Set(setupRequestHeader, "1")
	response := serveSetupRequest(handler, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var state serverAppState
	decodeSetupResponse(t, response, &state)
	if state.Mode != "setup" || state.ActiveCase != nil {
		t.Fatalf("state = %#v, want setup without a case", state)
	}
	if state.ActiveImport == nil || state.ActiveImport.ID != jobID || state.ActiveImport.Status != "importing" {
		t.Fatalf("active import = %#v, want in-progress import preserved", state.ActiveImport)
	}
}

func TestCaseHostFailedImportDoesNotPublishCase(t *testing.T) {
	host, handler := newSetupTestHost(t)
	const caseName = "broken-upload"

	request := newMultipartImportRequest(t, caseName, "broken.jsonl.gz", "not gzip data", true)
	response := serveSetupRequest(handler, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", response.Code, response.Body.String())
	}
	var accepted importJobDTO
	decodeSetupResponse(t, response, &accepted)

	failed := waitForSetupImport(t, handler, accepted.ID)
	if failed.Status != "failed" || failed.Phase != "failed" || failed.Error == "" {
		t.Fatalf("terminal import = %#v, want failed status with error", failed)
	}
	if _, err := os.Lstat(filepath.Join(host.casesDir, caseName)); !os.IsNotExist(err) {
		t.Fatalf("failed import published case: err=%v", err)
	}

	stateResponse := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/app-state", nil))
	var state serverAppState
	decodeSetupResponse(t, stateResponse, &state)
	if state.Mode != "setup" || state.ActiveCase != nil {
		t.Fatalf("app state after failed import = %#v, want setup without case", state)
	}
}

func TestCaseHostRejectsImportNameCollision(t *testing.T) {
	host, handler := newSetupTestHost(t)
	const caseName = "existing-case"
	if err := os.Mkdir(filepath.Join(host.casesDir, caseName), 0o755); err != nil {
		t.Fatalf("create existing case directory: %v", err)
	}

	request := newMultipartImportRequest(
		t,
		caseName,
		"tiny-audit.jsonl",
		setupTestAuditTrailLine+"\n",
		true,
	)
	response := serveSetupRequest(handler, request)
	if response.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body=%s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "already exists") {
		t.Fatalf("body = %q, want case collision error", response.Body.String())
	}
}

func TestCaseHostDiagnosticsPreviewSupportsVeryLargeInputLines(t *testing.T) {
	host, handler := newSetupTestHost(t)
	caseDir := filepath.Join(host.casesDir, "large-diagnostic")
	if err := os.MkdirAll(caseDir, 0o755); err != nil {
		t.Fatalf("create case directory: %v", err)
	}
	report, err := os.Create(filepath.Join(caseDir, "import_diagnostics.jsonl"))
	if err != nil {
		t.Fatalf("create diagnostic report: %v", err)
	}
	record := map[string]any{
		"source_file": "large.jsonl",
		"format":      "audit_trail",
		"line":        1,
		"kind":        "malformed_json",
		"error":       "invalid JSON",
		"preserved":   true,
		"fallback":    true,
		"raw_sha256":  "test-sha",
		"raw_line":    strings.Repeat("x", (33<<20)+1),
	}
	if err := json.NewEncoder(report).Encode(record); err != nil {
		_ = report.Close()
		t.Fatalf("write diagnostic report: %v", err)
	}
	if err := report.Close(); err != nil {
		t.Fatalf("close diagnostic report: %v", err)
	}

	jobID := "large-diagnostic-job"
	host.jobsMu.Lock()
	host.jobs[jobID] = &importJobState{
		job: importJobDTO{
			ID:          jobID,
			Status:      "completed",
			Phase:       "completed",
			Diagnostics: 1,
		},
		caseDir: caseDir,
	}
	host.jobsMu.Unlock()

	response := serveSetupRequest(
		handler,
		httptest.NewRequest(http.MethodGet, "/api/imports/"+jobID+"/diagnostics?limit=1", nil),
	)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var diagnostics importDiagnosticsResponse
	decodeSetupResponse(t, response, &diagnostics)
	if len(diagnostics.Items) != 1 || !diagnostics.Items[0].RawTruncated {
		t.Fatalf("diagnostics = %#v, want one truncated preview", diagnostics)
	}
	if len(diagnostics.Items[0].RawLine) != maxRawDiagnosticPreview {
		t.Fatalf("raw preview length = %d, want %d", len(diagnostics.Items[0].RawLine), maxRawDiagnosticPreview)
	}
}

func newSetupTestHost(t *testing.T) (*caseHost, http.Handler) {
	t.Helper()
	host, err := newCaseHost(Config{
		CasesDir:    filepath.Join(t.TempDir(), "cases"),
		Port:        8080,
		MCPPort:     0,
		ScenarioDir: filepath.Join(t.TempDir(), "scenarios"),
	})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	t.Cleanup(host.Close)

	mux := http.NewServeMux()
	host.registerRoutes(mux)
	return host, mux
}

func serveSetupRequest(handler http.Handler, request *http.Request) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func decodeSetupResponse(t *testing.T, response *httptest.ResponseRecorder, target any) {
	t.Helper()
	if err := json.Unmarshal(response.Body.Bytes(), target); err != nil {
		t.Fatalf("decode response %q: %v", response.Body.String(), err)
	}
}

func writeListedCase(t *testing.T, casesDir, name string, meta *timeline.CaseMeta) {
	t.Helper()
	caseDir := filepath.Join(casesDir, name)
	if err := os.MkdirAll(filepath.Join(caseDir, "events"), 0o755); err != nil {
		t.Fatalf("create case fixture %q: %v", name, err)
	}
	if err := meta.Save(caseDir); err != nil {
		t.Fatalf("save case fixture %q: %v", name, err)
	}
}

func newMultipartImportRequest(
	t *testing.T,
	caseName string,
	fileName string,
	content string,
	withSetupHeader bool,
) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("case_name", caseName); err != nil {
		t.Fatalf("write case_name field: %v", err)
	}
	if err := writer.WriteField("log_timezone", "UTC"); err != nil {
		t.Fatalf("write log_timezone field: %v", err)
	}
	file, err := writer.CreateFormFile("file", fileName)
	if err != nil {
		t.Fatalf("create file field: %v", err)
	}
	if _, err := file.Write([]byte(content)); err != nil {
		t.Fatalf("write file field: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/imports", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	if withSetupHeader {
		request.Header.Set(setupRequestHeader, "1")
	}
	return request
}

func waitForSetupImport(t *testing.T, handler http.Handler, jobID string) importJobDTO {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		response := serveSetupRequest(
			handler,
			httptest.NewRequest(http.MethodGet, "/api/imports/"+jobID, nil),
		)
		if response.Code != http.StatusOK {
			t.Fatalf("poll import status = %d, want 200; body=%s", response.Code, response.Body.String())
		}
		var job importJobDTO
		decodeSetupResponse(t, response, &job)
		switch job.Status {
		case "completed", "failed":
			return job
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("import job %q did not complete within 15s", jobID)
	return importJobDTO{}
}
