package importer

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// numberedAuditTrailLines returns count audit trail records with distinct
// IDs, one per line.
func numberedAuditTrailLines(count int) string {
	var lines strings.Builder
	for index := 1; index <= count; index++ {
		fmt.Fprintf(&lines, `{"id":"file:C:\\Temp\\f%d.exe","object":{"type":"file","path":"C:\\Temp\\f%d.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:05:07Z"},"reasons":[{"signature":{"score":80}}],"references":null}`+"\n", index, index)
	}
	return lines.String()
}

// runSniffingImport imports paths into the case "sniffing" below a new
// directory and returns that directory with the result.
func runSniffingImport(t *testing.T, paths ...string) (string, *Result, error) {
	t.Helper()
	parent := t.TempDir()
	caseDir := filepath.Join(parent, "sniffing")
	result, err := Run(Config{
		LogPaths: paths, CaseName: "sniffing", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 2, LogTimezone: "UTC",
	})
	return parent, result, err
}

// The content decides how an input is decompressed: a compression signature
// is decoded whatever the file is called, and the events are those of the
// plain input, because the source name stays the name without the
// compression suffix.
func TestImportDecodesCompressionByContent(t *testing.T) {
	content := auditTrailLine + "\n" + untimedAuditTrailLine + "\n"
	parent, _, err := runSniffingImport(t, writeLogFile(t, "input.jsonl", content))
	if err != nil {
		t.Fatalf("plain import: %v", err)
	}
	plainEvents := readEventIdentity(t, filepath.Join(parent, "sniffing"))

	gzipContent := string(gzipBytes(t, []byte(content)))
	zstdContent := string(encodeZstandardLog(t, content))
	for _, test := range []struct {
		name    string
		file    string
		content string
	}{
		{"Gzip under a plain name", "input.jsonl", gzipContent},
		{"Zstandard under a plain name", "input.jsonl", zstdContent},
		{"Zstandard under a Gzip name", "input.jsonl.gz", zstdContent},
		{"Gzip under a Zstandard name", "input.jsonl.zst", gzipContent},
	} {
		t.Run(test.name, func(t *testing.T) {
			parent, result, err := runSniffingImport(t, writeLogFile(t, test.file, test.content))
			if err != nil {
				t.Fatalf("Run() error = %v", err)
			}
			if result.InputLines != 2 || result.NormalizedLines != 2 || result.FallbackLines != 0 {
				t.Fatalf("lines=%d normalized=%d fallback=%d; want 2, 2, 0",
					result.InputLines, result.NormalizedLines, result.FallbackLines)
			}
			if events := readEventIdentity(t, filepath.Join(parent, "sniffing")); !reflect.DeepEqual(events, plainEvents) {
				t.Fatalf("events = %v; want the plain import's %v", events, plainEvents)
			}
		})
	}
}

// A compression suffix on content without that compression's signature is a
// damaged or misnamed file. The import says so instead of a decoder error.
func TestImportRejectsCompressedNameWithoutCompressedContent(t *testing.T) {
	for _, test := range []struct {
		file string
		want string
	}{
		{"input.jsonl.gz", "the name ends in .gz, but the content is not Gzip data"},
		{"input.jsonl.zst", "the name ends in .zst, but the content is not Zstandard data"},
		{"input.jsonl.ZSTD", "the name ends in .ZSTD, but the content is not Zstandard data"},
	} {
		t.Run(test.file, func(t *testing.T) {
			path := writeLogFile(t, test.file, auditTrailLine+"\n")
			parent, _, err := runSniffingImport(t, path)
			if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Run() error = %v; want it to name %s and say %q", err, path, test.want)
			}
			requireNothingStaged(t, parent, "sniffing")
		})
	}
}

// An empty file is empty whatever its name says; like an empty plain file it
// adds no records.
func TestImportTreatsEmptyCompressedFileAsEmptyInput(t *testing.T) {
	valid := writeLogFile(t, "valid.jsonl", auditTrailLine+"\n")
	empty := writeLogFile(t, "empty.jsonl.gz", "")
	_, result, err := runSniffingImport(t, valid, empty)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.InputLines != 1 || result.NormalizedLines != 1 || result.FileResults[1].InputLines != 0 {
		t.Fatalf("lines=%d normalized=%d empty file lines=%d; want 1, 1, 0",
			result.InputLines, result.NormalizedLines, result.FileResults[1].InputLines)
	}

	parent, _, err := runSniffingImport(t, empty)
	if err == nil || !strings.Contains(err.Error(), "no input records found") {
		t.Fatalf("Run() of the empty file alone: error = %v, want no input records found", err)
	}
	requireNothingStaged(t, parent, "sniffing")
}

// Copies made through tape or block devices end in zero bytes up to a block
// boundary. gunzip ignores them after the last member, and so does the import.
func TestGzipImportIgnoresZeroPaddingAfterLastMember(t *testing.T) {
	content := auditTrailLine + "\n" + untimedAuditTrailLine + "\n"
	member := gzipBytes(t, []byte(content))
	for _, test := range []struct {
		name  string
		data  []byte
		lines int64
	}{
		{"100 zero bytes", append(bytes.Clone(member), make([]byte, 100)...), 2},
		{"one zero byte", append(bytes.Clone(member), 0), 2},
		{"a 64 KiB block of zero bytes", append(bytes.Clone(member), make([]byte, 64*1024)...), 2},
		{"two members and padding", append(append(bytes.Clone(member), member...), make([]byte, 512)...), 4},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, result, err := runSniffingImport(t, writeLogFile(t, "input.jsonl.gz", string(test.data)))
			if err != nil {
				t.Fatalf("Run() error = %v", err)
			}
			if result.InputLines != test.lines || result.NormalizedLines != test.lines {
				t.Fatalf("lines=%d normalized=%d; want %d", result.InputLines, result.NormalizedLines, test.lines)
			}
		})
	}
}

// Anything else after the last member is not padding. The import fails and
// names the file and the line it stopped at.
func TestGzipImportRejectsDataAfterLastMember(t *testing.T) {
	member := gzipBytes(t, []byte(auditTrailLine+"\n"+untimedAuditTrailLine+"\n"))
	for _, test := range []struct {
		name string
		data []byte
	}{
		{"text after the member", append(bytes.Clone(member), "GARBAGE"...)},
		{"a long run of text after the member", append(bytes.Clone(member), strings.Repeat("GARBAGE", 10)...)},
		{"text after zero padding", append(append(bytes.Clone(member), make([]byte, 512)...), 'x')},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := writeLogFile(t, "input.jsonl.gz", string(test.data))
			parent, _, err := runSniffingImport(t, path)
			if err == nil || !strings.Contains(err.Error(), "input.jsonl.gz line 3") {
				t.Fatalf("Run() error = %v; want it to name input.jsonl.gz line 3", err)
			}
			requireNothingStaged(t, parent, "sniffing")
		})
	}
}

// A truncated Gzip file fails the import with the file and the line that
// could not be read in full, not a bare "unexpected EOF".
func TestTruncatedGzipImportNamesFileAndLine(t *testing.T) {
	compressed := gzipBytes(t, []byte(numberedAuditTrailLines(2000)))
	truncated := compressed[:len(compressed)/2]

	// The line the import stops at follows the last complete line that the
	// truncated stream holds.
	decoder, err := gzip.NewReader(bytes.NewReader(truncated))
	if err != nil {
		t.Fatal(err)
	}
	readable, err := io.ReadAll(decoder)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("reading the truncated stream: %v, want unexpected EOF", err)
	}
	failedLine := bytes.Count(readable, []byte{'\n'}) + 1

	parent, _, err := runSniffingImport(t, writeLogFile(t, "input.jsonl.gz", string(truncated)))
	want := fmt.Sprintf("input.jsonl.gz line %d", failedLine)
	if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "truncated") ||
		!errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("Run() error = %v; want it to name %s, say truncated and wrap io.ErrUnexpectedEOF", err, want)
	}
	requireNothingStaged(t, parent, "sniffing")
}

// Damaged Gzip data under a plain name is decoded as Gzip, and the decoder's
// error names the file, instead of binary lines becoming unparsed rows.
func TestImportOfDamagedGzipUnderPlainNameNamesTheFile(t *testing.T) {
	path := writeLogFile(t, "input.jsonl", "\x1f\x8b\x08\x00\x00\x00\x00\x00\x00\xff"+"not deflate data\n")
	parent, _, err := runSniffingImport(t, path)
	if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "flate") {
		t.Fatalf("Run() error = %v; want the Gzip decoder's error for %s", err, path)
	}
	requireNothingStaged(t, parent, "sniffing")
}
