package ingest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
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
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return nil, recordEnvelope{}, fmt.Errorf("decode JSON object: %w", err)
	}
	if !isV3Major(envelope.LogVersion) {
		return nil, recordEnvelope{}, fmt.Errorf("unsupported THOR JSON Log version")
	}
	if !strings.HasPrefix(envelope.Type, "THOR ") {
		return nil, recordEnvelope{}, fmt.Errorf("unsupported JSON object type")
	}
	if !validIdentityField(envelope.Meta.Hostname, 255) || !validIdentityField(envelope.Meta.ScanID, 512) {
		return nil, recordEnvelope{}, fmt.Errorf("THOR record identity exceeds receiver limits or contains control characters")
	}
	return payload, envelope, nil
}

func validIdentityField(value string, maxBytes int) bool {
	if len(value) > maxBytes {
		return false
	}
	for _, character := range value {
		if character < 0x20 || character == 0x7f {
			return false
		}
	}
	return true
}

func isV3Major(version string) bool {
	version = strings.TrimSpace(strings.ToLower(version))
	return version == "v3" || strings.HasPrefix(version, "v3.")
}

// extractJSONPayload accepts raw JSON or a JSON object following a syslog
// prefix. SYSLOGJSON commonly escapes the JSON object as a JSON string, so the
// escaped form is decoded as a second, deliberately bounded representation.
// It returns the object without insignificant space, as it is spooled.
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
	for start := bytes.IndexByte(frame, '{'); start >= 0; {
		candidate := bytes.TrimSpace(frame[start:])
		if payload, ok := exactJSONObject(candidate); ok {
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
					if payload, ok := exactJSONObject([]byte(decoded)); ok {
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

func exactJSONObject(candidate []byte) ([]byte, bool) {
	candidate = bytes.TrimSpace(candidate)
	if len(candidate) < 2 || candidate[0] != '{' || candidate[len(candidate)-1] != '}' {
		return nil, false
	}
	return compactJSON(candidate)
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

func normalizedLevel(level string) string {
	level = strings.ToLower(strings.TrimSpace(level))
	switch level {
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
		if level == "" {
			return "unknown"
		}
		return level
	}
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

func isFooterStart(envelope recordEnvelope) bool {
	return envelope.Type == "THOR message" && envelope.Meta.Module == "Report" && envelope.Message == "Assessments"
}

func exactFinishEvidence(envelope recordEnvelope) (observed, endTimeValid bool, observedAt, endTime time.Time) {
	if !isV3Major(envelope.LogVersion) || envelope.Type != "THOR message" ||
		envelope.Meta.Module != "Report" || envelope.Meta.Level != "Info" ||
		envelope.Message != "Thor Scan finished" {
		return false, false, time.Time{}, time.Time{}
	}
	var fields struct {
		EndTime *string `json:"end_time"`
	}
	if len(envelope.Fields) == 0 || json.Unmarshal(envelope.Fields, &fields) != nil || fields.EndTime == nil {
		return false, false, time.Time{}, time.Time{}
	}
	observedAt, observedOK := ParseV3Time(envelope.Meta.Time)
	endTime, endOK := ParseV3Time(*fields.EndTime)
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
