package importer

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"
)

type readLineResult struct {
	line     string
	oversize *oversizeLine
}

// readAllLines reads input with an importLineReader of limit whose buffered
// reader holds bufferBytes, the size of the fragments the reader sees.
func readAllLines(t *testing.T, input string, limit, bufferBytes int) []readLineResult {
	t.Helper()
	reader := &importLineReader{reader: bufio.NewReaderSize(strings.NewReader(input), bufferBytes), limit: limit}
	var lines []readLineResult
	for {
		line, oversize, read, err := reader.next()
		if read {
			lines = append(lines, readLineResult{line, oversize})
		}
		if err == io.EOF {
			return lines
		}
		if err != nil {
			t.Fatalf("next() error = %v", err)
		}
	}
}

func TestImportLineReaderSplitsAndTrimsLinesLikeReadString(t *testing.T) {
	for _, test := range []struct {
		name  string
		input string
		want  []string
	}{
		{"empty input", "", nil},
		{"line feeds", "a\nbc\n", []string{"a", "bc"}},
		{"last line without line feed", "a\nbc", []string{"a", "bc"}},
		{"empty lines", "\n\na\n\n", []string{"", "", "a", ""}},
		{"CRLF and stray carriage returns", "a\r\nb\r\r\n\r\nc\rd\r", []string{"a", "b", "", "c\rd"}},
		{"byte order mark on line 1 only", utf8ByteOrderMarkBytes + "a\n" + utf8ByteOrderMarkBytes + "b\n", []string{"a", utf8ByteOrderMarkBytes + "b"}},
		{"byte order mark alone", utf8ByteOrderMarkBytes, []string{""}},
		{"lines longer than the buffer", strings.Repeat("x", 40) + "\r\n" + strings.Repeat("y", 17), []string{strings.Repeat("x", 40), strings.Repeat("y", 17)}},
		{"carriage returns across fragments", "ab" + strings.Repeat("\r", 40) + "cd\r\r\n" + "ef" + strings.Repeat("\r", 40) + "\n", []string{"ab" + strings.Repeat("\r", 40) + "cd", "ef"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := readAllLines(t, test.input, 1024, 16)
			if len(got) != len(test.want) {
				t.Fatalf("read %d lines %+v, want %q", len(got), got, test.want)
			}
			for index, line := range got {
				if line.oversize != nil || line.line != test.want[index] {
					t.Fatalf("line %d = %q (oversize %+v), want %q", index+1, line.line, line.oversize, test.want[index])
				}
			}
		})
	}
}

func TestImportLineReaderAppliesTheLimitToTheLineWithoutTerminator(t *testing.T) {
	const limit = 32
	atLimit := strings.Repeat("a", limit)
	for _, test := range []struct {
		name         string
		input        string
		wantOversize int64 // 0 when the line is kept
	}{
		{"at the limit", atLimit + "\n", 0},
		{"at the limit with CRLF", atLimit + "\r\n", 0},
		{"at the limit with carriage returns past the buffer", atLimit + strings.Repeat("\r", 50) + "\n", 0},
		{"at the limit without line feed", atLimit, 0},
		{"one byte over", atLimit + "b\n", limit + 1},
		{"one byte over without line feed", atLimit + "b", limit + 1},
		{"over after carriage returns", atLimit + strings.Repeat("\r", 50) + "b\r\n", limit + 51},
	} {
		t.Run(test.name, func(t *testing.T) {
			// The line after a line feed is read in full.
			input, wantLines := test.input, 1
			if strings.HasSuffix(input, "\n") {
				input, wantLines = input+"next\n", 2
			}
			got := readAllLines(t, input, limit, 16)
			if len(got) != wantLines || wantLines == 2 && (got[1].line != "next" || got[1].oversize != nil) {
				t.Fatalf("read %+v, want %d lines", got, wantLines)
			}
			line := strings.TrimRight(test.input, "\r\n")
			if test.wantOversize == 0 {
				if got[0].oversize != nil || got[0].line != line {
					t.Fatalf("line = %q (oversize %+v), want %q kept", got[0].line, got[0].oversize, line)
				}
				return
			}
			oversize := got[0].oversize
			if oversize == nil {
				t.Fatalf("line of %d bytes kept, want it oversize", len(got[0].line))
			}
			if oversize.size != test.wantOversize || oversize.sha256 != sha256Hex(line) || oversize.limit != limit {
				t.Fatalf("oversize = %+v, want %d bytes with SHA-256 %s and limit %d", oversize, test.wantOversize, sha256Hex(line), limit)
			}
		})
	}
}

func TestImportLineReaderKeepsTheStartAndEndOfAnOversizeLine(t *testing.T) {
	// Both cuts, after the first and before the last 1024 bytes, fall inside an "ä".
	start := strings.Repeat("s", oversizeLinePreviewBytes-1) + "ä"
	end := strings.Repeat("e", oversizeLinePreviewBytes-2) + "Z"
	line := start + strings.Repeat("m", 3000) + "ä" + end
	got := readAllLines(t, line+"\r\n", 64, 16)
	if len(got) != 1 || got[0].oversize == nil {
		t.Fatalf("read %+v, want one oversize line", got)
	}
	want := fmt.Sprintf("%s...[%d bytes omitted]...%s",
		strings.Repeat("s", oversizeLinePreviewBytes-1), len(line)-2*(oversizeLinePreviewBytes-1), end)
	if got[0].line != want {
		t.Fatalf("preview = %q\nwant      %q", got[0].line, want)
	}
	if got[0].oversize.size != int64(len(line)) || got[0].oversize.sha256 != sha256Hex(line) {
		t.Fatalf("oversize = %+v, want %d bytes with SHA-256 %s", got[0].oversize, len(line), sha256Hex(line))
	}
	diagnostic := got[0].oversize.diagnostic()
	if diagnostic.kind != diagnosticOversizeLine || !strings.Contains(diagnostic.message, fmt.Sprintf("line of %d bytes", len(line))) {
		t.Fatalf("diagnostic = %+v, want %s naming the line length", diagnostic, diagnosticOversizeLine)
	}

	// The end of a line shorter than both previews does not repeat its start.
	got = readAllLines(t, strings.Repeat("x", oversizeLinePreviewBytes)+"yz", 64, 16)
	if want := strings.Repeat("x", oversizeLinePreviewBytes) + "...[0 bytes omitted]...yz"; len(got) != 1 || got[0].line != want {
		t.Fatalf("read %+v, want preview %q", got, want)
	}
}

// lineSource is an input of one line of size bytes and the line "next",
// generated while it is read.
type lineSource struct {
	size, offset int64
}

const lineSourceEnd = "\nnext\n"

func (s *lineSource) Read(p []byte) (int, error) {
	if s.offset == s.size+int64(len(lineSourceEnd)) {
		return 0, io.EOF
	}
	n := 0
	for ; n < len(p) && s.offset < s.size+int64(len(lineSourceEnd)); n++ {
		if s.offset < s.size {
			p[n] = 'x'
		} else {
			p[n] = lineSourceEnd[s.offset-s.size]
		}
		s.offset++
	}
	return n, nil
}

func TestImportLineReaderDoesNotHoldAnOversizeLine(t *testing.T) {
	const limit = 1 << 20
	const size = 64 << 20
	reader := newImportLineReader(&lineSource{size: size}, limit)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, oversize, _, err := reader.next()
	runtime.ReadMemStats(&after)
	if err != nil || oversize == nil || oversize.size != size {
		t.Fatalf("next() = oversize %+v, error %v; want a %d-byte oversize line", oversize, err, size)
	}
	// The read buffer and at most the limit of the line, never the line.
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 8*limit {
		t.Fatalf("reading a %d-byte line allocated %d bytes, want at most %d", size, allocated, 8*limit)
	}
	if line, oversize, read, err := reader.next(); !read || line != "next" || oversize != nil || err != nil {
		t.Fatalf("next() = %q, %+v, %t, %v; want the next line", line, oversize, read, err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("disk on fire") }

func TestImportLineReaderReturnsReadErrorsWithTheLineSoFar(t *testing.T) {
	reader := newImportLineReader(io.MultiReader(strings.NewReader("a\nbc"), failingReader{}), 1024)
	if line, _, read, err := reader.next(); line != "a" || !read || err != nil {
		t.Fatalf("next() = %q, %t, %v; want line a", line, read, err)
	}
	if line, _, read, err := reader.next(); line != "bc" || !read || err == nil || err.Error() != "disk on fire" {
		t.Fatalf("next() = %q, %t, %v; want line bc and the read error", line, read, err)
	}
}
