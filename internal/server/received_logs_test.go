package server

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/ingest"
)

// receiveCaseForLogTest receives the scans of two hosts into the case
// "received" below the cases directory of host, and returns their frames.
func receiveCaseForLogTest(t *testing.T, host *caseHost) (hostA, hostB []string) {
	t.Helper()
	hostA = receivedCompleteScanTestRecords("HOST-A", "scan-a")
	hostB = receivedCompleteScanTestRecords("HOST-B", "scan-b")
	receiver, err := ingest.Open(ingest.Config{CasesDir: host.casesDir, CaseName: "received", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() { serveDone <- receiver.Serve(ctx) }()
	closeReceiver := func() {
		cancel()
		_ = receiver.Close()
		<-serveDone
	}
	frames := append(append([]string(nil), hostA...), hostB...)
	sendReceivedScanTestRecords(t, receiver.Snapshot().ListenAddress, frames)
	waitForReceivedFrames(t, receiver, len(frames))
	// Close commits the last records to the manifest.
	closeReceiver()
	return hostA, hostB
}

func TestReceivedLogsAreListedAndDownloadedAsTheyWereSent(t *testing.T) {
	host, handler := newSetupTestHost(t)
	hostA, hostB := receiveCaseForLogTest(t, host)
	get := func(path string) *httptest.ResponseRecorder {
		return serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, path, nil))
	}

	var listing receivedLogsResponse
	listed := get("/api/cases/received/received-logs")
	if listed.Code != http.StatusOK {
		t.Fatalf("list = %d %s", listed.Code, listed.Body.String())
	}
	decodeSetupResponse(t, listed, &listing)
	if listing.CaseName != "received" || listing.Location != ".incoming/received/sources" ||
		listing.Records != int64(len(hostA)+len(hostB)) || len(listing.Logs) != 2 {
		t.Fatalf("listing = %+v", listing)
	}
	first := listing.Logs[0]
	if first.FileName != "HOST-A_scan-a.jsonl" || first.Hostname != "HOST-A" || first.ScanID != "scan-a" ||
		first.ScanRef == "" || first.Records != int64(len(hostA)) {
		t.Fatalf("first log = %+v", first)
	}
	if strings.Contains(listed.Body.String(), host.casesDir) {
		t.Fatalf("listing names the local cases directory: %s", listed.Body.String())
	}

	wantA := strings.Join(hostA, "\n") + "\n"
	single := get("/api/cases/received/received-logs/files/HOST-A_scan-a.jsonl")
	if single.Code != http.StatusOK || single.Body.String() != wantA {
		t.Fatalf("single log = %d\n%s\nwant\n%s", single.Code, single.Body.String(), wantA)
	}
	if disposition := single.Header().Get("Content-Disposition"); disposition != `attachment; filename="HOST-A_scan-a.jsonl"` {
		t.Fatalf("Content-Disposition = %q", disposition)
	}
	if contentType := single.Header().Get("Content-Type"); contentType != "application/x-ndjson" {
		t.Fatalf("Content-Type = %q", contentType)
	}

	archived := get("/api/cases/received/received-logs/archive")
	if archived.Code != http.StatusOK || archived.Header().Get("Content-Disposition") != `attachment; filename="received-thor-logs.zip"` {
		t.Fatalf("archive = %d with %q", archived.Code, archived.Header().Get("Content-Disposition"))
	}
	reader, err := zip.NewReader(bytes.NewReader(archived.Body.Bytes()), int64(archived.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	contents := make(map[string]string)
	for _, file := range reader.File {
		opened, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(opened)
		_ = opened.Close()
		if err != nil {
			t.Fatal(err)
		}
		contents[file.Name] = string(data)
	}
	if len(contents) != 2 || contents["HOST-A_scan-a.jsonl"] != wantA ||
		contents["HOST-B_scan-b.jsonl"] != strings.Join(hostB, "\n")+"\n" {
		t.Fatalf("archive holds %d files: %v", len(contents), contents)
	}
}

func TestReceivedLogRequestsThatNameNoLog(t *testing.T) {
	host, handler := newSetupTestHost(t)
	receiveCaseForLogTest(t, host)
	if err := os.MkdirAll(filepath.Join(host.casesDir, "imported"), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{
		"/api/cases/imported/received-logs":                               http.StatusNotFound,
		"/api/cases/imported/received-logs/archive":                       http.StatusNotFound,
		"/api/cases/received/received-logs/files/other.jsonl":             http.StatusNotFound,
		"/api/cases/received/received-logs/files/manifest.json":           http.StatusNotFound,
		"/api/cases/received/received-logs/files/..%2F..%2Fmanifest.json": http.StatusNotFound,
		"/api/cases/..%2Freceived/received-logs":                          http.StatusBadRequest,
	} {
		response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != want {
			t.Errorf("GET %s = %d, want %d: %s", path, response.Code, want, response.Body.String())
		}
	}
}
