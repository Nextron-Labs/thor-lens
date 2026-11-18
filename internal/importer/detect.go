package importer

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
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

// ErrUnsupportedJSONLogV1 is returned when the input is a THOR JSON log in the
// flat v1 layout, which THOR 10 writes unless --jsonv2 is given. Its findings
// hold the scanned object and its reasons as numbered top-level fields
// (file, md5, reason_1, subscore_1, ...), which Lens does not map to objects,
// reasons and timestamps.
var ErrUnsupportedJSONLogV1 = errors.New("THOR JSON log v1 is not supported: write JSON log v2 with THOR 10 (--jsonfile --jsonv2) or scan with THOR 11")

// ErrBinaryInput is returned when the start of the content, after Gzip or
// Zstandard decoding, holds a NUL byte between two other bytes of a line. A
// THOR log is UTF-8 text, which holds none; read line by line, binary content
// would only become unparsed records of replacement characters.
var ErrBinaryInput = errors.New("binary input is not supported")

// binarySniffBytes is how much of the start of the content decides whether it
// is binary, as much as Git reads to decide it for diffs. A NUL byte further
// on only makes its line an unparsed record.
const binarySniffBytes = 8 * 1024

// binaryContainers are the archive and compression formats that the importer
// does not unpack, by the signature their content holds at offset. They only
// name content that is binary already.
var binaryContainers = []struct {
	name      string
	offset    int
	signature string
}{
	{"a ZIP archive", 0, "PK\x03\x04"},
	{"a ZIP archive", 0, "PK\x05\x06"},
	{"a 7-Zip archive", 0, "7z\xbc\xaf\x27\x1c"},
	{"a TAR archive", 257, "ustar"},
	{"XZ data", 0, "\xfd7zXZ\x00"},
	{"Bzip2 data", 0, "BZh"},
}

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
// Input that starts with a UTF-16 byte order mark fails with ErrUnsupportedUTF16,
// binary input with ErrBinaryInput and a JSON log v1 with
// ErrUnsupportedJSONLogV1; a UTF-8 byte order mark is skipped.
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
	// A read error is left to the line reader below, which reports it as it
	// did before this check.
	window, _ := lineReader.Peek(binarySniffBytes)
	if err := binaryContentError(window); err != nil {
		return FormatUnknown, err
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
				if probe.Meta == nil && isJSONLogV1(probe.LogVersion) {
					return FormatUnknown, ErrUnsupportedJSONLogV1
				}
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

// binaryContentError returns an ErrBinaryInput error when window, the start
// of the content, holds binary data (see holdsBinaryNUL), and nil for text.
func binaryContentError(window []byte) error {
	if !holdsBinaryNUL(window) {
		return nil
	}
	for _, container := range binaryContainers {
		end := container.offset + len(container.signature)
		if len(window) >= end && string(window[container.offset:end]) == container.signature {
			return fmt.Errorf("%w: the content is %s; unpack the log first, the importer reads plain, Gzip and Zstandard files",
				ErrBinaryInput, container.name)
		}
	}
	return fmt.Errorf("%w: the content holds NUL bytes, which a UTF-8 text log does not; convert UTF-16 or UTF-32 text to UTF-8",
		ErrBinaryInput)
}

// holdsBinaryNUL reports whether window holds a run of NUL bytes between two
// other bytes of the same line. Zero bytes at the start or the end of a line,
// or of window, are what a padded or a torn write leaves: tape and
// block-device copies pad a log with them, and the receiver keeps a torn tail
// of its spool, ends it with a line feed and appends the next records.
func holdsBinaryNUL(window []byte) bool {
	for start := bytes.IndexByte(window, 0); start >= 0; {
		end := start + 1
		for end < len(window) && window[end] == 0 {
			end++
		}
		if start > 0 && window[start-1] != '\n' && end < len(window) && window[end] != '\n' && window[end] != '\r' {
			return true
		}
		next := bytes.IndexByte(window[end:], 0)
		if next < 0 {
			return false
		}
		start = end + next
	}
	return false
}

// isJSONLogV1 reports whether a standard THOR log record that has no v3 meta
// envelope is in the flat JSON log v1 layout, by its log_version: one that
// names v1, or none at all. JSON log v2 and v3 records always name their
// version, so a flat record without one is read as v1.
func isJSONLogV1(logVersion string) bool {
	version := strings.ToLower(strings.TrimSpace(logVersion))
	return version == "" || version == "v1" || strings.HasPrefix(version, "v1.")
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
