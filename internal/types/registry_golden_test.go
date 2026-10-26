package types

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

var updateHandlerGolden = flag.Bool("update-handler-golden", false, "rewrite testdata/handler_output_golden.jsonl from the current output")

const handlerGoldenFile = "testdata/handler_output_golden.jsonl"

// handlerGoldenTypes are the object types with a registered handler, and one
// without, which the fallback handler reads.
var handlerGoldenTypes = []string{
	"file", "process", "process handle", "process connection", "process start",
	"Windows service", "scheduled task", "registry key", "registry value",
	"eventlog entry", "log line", "autorun entry", "named pipe", "network share",
	"firewall rule", "environment variable", "Windows user", "user profile",
	"logged in user", "LSA session", "web page visit", "web download",
	"jump list entry", "shellbag entry", "AmCache entry", "shim cache entry",
	"shim cache", "shim database entry", "SRUM Resource Usage Entry",
	"PowerShell module analysis cache module entry", "WMI startup command",
	"WMI element", "antivirus exclusion", "hotfix summary", "USN entry",
}

// handlerGoldenFields are the fields that any handler reads, and the objects
// that hold the nested ones. A dot separates the levels of a nested field.
var handlerGoldenFields = []string{
	"path", "name", "pipe", "key", "value", "command", "commands", "url", "filename",
	"mutex", "event", "host", "ip", "type", "file", "file.path", "image", "image.path",
	"target", "target.path", "process", "process.name", "executable", "executable.path",
	"handle_type", "handle_name", "handle", "remote_ip", "remote_port", "local_ip",
	"port", "local_port", "key_name", "service_name", "provider", "event_id", "message",
	"computer", "entry", "entry.Provider_Name", "entry.EventID", "entry.Data_3", "entry.Data",
	"entry.Data_2", "entry.Computer", "entry.TimeCreated_SystemTime", "entry.Payload",
	"entry.Provider_Guid", "entry.EXE_APP_NAME", "entry.EXE_EXE_NAME", "entry.WILDCARD_NAME",
	"entry.NAME", "entry.DATABASE_ID", "time", "line", "launch_string", "protocol", "inbound",
	"local_ports", "remote_ports", "variable", "session_type", "user", "domain", "lsa_session",
	"server", "entries", "last_known_entries", "app_info", "app", "event_filter_name",
	"event_consumer_name", "event_filter", "exclusion", "hotfix_id", "last_hotfix",
	"last_logon_time", "created",
}

// handlerGoldenValues are the JSON values each field takes in turn, by the
// label a case names them with: strings that the handlers format, trim,
// split or parse, and every other JSON kind.
var handlerGoldenValues = [][2]string{
	{"path", `"C:\\Dir\\Sub\\Name.exe"`}, {"empty", `""`}, {"padded", `"  padded value  "`},
	{"directory", `"C:\\Dir\\"`}, {"multiline", `"line one\n\nline two\nline three\nline four"`},
	{"rfc3339", `"2026-08-03T18:52:12.5Z"`}, {"log-offset", `"2026-07-20 11:41:18 +0200 Service started"`},
	{"log-anydesk", `"   info 2026-08-03 18:54:22.141  installer"`},
	{"log-apache", `"127.0.0.1 - - [03/Aug/2026:20:48:41 +0200] \"GET / HTTP/1.1\" 200 1"`},
	{"filetime", `"130960800000000000"`}, {"star", `"*"`}, {"hex", `"0x1F"`}, {"unicode", `"Ünïcödé näme"`},
	{"one", `1`}, {"int", `7`}, {"float", `2.5`}, {"large", `1e21`}, {"true", `true`}, {"false", `false`}, {"null", `null`},
	{"object", `{"path":"C:\\Inner\\inner.dll","name":"inner"}`},
	{"array", `["C:\\First\\first.exe","second"]`}, {"empty-array", `[]`},
}

// handlerGoldenTexts are object texts that are not a JSON object with fields.
var handlerGoldenTexts = []string{`{}`, `[]`, `"text"`, `5`, `null`, ``, `{`}

var handlerGoldenTimestamps = map[string]string{
	"CREATED":    "2026-01-08T14:05:07Z",
	"MODIFIED":   "2026-01-08T14:05:07.1234567Z",
	"EVENT_TIME": "2026-08-03T18:52:12.5Z",
	"BROKEN":     "not a time",
}

var handlerGoldenReasons = []string{
	`null`,
	`[]`,
	`[{"summary":"Rule A","signature":{"score":60},"matched":[{"data":"Name","field":"/path"},{"data":{"data":"C:\\Dir","encoding":"plain"},"field":"/key"},{"data":"4688","field":"/entry/EventID"},{"data":"Sub","field":"/value"}]}]`,
	`[{"summary":"","signature":{"score":90},"matched":[{"data":"padded","field":"/value"}]},{"summary":"Rule B","signature":{"score":10},"matched":[]}]`,
}

var handlerGoldenReferences = []string{
	`null`,
	`[{"target_id":"File:C:\\ProgramData\\AnyDesk\\ad_svc.trace","relation_name":"origin"}]`,
	`[{"target_id":"File:C:\\ProgramData\\Microsoft\\Windows Defender\\Support\\MPLog-20260720-182805.log","relation_name":"origin"}]`,
}

// handlerGoldenOutput is what a handler derives from an object: the title,
// the entity, the entity with each of handlerGoldenReasons, the timestamps
// with handlerGoldenTimestamps, without them, and without them with each of
// handlerGoldenReferences, and ExtractObjectTimestamps, which does not depend
// on the type and is recorded for file objects only.
type handlerGoldenOutput struct {
	Title               string
	Entity              string
	ReasonEntities      []string
	Timestamps          []string
	BareTimestamps      []string
	ReferenceTimestamps [][]string
	ObjectTimestamps    []string
}

// handlerGoldenLine writes one case as a JSON object: its type and name, and
// each output that differs from baseline, or, without one, every output that
// is not null.
func handlerGoldenLine(objectType, name string, output handlerGoldenOutput, baseline *handlerGoldenOutput) []byte {
	fields := func(o handlerGoldenOutput) [][2]interface{} {
		return [][2]interface{}{
			{"title", o.Title}, {"entity", o.Entity}, {"reason_entities", o.ReasonEntities},
			{"timestamps", o.Timestamps}, {"bare_timestamps", o.BareTimestamps},
			{"reference_timestamps", o.ReferenceTimestamps}, {"object_timestamps", o.ObjectTimestamps},
		}
	}
	marshal := func(value interface{}) string {
		var encoded bytes.Buffer
		encoder := json.NewEncoder(&encoded)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(value); err != nil {
			panic(err)
		}
		return strings.TrimSuffix(encoded.String(), "\n")
	}
	parts := []string{`"type":` + marshal(objectType), `"case":` + marshal(name)}
	var baseFields [][2]interface{}
	if baseline != nil {
		baseFields = fields(*baseline)
	}
	for i, field := range fields(output) {
		value := marshal(field[1])
		if baseline == nil && value == "null" || baseline != nil && value == marshal(baseFields[i][1]) {
			continue
		}
		parts = append(parts, marshal(field[0])+":"+value)
	}
	return []byte("{" + strings.Join(parts, ",") + "}")
}

// TestHandlersMatchGoldenOutput pins what every handler derives from objects
// of its type: for each type, the object with the type alone, every object
// text that is not a JSON object, each field of handlerGoldenFields with each
// value of handlerGoldenValues, and, for the fields whose value changes the
// output, each pair of them and all of them together. A case records only
// the outputs that differ from those of the object with the type alone, and
// a case without such outputs is left out, so a change in what any case
// derives still changes the file. The import tests pin the handlers' output
// for the reference library samples. Rewrite the file with
// -update-handler-golden only for an intended output change.
func TestHandlersMatchGoldenOutput(t *testing.T) {
	registry := NewRegistryWithLogLocation(time.FixedZone("Test+02", 2*60*60))
	var got bytes.Buffer
	writeLine := func(line []byte) {
		got.Write(line)
		got.WriteByte('\n')
	}
	for _, objectType := range handlerGoldenTypes {
		handler := registry.Get(objectType)
		withObjectTimestamps := objectType == "file"
		typeOnly := handlerGoldenObject(objectType, nil)
		baseline := handlerGoldenOutputOf(handler, typeOnly, withObjectTimestamps)
		writeLine(handlerGoldenLine(objectType, "type only", baseline, nil))
		record := func(name string, object json.RawMessage) bool {
			output := handlerGoldenOutputOf(handler, object, withObjectTimestamps)
			line := handlerGoldenLine(objectType, name, output, &baseline)
			if bytes.Equal(line, handlerGoldenLine(objectType, name, baseline, &baseline)) {
				return false
			}
			writeLine(line)
			return true
		}

		texts := append([]string{
			string(handlerGoldenObject(strings.ToUpper(objectType), nil)),
			`{"path":"C:\\Dir\\Sub\\Name.exe","name":"Name"}`,
			`{"Type":` + handlerGoldenJSON(objectType) + `,"path":"C:\\Dir\\Sub\\Name.exe"}`,
		}, handlerGoldenTexts...)
		for _, text := range texts {
			record("object "+text, json.RawMessage(text))
		}

		var relevant []string
		for _, field := range handlerGoldenFields {
			changed := false
			for _, value := range handlerGoldenValues {
				object := handlerGoldenObject(objectType, map[string]string{field: value[1]})
				if record(field+"="+value[0], object) && (value[0] == "path" || value[0] == "directory") {
					changed = true
				}
			}
			if changed {
				relevant = append(relevant, field)
			}
		}
		for i, first := range relevant {
			for _, second := range relevant[i+1:] {
				if handlerGoldenNested(first, second) {
					continue
				}
				record(first+"+"+second, handlerGoldenObject(objectType, map[string]string{
					first:  handlerGoldenFieldValue(first),
					second: handlerGoldenFieldValue(second),
				}))
			}
		}
		if len(relevant) > 2 {
			fields := make(map[string]string)
			for _, field := range relevant {
				if !handlerGoldenHasNestedIn(field, relevant) {
					fields[field] = handlerGoldenFieldValue(field)
				}
			}
			record("all relevant", handlerGoldenObject(objectType, fields))
		}
	}

	if *updateHandlerGolden {
		if err := os.MkdirAll(filepath.Dir(handlerGoldenFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(handlerGoldenFile, got.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(handlerGoldenFile)
	if err != nil {
		t.Fatalf("read %s (rewrite it with -update-handler-golden): %v", handlerGoldenFile, err)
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
			t.Errorf("line %d differs from %s\nwant %s\ngot  %s", i+1, handlerGoldenFile, wantLine, gotLine)
			if reported++; reported == 10 {
				t.Fatalf("more differences left out (%d lines want, %d got)", len(wantLines), len(gotLines))
			}
		}
	}
}

func handlerGoldenOutputOf(handler TypeHandler, text json.RawMessage, withObjectTimestamps bool) handlerGoldenOutput {
	object := NewObject(text)
	output := handlerGoldenOutput{
		Title:          handlerTitle(handler, object),
		Entity:         handlerEntity(handler, object),
		Timestamps:     handlerGoldenTimes(handlerTimestamps(handler, object, handlerGoldenCopy(handlerGoldenTimestamps), nil)),
		BareTimestamps: handlerGoldenTimes(handlerTimestamps(handler, object, nil, nil)),
	}
	if withObjectTimestamps {
		output.ObjectTimestamps = handlerGoldenTimes(objectTimestamps(object))
	}
	for _, reasons := range handlerGoldenReasons {
		if entity, ok := handlerReasonEntity(handler, object, json.RawMessage(reasons)); ok {
			output.ReasonEntities = append(output.ReasonEntities, entity)
		}
	}
	if _, ok := handler.(ReferenceAwareTypeHandler); ok {
		for _, references := range handlerGoldenReferences {
			output.ReferenceTimestamps = append(output.ReferenceTimestamps,
				handlerGoldenTimes(handlerTimestamps(handler, object, map[string]string{}, json.RawMessage(references))))
		}
	}
	return output
}

// The handler calls of the golden test, in one place.

func handlerTitle(handler TypeHandler, object *Object) string {
	return handler.ExtractTitle(object)
}

func handlerEntity(handler TypeHandler, object *Object) string {
	return handler.ExtractEntity(object)
}

func handlerReasonEntity(handler TypeHandler, object *Object, reasons json.RawMessage) (string, bool) {
	reasonAware, ok := handler.(ReasonAwareTypeHandler)
	if !ok {
		return "", false
	}
	return reasonAware.ExtractEntityWithReasons(object, reasons), true
}

func handlerTimestamps(handler TypeHandler, object *Object, timestamps map[string]string, references json.RawMessage) []timeline.TimestampCandidate {
	if referenceAware, ok := handler.(ReferenceAwareTypeHandler); ok && references != nil {
		return referenceAware.ExtractTimestampsWithReferences(object, timestamps, references)
	}
	return handler.ExtractTimestamps(object, timestamps)
}

func objectTimestamps(object *Object) []timeline.TimestampCandidate {
	return ExtractObjectTimestamps(object)
}

// handlerGoldenTimes writes candidates in a stable order: handlers return
// the timestamps map's candidates in map order.
func handlerGoldenTimes(candidates []timeline.TimestampCandidate) []string {
	if candidates == nil {
		return nil
	}
	times := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		text := candidate.TimeKind + " " + candidate.Value.UTC().Format(time.RFC3339Nano) + " " + candidate.Source
		if candidate.AmbiguousLocalTime != "" {
			text += " (" + candidate.AmbiguousLocalTime + ")"
		}
		times = append(times, text)
	}
	sort.Strings(times)
	return times
}

// handlerGoldenObject returns {"type": objectType} with fields, whose names
// may be nested and whose values are JSON texts.
func handlerGoldenObject(objectType string, fields map[string]string) json.RawMessage {
	object := map[string]interface{}{"type": objectType}
	for field, value := range fields {
		current := object
		parts := strings.Split(field, ".")
		for _, part := range parts[:len(parts)-1] {
			child, ok := current[part].(map[string]interface{})
			if !ok {
				child = make(map[string]interface{})
				current[part] = child
			}
			current = child
		}
		current[parts[len(parts)-1]] = json.RawMessage(value)
	}
	encoded, err := json.Marshal(object)
	if err != nil {
		panic(err)
	}
	return encoded
}

// handlerGoldenFieldValue is a path-like value that names its field, so a
// title or entity shows which field it came from.
func handlerGoldenFieldValue(field string) string {
	return handlerGoldenJSON(`C:\` + field + `\` + strings.ReplaceAll(field, ".", "_") + ".exe")
}

func handlerGoldenJSON(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// handlerGoldenNested reports whether one field holds the other.
func handlerGoldenNested(a, b string) bool {
	return strings.HasPrefix(a, b+".") || strings.HasPrefix(b, a+".")
}

func handlerGoldenHasNestedIn(field string, fields []string) bool {
	for _, other := range fields {
		if strings.HasPrefix(other, field+".") {
			return true
		}
	}
	return false
}

func handlerGoldenCopy(values map[string]string) map[string]string {
	copied := make(map[string]string, len(values))
	for key, value := range values {
		copied[key] = value
	}
	return copied
}
