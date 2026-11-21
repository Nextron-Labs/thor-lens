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
		"/api/cases/imported/received-logs":                                http.StatusNotFound,
		"/api/cases/imported/received-logs/archive":                        http.StatusNotFound,
		"/api/cases/received/received-logs/files/other.jsonl":              http.StatusNotFound,
		"/api/cases/received/received-logs/files/other.jsonl/init":         http.StatusNotFound,
		"/api/cases/imported/received-logs/files/HOST-A_scan-a.jsonl/init": http.StatusNotFound,
		"/api/cases/received/received-logs/files/manifest.json":            http.StatusNotFound,
		"/api/cases/received/received-logs/files/..%2F..%2Fmanifest.json":  http.StatusNotFound,
		"/api/cases/..%2Freceived/received-logs":                           http.StatusBadRequest,
	} {
		response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != want {
			t.Errorf("GET %s = %d, want %d: %s", path, response.Code, want, response.Body.String())
		}
	}
}

func TestReceivedScanInitIsReadFromTheHeadOfItsLog(t *testing.T) {
	host, handler := newSetupTestHost(t)
	record := func(recordType, level, module, message, fields string) string {
		return receivedScanTestRecord(recordType, level, module, "HOST-A", "scan-a", message, fields)
	}
	frames := []string{
		record("THOR message", "Info", "Startup", "Thor Version: 11.0.0", `{}`),
		record("THOR message", "Warning", "Startup", "THOR should be started with Full Disk Access", `{}`),
		record("THOR message", "Info", "Init", "System Information", `{"object":{"type":"system information","hostname":"HOST-A","platform":{"name":"macOS","version":"27.2"},"memory":25769803776,"interfaces":[{"name":"en0","ip_address":"192.0.2.7"}]}}`),
		record("THOR message", "Info", "Init", "Disabled components", `{"reason":"Component unavailable for this platform","modules":["Rootkit"],"features":["ETL"]}`),
		record("THOR message", "Info", "Init", "Scan Information", `{"object":{"type":"THOR invocation information","user":"root","elevated":true,"arguments":["--path","/data","--portal-api-key","s3cret","--token=abc","--soft"],"active_modules":["Filescan"],"license":{"owner":"Lab","license_type":"lab","hash":"4e20"}}}`),
		record("THOR message", "Info", "Init", "Loaded IOCs from custom IOC file", `{"file":"/opt/thor/custom-signatures/iocs/c2.txt","type":"domain"}`),
		record("THOR message", "Info", "Filescan", "Starting module", `{}`),
		// What a module says is no part of the start.
		record("THOR message", "Info", "Init", "Object type reached the log limit", `{"type":"scheduled task"}`),
		record("THOR assessment", "Alert", "Filescan", "finding", `{}`),
	}
	receiver, err := ingest.Open(ingest.Config{CasesDir: host.casesDir, CaseName: "received", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() { serveDone <- receiver.Serve(ctx) }()
	sendReceivedScanTestRecords(t, receiver.Snapshot().ListenAddress, frames)
	waitForReceivedFrames(t, receiver, len(frames))
	cancel()
	_ = receiver.Close()
	<-serveDone

	response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/cases/received/received-logs/files/HOST-A_scan-a.jsonl/init", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("init = %d %s", response.Code, response.Body.String())
	}
	var init struct {
		FileName string `json:"file_name"`
		Hostname string `json:"hostname"`
		ScanID   string `json:"scan_id"`
		System   struct {
			Hostname   string            `json:"hostname"`
			Platform   map[string]string `json:"platform"`
			Memory     int64             `json:"memory"`
			Interfaces []map[string]string
		} `json:"system"`
		Scan struct {
			User          string            `json:"user"`
			Elevated      *bool             `json:"elevated"`
			Arguments     []string          `json:"arguments"`
			ActiveModules []string          `json:"active_modules"`
			License       map[string]string `json:"license"`
		} `json:"scan"`
		DisabledComponents struct {
			Reason  string   `json:"reason"`
			Modules []string `json:"modules"`
		} `json:"disabled_components"`
		Messages []scanInitMessageDTO `json:"messages"`
	}
	decodeSetupResponse(t, response, &init)
	if init.FileName != "HOST-A_scan-a.jsonl" || init.Hostname != "HOST-A" || init.ScanID != "scan-a" {
		t.Fatalf("identity = %q %q %q", init.FileName, init.Hostname, init.ScanID)
	}
	if init.System.Platform["name"] != "macOS" || init.System.Memory != 25769803776 || len(init.System.Interfaces) != 1 {
		t.Fatalf("system = %+v", init.System)
	}
	if init.Scan.User != "root" || init.Scan.Elevated == nil || !*init.Scan.Elevated || len(init.Scan.ActiveModules) != 1 {
		t.Fatalf("scan = %+v", init.Scan)
	}
	// The values of secret arguments and the license hash are not shown.
	wantArguments := []string{"--path", "/data", "--portal-api-key", "(not shown)", "--token=(not shown)", "--soft"}
	if strings.Join(init.Scan.Arguments, " ") != strings.Join(wantArguments, " ") {
		t.Fatalf("arguments = %q, want %q", init.Scan.Arguments, wantArguments)
	}
	if _, shown := init.Scan.License["hash"]; shown || init.Scan.License["owner"] != "Lab" {
		t.Fatalf("license = %v", init.Scan.License)
	}
	if strings.Contains(response.Body.String(), "s3cret") || strings.Contains(response.Body.String(), "4e20") {
		t.Fatalf("answer holds a secret: %s", response.Body.String())
	}
	if init.DisabledComponents.Reason == "" || len(init.DisabledComponents.Modules) != 1 {
		t.Fatalf("disabled components = %+v", init.DisabledComponents)
	}
	var messages []string
	for _, message := range init.Messages {
		messages = append(messages, message.Level+" "+message.Module+": "+message.Message)
	}
	want := []string{
		"Info Startup: Thor Version: 11.0.0",
		"Warning Startup: THOR should be started with Full Disk Access",
		"Info Init: Loaded IOCs from custom IOC file",
	}
	if strings.Join(messages, "|") != strings.Join(want, "|") {
		t.Fatalf("messages = %q, want %q", messages, want)
	}
	if string(init.Messages[2].Fields) != `{"file":"/opt/thor/custom-signatures/iocs/c2.txt","type":"domain"}` || init.Messages[0].Fields != nil {
		t.Fatalf("message fields = %s / %s", init.Messages[2].Fields, init.Messages[0].Fields)
	}
}
