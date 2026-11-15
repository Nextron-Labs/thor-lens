package ingest

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"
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

// An octet-counted frame takes budget as its bytes arrive, as a newline frame
// does, and not the length it declares: a sender that declares a large frame
// and stops holds only what it sent.
func TestReadFrameChargesAnOctetCountedFrameAsItsBytesArrive(t *testing.T) {
	const declared = 1 << 20
	sent := strings.Repeat("x", 10_000)
	for name, test := range map[string]struct {
		input      string
		maxCharged int
	}{
		"stops":    {input: fmt.Sprintf("%d %s", declared, sent), maxCharged: 2 * len(sent)},
		"complete": {input: fmt.Sprintf("%d %s", len(sent), sent), maxCharged: len(sent) + len("10000 ")},
	} {
		t.Run(name, func(t *testing.T) {
			charged := 0
			frame, err := readFrame(bufio.NewReaderSize(strings.NewReader(test.input), 4096), declared,
				func(n int) error { charged += n; return nil })
			if name == "complete" && (err != nil || string(frame) != sent) {
				t.Fatalf("complete frame: %d bytes, %v; want the %d bytes sent", len(frame), err, len(sent))
			}
			if name == "stops" && (err == nil || string(frame) != test.input) {
				t.Fatalf("frame the sender stopped: %d bytes, %v; want the %d bytes sent and an error", len(frame), err, len(test.input))
			}
			if charged > test.maxCharged {
				t.Fatalf("%d bytes charged after %d bytes of a frame that declares %d, want at most %d",
					charged, len(sent), declared, test.maxCharged)
			}
		})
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

// readFrames reads input with readFrame until it fails and returns the
// frames and the error.
func readFrames(input string, maxBytes int) ([]string, error) {
	reader := bufio.NewReaderSize(strings.NewReader(input), 16)
	var frames []string
	for {
		frame, err := readFrame(reader, maxBytes, unbudgeted)
		if err != nil {
			return frames, err
		}
		frames = append(frames, string(frame))
	}
}

func TestReadFrameDigitsOnlyLine(t *testing.T) {
	for name, test := range map[string]struct {
		input  string
		frames []string
	}{
		"before a record":    {"123\n{\"a\":1}\n", []string{"123", `{"a":1}`}},
		"after a record":     {"{\"a\":1}\n42\n{\"b\":2}\n", []string{`{"a":1}`, "42", `{"b":2}`}},
		"crlf":               {"123\r\n{\"a\":1}\r\n", []string{"123", `{"a":1}`}},
		"before a blank":     {"7\n\nlast\n", []string{"7", "", "last"}},
		"nineteen digits":    {"1234567890123456789\nnext\n", []string{"1234567890123456789", "next"}},
		"before octet frame": {"9\n3 abc", []string{"9", "abc"}},
	} {
		t.Run(name, func(t *testing.T) {
			frames, err := readFrames(test.input, 1024)
			if !errors.Is(err, io.EOF) || !slices.Equal(frames, test.frames) {
				t.Fatalf("frames = %q, %v; want %q, EOF", frames, err, test.frames)
			}
		})
	}
	// A line of digits must not take the frame size limit from the next
	// line: a record of the maximum size after it is still read.
	record := strings.Repeat("x", 8)
	frames, err := readFrames("12\n"+record+"\n123456789\n"+record+"\n", 8)
	if !slices.Equal(frames, []string{"12", record}) || err != errFrameTooLarge {
		t.Fatalf("frames = %q, %v; want %q and the bare errFrameTooLarge for the nine digits", frames, err, []string{"12", record})
	}
}

// A line of digits alone is a frame of its own, rejected like any other line
// without a JSON object, and the record after it is the next frame.
func TestReceiverRejectsADigitsOnlyLineAsItsOwnFrame(t *testing.T) {
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "digits-only-line", ListenAddress: "127.0.0.1:0", MaxRecordBytes: minimumRecordBytes,
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()
	small := v3Record("THOR message", "Info", "Startup", "HOST", "scan", "started", `{}`)
	largest := v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "finding", `{"pad":""}`)
	largest = strings.Replace(largest, `"pad":""`, `"pad":"`+strings.Repeat("x", minimumRecordBytes-len(largest))+`"`, 1)
	connection := dialReceiver(t, receiver)
	if _, err := fmt.Fprintf(connection, "42\n%s\n7\n%s\n", largest, small); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = connection.Close()
	snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
		return snapshot.ActiveConnections == 0 && snapshot.Records+snapshot.Rejected >= 2
	})
	if snapshot.Records != 2 || snapshot.Rejected != 2 || snapshot.Diagnostics != 2 {
		t.Fatalf("records=%d rejected=%d diagnostics=%d; want both records and the two digit lines rejected",
			snapshot.Records, snapshot.Rejected, snapshot.Diagnostics)
	}
}

// TestExtractJSONPayloadTakesLinearTimeOnBraceHeavyFrames bounds the time
// for 1 MiB brace-heavy frames. A search that tries each '{' with a pass
// over the rest of the frame takes minutes for them.
func TestExtractJSONPayloadTakesLinearTimeOnBraceHeavyFrames(t *testing.T) {
	const limit = 5 * time.Second
	for _, shape := range braceHeavyFrames {
		t.Run(shape.name, func(t *testing.T) {
			input := []byte(shape.frame(1 << 20))
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = extractJSONPayload(input)
			}()
			select {
			case <-done:
			case <-time.After(limit):
				t.Fatalf("extractJSONPayload took more than %v for a %d-byte frame", limit, len(input))
			}
		})
	}
}

// FuzzReadFrame reads input without spaces, so no frame is octet-counted:
// each line is one frame, without a carriage return before its newline.
func FuzzReadFrame(f *testing.F) {
	f.Add([]byte("123\n{\"a\":1}\n"))
	f.Add([]byte("first\r\n\n\r\nlast"))
	f.Add([]byte("12345678901234567890123\nnext\n"))
	f.Add([]byte(strings.Repeat("x", 40) + "\nabc\r\n9\r\n0"))
	f.Add([]byte("1234567890123456\n12345678901234567\n12\r"))
	f.Fuzz(func(t *testing.T, input []byte) {
		const maximum = 16
		input = bytes.ReplaceAll(input, []byte{' '}, []byte{'_'})
		reader := bufio.NewReaderSize(bytes.NewReader(input), 16)
		for _, line := range bytes.SplitAfter(input, []byte{'\n'}) {
			if len(line) == 0 {
				break
			}
			charged := 0
			frame, err := readFrame(reader, maximum, func(n int) error { charged += n; return nil })
			terminated := line[len(line)-1] == '\n'
			want := line
			if terminated {
				want = bytes.TrimSuffix(line[:len(line)-1], []byte{'\r'})
			}
			digits := 0
			for digits < len(line) && line[digits] >= '0' && line[digits] <= '9' {
				digits++
			}
			switch {
			case digits >= 20 || (digits > 0 && digits == len(line)):
				// An overlong or unterminated length; the stream cannot be
				// followed past it.
				if err == nil {
					t.Fatalf("line %q: frame %q without an error", line, frame)
				}
				return
			case len(want) > maximum:
				if !errors.Is(err, errFrameTooLarge) || (terminated && err != errFrameTooLarge) {
					t.Fatalf("line %q: error = %v, want errFrameTooLarge", line, err)
				}
				if !terminated {
					return
				}
			case err != nil || !bytes.Equal(frame, want):
				t.Fatalf("line %q: frame = %q, %v; want %q", line, frame, err, want)
			case charged < len(frame):
				t.Fatalf("line %q: %d bytes charged for a frame of %d", line, charged, len(frame))
			}
		}
		if frame, err := readFrame(reader, maximum, unbudgeted); !errors.Is(err, io.EOF) {
			t.Fatalf("after the last line: frame = %q, %v; want EOF", frame, err)
		}
	})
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
		if len(input) > defaultMaxRecordBytes {
			t.Skip()
		}
		_, _ = extractJSONPayload(bytes.Clone(input))
	})
}
