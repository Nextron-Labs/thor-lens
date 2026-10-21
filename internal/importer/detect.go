package importer

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
)

// ErrUnsupportedJSONDocument is returned when the input looks like a JSON
// document or array instead of newline-delimited JSON objects.
var ErrUnsupportedJSONDocument = errors.New("unsupported JSON document format: expected newline-delimited JSON objects")

// LogFormat represents the detected format of a THOR log file
type LogFormat int

const (
	FormatUnknown    LogFormat = iota
	FormatAuditTrail           // Audit trail JSONL (id, object, timestamps, reasons, references)
	FormatThorLog              // Standard THOR JSON log (time, hostname, level, module, message)
)

func (f LogFormat) String() string {
	switch f {
	case FormatAuditTrail:
		return "audit_trail"
	case FormatThorLog:
		return "thor_log"
	default:
		return "unknown"
	}
}

// formatProbe holds just enough fields to detect the format from a single line
type formatProbe struct {
	// Audit trail fields
	ID         *json.RawMessage `json:"id"`
	Object     *json.RawMessage `json:"object"`
	Timestamps *json.RawMessage `json:"timestamps"`

	// Standard log fields
	LogVersion string `json:"log_version"`
	Module     string `json:"module"`
	Type       string `json:"type"`
	Meta       *struct {
		Time     string `json:"time"`
		Module   string `json:"module"`
		Level    string `json:"level"`
		Hostname string `json:"hostname"`
	} `json:"meta"`
}

// DetectFormat reads the first valid JSON line of a file and determines the format.
func DetectFormat(path string) (LogFormat, error) {
	file, err := os.Open(path)
	if err != nil {
		return FormatUnknown, err
	}
	defer file.Close()

	reader, closeReader, err := decompressedLogReader(path, file)
	if err != nil {
		return FormatUnknown, err
	}
	defer closeReader()

	lineReader := bufio.NewReaderSize(reader, 1024*1024)
	firstNonEmpty := true
	for {
		line, err := lineReader.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimSpace(line)
			if line == "" {
				if err == io.EOF {
					break
				}
				if err != nil {
					return FormatUnknown, err
				}
				continue
			}

			if firstNonEmpty {
				firstNonEmpty = false
				if line == "{" || strings.HasPrefix(line, "[") {
					return FormatUnknown, ErrUnsupportedJSONDocument
				}
			}

			var probe formatProbe
			if err := json.Unmarshal([]byte(line), &probe); err != nil {
				if err == io.EOF {
					break
				}
				if err != nil {
					continue
				}
			}

			// New audit trails also have log_version and include startup messages
			// before the object records. Their explicit envelope takes precedence.
			if isAuditEnvelopeType(probe.Type) {
				return FormatAuditTrail, nil
			}

			// Standard THOR log: has log_version or module field
			if probe.LogVersion != "" || probe.Module != "" || isV3ThorLog(probe) {
				return FormatThorLog, nil
			}

			// Audit trail: id + object are sufficient for lossless routing. A
			// missing timestamps field is diagnosed and preserved as untimed.
			if probe.ID != nil && probe.Object != nil {
				return FormatAuditTrail, nil
			}
		}

		if err == io.EOF {
			break
		}
		if err != nil {
			return FormatUnknown, err
		}
	}

	return FormatUnknown, nil
}

func isV3ThorLog(probe formatProbe) bool {
	if probe.Meta == nil {
		return false
	}
	if probe.Type != "" && !strings.HasPrefix(probe.Type, "THOR ") {
		return false
	}
	return probe.Meta.Time != "" ||
		probe.Meta.Module != "" ||
		probe.Meta.Level != "" ||
		probe.Meta.Hostname != ""
}
