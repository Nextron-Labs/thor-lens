package importer

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/types"
)

var updateObjectHandlersGolden = flag.Bool("update-object-handlers-golden", false, "rewrite testdata/object_handlers_golden.jsonl from the current output")

const objectHandlersGoldenFile = "testdata/object_handlers_golden.jsonl"

// objectHandlersGoldenRecord is an audit-trail record whose fields are kept
// as their JSON text.
type objectHandlersGoldenRecord struct {
	name       string
	ID         string          `json:"id"`
	Object     json.RawMessage `json:"object"`
	Timestamps json.RawMessage `json:"timestamps"`
	Reasons    json.RawMessage `json:"reasons"`
	References json.RawMessage `json:"references"`
}

// objectHandlersGoldenObjects are objects of the types the reference library
// has no sample of, log lines of each timestamp grammar, and objects whose
// type key or value is spelled, repeated or typed unusually.
var objectHandlersGoldenObjects = []struct {
	name       string
	object     string
	references string
}{
	{"logged in user", `{"type":"logged in user","name":"analyst","user":"ACME\\analyst"}`, ``},
	{"LSA session", `{"type":"LSA session","domain":"ACME","user":"analyst","session_type":"RemoteInteractive","logon_time":"2026-01-08T14:05:07Z"}`, ``},
	{"WMI element", `{"type":"WMI element","event_filter_name":"SCM Event Log Filter","event_consumer_name":"SCM Event Log Consumer","key":"Binding 0"}`, ``},
	{"hotfix summary", `{"type":"hotfix summary","hotfix_id":"KB5034441","last_hotfix":"2025-12-10T00:00:00Z"}`, ``},
	{"USN entry", `{"type":"USN entry","event_time":"2026-08-03T11:09:20.5158635+02:00","filename":"FailoverCluster.cat","reasons":["CLOSE","FILE_DELETE"]}`, ``},
	{"prefetch info", `{"type":"prefetch info","executable":{"type":"file","path":"C:\\PROGRAM FILES\\7-ZIP\\7ZG.EXE","file_times":{"modified":"2025-03-01T04:13:25Z"}},"execution_count":2,"execution_times":["2025-03-03T04:13:25-08:00","2025-03-04T04:13:25Z"]}`, ``},
	{"DNS cache entry", `{"type":"DNS cache entry","host":"ts-frontend.trafficmanager.net","ip":"72.145.35.144"}`, ``},
	{"MFT entry", `{"type":"MFT entry","path":"C:\\$AttrDef","filename":"$AttrDef","modified":"2026-01-01T00:00:00Z","created":"2025-01-01T00:00:00Z"}`, ``},
	{"system information", `{"type":"system information","hostname":"golden","platform":{"type":"Windows platform information","installed_on":"2026-04-27T14:53:30Z"}}`, ``},
	{"Windows service with image times", `{"type":"Windows service","key_name":"UpdaterSvc","service_name":"Updater Service","image":{"path":"C:\\Updater\\updater.exe","file_times":{"modified":"2025-05-01T10:00:00Z","created":"0001-01-01T00:00:00Z"}},"modified":"2026-02-01T10:00:00Z"}`, ``},
	{"eventlog entry with native time", `{"type":"eventlog entry","time":"2026-08-03T20:52:12Z","entry":{"Provider_Name":"Microsoft-Windows-Security-Auditing","EventID":"4688","TimeCreated_SystemTime":"2026-08-03T18:52:12.751214504Z","Computer":"HOST-1","CommandLine":"cmd.exe /c whoami"}}`, ``},
	{"log line AnyDesk", `{"type":"log line","line_index":1,"line":"   info 2026-08-03 18:54:22.141  installer   3596   8596  main - Command Line params"}`, `[{"target_id":"File:C:\\ProgramData\\AnyDesk\\ad_svc.trace","relation_name":"origin","relation_type":"derived from"}]`},
	{"log line Apache", `{"type":"log line","line_index":2,"line":"127.0.0.1 - - [03/Aug/2026:20:48:41 +0200] \"GET / HTTP/1.1\" 200 12"}`, `[{"target_id":"File:C:\\xampp\\apache\\logs\\access.log","relation_name":"origin","relation_type":"derived from"}]`},
	{"log line Defender", `{"type":"log line","line_index":3,"line":"2026-08-03T19:09:19.509 DETECTION_ADD#2 HackTool:Win32/Test"}`, `[{"target_id":"File:C:\\ProgramData\\Microsoft\\Windows Defender\\Support\\MPLog-20260720-182805.log","relation_name":"origin","relation_type":"derived from"}]`},
	{"log line local time in a gap", `{"type":"log line","line_index":4,"line":"2026-03-29 02:30:00, Info CBS Starting"}`, ``},
	{"log line object time", `{"type":"log line","line_index":5,"time":"2026-08-03T19:00:00Z","line":"no time here"}`, ``},
	{"log line untimed", `{"type":"log line","line_index":6,"line":"IOC published 2026-08-03 18:54:22.141"}`, ``},
	{"type key title case", `{"Type":"file","path":"C:\\Tools\\title.exe"}`, ``},
	{"type key upper case", `{"TYPE":"process","name":"upper.exe","command":"upper.exe /x"}`, ``},
	{"type key escaped", `{"\u0074ype":"file","path":"C:\\Tools\\escaped.exe"}`, ``},
	{"type key two spellings", `{"type":"file","Type":"process","name":"two.exe","path":"C:\\Tools\\two.exe"}`, ``},
	{"type key two spellings reversed", `{"Type":"process","type":"file","name":"two.exe","path":"C:\\Tools\\two.exe"}`, ``},
	{"type key repeated", `{"type":"process","path":"C:\\Tools\\repeated.exe","type":"file"}`, ``},
	{"type key repeated after a number", `{"type":5,"path":"C:\\Tools\\number.exe","type":"file"}`, ``},
	{"type key repeated with a number", `{"type":"file","path":"C:\\Tools\\number.exe","type":5}`, ``},
	{"type key repeated with null", `{"type":"file","path":"C:\\Tools\\null.exe","type":null}`, ``},
	{"type key repeated after null", `{"type":null,"path":"C:\\Tools\\null.exe","type":"file"}`, ``},
	{"type value escaped", `{"type":"fi\u006ce","path":"C:\\Tools\\value.exe"}`, ``},
	{"type value with a nested type", `{"type":"file","path":"C:\\Tools\\nested.exe","permissions":{"type":5},"note":"\"type\": 5"}`, ``},
	{"type value number", `{"type":5,"path":"C:\\Tools\\number.exe"}`, ``},
	{"type value boolean", `{"type":true,"path":"C:\\Tools\\bool.exe"}`, ``},
	{"type value array", `{"type":["file"],"path":"C:\\Tools\\array.exe"}`, ``},
	{"type value object", `{"type":{"name":"file"},"path":"C:\\Tools\\object.exe"}`, ``},
	{"type value null", `{"type":null,"path":"C:\\Tools\\null.exe"}`, ``},
	{"type value empty", `{"type":"","path":"C:\\Tools\\empty.exe"}`, ``},
	{"type value non-ASCII", `{"type":"Fïle","path":"C:\\Tools\\unicode.exe"}`, ``},
	{"type missing", `{"path":"C:\\Tools\\missing.exe","name":"missing"}`, ``},
	{"object array", `[{"type":"file","path":"C:\\Tools\\array.exe"}]`, ``},
	{"object string", `"file"`, ``},
	{"object number", `5`, ``},
	{"object empty", `{}`, ``},
}

// TestObjectHandlersMatchGoldenOutput pins what an import derives from the
// object of a record: the object type, title and entity, the record kind,
// the observation time, the diagnostic and, per event, the time kind, time,
// time basis and event ID. Every reference library sample and every object of
// objectHandlersGoldenObjects is parsed as a legacy audit-trail record, as a
// v3 audit record with only OBSERVED, and as the subject of a JSON log v3
// assessment. Rewrite the file with
// -update-object-handlers-golden only for an intended output change.
func TestObjectHandlersMatchGoldenOutput(t *testing.T) {
	records := objectHandlersGoldenSamples(t)
	for index, object := range objectHandlersGoldenObjects {
		references := object.references
		if references == "" {
			references = "null"
		}
		records = append(records, objectHandlersGoldenRecord{
			name:       object.name,
			ID:         fmt.Sprintf("golden-%02d", index),
			Object:     json.RawMessage(object.object),
			Timestamps: json.RawMessage(`{"CREATED":"2026-01-08T14:05:07Z","OBSERVED":"2026-10-04T08:43:49.88458813Z"}`),
			Reasons:    json.RawMessage(`[{"summary":"Golden rule","signature":{"score":60},"matched":[{"data":"Tools","field":"/path"}]}]`),
			References: json.RawMessage(references),
		})
	}

	run := &importRun{
		cfg:      Config{CaseName: "golden"},
		registry: types.NewRegistryWithLogLocation(time.FixedZone("Test+02", 2*60*60)),
	}
	var got bytes.Buffer
	lineNum := int64(0)
	for _, record := range records {
		for _, form := range objectHandlersGoldenForms(record) {
			lineNum++
			parsed := run.parseLine(inputFile{format: form.format}, lineWork{lineNum: lineNum, line: form.line, sourceFile: "golden.jsonl"})
			got.Write(objectHandlersGoldenLine(t, record.name+" "+form.name, parsed))
			got.WriteByte('\n')
		}
	}

	if *updateObjectHandlersGolden {
		if err := os.MkdirAll(filepath.Dir(objectHandlersGoldenFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(objectHandlersGoldenFile, got.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(objectHandlersGoldenFile)
	if err != nil {
		t.Fatalf("read %s (rewrite it with -update-object-handlers-golden): %v", objectHandlersGoldenFile, err)
	}
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	if bytes.Equal(got.Bytes(), want) {
		return
	}
	gotLines := strings.Split(got.String(), "\n")
	wantLines := strings.Split(string(want), "\n")
	reported := 0
	for i := 0; i < len(gotLines) || i < len(wantLines); i++ {
		var gotLine, wantLine string
		if i < len(gotLines) {
			gotLine = gotLines[i]
		}
		if i < len(wantLines) {
			wantLine = wantLines[i]
		}
		if gotLine != wantLine {
			t.Errorf("line %d differs from %s\nwant %s\ngot  %s", i+1, objectHandlersGoldenFile, wantLine, gotLine)
			if reported++; reported == 10 {
				t.Fatalf("more differences left out (%d lines want, %d got)", len(wantLines), len(gotLines))
			}
		}
	}
}

func objectHandlersGoldenSamples(t *testing.T) []objectHandlersGoldenRecord {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("..", "..", "references", "reference-library", "samples", "*.jsonl"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("find reference library samples: %v (%d files)", err, len(paths))
	}
	sort.Strings(paths)
	var records []objectHandlersGoldenRecord
	for _, path := range paths {
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 1<<20), 64<<20)
		for line := 1; scanner.Scan(); line++ {
			var record objectHandlersGoldenRecord
			if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
				t.Fatalf("%s:%d: %v", path, line, err)
			}
			record.name = fmt.Sprintf("sample %s:%d", filepath.Base(path), line)
			records = append(records, record)
		}
		if err := scanner.Err(); err != nil {
			t.Fatal(err)
		}
		file.Close()
	}
	return records
}

type objectHandlersGoldenForm struct {
	name   string
	format LogFormat
	line   string
}

// objectHandlersGoldenForms writes record as a legacy audit-trail record, as
// a v3 audit record with only OBSERVED, which reads the object's schema
// timestamps, and as the subject of a JSON log v3 assessment whose context
// holds the origin of the record's references.
func objectHandlersGoldenForms(record objectHandlersGoldenRecord) []objectHandlersGoldenForm {
	text := func(raw json.RawMessage) string {
		if len(raw) == 0 {
			return "null"
		}
		return string(raw)
	}
	id, _ := json.Marshal(record.ID)
	fields := `"id":` + string(id) + `,"object":` + text(record.Object)
	rest := `,"reasons":` + text(record.Reasons) + `,"references":` + text(record.References)
	return []objectHandlersGoldenForm{
		{"legacy", FormatAuditTrail, `{` + fields + `,"timestamps":` + text(record.Timestamps) + rest + `}`},
		{"v3 observed", FormatAuditTrail, `{"type":"THOR audit record",` + fields + `,"timestamps":{"OBSERVED":"2026-10-04T08:43:49.88458813Z"}` + rest + `,"log_version":"v3.0.0"}`},
		{"assessment", FormatThorLog, `{"type":"THOR assessment","meta":{"time":"2026-10-04T08:43:49.88458813Z","level":"Warning","module":"Golden","scan_id":"S-golden","hostname":"GOLDEN"},` +
			`"message":"golden assessment","score":50,"subject":` + text(record.Object) + `,"reasons":` + text(record.Reasons) +
			`,"context":` + objectHandlersGoldenContext(record.References) + `,"log_version":"v3.0.0"}`},
	}
}

// objectHandlersGoldenContext returns a v3 context with a file object for
// each origin of references.
func objectHandlersGoldenContext(references json.RawMessage) string {
	var values []struct {
		TargetID     string `json:"target_id"`
		RelationName string `json:"relation_name"`
	}
	if json.Unmarshal(references, &values) != nil {
		return "null"
	}
	var context []string
	for _, reference := range values {
		path, ok := strings.CutPrefix(reference.TargetID, "File:")
		if !ok || reference.RelationName != "origin" {
			continue
		}
		object, _ := json.Marshal(map[string]string{"type": "file", "path": path})
		context = append(context, `{"object":`+string(object)+`,"relations":[{"relation_type":"derived from","relation_name":"origin","unique":true}]}`)
	}
	if len(context) == 0 {
		return "null"
	}
	return "[" + strings.Join(context, ",") + "]"
}

// objectHandlersGoldenLine writes what parsing one line derived. The events
// of a record share their object type, title, entity, record kind and
// observation time.
func objectHandlersGoldenLine(t *testing.T, name string, parsed parsedLine) []byte {
	t.Helper()
	line := struct {
		Input      string   `json:"input"`
		ObjectType string   `json:"object_type"`
		Title      string   `json:"title"`
		Entity     string   `json:"entity"`
		RecordKind string   `json:"record_kind,omitempty"`
		ObservedAt string   `json:"observed_at,omitempty"`
		Diagnostic string   `json:"diagnostic,omitempty"`
		Events     []string `json:"events"`
	}{Input: name}
	if parsed.diagnostic != nil {
		line.Diagnostic = parsed.diagnostic.kind + ": " + parsed.diagnostic.message
	}
	for index, event := range parsed.events {
		observed := ""
		if event.ObservedAt != nil {
			observed = event.ObservedAt.UTC().Format(time.RFC3339Nano)
		}
		if index == 0 {
			line.ObjectType, line.Title, line.Entity, line.RecordKind, line.ObservedAt = event.ObjectType, event.Title, event.Entity, event.RecordKind, observed
		} else if event.ObjectType != line.ObjectType || event.Title != line.Title || event.Entity != line.Entity ||
			event.RecordKind != line.RecordKind || observed != line.ObservedAt {
			t.Fatalf("%s: events of one record differ: %+v", name, parsed.events)
		}
		line.Events = append(line.Events, fmt.Sprintf("%s %s %s %s",
			event.TimeKind, event.Ts.UTC().Format(time.RFC3339Nano), event.TimeBasis, event.EventID))
	}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(line); err != nil {
		t.Fatal(err)
	}
	return bytes.TrimSuffix(encoded.Bytes(), []byte("\n"))
}
