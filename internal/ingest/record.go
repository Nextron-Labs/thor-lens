package ingest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type recordEnvelope struct {
	LogVersion string `json:"log_version"`
	Type       string `json:"type"`
	Message    string `json:"message"`
	Meta       struct {
		Time     string `json:"time"`
		Level    string `json:"level"`
		Module   string `json:"module"`
		ScanID   string `json:"scan_id"`
		Hostname string `json:"hostname"`
	} `json:"meta"`
	Fields json.RawMessage `json:"fields"`

	// v2 is set for a JSON log v2 record, see v2Envelope. Its Type and Meta
	// are filled from the record's top-level fields.
	v2 *v2Report
}

// v2Report holds what a JSON log v2 record carries at its top level and a v3
// record under fields: the end time and the totals of the report.
type v2Report struct {
	// endTime is the end_time of "Thor Scan finished", nil on other records.
	endTime *string
	// totals are the alerts, warnings, notices and errors of "Results" and
	// "Thor Scan finished" by normalized level, nil when the record has none
	// or one of them is not a count.
	totals map[string]int64
}

// v2Record is a THOR JSON log v2 record, which THOR 10 writes with --jsonv2.
// It has no type and no meta object: time, hostname, level, module and scan
// ID are top-level fields, next to those of the module that wrote the record.
type v2Record struct {
	Time     string `json:"time"`
	Hostname string `json:"hostname"`
	Level    string `json:"level"`
	Module   string `json:"module"`
	Message  string `json:"message"`
	ScanID   string `json:"scanid"`

	EndTime  json.RawMessage `json:"end_time"`
	Alerts   json.RawMessage `json:"alerts"`
	Warnings json.RawMessage `json:"warnings"`
	Notices  json.RawMessage `json:"notices"`
	Errors   json.RawMessage `json:"errors"`
}

// v2Envelope reads payload, a JSON log v2 record, as the envelope the
// receiver tracks scans with. A v2 record names no type: one at the level
// Alert, Warning or Notice counts as a finding, as THOR's own totals count
// it, and any other as a message. A module field of an unexpected type leaves
// its envelope field empty and does not refuse the record.
func v2Envelope(payload []byte, logVersion string) recordEnvelope {
	var record v2Record
	_ = json.Unmarshal(payload, &record)
	envelope := recordEnvelope{LogVersion: logVersion, Type: "THOR message", Message: record.Message, v2: &v2Report{}}
	envelope.Meta.Time, envelope.Meta.Level, envelope.Meta.Module = record.Time, record.Level, record.Module
	envelope.Meta.ScanID, envelope.Meta.Hostname = record.ScanID, record.Hostname
	switch normalizedLevel(record.Level) {
	case "alerts", "warnings", "notices":
		envelope.Type = "THOR finding"
	}
	if envelope.Meta.Module != "Report" {
		return envelope
	}
	var endTime string
	if json.Unmarshal(record.EndTime, &endTime) == nil && len(record.EndTime) > 0 {
		envelope.v2.endTime = &endTime
	}
	totals := make(map[string]int64, 4)
	for level, raw := range map[string]json.RawMessage{
		"alerts": record.Alerts, "warnings": record.Warnings, "notices": record.Notices, "errors": record.Errors,
	} {
		var count int64
		if len(raw) == 0 || json.Unmarshal(raw, &count) != nil || count < 0 {
			return envelope
		}
		totals[level] = count
	}
	envelope.v2.totals = totals
	return envelope
}

// v2ReportedTotals returns the totals a v2 report record names, split the way
// the receiver counts v2 records: the findings by level, and the errors, the
// only messages a v2 report counts.
func (envelope recordEnvelope) v2ReportedTotals() (findings, messages map[string]int64, ok bool) {
	if envelope.v2 == nil || envelope.v2.totals == nil || envelope.Meta.Module != "Report" ||
		(envelope.Message != "Results" && envelope.Message != "Thor Scan finished") {
		return nil, nil, false
	}
	totals := envelope.v2.totals
	return map[string]int64{"alerts": totals["alerts"], "warnings": totals["warnings"], "notices": totals["notices"]},
		map[string]int64{"errors": totals["errors"]}, true
}

func parseRecord(frame []byte) ([]byte, recordEnvelope, error) {
	if !utf8.Valid(frame) {
		return nil, recordEnvelope{}, fmt.Errorf("frame is not valid UTF-8")
	}
	payload, err := extractJSONPayload(frame)
	if err != nil {
		return nil, recordEnvelope{}, err
	}
	var envelope recordEnvelope
	err = json.Unmarshal(payload, &envelope)
	switch {
	case isV2Major(envelope.LogVersion):
		// A v2 module field may have the name of a v3 envelope field and
		// another type, which is not an error of the record.
		envelope = v2Envelope(payload, envelope.LogVersion)
		if strings.TrimSpace(envelope.Meta.Module) == "" {
			return nil, recordEnvelope{}, fmt.Errorf("THOR JSON Log v2 record names no module")
		}
	case err != nil:
		return nil, recordEnvelope{}, fmt.Errorf("decode JSON object: %w", err)
	case !isV3Major(envelope.LogVersion):
		return nil, recordEnvelope{}, fmt.Errorf("unsupported THOR JSON Log version")
	case !strings.HasPrefix(envelope.Type, "THOR "):
		return nil, recordEnvelope{}, fmt.Errorf("unsupported JSON object type")
	}
	if !validIdentityField(envelope.Meta.Hostname, 255) || !validIdentityField(envelope.Meta.ScanID, 512) {
		return nil, recordEnvelope{}, fmt.Errorf("THOR record identity exceeds receiver limits or contains control or format characters")
	}
	return payload, envelope, nil
}

// validIdentityField reports whether a host name or scan ID is at most maxBytes
// long and free of control characters (Cc) and format characters (Cf). An
// analyst reads them, and a format character, such as a bidirectional override
// or a zero width space, makes one identity look like another.
func validIdentityField(value string, maxBytes int) bool {
	if len(value) > maxBytes {
		return false
	}
	for _, character := range value {
		if unicode.In(character, unicode.Cc, unicode.Cf) {
			return false
		}
	}
	return true
}

func isV3Major(version string) bool {
	version = strings.TrimSpace(strings.ToLower(version))
	return version == "v3" || strings.HasPrefix(version, "v3.")
}

func isV2Major(version string) bool {
	version = strings.TrimSpace(strings.ToLower(version))
	return version == "v2" || strings.HasPrefix(version, "v2.")
}

// extractJSONPayload accepts raw JSON or a JSON object following a syslog
// prefix. SYSLOGJSON commonly escapes the JSON object as a JSON string, so the
// escaped form is decoded as a second, deliberately bounded representation.
// It returns the object without insignificant space, as it is spooled.
//
// After a prefix, the object starts at the first '{' from which the rest of
// the frame is one JSON object, either as it is or decoded as the contents of
// a JSON string that holds an escaped quote and ends at the last '}'. Only one
// '{' can start an object that ends where a text ends (see
// objectSuffixStart), so the search takes time linear in the frame size.
func extractJSONPayload(frame []byte) ([]byte, error) {
	frame = bytes.TrimSpace(frame)
	if len(frame) == 0 {
		return nil, fmt.Errorf("empty frame")
	}
	if frame[0] == '{' {
		// Compact fails unless the frame is exactly one JSON value, which
		// is an object because it starts with '{'.
		if payload, ok := compactJSON(frame); ok {
			return payload, nil
		}
		return nil, fmt.Errorf("raw frame is not exactly one JSON object")
	}
	rawStart, rawPayload := -1, []byte(nil)
	if start := objectSuffixStart(frame); start >= 0 {
		if payload, ok := compactJSON(frame[start:]); ok {
			rawStart, rawPayload = start, payload
		}
	}
	if payload, ok := escapedJSONPayload(frame, rawStart); ok {
		return payload, nil
	}
	if rawStart >= 0 {
		return rawPayload, nil
	}
	return nil, fmt.Errorf("frame does not contain a JSON object")
}

// escapedJSONPayload returns the compact form of the object that frame holds
// escaped as the contents of a JSON string. The string runs from a '{' to the
// frame's last '}', which only space and a closing quote may follow. Its '{'
// comes before the frame's last escaped quote and, if before is not
// negative, before that offset.
func escapedJSONPayload(frame []byte, before int) ([]byte, bool) {
	start, end := bytes.IndexByte(frame, '{'), bytes.LastIndexByte(frame, '}')
	if start < 0 || end < start || (before >= 0 && start >= before) {
		return nil, false
	}
	if suffix := bytes.TrimSpace(frame[end+1:]); len(suffix) > 0 && !bytes.Equal(suffix, []byte{'"'}) {
		return nil, false
	}
	last := bytes.LastIndex(frame[:end+1], []byte(`\"`))
	if before >= 0 {
		last = min(last, before-1)
	}
	// The string from start fails at the first invalid byte, and so does the
	// string from every '{' before that byte, so the search goes on from it.
	// Each byte is checked once.
	for {
		if start < 0 || start > last {
			return nil, false
		}
		invalid := jsonStringError(frame[start : end+1])
		if invalid < 0 {
			break
		}
		next := bytes.IndexByte(frame[start+invalid:], '{')
		if next < 0 {
			return nil, false
		}
		start += invalid + next
	}
	quoted := make([]byte, 0, end-start+3)
	quoted = append(append(append(quoted, '"'), frame[start:end+1]...), '"')
	var decoded string
	if json.Unmarshal(quoted, &decoded) != nil {
		return nil, false
	}
	// The string from each later '{' decodes to a tail of this one, and
	// only the tail at objectSuffixStart can be an object.
	text := []byte(decoded)
	object := objectSuffixStart(text)
	if object < 0 {
		return nil, false
	}
	brace := rawBraceOffset(frame[start:end+1], bytes.Count(text[:object], []byte{'{'}))
	if brace < 0 || start+brace > last {
		return nil, false
	}
	return compactJSON(text[object:])
}

// objectSuffixStart returns the offset of the only '{' at which text can hold
// exactly one JSON object up to its end, or -1. text must not end in space.
// Whether that object is valid JSON is left to the caller.
//
// A JSON text has no backslashes outside its strings. So in an object that
// ends where text ends, a quote that follows an even number of backslashes
// starts or ends a string, and an even number of such quotes follows each
// byte outside the strings. The object's '{' is the bracket that the final
// '}' closes when the brackets outside the strings are matched from the end.
func objectSuffixStart(text []byte) int {
	last := len(text) - 1
	if last < 1 || text[last] != '}' {
		return -1
	}
	quotes, depth := 0, 1
	for i := last - 1; i >= 0; i-- {
		switch c := text[i]; {
		case c == '"':
			backslashes := 0
			for backslashes < i && text[i-backslashes-1] == '\\' {
				backslashes++
			}
			if backslashes%2 == 0 {
				quotes++
			}
		case quotes%2 == 1:
			// Inside a string.
		case c == '}' || c == ']':
			depth++
		case c == '{' || c == '[':
			if depth--; depth == 0 {
				if c == '[' {
					return -1
				}
				return i
			}
		}
	}
	return -1
}

// jsonStringError returns the offset of the first byte at which text stops
// being the contents of a JSON string, or -1 if all of it is. Like
// encoding/json, it rejects control characters, unescaped quotes and unknown
// escapes, and accepts any other byte.
func jsonStringError(text []byte) int {
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case c == '"' || c < 0x20:
			return i
		case c == '\\':
			if i++; i == len(text) {
				return i
			}
			switch text[i] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
			case 'u':
				for range 4 {
					if i++; i == len(text) || !isHexDigit(text[i]) {
						return i
					}
				}
			default:
				return i
			}
		}
	}
	return -1
}

func isHexDigit(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// rawBraceOffset returns the offset in contents, the valid contents of a JSON
// string, of the '{' byte that decodes to the n-th '{' (from 0) of the
// string, or -1 if a \u escape of U+007B decodes to it. Nothing else decodes
// to '{'.
func rawBraceOffset(contents []byte, n int) int {
	for i := 0; i < len(contents); i++ {
		switch contents[i] {
		case '{':
			if n == 0 {
				return i
			}
			n--
		case '\\':
			if i++; contents[i] != 'u' {
				continue
			}
			if string(contents[i+1:i+4]) == "007" && contents[i+4]|0x20 == 'b' {
				if n == 0 {
					return -1
				}
				n--
			}
			i += 4
		}
	}
	return -1
}

// compactJSON returns text without insignificant space if text is exactly
// one JSON value.
func compactJSON(text []byte) ([]byte, bool) {
	var compact bytes.Buffer
	if json.Compact(&compact, text) != nil {
		return nil, false
	}
	return compact.Bytes(), true
}

func canonicalIdentity(hostname, scanID string) (key, displayHost, displayScan string, ambiguous bool) {
	displayHost = strings.TrimSpace(hostname)
	displayScan = strings.TrimSpace(scanID)
	if displayHost == "" || displayScan == "" {
		return "ambiguous", "", "", true
	}
	return strings.ToLower(displayHost) + "\x00" + displayScan, displayHost, displayScan, false
}

// normalizedLevel returns the count key of a THOR level: of a record's
// meta.level, or of a key in a Report record's counts. THOR's levels are the
// ones its Report records count (alerts, warnings and notices of assessments;
// errors, warnings, notices and infos of messages). Both come from the sender,
// so anything else, an empty level included, counts as "unknown": a sender
// cannot add keys to the receiver state.
func normalizedLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "alert", "alerts":
		return "alerts"
	case "warning", "warnings":
		return "warnings"
	case "notice", "notices":
		return "notices"
	case "info", "infos", "information":
		return "infos"
	case "error", "errors":
		return "errors"
	default:
		return "unknown"
	}
}

// maxModuleNameBytes bounds the module name the receiver keeps of a scan's
// last record; THOR's module names are far shorter.
const maxModuleNameBytes = 64

// maxScanModules bounds each list of modules the receiver keeps of a scan. A
// THOR scan runs about 30; the limit keeps a sender from growing a list.
const maxScanModules = 64

// The messages with which a THOR module says that it starts and that it is
// done. THOR 10 and THOR 11 write the same.
const (
	moduleStartMessage  = "Starting module"
	moduleFinishMessage = "Finished module"
)

// moduleEvent returns the module that the record says starts or is finished.
func (envelope recordEnvelope) moduleEvent() (module string, finished, ok bool) {
	if envelope.Type != "THOR message" ||
		(envelope.Message != moduleStartMessage && envelope.Message != moduleFinishMessage) {
		return "", false, false
	}
	module = strings.TrimSpace(envelope.Meta.Module)
	if module == "" {
		return "", false, false
	}
	return truncateText(module, maxModuleNameBytes), envelope.Message == moduleFinishMessage, true
}

// activeModules returns the modules that the "Scan Information" record of
// THOR's Init module says the scan will run, in THOR's order and without
// repeats. A JSON log v2 record carries no such list.
func (envelope recordEnvelope) activeModules() ([]string, bool) {
	if envelope.Type != "THOR message" || envelope.Meta.Module != "Init" ||
		envelope.Message != "Scan Information" || len(envelope.Fields) == 0 {
		return nil, false
	}
	var fields struct {
		Object struct {
			ActiveModules []string `json:"active_modules"`
		} `json:"object"`
	}
	if json.Unmarshal(envelope.Fields, &fields) != nil {
		return nil, false
	}
	active := make([]string, 0, min(len(fields.Object.ActiveModules), maxScanModules))
	for _, name := range fields.Object.ActiveModules {
		name = truncateText(strings.TrimSpace(name), maxModuleNameBytes)
		if name == "" || slices.Contains(active, name) {
			continue
		}
		if len(active) == maxScanModules {
			break
		}
		active = append(active, name)
	}
	return active, len(active) > 0
}

// maxPlatformNameBytes and maxVersionBytes bound the platform name and the
// THOR version the receiver keeps of a scan.
const (
	maxPlatformNameBytes = 96
	maxVersionBytes      = 64
)

// thorVersionPrefix starts the message of the startup record that names the
// THOR version.
const thorVersionPrefix = "Thor Version: "

// thorVersion returns the THOR version a startup record names.
func (envelope recordEnvelope) thorVersion() (string, bool) {
	if envelope.Type != "THOR message" || envelope.Meta.Module != "Startup" {
		return "", false
	}
	version, found := strings.CutPrefix(envelope.Message, thorVersionPrefix)
	version = strings.TrimSpace(version)
	if !found || version == "" {
		return "", false
	}
	return truncateText(version, maxVersionBytes), true
}

// systemPlatform returns the platform that the "System Information" record
// of THOR's Init module names: its family ("windows", "linux", "macos", or
// "" for another) and its name with its version. A JSON log v2 record carries
// no such object.
func (envelope recordEnvelope) systemPlatform() (family, name string, ok bool) {
	if envelope.Type != "THOR message" || envelope.Meta.Module != "Init" ||
		envelope.Message != "System Information" || len(envelope.Fields) == 0 {
		return "", "", false
	}
	var fields struct {
		Object struct {
			Platform struct {
				Type       string `json:"type"`
				Name       string `json:"name"`
				Version    string `json:"version"`
				KernelName string `json:"kernel_name"`
			} `json:"platform"`
		} `json:"object"`
	}
	if json.Unmarshal(envelope.Fields, &fields) != nil {
		return "", "", false
	}
	platform := fields.Object.Platform
	name = strings.TrimSpace(platform.Name)
	if version := strings.TrimSpace(platform.Version); version != "" && !strings.Contains(name, version) {
		name = strings.TrimSpace(name + " " + version)
	}
	family = platformFamily(platform.Type, platform.Name, platform.KernelName)
	if name == "" && family == "" {
		return "", "", false
	}
	return family, truncateText(name, maxPlatformNameBytes), true
}

// platformFamily names the family of a platform from the type of its record,
// its name and its kernel, in that order.
func platformFamily(values ...string) string {
	for _, value := range values {
		value = strings.ToLower(value)
		switch {
		case strings.Contains(value, "windows"):
			return "windows"
		case strings.Contains(value, "macos"), strings.Contains(value, "mac os"), strings.Contains(value, "darwin"):
			return "macos"
		case strings.Contains(value, "linux"):
			return "linux"
		}
	}
	return ""
}

// maxErrorMessageBytes bounds the last error text the receiver keeps of a
// scan; the record itself stays whole in its spool.
const maxErrorMessageBytes = 1024

// truncateText returns text cut at a character boundary to at most limit
// bytes, an ellipsis included, when it is longer.
func truncateText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	const ellipsis = "…"
	cut := limit - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + ellipsis
}

// foldedCounts returns counts with its keys folded by normalizedLevel, and
// whether that changed them. Receivers before the fold kept any level a
// sender sent.
func foldedCounts(counts map[string]int64) (map[string]int64, bool) {
	for key := range counts {
		if normalizedLevel(key) != key {
			if folded, valid := normalizedCounts(counts); valid {
				return folded, true
			}
			break
		}
	}
	return counts, false
}

func normalizedCounts(input map[string]int64) (map[string]int64, bool) {
	if len(input) == 0 {
		return nil, true
	}
	result := make(map[string]int64, len(input))
	for key, value := range input {
		normalized := normalizedLevel(key)
		if value < 0 || value > math.MaxInt64-result[normalized] {
			return nil, false
		}
		result[normalized] += value
	}
	return result, true
}

// ParseV3Time parses a THOR JSON log v3 time and returns it in UTC. A time
// that parses but lies outside the years 0 to 9999 in UTC, such as
// 0000-01-01T00:00:00+01:00, is as invalid as an unreadable one: JSON cannot
// encode it, so neither the receiver manifest nor case metadata could store
// it. The receiver and the file importer read THOR times with this rule.
func ParseV3Time(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, false
	}
	parsed = parsed.UTC()
	if year := parsed.Year(); year < 0 || year > 9999 {
		return time.Time{}, false
	}
	return parsed, true
}

// isFooterStart reports whether envelope opens the report at the end of a
// scan: "Assessments" in v3, "Results" in v2. THOR's totals count the
// messages before it.
func isFooterStart(envelope recordEnvelope) bool {
	if envelope.Type != "THOR message" || envelope.Meta.Module != "Report" {
		return false
	}
	if envelope.v2 != nil {
		return envelope.Message == "Results"
	}
	return envelope.Message == "Assessments"
}

func exactFinishEvidence(envelope recordEnvelope) (observed, endTimeValid bool, observedAt, endTime time.Time) {
	if envelope.Type != "THOR message" ||
		envelope.Meta.Module != "Report" || envelope.Meta.Level != "Info" ||
		envelope.Message != "Thor Scan finished" {
		return false, false, time.Time{}, time.Time{}
	}
	var reportedEnd *string
	switch {
	case envelope.v2 != nil:
		reportedEnd = envelope.v2.endTime
	case isV3Major(envelope.LogVersion):
		var fields struct {
			EndTime *string `json:"end_time"`
		}
		if len(envelope.Fields) == 0 || json.Unmarshal(envelope.Fields, &fields) != nil {
			return false, false, time.Time{}, time.Time{}
		}
		reportedEnd = fields.EndTime
	}
	if reportedEnd == nil {
		return false, false, time.Time{}, time.Time{}
	}
	observedAt, observedOK := ParseV3Time(envelope.Meta.Time)
	endTime, endOK := ParseV3Time(*reportedEnd)
	return observedOK && endOK, endOK, observedAt, endTime
}

func reportCounts(envelope recordEnvelope, field string) (map[string]int64, bool) {
	if len(envelope.Fields) == 0 {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(envelope.Fields, &fields) != nil {
		return nil, false
	}
	raw, ok := fields[field]
	if !ok {
		return nil, false
	}
	var counts map[string]int64
	if json.Unmarshal(raw, &counts) != nil || len(counts) == 0 {
		return nil, false
	}
	for _, value := range counts {
		if value < 0 {
			return nil, false
		}
	}
	normalized, valid := normalizedCounts(counts)
	return normalized, valid
}

func safeSourceComponent(value string) string {
	value = strings.TrimSpace(value)
	var builder strings.Builder
	for _, character := range value {
		switch {
		case character >= 'a' && character <= 'z', character >= 'A' && character <= 'Z', character >= '0' && character <= '9':
			builder.WriteRune(character)
		case character == '-', character == '_', character == '.':
			builder.WriteRune(character)
		default:
			builder.WriteByte('_')
		}
		if builder.Len() >= 48 {
			break
		}
	}
	result := strings.Trim(builder.String(), "._-")
	if result == "" {
		return "unknown"
	}
	return result
}

func appendCount(target map[string]int64, key string) {
	if target != nil {
		target[key]++
	}
}

func mapsEqual(left, right map[string]int64) bool {
	keys := map[string]struct{}{}
	for key := range left {
		keys[key] = struct{}{}
	}
	for key := range right {
		keys[key] = struct{}{}
	}
	for key := range keys {
		if left[key] != right[key] {
			return false
		}
	}
	return true
}
