package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestCaseSystemInfoReadsImportedInitWithoutActivatingCase(t *testing.T) {
	host, handler := newSetupTestHost(t)
	caseDir := filepath.Join(host.casesDir, "host-case")
	logPath := filepath.Join(t.TempDir(), "audit.jsonl")
	input := strings.Join([]string{
		`{"type":"THOR audit message","time":"2026-10-04T08:43:49Z","module":"Startup","message":"Thor Version: 11"}`,
		`{"type":"THOR audit message","time":"2026-10-04T08:43:50.123456789Z","module":"Init","message":"System Information","fields":{"object":{"type":"system information","hostname":"HOST-A","domain":"example.test","platform":{"name":"Ubuntu","arch":"x86_64"},"cpu_count":4,"memory":8121950208,"uptime":13226163000000000,"timezone":"UTC","language":"en_US","system_type":"Server","interfaces":[{"name":"eth0","ip_address":"192.0.2.10"}],"mount_points":[{"fs_type":"ext4","source":"/dev/sda1","target":"/","class":"local"}]}}}`,
		`{"type":"THOR audit message","time":"2026-10-04T08:43:51Z","module":"Init","message":"Invocation","fields":{"object":{"type":"THOR invocation information","scan_id":"scan-a","versions":{"thor":"11.0.0","signatures":"test-signatures"},"user":"root","elevated":true,"active_modules":["Filescan"],"active_features":["AuditTrail"],"threads":3,"cpu_limit":70,"file_size_limit":67108864,"timeout":604800000000000,"license":{"owner":"private-license"},"arguments":["private-argument"],"thor_dir":"private-path"}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(logPath, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Run(importer.Config{LogPaths: []string{logPath}, CaseName: "host-case", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1}); err != nil {
		t.Fatal(err)
	}

	response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/cases/host-case/system-info", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", response.Code, response.Body.String())
	}
	var details caseSystemInfo
	decodeSetupResponse(t, response, &details)
	if details.Hostname != "HOST-A" || details.ObservedAt == nil || details.ObservedAt.Format(time.RFC3339Nano) != "2026-10-04T08:43:50.123456789Z" ||
		details.System == nil || details.System.Platform["name"] != "Ubuntu" || details.System.CPUCount == nil || *details.System.CPUCount != 4 ||
		details.System.Memory == nil || *details.System.Memory != 8121950208 || details.System.Uptime == nil || *details.System.Uptime != 13226163000000000 ||
		len(details.System.Interfaces) != 1 || details.System.Interfaces[0].IPAddress != "192.0.2.10" ||
		len(details.System.MountPoints) != 1 || details.System.MountPoints[0].Target != "/" {
		t.Fatalf("unexpected system details: %+v; body=%s", details, response.Body.String())
	}
	if details.Scan == nil || details.Scan.ScanID != "scan-a" || details.Scan.Versions["thor"] != "11.0.0" ||
		details.Scan.Elevated == nil || !*details.Scan.Elevated || details.Scan.Timeout == nil || *details.Scan.Timeout != 604800000000000 ||
		len(details.Scan.ActiveModules) != 1 || details.Scan.ActiveModules[0] != "Filescan" {
		t.Fatalf("unexpected scan details: %+v", details.Scan)
	}
	for _, private := range []string{"private-license", "private-argument", "private-path", `"license"`, `"arguments"`, `"raw_record"`} {
		if strings.Contains(response.Body.String(), private) {
			t.Fatalf("overview leaked %q", private)
		}
	}
	if host.runtime != nil || host.appState().Mode != "setup" {
		t.Fatal("reading system information activated the case")
	}
	if _, err := os.Stat(filepath.Join(caseDir, "annotations.db")); !os.IsNotExist(err) {
		t.Fatalf("reading details created annotations: %v", err)
	}
	list := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/cases", nil))
	if !strings.Contains(list.Body.String(), `"hostnames":["HOST-A"]`) {
		t.Fatalf("case list omitted hostname: %s", list.Body.String())
	}

	otherDir := writeCaseSystemInfoFixture(t, host, "active-case", []string{"OTHER"}, []timeline.Event{caseInfoEvent("file", "OTHER", "file", `{}`, 1)})
	if err := host.activateCase(otherDir); err != nil {
		t.Fatal(err)
	}
	active := host.runtime
	response = serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/cases/host-case/system-info", nil))
	if response.Code != http.StatusOK || host.runtime != active || host.appState().ActiveCase.Name != "active-case" {
		t.Fatalf("reading details affected active case: status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestCaseSystemInfoMissingInitAndHostGuards(t *testing.T) {
	for _, test := range []struct {
		name      string
		hostnames []string
		events    []timeline.Event
		status    int
	}{
		{"legacy", []string{"HOST-A"}, []timeline.Event{caseInfoEvent("file", "", "file", `{}`, 1)}, http.StatusOK},
		{"case-normalization", []string{" HOST-A ", "host-a", ""}, []timeline.Event{caseInfoEvent("file", "HOST-A", "file", `{}`, 1)}, http.StatusOK},
		{"whitespace-host", []string{"HOST-A"}, []timeline.Event{caseInfoEvent("a", "HOST-A\u2028", "file", `{}`, 1), caseInfoEvent("b", "\t", "file", `{}`, 2)}, http.StatusOK},
		{"unknown-host", nil, []timeline.Event{caseInfoEvent("file", "", "file", `{}`, 1)}, http.StatusConflict},
		{"multi-host", []string{"HOST-A", "HOST-B"}, []timeline.Event{caseInfoEvent("file", "HOST-A", "file", `{}`, 1)}, http.StatusConflict},
		{"stale-metadata", []string{"HOST-A"}, []timeline.Event{caseInfoEvent("a", "HOST-A", "file", `{}`, 1), caseInfoEvent("b", "HOST-B", "file", `{}`, 2)}, http.StatusConflict},
		{"conflicting-init", []string{"HOST-A"}, []timeline.Event{caseInfoEvent("init", "HOST-A", "system information", `{"hostname":"HOST-B"}`, 1)}, http.StatusConflict},
	} {
		t.Run(test.name, func(t *testing.T) {
			host, handler := newSetupTestHost(t)
			writeCaseSystemInfoFixture(t, host, "example", test.hostnames, test.events)
			response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/cases/example/system-info", nil))
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d; body=%s", response.Code, test.status, response.Body.String())
			}
			if test.status == http.StatusOK {
				var details caseSystemInfo
				decodeSetupResponse(t, response, &details)
				if details.System != nil || details.Scan != nil || !strings.EqualFold(details.Hostname, "HOST-A") {
					t.Fatalf("legacy case must have no invented details: %+v", details)
				}
			}
		})
	}
}

func TestCaseSystemInfoRejectsHostilePaths(t *testing.T) {
	host, handler := newSetupTestHost(t)
	for _, name := range []string{"../outside", `nested\case`, ".hidden"} {
		response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/cases/"+url.PathEscape(name)+"/system-info", nil))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("path %q status = %d; body=%s", name, response.Code, response.Body.String())
		}
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(host.casesDir, "linked")); err != nil {
		t.Fatal(err)
	}
	response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/cases/linked/system-info", nil))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("symlink status = %d; body=%s", response.Code, response.Body.String())
	}
	response = serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/cases/missing/system-info", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing case status = %d", response.Code)
	}
}

func TestCaseInitSelectsLatestSnapshotAndDoesNotMixRuns(t *testing.T) {
	first := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	latest := first.Add(24 * time.Hour)
	record := func(kind, source string, line int64, observed *time.Time, raw string) storage.CaseInitRecord {
		return storage.CaseInitRecord{ObjectType: kind, Module: "Init", SourceFile: source, SourceLine: line, ObservedAt: observed, RawObject: raw}
	}
	base := []storage.CaseInitRecord{
		record("system information", "a", 3, &first, `{"hostname":"HOST-A","platform":{"name":"old"}}`),
		record("THOR invocation information", "a", 5, &first, `{"scan_id":"old-scan"}`),
		record("system information", "b", 3, &latest, `{"hostname":"HOST-A","platform":{"name":"new"}}`),
	}
	for _, test := range []struct {
		name string
		tail []storage.CaseInitRecord
		scan string
	}{
		{"matching-invocation", []storage.CaseInitRecord{record("THOR invocation information", "b", 5, &latest, `{"scan_id":"new-scan"}`)}, "new-scan"},
		{"missing-invocation", nil, ""},
		{"another-source", []storage.CaseInitRecord{record("THOR invocation information", "c", 5, &latest, `{"scan_id":"unrelated"}`)}, ""},
		{"next-run", []storage.CaseInitRecord{{Module: "Startup", SourceFile: "b", SourceLine: 10}, record("THOR invocation information", "b", 15, &latest, `{"scan_id":"unrelated"}`)}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			details, ok := summarizeCaseInit("HOST-A", append(append([]storage.CaseInitRecord(nil), base...), test.tail...))
			if !ok || details.System == nil || details.System.Platform["name"] != "new" || details.ObservedAt == nil || !details.ObservedAt.Equal(latest) {
				t.Fatalf("latest snapshot = %+v", details)
			}
			if test.scan == "" && details.Scan != nil || test.scan != "" && (details.Scan == nil || details.Scan.ScanID != test.scan) {
				t.Fatalf("scan = %+v, want %q", details.Scan, test.scan)
			}
		})
	}
}

func writeCaseSystemInfoFixture(t *testing.T, host *caseHost, name string, hostnames []string, events []timeline.Event) string {
	t.Helper()
	writeListedCase(t, host.casesDir, name, &timeline.CaseMeta{CaseName: name, Hostnames: hostnames})
	caseDir := filepath.Join(host.casesDir, name)
	writer, err := storage.NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if err := writer.Write(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return caseDir
}

func caseInfoEvent(id, hostname, objectType, rawObject string, line int64) timeline.Event {
	return timeline.Event{EventID: id, ObjectID: id, Hostname: hostname, Module: "Init", ObjectType: objectType,
		RawObject: rawObject, Ts: timeline.UntimedTimestamp(), TsPrecision: timeline.UntimedTsPrecision,
		TimeKind: timeline.UntimedTimeKind, SourceFile: "audit.jsonl", SourceLine: line}
}
