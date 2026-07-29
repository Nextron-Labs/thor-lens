package importer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// thorLogLine is the minimal structure for per-line format detection
type thorLogLine struct {
	// Common to all versions
	LogVersion string          `json:"log_version"`
	Message    string          `json:"message"`
	Reasons    json.RawMessage `json:"reasons"`
	Score      int             `json:"score"`

	// v1/v2: flat fields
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
}

type thorLogMeta struct {
	Time     string `json:"time"`
	Level    string `json:"level"`
	Module   string `json:"module"`
	ScanID   string `json:"scan_id"`
	Hostname string `json:"hostname"`
}

// processThorLogLine parses a standard THOR JSON log line into a timeline event
func processThorLogLine(caseName, line string) ([]timeline.Event, error) {
	events, _, err := processThorLogLineDetailed(caseName, line)
	return events, err
}

func processThorLogLineDetailed(caseName, line string) ([]timeline.Event, *lineDiagnostic, error) {
	var tl thorLogLine
	if err := json.Unmarshal([]byte(line), &tl); err != nil {
		return nil, nil, err
	}
	if tl.LogVersion == "" && tl.Module == "" && !isRecognizedV3Line(tl) {
		return nil, nil, fmt.Errorf("%w: JSON object is not a recognized THOR log record", errUnsupportedRecordSchema)
	}

	// Extract fields based on version
	var (
		ts         time.Time
		timeText   string
		hostname   string
		level      string
		module     string
		timeParsed bool
		diagnostic *lineDiagnostic
	)

	if tl.Meta != nil {
		// v3 format: fields in meta
		hostname = tl.Meta.Hostname
		level = tl.Meta.Level
		module = tl.Meta.Module
		timeText = tl.Meta.Time
	} else {
		// v1/v2 format: flat fields
		hostname = tl.Hostname
		level = tl.Level
		module = tl.Module
		timeText = tl.Time
	}

	if parsedTs, err := parseTimestamp(timeText); err == nil {
		ts = parsedTs
		timeParsed = true
	} else {
		ts = timeline.UntimedTimestamp()
		if timeText != "" {
			diagnostic = &lineDiagnostic{
				kind:    diagnosticInvalidTimestamp,
				message: fmt.Sprintf("invalid timestamp %q; raw record preserved as untimed", timeText),
			}
		}
	}

	// Determine object type
	objectType := module
	if tl.Type == "THOR finding" && tl.Subject != nil {
		// v3 findings: use subject.type if available
		var subjectHeader struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(tl.Subject, &subjectHeader); err == nil && subjectHeader.Type != "" {
			objectType = subjectHeader.Type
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

	// Extract title and entity
	title := tl.Message
	if title == "" {
		title = objectType
	}
	entity := extractEntity(line, tl)

	// Truncate title if too long
	if len(title) > 200 {
		title = title[:197] + "..."
	}

	// Generate a deterministic object ID
	objectID := generateObjectID(line)

	// Generate event ID
	timeKind := "LOGGED"
	precision := "second"
	if !timeParsed {
		timeKind = timeline.UntimedTimeKind
		precision = timeline.UntimedTsPrecision
	} else if ts.Nanosecond() != 0 {
		precision = "nanosecond"
	}
	eventID := timeline.GenerateEventID(caseName, objectID, objectType, timeKind, ts)

	// Store raw reasons
	rawReasons := string(tl.Reasons)

	// For v3 findings, store subject as raw_object; for v1/v2, store the whole line
	rawObject := line
	if tl.Subject != nil {
		rawObject = string(tl.Subject)
	}

	evt := timeline.Event{
		EventID:       eventID,
		ObjectID:      objectID,
		Ts:            ts,
		TsPrecision:   precision,
		TimeKind:      timeKind,
		ObjectType:    objectType,
		Title:         title,
		Entity:        entity,
		RawObject:     rawObject,
		RawReasons:    rawReasons,
		RawReferences: "",
		RawRecord:     line,
		Score:         tl.Score,
		Hostname:      hostname,
		Level:         level,
	}

	return []timeline.Event{evt}, diagnostic, nil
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
			return t.UTC(), nil
		}
	}

	return time.Time{}, fmt.Errorf("cannot parse timestamp: %s", s)
}
