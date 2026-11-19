package ingest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// serviceRecord is a THOR JSON log v3 record of about 2.4 KB, shaped like
// a Windows service record of a THOR 11 scan. The values are invented.
var serviceRecord = `{"type":"THOR assessment","meta":{"time":"2026-08-22T10:41:07.123456789Z","level":"Info","module":"ServiceCheck","scan_id":"S-e8wQ6UQdBjg","hostname":"WIN-SRV-0042"},` +
	`"message":"Service found during scan","score":0,"subject":{"type":"Windows service",` +
	`"key":"HKLM\\SYSTEM\\CurrentControlSet\\Services\\ExampleUpdateSvc","key_name":"Start","service_name":"Example Update Service (ExampleUpdateSvc)",` +
	`"modified":"2026-07-14T08:12:44.0000000Z","start_type":"AUTO_START","service_type":"WIN32_OWN","user":"LocalSystem",` +
	`"description":"` + strings.Repeat("Keeps the example software up to date and installs signed updates. ", 5) + `","failure_command":"",` +
	`"image":{"type":"file","path":"C:\\Program Files (x86)\\Example\\Update\\ExampleUpdateService.exe","exists":"yes","extension":".exe","magic_header":"EXE",` +
	`"hashes":{"md5":"0123456789abcdef0123456789abcdef","sha1":"0123456789abcdef0123456789abcdef01234567","sha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},` +
	`"first_bytes":{"hex":"4d5a90000300000004000000ffff0000b8000000","ascii":"MZ"},` +
	`"file_times":{"modified":"2026-07-14T08:12:40.0000000Z","accessed":"2026-08-22T10:40:01.0000000Z","created":"2026-07-14T08:12:40.0000000Z"},"size":167504,` +
	`"permissions":{"type":"Windows permissions","owner":"NT AUTHORITY\\SYSTEM","acl":[{"group":"BUILTIN\\Administrators","access":"F"},{"group":"NT AUTHORITY\\SYSTEM","access":"F"}]},` +
	`"pe_info":{"company":"Example Corporation","description":"Example Update Service","legal_copyright":"Copyright (C) Example Corporation 2026","product":"Example Update Service",` +
	`"original_name":"ExampleUpdateService.exe","internal_name":"ExampleUpdateService","signed":true,` +
	`"signatures":[{"certificate_name":"CN=Example Corporation, O=Example Corporation, L=Example City, S=Example State, C=US","signature_valid":true}],` +
	`"imphash":"fedcba9876543210fedcba9876543210","rich_header_hash":"00112233445566778899aabbccddeeff","creation_timestamp":"2026-06-30T12:00:00Z"}}},` +
	`"reasons":null,"reason_count":0,"context":null,"log_version":"v3.0.0"}`

// escapedBrace is '{' as a \u escape, which decodes to a brace that cannot
// start the escaped object.
const escapedBrace = `\` + "u007b"

// escapeJSONString returns value encoded as the contents of a JSON string,
// the form SYSLOGJSON sends a record in.
func escapeJSONString(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(encoded[1 : len(encoded)-1])
}

// BenchmarkParseRecord measures parseRecord on one record framed the three
// ways the receiver accepts.
func BenchmarkParseRecord(b *testing.B) {
	for _, frame := range []struct{ name, frame string }{
		{"raw", serviceRecord},
		{"syslog", `<134>1 2026-08-22T10:41:07Z WIN-SRV-0042 thor - - - ` + serviceRecord},
		{"escaped", `<134>Aug 22 10:41:07 WIN-SRV-0042 thor: msg="` + escapeJSONString(serviceRecord) + `"`},
	} {
		b.Run(frame.name, func(b *testing.B) {
			input := []byte(frame.frame)
			b.SetBytes(int64(len(input)))
			b.ReportAllocs()
			for b.Loop() {
				if _, _, err := parseRecord(input); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// braceHeavyFrames are syslog frames that are mostly braces. Each '{' is a
// place where a JSON object could start.
var braceHeavyFrames = []struct {
	name  string
	frame func(size int) string
}{
	{"open braces", func(size int) string { return "x" + strings.Repeat("{", size-1) }},
	{"open braces and one close", func(size int) string { return "x" + strings.Repeat("{", size-2) + "}" }},
	{"nested keys", func(size int) string { return "x" + strings.Repeat(`{"a":`, size/5) + "}" }},
	{"escaped quotes", func(size int) string { return "x" + strings.Repeat(`{\"`, size/3) + "}" }},
	{"escaped nested keys", func(size int) string { return `x"` + strings.Repeat(`{\"a\":`, size/7) + `}"` }},
}

// BenchmarkExtractJSONPayloadBraceHeavy measures extractJSONPayload on
// 64 KiB brace-heavy frames.
func BenchmarkExtractJSONPayloadBraceHeavy(b *testing.B) {
	for _, shape := range braceHeavyFrames {
		b.Run(shape.name, func(b *testing.B) {
			input := []byte(shape.frame(64 << 10))
			b.SetBytes(int64(len(input)))
			for b.Loop() {
				_, _ = extractJSONPayload(input)
			}
		})
	}
}

// referenceParseRecord, referenceExtractJSONPayload and
// referenceExactJSONObject are the receiver's record parser as it was
// before the frame is validated in one pass and its candidate braces are
// searched in linear time. The tests below hold the parser to their results.
func referenceParseRecord(frame []byte) ([]byte, recordEnvelope, error) {
	if !utf8.Valid(frame) {
		return nil, recordEnvelope{}, fmt.Errorf("frame is not valid UTF-8")
	}
	payload, err := referenceExtractJSONPayload(frame)
	if err != nil {
		return nil, recordEnvelope{}, err
	}
	var envelope recordEnvelope
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decodeErr := decoder.Decode(&envelope)
	if version := strings.ToLower(strings.TrimSpace(envelope.LogVersion)); version == "v2" || strings.HasPrefix(version, "v2.") {
		var err error
		if envelope, err = referenceV2Envelope(payload, envelope.LogVersion); err != nil {
			return nil, recordEnvelope{}, err
		}
	} else {
		if decodeErr != nil {
			return nil, recordEnvelope{}, fmt.Errorf("decode JSON object: %w", decodeErr)
		}
		if !isV3Major(envelope.LogVersion) {
			return nil, recordEnvelope{}, fmt.Errorf("unsupported THOR JSON Log version")
		}
		if !strings.HasPrefix(envelope.Type, "THOR ") {
			return nil, recordEnvelope{}, fmt.Errorf("unsupported JSON object type")
		}
	}
	if !validIdentityField(envelope.Meta.Hostname, 255) || !validIdentityField(envelope.Meta.ScanID, 512) {
		return nil, recordEnvelope{}, fmt.Errorf("THOR record identity exceeds receiver limits or contains control or format characters")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, payload); err != nil {
		return nil, recordEnvelope{}, fmt.Errorf("compact JSON object: %w", err)
	}
	return compact.Bytes(), envelope, nil
}

func referenceExtractJSONPayload(frame []byte) ([]byte, error) {
	frame = bytes.TrimSpace(frame)
	if len(frame) == 0 {
		return nil, fmt.Errorf("empty frame")
	}
	if frame[0] == '{' {
		if payload, ok := referenceExactJSONObject(frame); ok {
			return payload, nil
		}
		return nil, fmt.Errorf("raw frame is not exactly one JSON object")
	}
	for start := bytes.IndexByte(frame, '{'); start >= 0; {
		candidate := bytes.TrimSpace(frame[start:])
		if payload, ok := referenceExactJSONObject(candidate); ok {
			return payload, nil
		}
		if end := bytes.LastIndexByte(candidate, '}'); end >= 0 {
			suffix := bytes.TrimSpace(candidate[end+1:])
			escaped := candidate[:end+1]
			if (len(suffix) == 0 || bytes.Equal(suffix, []byte{'"'})) && bytes.Contains(escaped, []byte(`\"`)) {
				quoted := make([]byte, 0, len(escaped)+2)
				quoted = append(quoted, '"')
				quoted = append(quoted, escaped...)
				quoted = append(quoted, '"')
				var decoded string
				if json.Unmarshal(quoted, &decoded) == nil {
					if payload, ok := referenceExactJSONObject([]byte(decoded)); ok {
						return payload, nil
					}
				}
			}
		}
		next := bytes.IndexByte(frame[start+1:], '{')
		if next < 0 {
			break
		}
		start += next + 1
	}
	return nil, fmt.Errorf("frame does not contain a JSON object")
}

func referenceExactJSONObject(candidate []byte) ([]byte, bool) {
	candidate = bytes.TrimSpace(candidate)
	if len(candidate) < 2 || candidate[0] != '{' || candidate[len(candidate)-1] != '}' || !json.Valid(candidate) {
		return nil, false
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(candidate, &object) != nil {
		return nil, false
	}
	return append([]byte(nil), candidate...), true
}

// referenceInputLimit bounds the inputs compared with the reference, whose
// candidate search takes quadratic time.
const referenceInputLimit = 64 << 10

func errorText(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

// referenceV2Envelope reads a JSON log v2 record field by field from a map,
// independently of v2Envelope: the top-level time, hostname, level, module,
// message and scanid, and on a Report record the end time and the totals.
func referenceV2Envelope(payload []byte, logVersion string) (recordEnvelope, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return recordEnvelope{}, fmt.Errorf("decode JSON object: %w", err)
	}
	// encoding/json matches a field name whatever its case, and the last
	// duplicate wins.
	folded := map[string]json.RawMessage{}
	var compact bytes.Buffer
	_ = json.Compact(&compact, payload)
	decoder := json.NewDecoder(bytes.NewReader(compact.Bytes()))
	_, _ = decoder.Token()
	for decoder.More() {
		key, _ := decoder.Token()
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			break
		}
		folded[strings.ToLower(key.(string))] = value
	}
	text := func(name string) string {
		var value string
		_ = json.Unmarshal(folded[name], &value)
		return value
	}
	envelope := recordEnvelope{LogVersion: logVersion, Type: "THOR message", Message: text("message"), v2: &v2Report{}}
	envelope.Meta.Time, envelope.Meta.Level, envelope.Meta.Module = text("time"), text("level"), text("module")
	envelope.Meta.ScanID, envelope.Meta.Hostname = text("scanid"), text("hostname")
	if strings.TrimSpace(envelope.Meta.Module) == "" {
		return recordEnvelope{}, fmt.Errorf("THOR JSON Log v2 record names no module")
	}
	switch strings.ToLower(strings.TrimSpace(envelope.Meta.Level)) {
	case "alert", "alerts", "warning", "warnings", "notice", "notices":
		envelope.Type = "THOR finding"
	}
	if envelope.Meta.Module != "Report" {
		return envelope, nil
	}
	var endTime string
	if raw, ok := folded["end_time"]; ok && json.Unmarshal(raw, &endTime) == nil {
		envelope.v2.endTime = &endTime
	}
	totals := map[string]int64{}
	for _, level := range []string{"alerts", "warnings", "notices", "errors"} {
		var count int64
		raw, ok := folded[level]
		if !ok || json.Unmarshal(raw, &count) != nil || count < 0 {
			return envelope, nil
		}
		totals[level] = count
	}
	envelope.v2.totals = totals
	return envelope, nil
}

// v2TestRecord is a THOR JSON log v2 record with the extra top-level fields
// of extra, such as `"score":80,"file":{"path":"/tmp/x"}`.
func v2TestRecord(level, module, hostname, scanID, message, extra string) string {
	if extra != "" {
		extra = "," + extra
	}
	return fmt.Sprintf(`{"time":"2026-08-22T12:00:00Z","hostname":%q,"level":%q,"module":%q,"message":%q,"scanid":%q%s,"log_version":"v2.0.0"}`,
		hostname, level, module, message, scanID, extra)
}

// compactOrSelf returns value without insignificant space, or value itself
// if it is not JSON.
func compactOrSelf(value []byte) []byte {
	var compact bytes.Buffer
	if json.Compact(&compact, value) != nil {
		return value
	}
	return compact.Bytes()
}

// sameParse reports how parseRecord and extractJSONPayload differ from the
// reference on input, or "" if they agree. The spooled record is the
// payload, and a rejected frame's diagnostic records the error text, so
// both must be identical. The envelope must be equal, except that its
// fields may differ in insignificant space.
func sameParse(input []byte) (accepted bool, difference string) {
	wantPayload, wantEnvelope, wantErr := referenceParseRecord(bytes.Clone(input))
	gotPayload, gotEnvelope, gotErr := parseRecord(bytes.Clone(input))
	if errorText(gotErr) != errorText(wantErr) {
		return false, fmt.Sprintf("parseRecord error = %q, reference %q", errorText(gotErr), errorText(wantErr))
	}
	if !bytes.Equal(gotPayload, wantPayload) {
		return false, fmt.Sprintf("parseRecord payload = %q, reference %q", gotPayload, wantPayload)
	}
	wantFields, gotFields := compactOrSelf(wantEnvelope.Fields), compactOrSelf(gotEnvelope.Fields)
	wantEnvelope.Fields, gotEnvelope.Fields = nil, nil
	if !reflect.DeepEqual(gotEnvelope, wantEnvelope) || !bytes.Equal(gotFields, wantFields) {
		return false, fmt.Sprintf("parseRecord envelope = %+v %q, reference %+v %q", gotEnvelope, gotFields, wantEnvelope, wantFields)
	}
	wantObject, wantExtractErr := referenceExtractJSONPayload(bytes.Clone(input))
	gotObject, gotExtractErr := extractJSONPayload(bytes.Clone(input))
	if errorText(gotExtractErr) != errorText(wantExtractErr) {
		return false, fmt.Sprintf("extractJSONPayload error = %q, reference %q", errorText(gotExtractErr), errorText(wantExtractErr))
	}
	if !bytes.Equal(compactOrSelf(gotObject), compactOrSelf(wantObject)) {
		return false, fmt.Sprintf("extractJSONPayload object = %q, reference %q", gotObject, wantObject)
	}
	return wantErr == nil, ""
}

// frameVariants returns record framed and damaged in the ways the receiver
// sees, each with a name.
func frameVariants(record string) map[string]string {
	var indented bytes.Buffer
	if json.Indent(&indented, []byte(record), "", "  ") != nil {
		indented.WriteString(record)
	}
	escaped := escapeJSONString(record)
	syslog := `<134>1 2026-08-22T12:00:00Z host thor - - - `
	return map[string]string{
		"raw":                    record,
		"padded":                 " \t" + record + "\r\n",
		"indented":               indented.String(),
		"syslog":                 syslog + record,
		"syslog indented":        syslog + indented.String(),
		"syslog with braces":     `<134>{host} {thor} ` + record,
		"escaped":                `<134>thor msg="` + escaped + `"`,
		"escaped unquoted":       `<134>thor msg=` + escaped,
		"escaped braces":         `<134>thor msg="{` + strings.ReplaceAll(escaped[1:], "{", escapedBrace) + `"`,
		"escaped after raw":      `<134>{"a":1} msg="` + escaped + `"`,
		"trailing":               record + " trailing",
		"concatenated":           record + record,
		"syslog trailing":        syslog + record + " trailing",
		"syslog concatenated":    syslog + record + record,
		"escaped trailing":       `<134>thor msg="` + escaped + `" trailing`,
		"truncated":              record[:len(record)/2],
		"syslog truncated":       syslog + record[:len(record)-1],
		"escaped truncated":      `<134>thor msg="` + escaped[:len(escaped)/2] + `}"`,
		"syslog nested":          `<134>{"outer":` + record,
		"escaped in raw":         `<134>{"msg":"` + escaped + `"}`,
		"escaped backslash":      `<134>thor msg="` + strings.ReplaceAll(escaped, `\"`, `\\"`) + `"`,
		"invalid UTF-8 prefixed": "\xff" + syslog + record,
	}
}

// thorRecords returns JSON objects to frame: the repository's reference
// samples, alone and as the fields of a THOR JSON log v3 record, and
// records with edge cases in their envelope.
func thorRecords(t testing.TB) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("..", "..", "references", "reference-library", "samples", "*.jsonl"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("reference samples: %v (%d files)", err, len(paths))
	}
	records := []string{
		serviceRecord,
		v3Record("THOR message", "Info", "Report", "HOST", "scan", "Thor Scan finished", `{"end_time":"2026-08-22T12:00:00Z"}`),
		v3Record("THOR message", "Info", "Report", "HOST", "scan", "Assessments", `{"assessments":{"alerts":1,"Warning":2}}`),
		v3Record("THOR finding", "Alert", "Filescan", " HOST ", "scan", "quote \" and backslash \\ and \u2028", `{"a":[1,2.5e3,true,null,{"b":"}{"}]}`),
		`{"log_version":"v3","type":"THOR message","meta":{"hostname":"H","scan_id":"S"},"fields":null}`,
		`{"log_version":"v3.0.0","type":"THOR message","meta":{"hostname":"H","scan_id":"S"},"fields":{"x":1},"fields":{ "y" : [ 2 ] }}`,
		`{"Log_Version":"V3.1","TYPE":"THOR message","meta":{"HOSTNAME":"H","Scan_ID":"S"}}`,
		`{"log_version":3,"type":"THOR message"}`,
		`{"log_version":"v3.0.0","type":"THOR message","meta":{"hostname":"H\u0001","scan_id":"S"}}`,
		`{"log_version":"v3.0.0","type":"THOR message","meta":"not an object"}`,
		`{"log_version":"v2.0.0","type":"THOR message"}`,
		`{}`,
		v2TestRecord("Info", "Startup", "HOST", "scan", "Thor Version: 10.7.20", ""),
		v2TestRecord("Alert", "Filescan", " HOST ", "scan", "Malware file found", `"score":91,"file":{"path":"C:\\Temp\\a.exe"},"reasons":[{"name":"YARA rule X","score":85}]`),
		v2TestRecord("Info", "Report", "HOST", "scan", "Results", `"alerts":6,"warnings":10,"notices":7,"errors":2`),
		v2TestRecord("Info", "Report", "HOST", "scan", "Thor Scan finished", `"end_time":"2026-08-22T14:00:00.5+02:00","alerts":6,"warnings":10,"notices":7,"errors":2`),
		v2TestRecord("Info", "Report", "HOST", "scan", "Thor Scan finished", `"end_time":"2026-08-22T14:00:00Z","alerts":"many","warnings":1,"notices":0,"errors":0`),
		// A module field with the name and not the type of a v3 envelope field.
		v2TestRecord("Notice", "ProcessCheck", "HOST", "scan", "Suspicious process", `"type":7,"meta":"text","fields":[1],"errors":{"a":1}`),
		`{"Log_Version":"V2.0.0","TIME":"2026-08-22T12:00:00Z","HostName":"H","Level":"Warning","Module":"Filescan","Message":"m","ScanID":"S"}`,
		`{"log_version":"v2.0.0","time":"2026-08-22T12:00:00Z","hostname":"H\u0001","level":"Info","module":"Startup","message":"m","scanid":"S"}`,
	}
	for _, path := range paths {
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(nil, 8<<20)
		for scanner.Scan() {
			sample := scanner.Text()
			if len(sample) > referenceInputLimit {
				// Two samples, of 350 KB and 5 MB, would take the reference
				// most of a minute under the race detector.
				continue
			}
			records = append(records, sample, v3Record("THOR finding", "Warning", "Filescan", "HOST", "scan", "sample", sample))
		}
		if err := scanner.Err(); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		_ = file.Close()
	}
	return records
}

// TestParseRecordMatchesReference holds parseRecord and extractJSONPayload
// to the reference parser on the repository's reference samples and on
// THOR records, each framed and damaged in many ways.
func TestParseRecordMatchesReference(t *testing.T) {
	records := thorRecords(t)
	framed := make([]map[string]string, len(records))
	for index, record := range records {
		framed[index] = frameVariants(record)
	}
	// These framings keep a valid record, so most of their frames must be
	// accepted for the comparison to cover the payload and the envelope.
	keepRecord := map[string]bool{
		"raw": true, "padded": true, "indented": true, "syslog": true, "syslog indented": true, "syslog with braces": true,
		"escaped": true, "escaped unquoted": true, "escaped braces": true, "escaped after raw": true, "syslog nested": true,
	}
	for _, name := range slices.Sorted(maps.Keys(framed[0])) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			accepted := 0
			for index := range framed {
				ok, difference := sameParse([]byte(framed[index][name]))
				if difference != "" {
					t.Fatalf("record %d: %s", index, difference)
				}
				if ok {
					accepted++
				}
			}
			if keepRecord[name] && accepted < len(framed)/3 {
				t.Errorf("only %d of %d frames were accepted", accepted, len(framed))
			}
		})
	}
}

// escapedFrames are syslog frames whose escapes decide where the escaped
// object starts, with the payload the reference returns ("" if none).
var escapedFrames = []struct{ name, frame, payload string }{
	{"raw brace after an escaped one", `x{` + escapedBrace + `{\"a\":1}`, `{"a":1}`},
	{"object at an escaped brace", `x{ \` + "u007B" + `\"a\":{\"b\":1}}`, ""},
	{"unknown escape", `x{\'{\"a\":1}`, `{"a":1}`},
	{"escape of a brace", `x{\{\"a\":1}`, `{"a":1}`},
	{"short unicode escape", `x{\u12g4{\"a\":1}`, `{"a":1}`},
	{"control character", "x{\x01{\\\"a\\\":1}", `{"a":1}`},
	{"unescaped quote", `x{"{\"a\":1}`, `{"a":1}`},
	{"backspace escape", `x{\b{\"a\":1}`, `{"a":1}`},
	{"space, slash and unicode escapes", `x{\n\"a\\\\\":\t\"\/\` + "u00e9" + `\` + "ud83d" + `\` + "ude00" + `\` + "ud800" + `\"\r}`, "{\"a\\\\\":\"/é😀�\"}"},
	{"escaped object inside a raw one", `x{"a":"{\"b\":1}"}`, `{"a":"{\"b\":1}"}`},
	{"escaped object after a raw one", `x{"a":1}{\"b\":1}`, `{"b":1}`},
	{"escaped object around an empty one", `x{\"a\":1}{}`, `{}`},
}

// TestExtractJSONPayloadFollowsTheEscapedString checks where the escaped
// object starts when escapes end the string from an earlier brace or decode
// to a brace.
func TestExtractJSONPayloadFollowsTheEscapedString(t *testing.T) {
	for _, test := range escapedFrames {
		t.Run(test.name, func(t *testing.T) {
			payload, err := extractJSONPayload([]byte(test.frame))
			if string(payload) != test.payload || (err == nil) != (test.payload != "") {
				t.Fatalf("payload = %q, %v; want %q", payload, err, test.payload)
			}
			if _, difference := sameParse([]byte(test.frame)); difference != "" {
				t.Fatal(difference)
			}
		})
	}
}

// generatedJSONValue returns a small JSON value whose strings hold braces,
// quotes, backslashes and \u escapes of '{'.
func generatedJSONValue(random *rand.Rand, depth int) string {
	texts := []string{`"a"`, `"{"`, `"}"`, `"\""`, `"\\"`, `"x\\\"y"`, `"` + escapedBrace + `"`}
	var value strings.Builder
	switch kind := random.IntN(7); {
	case depth > 3 || kind == 0:
		return []string{`1`, `true`, `null`, texts[random.IntN(len(texts))]}[random.IntN(4)]
	case kind <= 3:
		value.WriteByte('{')
		for index := range random.IntN(3) {
			if index > 0 {
				value.WriteByte(',')
			}
			value.WriteString(texts[random.IntN(len(texts))] + ":" + generatedJSONValue(random, depth+1))
		}
		value.WriteByte('}')
	default:
		value.WriteByte('[')
		for index := range random.IntN(3) {
			if index > 0 {
				value.WriteByte(',')
			}
			value.WriteString(generatedJSONValue(random, depth+1))
		}
		value.WriteByte(']')
	}
	return value.String()
}

// TestParseRecordMatchesReferenceOnGeneratedFrames compares the parsers on
// small objects, raw, escaped once or twice, or escaped with \u escapes for
// their braces, between junk of braces, quotes and escapes, some with one
// byte changed.
func TestParseRecordMatchesReferenceOnGeneratedFrames(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	junk := func() string {
		tokens := []string{`{`, `}`, `[`, `]`, `"`, `:`, `,`, `\`, ` `, `a`, `1`, `\"`, `\\`, `\'`, escapedBrace, `\u12`, "\x01"}
		var value strings.Builder
		for range random.IntN(6) {
			value.WriteString(tokens[random.IntN(len(tokens))])
		}
		return value.String()
	}
	accepted, decoded := 0, 0
	for range 50000 {
		object := ""
		for !strings.HasPrefix(object, "{") {
			object = generatedJSONValue(random, 0)
		}
		body := object
		switch random.IntN(4) {
		case 1:
			body = escapeJSONString(object)
		case 2:
			body = strings.ReplaceAll(escapeJSONString(object), "{", escapedBrace)
			if random.IntN(2) == 0 {
				body = "{" + strings.TrimPrefix(body, escapedBrace)
			}
		case 3:
			body = escapeJSONString(escapeJSONString(object))
		}
		frame := []byte("x" + junk() + body + junk() + []string{"", `"`}[random.IntN(2)])
		if random.IntN(5) == 0 {
			frame[1+random.IntN(len(frame)-1)] = `{}"\:`[random.IntN(5)]
		}
		if payload, err := referenceExtractJSONPayload(frame); err == nil {
			accepted++
			if !bytes.Contains(frame, payload) {
				decoded++
			}
		}
		if _, difference := sameParse(frame); difference != "" {
			t.Fatalf("frame %q: %s", frame, difference)
		}
	}
	if accepted < 3000 || decoded < 1500 {
		t.Fatalf("the reference accepted %d frames, %d of them escaped; the comparison needs more", accepted, decoded)
	}
}

func FuzzParseRecordMatchesReference(f *testing.F) {
	for _, record := range []string{
		serviceRecord,
		v3Record("THOR finding", "Alert", "Filescan", "HOST", "scan", `"{}"`, `{"a":"{\"b\":1}"}`),
	} {
		for _, frame := range frameVariants(record) {
			f.Add([]byte(frame))
		}
	}
	for _, shape := range braceHeavyFrames {
		f.Add([]byte(shape.frame(64)))
	}
	for _, test := range escapedFrames {
		f.Add([]byte(test.frame))
	}
	f.Fuzz(func(t *testing.T, input []byte) {
		if len(input) > referenceInputLimit {
			t.Skip()
		}
		if _, difference := sameParse(input); difference != "" {
			t.Fatal(difference)
		}
	})
}
