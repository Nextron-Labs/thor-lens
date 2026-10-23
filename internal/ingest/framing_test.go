package ingest

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// unbudgeted lets readFrame allocate frame buffers without a frame budget.
func unbudgeted(int) error { return nil }

func TestReadFrameSupportsNewlineAndRFC6587OctetCounting(t *testing.T) {
	input := "first\r\n5 secondthird\n"
	reader := bufio.NewReader(strings.NewReader(input))
	for index, expected := range []string{"first", "secon", "dthird"} {
		frame, err := readFrame(reader, 1024, unbudgeted)
		if err != nil {
			t.Fatalf("frame %d: %v", index, err)
		}
		if string(frame) != expected {
			t.Fatalf("frame %d = %q, want %q", index, frame, expected)
		}
	}
	if _, err := readFrame(reader, 1024, unbudgeted); !errors.Is(err, io.EOF) {
		t.Fatalf("final read error = %v, want EOF", err)
	}
}

func TestReadFrameRejectsOversizedFrames(t *testing.T) {
	for name, input := range map[string]string{
		"octet":   "20 abcdefghijklmnopqrst",
		"newline": "abcdefghijklmnop\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := readFrame(bufio.NewReaderSize(strings.NewReader(input), 4), 8, unbudgeted)
			if !errors.Is(err, errFrameTooLarge) {
				t.Fatalf("error = %v, want errFrameTooLarge", err)
			}
		})
	}
}

func TestReadNewlineFrameSizeBoundaryExcludesDelimiter(t *testing.T) {
	const maximum = 8
	for _, delimiter := range []string{"", "\n", "\r\n"} {
		t.Run(fmt.Sprintf("delimiter_%q", delimiter), func(t *testing.T) {
			exact := strings.Repeat("x", maximum) + delimiter
			frame, err := readFrame(bufio.NewReaderSize(strings.NewReader(exact), 3), maximum, unbudgeted)
			if err != nil || len(frame) != maximum {
				t.Fatalf("exact boundary frame len=%d error=%v", len(frame), err)
			}
			oversized := strings.Repeat("x", maximum+1) + delimiter
			if _, err := readFrame(bufio.NewReaderSize(strings.NewReader(oversized), 3), maximum, unbudgeted); !errors.Is(err, errFrameTooLarge) {
				t.Fatalf("max+1 error = %v, want errFrameTooLarge", err)
			}
		})
	}
	empty, err := readFrame(bufio.NewReader(strings.NewReader("\nnext\n")), maximum, unbudgeted)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty frame = %q, %v", empty, err)
	}
}

func TestReadFrameReturnsBoundedTruncatedOctetBytesForDiagnostics(t *testing.T) {
	frame, err := readFrame(bufio.NewReader(strings.NewReader("10 abc")), 16, unbudgeted)
	if err == nil || (!errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF)) {
		t.Fatalf("truncated frame error = %v", err)
	}
	if string(frame) != "10 abc" {
		t.Fatalf("truncated diagnostic bytes = %q", frame)
	}
}

func TestReadFrameSkipsAnOversizedFrameAndReadsTheNextOne(t *testing.T) {
	for name, input := range map[string]string{
		"octet":        "20 abcdefghijklmnopqrst3 abc",
		"newline":      strings.Repeat("x", 64) + "\nabc\n",
		"newline crlf": strings.Repeat("x", 64) + "\r\nabc\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			reader := bufio.NewReaderSize(strings.NewReader(input), 16)
			if _, err := readFrame(reader, 8, unbudgeted); err != errFrameTooLarge {
				t.Fatalf("oversized frame error = %v, want the bare errFrameTooLarge", err)
			}
			frame, err := readFrame(reader, 8, unbudgeted)
			if err != nil || string(frame) != "abc" {
				t.Fatalf("frame after the oversized one = %q, %v; want \"abc\"", frame, err)
			}
		})
	}
}

func TestReadFrameReportsAnOversizedFrameCutOffByAConnectionError(t *testing.T) {
	reset := errors.New("connection reset")
	for name, input := range map[string]string{
		"octet":   "20 abcdefgh",
		"newline": strings.Repeat("x", 64),
	} {
		t.Run(name, func(t *testing.T) {
			reader := bufio.NewReaderSize(io.MultiReader(strings.NewReader(input), iotest.ErrReader(reset)), 16)
			_, err := readFrame(reader, 8, unbudgeted)
			if !errors.Is(err, errFrameTooLarge) || !errors.Is(err, reset) {
				t.Fatalf("error = %v, want errFrameTooLarge wrapping the connection error", err)
			}
		})
	}
}

func TestExtractJSONPayloadIsStrictForRawFramesAndAcceptsSyslogPrefixes(t *testing.T) {
	record := `{"log_version":"v3.0.0","type":"THOR message","meta":{"hostname":"H","scan_id":"S"}}`
	for name, frame := range map[string]string{
		"raw":           record,
		"syslog prefix": `<134>1 2026-08-22T12:00:00Z host thor - - - ` + record,
		"escaped":       `<134>thor msg="{\"log_version\":\"v3.0.0\",\"type\":\"THOR message\",\"meta\":{\"hostname\":\"H\",\"scan_id\":\"S\"}}"`,
	} {
		t.Run(name, func(t *testing.T) {
			payload, err := extractJSONPayload([]byte(frame))
			if err != nil {
				t.Fatalf("extract: %v", err)
			}
			if string(payload) != record {
				t.Fatalf("payload = %q, want %q", payload, record)
			}
		})
	}
	for name, frame := range map[string]string{
		"trailing":          record + " trailing",
		"concatenated":      record + record,
		"prefixed trailing": `<134>host ` + record + " trailing",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := extractJSONPayload([]byte(frame)); err == nil {
				t.Fatal("invalid raw frame was accepted")
			}
		})
	}
}

func TestParseRecordRequiresTHORJSONLogV3(t *testing.T) {
	valid := `{"log_version":"v3.0.0","type":"THOR message","meta":{"hostname":"H","scan_id":"S"},"fields":{"unrelated":"shape"}}`
	if _, _, err := parseRecord([]byte(valid)); err != nil {
		t.Fatalf("valid v3 record: %v", err)
	}
	for _, invalid := range []string{
		`{"log_version":"v2.0.0","type":"THOR message"}`,
		`{"type":"THOR message"}`,
		`{"log_version":"v3.0.0","type":"other"}`,
	} {
		if _, _, err := parseRecord([]byte(invalid)); err == nil {
			t.Fatalf("invalid record accepted: %s", invalid)
		}
	}
	invalidUTF8 := append([]byte(valid), 0xff)
	if _, _, err := parseRecord(invalidUTF8); err == nil {
		t.Fatal("invalid UTF-8 record accepted")
	}
	tooLongHost := strings.Repeat("h", 256)
	tooLongIdentity := strings.Replace(valid, `"hostname":"H"`, `"hostname":"`+tooLongHost+`"`, 1)
	if _, _, err := parseRecord([]byte(tooLongIdentity)); err == nil {
		t.Fatal("oversized hostname accepted")
	}
}

func TestReportCountsRejectsMalformedAndNegativeMapsWithoutRejectingRecord(t *testing.T) {
	for _, fields := range []string{
		`{"assessments":{"alerts":-1}}`,
		`{"assessments":{"alerts":"one"}}`,
		`{"assessments":[]}`,
	} {
		record := `{"log_version":"v3.0.0","type":"THOR message","message":"Assessments","meta":{"module":"Report"},"fields":` + fields + `}`
		_, envelope, err := parseRecord([]byte(record))
		if err != nil {
			t.Fatalf("base record rejected for open fields: %v", err)
		}
		if _, ok := reportCounts(envelope, "assessments"); ok {
			t.Fatalf("invalid counters accepted: %s", fields)
		}
	}
}

func FuzzExtractJSONPayloadDoesNotPanic(f *testing.F) {
	f.Add([]byte(`{"log_version":"v3.0.0","type":"THOR message"}`))
	f.Add([]byte{0xff, '{', '}', '\n'})
	f.Fuzz(func(t *testing.T, input []byte) {
		if len(input) > 64<<10 {
			t.Skip()
		}
		_, _ = extractJSONPayload(bytes.Clone(input))
	})
}
