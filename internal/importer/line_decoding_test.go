package importer

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// These tests pin what a line's JSON decoding produces wherever the importer
// skips or defers a decode: the entity of a JSON log record, the origin
// references of its context, the audit identity and the scan evidence.

const entityTestMeta = `"meta":{"time":"2026-08-22T10:41:34Z","hostname":"HOST1","level":"Info","module":"Filescan","scan_id":"scan-1"}`

func TestThorLogEntityPrecedence(t *testing.T) {
	flat := func(fields string) string {
		return `{"log_version":"2","time":"2026-01-08T14:05:07Z","module":"FileCheck","message":"line message"` + fields + `}`
	}
	assessment := func(subject, fields string) string {
		return `{"log_version":"v3.0.0","type":"THOR assessment",` + entityTestMeta + `,"message":"assessment message","score":0,"subject":` + subject + fields + `}`
	}
	eventlogReasons := `,"reasons":[{"summary":"Sigma rule Suspicious Process","signature":{"score":70},"matched":[{"data":{"data":"\\cmd.exe","encoding":"plain"},"field":"/entry/NewProcessName"}]}]`
	tests := []struct {
		name string
		line string
		want string
	}{
		{"file path first", flat(`,"file":{"path":"/line/file"},"image":{"path":"/line/image"},"command":"cmd","process_name":"proc","path":"/line/path"`), "/line/file"},
		{"image path", flat(`,"image":{"path":"/line/image"},"command":"cmd","process_name":"proc","path":"/line/path"`), "/line/image"},
		{"command", flat(`,"command":"cmd --run","process_name":"proc","path":"/line/path"`), "cmd --run"},
		{"process name", flat(`,"process_name":"proc","path":"/line/path"`), "proc"},
		{"flat path", flat(`,"path":"/line/path"`), "/line/path"},
		{"empty and mistyped values fall through", flat(`,"file":{"path":""},"image":"text","command":7,"process_name":"","path":"/line/path"`), "/line/path"},
		{"line subject fields", flat(`,"subject":{"name":7,"user":"alice","service":"svc"}`), "alice"},
		{"message last", flat(`,"fields":{"path":"/nested"}`), "line message"},
		{"subject handler before line fields", assessment(`{"type":"file","path":"C:\\subject.exe"}`, `,"file":{"path":"/line/file"}`), `C:\subject.exe`},
		{"line fields when the handler finds none", assessment(`{"type":"file","size":10}`, `,"image":{"path":"/line/image"}`), "/line/image"},
		{"subject fields when the handler finds none", assessment(`{"type":"unknown kind","user":"alice"}`, ``), "alice"},
		{"message when nothing names the subject", assessment(`{"type":"file","size":10}`, ``), "assessment message"},
		{"reason-aware handler", assessment(`{"type":"eventlog entry","entry":{"Computer":"HOST-1","EventID":"4688"}}`, eventlogReasons+`,"path":"/line/path"`), `Sigma rule Suspicious Process · \cmd.exe`},
		{"reason-aware handler without reasons", assessment(`{"type":"registry value","key":"HKCU\\Run","value":"x"}`, `,"path":"/line/path"`), `HKCU\Run = x`},
		{"null subject", assessment(`null`, `,"path":"/line/path"`), "/line/path"},
		{"message record", `{"log_version":"v3.0.0","type":"THOR message",` + entityTestMeta + `,"message":"Scan started","fields":{"path":"/nested"}}`, "Scan started"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			events, err := processThorLogLine("case-a", test.line)
			if err != nil {
				t.Fatalf("processThorLogLine() error = %v", err)
			}
			if got := events[0].Entity; got != test.want {
				t.Fatalf("Entity = %q, want %q", got, test.want)
			}
		})
	}
}

func TestStandardV3OriginReferences(t *testing.T) {
	origin := `"relations":[{"relation_type":"derived from","relation_name":"parent"},{"relation_type":"derived from","relation_name":"origin"}]`
	parent := `"relations":[{"relation_type":"derived from","relation_name":"parent"}]`
	tests := []struct {
		name    string
		context string
		want    string
	}{
		{"absent", ``, ``},
		{"null", `null`, ``},
		{"not a list", `{"object":{"type":"file","path":"C:\\a"},` + origin + `}`, ``},
		{"no origin relation", `[{"object":{"type":"file","path":"C:\\a"},` + parent + `}]`, ``},
		{"origin of a file", `[{"object":{"type":"file","path":"C:\\a"},` + origin + `}]`, `[{"target_id":"File:C:\\a","relation_name":"origin","relation_type":"derived from"}]`},
		{"name, case and space of the relation", `[{"object":{"type":"registry value","key":"HKLM\\Run","name":"x"},"relations":[{"relation_name":" Origin "}]}]`, `[{"target_id":"registry value:x","relation_name":"origin"}]`},
		{"identity without a type", `[{"object":{"pipe":"\\\\.\\pipe\\p"},` + origin + `}]`, `[{"target_id":"\\\\.\\pipe\\p","relation_name":"origin","relation_type":"derived from"}]`},
		{"origin object without identity", `[{"object":{"type":"file","size":3},` + origin + `}]`, ``},
		{"origin object that is not an object", `[{"object":"C:\\a",` + origin + `}]`, ``},
		{"repeated origin relation", `[{"object":{"type":"file","path":"C:\\a"},"relations":[{"relation_name":"origin"},{"relation_name":"origin"}]}]`, `[{"target_id":"File:C:\\a","relation_name":"origin"}]`},
		{"only the objects with an origin, sorted", `[{"object":{"type":"file","path":"C:\\z"},` + origin + `},{"object":{"type":"file","path":"C:\\m"},` + parent + `},{"object":{"type":"file","path":"C:\\b"},` + origin + `}]`,
			`[{"target_id":"File:C:\\b","relation_name":"origin","relation_type":"derived from"},{"target_id":"File:C:\\z","relation_name":"origin","relation_type":"derived from"}]`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := string(standardV3OriginReferences(json.RawMessage(test.context))); got != test.want {
				t.Fatalf("standardV3OriginReferences() = %s, want %s", got, test.want)
			}
		})
	}
}

func TestAuditIdentityReadsTheDecodedMessageType(t *testing.T) {
	escape := func(line, typeValue string) string {
		return strings.Replace(line, `"type":"THOR audit message"`, `"type":"`+typeValue+`"`, 1)
	}
	var identity auditSourceIdentity
	identity.Observe(escape(auditV3System, `THOR audit \u006dessage`))
	identity.Observe(escape(auditV3Invocation, `\u0054HOR\u0020audit message`))
	if identity.Hostname != "HOST-A" || identity.ScanID != "scan-a" {
		t.Fatalf("identity from escaped message types = %#v", identity)
	}
	// Records are not messages, even when they mention the message type.
	identity.Observe(`{"type":"THOR audit record","id":"x","object":{"type":"file","path":"THOR audit message"},"timestamps":{},"log_version":"v3.0.0","module":"Init","message":"Thor Version: x"}`)
	identity.Observe(escape(auditV3System, `THOR audit messages`))
	if identity.Hostname != "HOST-A" || identity.ScanID != "scan-a" {
		t.Fatalf("identity changed by lines that are not messages = %#v", identity)
	}
	identity.Observe(escape(auditV3Startup, `THOR audit me\u0073sage`))
	if identity != (auditSourceIdentity{}) {
		t.Fatalf("escaped startup message did not reset the identity: %#v", identity)
	}
}

// TestRunKeepsScanEvidenceForEveryLogVersionKeySpelling: encoding/json
// matches object keys to struct fields ignoring case, folds ſ to s and reads
// \u escapes, so each of these records is a v3 record of the scan.
func TestRunKeepsScanEvidenceForEveryLogVersionKeySpelling(t *testing.T) {
	var lines []string
	for _, key := range []string{`log_version`, `LOG_VERSION`, `Log_Version`, `log\u005fversion`, `log_ver\u017fion`, "log_ver\u017fion"} {
		lines = append(lines, strings.Replace(liveTimedAssessment, `"log_version"`, `"`+key+`"`, 1))
	}
	lines = append(lines, flatThorLogLine)
	caseDir := filepath.Join(t.TempDir(), "case")
	path := writeLogFile(t, "keys.jsonl", strings.Join(lines, "\n")+"\n")
	if _, err := Run(Config{LogPaths: []string{path}, CaseName: "keys", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 2}); err != nil {
		t.Fatal(err)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Ingestion == nil || len(meta.Ingestion.Scans) != 1 || meta.Ingestion.Scans[0].Records != 6 {
		t.Fatalf("scan evidence = %#v", meta.Ingestion)
	}
}

// TestRunWritesTheSameCaseAtEveryWorkerCount imports the same audit trail and
// JSON log at one and at eight workers. Only the order of the rows within a
// Parquet file and of the diagnostics may differ.
func TestRunWritesTheSameCaseAtEveryWorkerCount(t *testing.T) {
	edge := []string{
		"not json", `{"id":"broken","object":`, `[1,2]`, ``, `   `,
		flatThorLogLine, strings.Replace(flatThorLogLine, "2026-01-08T14:05:07Z", "not-a-time", 1),
		v3ThorAssessmentLine, liveMessage, liveUntimedAssessment, accountingMultiTimeAssessment,
		auditTrailLine, untimedAuditTrailLine, accountingLogLine, accountingTwoTimestamps,
		auditV3Startup, auditV3System, auditV3Invocation, auditV3Observed, auditV3File,
	}
	dir := t.TempDir()
	audit := writeLogFile(t, "audit.jsonl", strings.Join(append(benchmarkAuditTrailLines(400), edge...), "\n")+"\n")
	standard := writeLogFile(t, "thor.jsonl", strings.Join(append(benchmarkThorLogLines(400), edge...), "\n")+"\n")
	var cases []map[string][]string
	for _, workers := range []int{1, 8} {
		caseDir := filepath.Join(dir, fmt.Sprintf("case-%d", workers))
		if _, err := Run(Config{LogPaths: []string{audit, standard}, CaseName: "workers", CaseDir: caseDir,
			EventsDir: filepath.Join(caseDir, "events"), Workers: workers}); err != nil {
			t.Fatal(err)
		}
		cases = append(cases, importedCaseContent(t, caseDir))
	}
	rows := 0
	for name, content := range cases[0] {
		if strings.HasSuffix(name, ".parquet") {
			rows += len(content)
		}
	}
	if rows < 1600 || len(cases[0][importDiagnosticReportName]) < 10 {
		t.Fatalf("imported %d rows and %d diagnostics", rows, len(cases[0][importDiagnosticReportName]))
	}
	if !reflect.DeepEqual(cases[0], cases[1]) {
		for name, content := range cases[0] {
			if !reflect.DeepEqual(content, cases[1][name]) {
				t.Errorf("%s differs between one and eight workers", name)
			}
		}
		t.Fatalf("case files = %d and %d", len(cases[0]), len(cases[1]))
	}
}

// importedCaseContent returns every file of an imported case by its path in
// the case: the sorted rows of a Parquet file, the sorted lines of the
// diagnostics, and meta.json without the import time.
func importedCaseContent(t *testing.T, caseDir string) map[string][]string {
	t.Helper()
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	content := make(map[string][]string)
	err = filepath.WalkDir(caseDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name, err := filepath.Rel(caseDir, path)
		if err != nil {
			return err
		}
		switch {
		case strings.HasSuffix(name, ".parquet"):
			content[name], err = parquetRows(db, path)
		case name == "meta.json":
			content[name], err = metaWithoutImportTime(path)
		default:
			content[name], err = sortedLines(path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func parquetRows(db *sql.DB, path string) ([]string, error) {
	rows, err := db.Query(`SELECT * FROM read_parquet(?)`, path)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var result []string
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		result = append(result, fmt.Sprintf("%#v", values))
	}
	sort.Strings(result)
	return result, rows.Err()
}

func metaWithoutImportTime(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var meta map[string]any
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, err
	}
	delete(meta, "import_time")
	if ingestion, ok := meta["ingestion"].(map[string]any); ok {
		if finalization, ok := ingestion["finalization"].(map[string]any); ok {
			delete(finalization, "finalized_at")
		}
	}
	encoded, err := json.Marshal(meta)
	return []string{string(encoded)}, err
}

func sortedLines(path string) ([]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var lines []string
	scanner := bufio.NewScanner(file)
	scanner.Buffer(nil, 1<<26)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	sort.Strings(lines)
	return lines, scanner.Err()
}
