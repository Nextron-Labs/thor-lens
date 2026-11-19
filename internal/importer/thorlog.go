package importer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
)

// thorLogLine is the minimal structure for per-line format detection
type thorLogLine struct {
	// Common to all versions
	LogVersion string          `json:"log_version"`
	Message    string          `json:"message"`
	Reasons    json.RawMessage `json:"reasons"`
	Score      int             `json:"score"`

	// v2: flat fields
	Time     string `json:"time"`
	Hostname string `json:"hostname"`
	Level    string `json:"level"`
	Module   string `json:"module"`
	ScanID   string `json:"scanid"`

	// v3: nested meta
	Type string       `json:"type"`
	Meta *thorLogMeta `json:"meta"`

	// v3 finding subject
	Subject json.RawMessage `json:"subject"`
	Context json.RawMessage `json:"context"`
}

type thorLogMeta struct {
	Time     string `json:"time"`
	Level    string `json:"level"`
	Module   string `json:"module"`
	ScanID   string `json:"scan_id"`
	Hostname string `json:"hostname"`
}

func processThorLogLineDetailed(caseName, line string, registry *types.Registry) ([]timeline.Event, *lineDiagnostic, error) {
	var tl thorLogLine
	if err := json.Unmarshal([]byte(line), &tl); err != nil {
		return nil, nil, err
	}
	if isAuditEnvelopeType(tl.Type) {
		// A line with an audit type is not a legacy record: nothing to count.
		return processAuditTrailLine(caseName, line, registry, &legacyEnvelopeTimes{})
	}
	if tl.LogVersion == "" && tl.Module == "" && !isRecognizedV3Line(tl) {
		return nil, nil, fmt.Errorf("%w: JSON object is not a recognized THOR log record", errUnsupportedRecordSchema)
	}
	// DetectFormat rejects a file that starts with a v1 record. One between
	// the records of another version is preserved as an unparsed record.
	if tl.Meta == nil && isJSONLogV1(tl.LogVersion) {
		return nil, nil, fmt.Errorf("%w: THOR JSON log v1 record is not supported", errUnsupportedRecordSchema)
	}

	if registry == nil {
		registry = types.NewRegistry()
	}

	// Extract fields based on version. In JSON log v3, meta.time is the
	// observation time of the THOR record. It must never position evidence on
	// the incident timeline.
	var (
		ts         time.Time
		hostname   string
		level      string
		module     string
		scanID     string
		timeParsed bool
		observedAt *time.Time
		diagnostic *lineDiagnostic
	)

	if tl.Meta != nil {
		// v3 format: fields in meta
		hostname = tl.Meta.Hostname
		level = tl.Meta.Level
		module = tl.Meta.Module
		scanID = tl.Meta.ScanID
		if tl.Meta.Time != "" {
			if parsed, err := parseTimestamp(tl.Meta.Time); err == nil {
				observedAt = &parsed
				diagnostic = observedAtOutsideStorageDiagnostic("meta.time", tl.Meta.Time, parsed)
			} else {
				diagnostic = &lineDiagnostic{
					kind:    diagnosticInvalidTimestamp,
					message: fmt.Sprintf("invalid observation timestamp %q; record preserved without observed_at", tl.Meta.Time),
				}
			}
		}
	} else {
		// v2 format: flat fields
		hostname = tl.Hostname
		level = tl.Level
		module = tl.Module
		scanID = tl.ScanID
		if parsedTs, err := parseTimestamp(tl.Time); err == nil {
			ts = parsedTs
			timeParsed = true
		} else {
			ts = timeline.UntimedTimestamp()
			if tl.Time != "" {
				diagnostic = &lineDiagnostic{
					kind:    diagnosticInvalidTimestamp,
					message: fmt.Sprintf("invalid timestamp %q; raw record preserved as untimed", tl.Time),
				}
			}
		}
	}

	// Determine object type. The type and the handler calls below share one
	// decode of the subject.
	objectType := module
	subject := types.NewObject(tl.Subject)
	if (tl.Type == "THOR finding" || tl.Type == "THOR assessment") && tl.Subject != nil {
		// v3 findings: use subject.type if available
		if subjectType, err := readObjectType(subject); err == nil && subjectType != "" {
			objectType = subjectType
		}
	} else if tl.Type == "THOR message" {
		objectType = "message"
	}
	if objectType == "" {
		objectType = "thor log"
		if diagnostic == nil {
			diagnostic = &lineDiagnostic{
				kind:    diagnosticMissingField,
				message: "THOR log record has no module or subject type; preserved as type thor log",
			}
		}
	}

	// Extract title and entity. V3 subjects use the same object handlers as the
	// audit trail so both import paths present an object consistently.
	title := tl.Message
	if title == "" {
		title = objectType
	}
	// The first non-empty of: the reason-aware entity of the subject, the
	// subject's entity, an entity field of the whole line. Each is computed
	// only when the ones before it are empty: the last decodes the line again.
	handler := registry.Get(objectType)
	entity := ""
	if len(tl.Subject) > 0 && string(tl.Subject) != "null" {
		if reasonAware, ok := handler.(types.ReasonAwareTypeHandler); ok {
			entity = reasonAware.ExtractEntityWithReasons(subject, tl.Reasons)
		}
		if entity == "" {
			entity = handler.ExtractEntity(subject)
		}
	}
	if entity == "" {
		entity = extractEntity(line, tl)
	}

	// Truncate title if too long. The limit counts characters: cutting at a byte
	// offset can split a multi-byte rune, and Parquet rejects invalid UTF-8.
	if len(title) > 200 && utf8.RuneCountInString(title) > 200 {
		title = string([]rune(title)[:197]) + "..."
	}

	// Generate a deterministic object ID
	objectID := generateObjectID(line)

	// Store raw reasons
	rawReasons := string(tl.Reasons)

	// For v3 findings, store subject as raw_object; for v2, store the whole line
	rawObject := line
	if tl.Subject != nil {
		rawObject = string(tl.Subject)
	}

	rawReferences := ""
	var candidates []standardV3TimestampCandidate
	if tl.Meta != nil && (tl.Type == "THOR assessment" || tl.Type == "THOR finding") {
		adaptedReferences := standardV3OriginReferences(tl.Context)
		if len(adaptedReferences) > 0 {
			rawReferences = string(adaptedReferences)
		}
		var invalidSources []string
		candidates, invalidSources = extractStandardV3Timestamps(objectType, subject, adaptedReferences, handler)
		if len(invalidSources) > 0 && diagnostic == nil {
			diagnostic = &lineDiagnostic{
				kind: diagnosticInvalidTimestamp,
				message: fmt.Sprintf(
					"invalid subject timestamp value(s) at %s; unusable values ignored",
					strings.Join(invalidSources, ", "),
				),
			}
		}
		for _, candidate := range candidates {
			if diagnostic == nil {
				diagnostic = ambiguousLocalTimeDiagnostic(candidate.TimestampCandidate)
			}
		}
	}

	base := timeline.Event{
		ObjectID:      objectID,
		ObservedAt:    observedAt,
		ObjectType:    objectType,
		Title:         title,
		Entity:        entity,
		RawObject:     rawObject,
		RawReasons:    rawReasons,
		RawReferences: rawReferences,
		RawRecord:     line,
		Score:         tl.Score,
		Hostname:      hostname,
		Level:         level,
		Module:        module,
		ScanID:        scanID,
		RecordKind:    normalizedThorRecordKind(tl),
	}

	if tl.Meta != nil {
		if len(candidates) == 0 {
			ts = timeline.UntimedTimestamp()
			base.EventID = timeline.GenerateEventID(caseName, objectID, objectType, timeline.UntimedTimeKind, ts)
			base.Ts = ts
			base.TsPrecision = timeline.UntimedTsPrecision
			base.TimeKind = timeline.UntimedTimeKind
			base.TimeBasis = timeline.TimeBasisNone
			return []timeline.Event{base}, diagnostic, nil
		}

		events := make([]timeline.Event, 0, len(candidates))
		for _, candidate := range candidates {
			evt := base
			evt.EventID = timeline.GenerateEventID(caseName, objectID, objectType, candidate.TimeKind, candidate.Value)
			evt.Ts = candidate.Value
			evt.TsPrecision = timestampPrecision(candidate.Value)
			evt.TimeKind = candidate.TimeKind
			evt.TimeBasis = candidate.TimeBasis
			events = append(events, evt)
		}
		return events, diagnostic, nil
	}

	// V2 retains its legacy top-level log-time behavior. The semantic split
	// between observation time and evidence time is defined by the strict v3
	// schema and its nested metadata envelope.
	timeKind := "LOGGED"
	precision := timestampPrecision(ts)
	if !timeParsed {
		timeKind = timeline.UntimedTimeKind
		precision = timeline.UntimedTsPrecision
		base.TimeBasis = timeline.TimeBasisNone
	} else {
		base.TimeBasis = timeline.TimeBasisOccurrence
	}
	base.EventID = timeline.GenerateEventID(caseName, objectID, objectType, timeKind, ts)
	base.Ts = ts
	base.TsPrecision = precision
	base.TimeKind = timeKind

	return []timeline.Event{base}, diagnostic, nil
}

func timestampPrecision(ts time.Time) string {
	if ts.Nanosecond() != 0 {
		return "nanosecond"
	}
	return "second"
}

func normalizedThorRecordKind(line thorLogLine) string {
	switch line.Type {
	case "THOR assessment", "THOR finding":
		return "assessment"
	case "THOR message":
		return "message"
	default:
		return "log"
	}
}

func isRecognizedV3Line(line thorLogLine) bool {
	return line.Meta != nil && strings.HasPrefix(line.Type, "THOR ")
}

// extractEntity tries to find the most relevant entity from the log line
func extractEntity(line string, tl thorLogLine) string {
	// Parse the full line to look for common entity fields
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &fields); err != nil {
		return tl.Message
	}

	// Try nested file.path
	if raw, ok := fields["file"]; ok {
		var file struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(raw, &file) == nil && file.Path != "" {
			return file.Path
		}
	}

	// Try nested image.path (process findings)
	if raw, ok := fields["image"]; ok {
		var image struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(raw, &image) == nil && image.Path != "" {
			return image.Path
		}
	}

	// Try command (process findings)
	if raw, ok := fields["command"]; ok {
		var cmd string
		if json.Unmarshal(raw, &cmd) == nil && cmd != "" {
			return cmd
		}
	}

	// Try process_name
	if raw, ok := fields["process_name"]; ok {
		var name string
		if json.Unmarshal(raw, &name) == nil && name != "" {
			return name
		}
	}

	// Try flat path field
	if raw, ok := fields["path"]; ok {
		var path string
		if json.Unmarshal(raw, &path) == nil && path != "" {
			return path
		}
	}

	// v3: try subject fields
	if raw, ok := fields["subject"]; ok {
		var subj map[string]json.RawMessage
		if json.Unmarshal(raw, &subj) == nil {
			// Try common subject fields
			for _, key := range []string{"path", "pipe", "user", "name", "service", "command", "key"} {
				if val, ok := subj[key]; ok {
					var s string
					if json.Unmarshal(val, &s) == nil && s != "" {
						return s
					}
				}
			}
		}
	}

	// Fallback to message
	return tl.Message
}

// generateObjectID creates a deterministic ID for a standard log line
func generateObjectID(line string) string {
	hash := sha256.Sum256([]byte(line))
	return hex.EncodeToString(hash[:])[:16]
}

// parseTimestamp parses various ISO 8601 formats used by THOR
func parseTimestamp(s string) (time.Time, error) {
	t, err := parseStatedTimestamp(s)
	return t.UTC(), err
}

// parseStatedTimestamp is parseTimestamp with the time in the offset it states.
func parseStatedTimestamp(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, fmt.Errorf("empty timestamp")
	}

	formats := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05Z",
		"2006-01-02T15:04:05",
	}

	for _, f := range formats {
		if t, err := time.Parse(f, s); err == nil {
			return t, nil
		}
	}

	return time.Time{}, fmt.Errorf("cannot parse timestamp: %s", s)
}
