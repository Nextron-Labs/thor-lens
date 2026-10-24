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

// ErrUnsupportedUTF16 is returned when the input starts with a UTF-16 byte
// order mark. Without the check every line of such a file would import as a
// NUL-filled "unparsed record".
var ErrUnsupportedUTF16 = errors.New("UTF-16 input is not supported; convert to UTF-8")

// utf8ByteOrderMark is the UTF-8 encoding of U+FEFF, which Windows Notepad and
// PowerShell's Out-File write at the start of a UTF-8 file. Format detection
// and the importer remove it from the first line; it is not part of a record.
const utf8ByteOrderMark = "\xef\xbb\xbf"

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
// Input that starts with a UTF-16 byte order mark fails with ErrUnsupportedUTF16;
// a UTF-8 byte order mark is skipped.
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
	head, err := lineReader.Peek(2)
	if err != nil && err != io.EOF {
		return FormatUnknown, err
	}
	if hasUTF16ByteOrderMark(head) {
		return FormatUnknown, ErrUnsupportedUTF16
	}
	// The import's line reader removes the UTF-8 byte order mark and does not
	// load a line over the import line limit.
	lines := newImportLineReader(lineReader, maxImportLineBytes)
	firstNonEmpty := true
	for {
		line, oversize, read, err := lines.next()
		if read {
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
				if opensJSONDocument(line) {
					return FormatUnknown, ErrUnsupportedJSONDocument
				}
			}

			// Of an oversize line only its start and end were kept, which is
			// not the record; the import stores the line as an unparsed row.
			if oversize != nil {
				continue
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

// opensJSONDocument reports whether the first non-blank line of an input,
// trimmed, opens a pretty-printed JSON object or a JSON array of objects
// rather than holding a record. A text log line such as "[2026-01-08 14:05:07]
// INFO ..." starts with a bracket too and does not open one.
func opensJSONDocument(line string) bool {
	if line == "{" {
		return true
	}
	rest, isArray := strings.CutPrefix(line, "[")
	if !isArray {
		return false
	}
	rest = strings.TrimLeft(rest, " \t")
	return rest == "" || rest[0] == '{' || rest[0] == ']'
}

// hasUTF16ByteOrderMark reports whether head starts with the UTF-16 little
// endian (FF FE) or big endian (FE FF) byte order mark. The UTF-32 little
// endian mark begins with FF FE too and is rejected along with it.
func hasUTF16ByteOrderMark(head []byte) bool {
	return len(head) >= 2 && (head[0] == 0xFF && head[1] == 0xFE || head[0] == 0xFE && head[1] == 0xFF)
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
