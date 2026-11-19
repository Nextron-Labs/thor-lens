package importer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The records below are the same finding as THOR writes it in each JSON log
// version. v1 holds the file and its reasons as numbered top-level fields.
const (
	jsonLogV1Finding = `{"time":"2026-03-28T00:46:39Z","hostname":"HOST1","level":"Notice","module":"Filescan","message":"Suspicious file found","scanid":"S-1","score":40,"file":"/tmp/stub-server","md5":"2bbed03bb944addae94cdfe130d11acb","modified":"2026-02-25T20:03:04Z","reason_1":"YARA rule SUSP_LNX_Exe_In_Tmp_May21","subscore_1":40,"reasons_count":1,"log_version":"v1.0.0"}`
	jsonLogV2Finding = `{"time":"2026-03-28T00:46:39Z","hostname":"HOST1","level":"Notice","module":"Filescan","message":"Suspicious file found","scanid":"S-1","score":40,"file":{"path":"/tmp/stub-server","md5":"2bbed03bb944addae94cdfe130d11acb","modified":"2026-02-25T20:03:04Z"},"reasons":[{"name":"YARA rule SUSP_LNX_Exe_In_Tmp_May21","score":40}],"log_version":"v2.0.0"}`
	jsonLogV3Finding = `{"type":"THOR finding","meta":{"time":"2026-03-28T00:46:39Z","level":"Notice","module":"Filescan","scan_id":"S-1","hostname":"HOST1"},"message":"Suspicious file found","subject":{"type":"file","path":"/tmp/stub-server","modified":"2026-02-25T20:03:04Z"},"score":40,"reasons":[],"log_version":"v3.0.0"}`
	// THOR 10 names the version of every v2 record, so a flat record without
	// log_version is read as v1.
	jsonLogUnversionedMessage = `{"time":"2026-03-28T00:45:12Z","hostname":"HOST1","level":"Info","module":"Startup","message":"Thor Version: 10.6.0","scanid":"S-1"}`
)

func TestDetectFormatRejectsJSONLogV1(t *testing.T) {
	for _, test := range []struct {
		name    string
		content string
		want    LogFormat
		wantErr error
	}{
		{"v1 by log_version", jsonLogV1Finding + "\n", FormatUnknown, ErrUnsupportedJSONLogV1},
		{"v1 with another patch version", strings.Replace(jsonLogV1Finding, "v1.0.0", "V1.2.3", 1) + "\n", FormatUnknown, ErrUnsupportedJSONLogV1},
		{"flat record without log_version", jsonLogUnversionedMessage + "\n", FormatUnknown, ErrUnsupportedJSONLogV1},
		{"v1 after blank and unreadable lines", "\n{\"broken\":\n" + jsonLogV1Finding + "\n", FormatUnknown, ErrUnsupportedJSONLogV1},
		{"v2", jsonLogV2Finding + "\n", FormatThorLog, nil},
		{"v3", jsonLogV3Finding + "\n", FormatThorLog, nil},
		{"legacy audit trail without log_version", auditTrailLine + "\n", FormatAuditTrail, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := DetectFormat(writeLogFile(t, "input.json", test.content))
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("DetectFormat() error = %v, want %v", err, test.wantErr)
			}
			if got != test.want {
				t.Fatalf("DetectFormat() = %s, want %s", got, test.want)
			}
		})
	}
}

// A v1 file fails the import by name and publishes no case, also when a
// supported file is imported with it.
func TestRunRejectsJSONLogV1File(t *testing.T) {
	for _, withValid := range []bool{false, true} {
		caseDir := filepath.Join(t.TempDir(), "case")
		v1Path := writeLogFile(t, "host_thor.json", jsonLogV1Finding+"\n")
		paths := []string{v1Path}
		if withValid {
			paths = append([]string{writeLogFile(t, "valid.jsonl", jsonLogV2Finding+"\n")}, paths...)
		}
		_, err := Run(Config{
			LogPaths: paths, CaseName: "json-v1", CaseDir: caseDir,
			EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
		})
		if !errors.Is(err, ErrUnsupportedJSONLogV1) || !strings.Contains(err.Error(), v1Path) {
			t.Fatalf("Run() error = %v, want ErrUnsupportedJSONLogV1 for %s", err, v1Path)
		}
		if !strings.Contains(err.Error(), "--jsonv2") {
			t.Fatalf("Run() error = %v, want it to name --jsonv2", err)
		}
		if _, statErr := os.Stat(caseDir); !os.IsNotExist(statErr) {
			t.Fatalf("failed import published a case: %v", statErr)
		}
	}
}

// A v1 record between the records of a supported version does not fail the
// import. It is preserved as an unparsed record with a diagnostic.
func TestRunPreservesJSONLogV1RecordBetweenV2Records(t *testing.T) {
	caseDir := filepath.Join(t.TempDir(), "case")
	logPath := writeLogFile(t, "mixed.json", jsonLogV2Finding+"\n"+jsonLogV1Finding+"\n"+jsonLogUnversionedMessage+"\n")
	result, err := Run(Config{
		LogPaths: []string{logPath}, CaseName: "mixed", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.NormalizedLines != 1 || result.FallbackLines != 2 {
		t.Fatalf("line accounting normalized=%d fallback=%d, want 1 and 2", result.NormalizedLines, result.FallbackLines)
	}
	if result.Diagnostics != 2 {
		t.Fatalf("Diagnostics = %d, want 2", result.Diagnostics)
	}
}

func TestProcessThorLogLineRejectsJSONLogV1(t *testing.T) {
	for name, line := range map[string]string{"v1": jsonLogV1Finding, "no log_version": jsonLogUnversionedMessage} {
		_, _, err := processThorLogLineDetailed("case-a", line, nil)
		if !errors.Is(err, errUnsupportedRecordSchema) || !strings.Contains(err.Error(), "v1") {
			t.Fatalf("%s: processThorLogLineDetailed() error = %v, want an unsupported v1 record", name, err)
		}
	}
	for name, line := range map[string]string{"v2": jsonLogV2Finding, "v3": jsonLogV3Finding} {
		if events, _, err := processThorLogLineDetailed("case-a", line, nil); err != nil || len(events) == 0 {
			t.Fatalf("%s: processThorLogLineDetailed() = %d events, error %v", name, len(events), err)
		}
	}
}
