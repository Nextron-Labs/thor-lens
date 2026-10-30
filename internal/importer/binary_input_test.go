package importer

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"errors"
	"math/rand/v2"
	"strings"
	"testing"
)

// noisyBytes returns size bytes that look like compressed data: every byte
// value, NUL among them, in no order.
func noisyBytes(size int) []byte {
	source := rand.New(rand.NewPCG(1, 2))
	data := make([]byte, size)
	for index := range data {
		data[index] = byte(source.UintN(256))
	}
	return data
}

func zipArchive(t *testing.T, name, content string) []byte {
	t.Helper()
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	member, err := writer.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := member.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

func tarArchive(t *testing.T, name, content string) []byte {
	t.Helper()
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	if err := writer.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

// encodeUTF32LE returns text as UTF-32 little endian without a byte order mark.
func encodeUTF32LE(text string) []byte {
	encoded := make([]byte, 0, 4*len(text))
	for _, r := range text {
		encoded = append(encoded, byte(r), byte(r>>8), byte(r>>16), byte(r>>24))
	}
	return encoded
}

// Binary content is not a log. Read line by line it became hundreds of
// "Unparsed input record" rows of replacement characters next to a real log,
// and alone it failed with a line count that means nothing for binary data.
// The import refuses it, names the file and, for an archive or a compression
// the importer does not read, names the format.
func TestImportRefusesBinaryInput(t *testing.T) {
	logLines := numberedAuditTrailLines(40)
	utf16Text := encodeUTF16(logLines, false)[2:] // without its byte order mark
	for _, test := range []struct {
		name    string
		file    string
		content []byte
		want    string
	}{
		{"random bytes", "random.bin", noisyBytes(64 * 1024), "binary input is not supported: the content holds NUL bytes"},
		{"executable", "thor.jsonl", append([]byte("\x7fELF\x02\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00"), logLines...), "binary input is not supported: the content holds NUL bytes"},
		{"UTF-16LE text without byte order mark", "powershell.jsonl", utf16Text, "binary input is not supported: the content holds NUL bytes"},
		{"UTF-32LE text without byte order mark", "utf32.jsonl", encodeUTF32LE(logLines), "binary input is not supported: the content holds NUL bytes"},
		{"Gzip of random bytes", "random.jsonl.gz", gzipBytes(t, noisyBytes(16*1024)), "binary input is not supported: the content holds NUL bytes"},
		{"ZIP archive of a log", "logs.zip", zipArchive(t, "audit.jsonl", logLines), "binary input is not supported: the content is a ZIP archive"},
		{"ZIP archive under a log name", "audit.jsonl", zipArchive(t, "audit.jsonl", logLines), "binary input is not supported: the content is a ZIP archive"},
		{"TAR archive of a log", "logs.tar", tarArchive(t, "audit.jsonl", logLines), "binary input is not supported: the content is a TAR archive"},
		{"Gzip-compressed TAR archive", "logs.tar.gz", gzipBytes(t, tarArchive(t, "audit.jsonl", logLines)), "binary input is not supported: the content is a TAR archive"},
		{"7-Zip archive", "logs.7z", append([]byte("7z\xbc\xaf\x27\x1c\x00\x04"), noisyBytes(4096)...), "binary input is not supported: the content is a 7-Zip archive"},
		{"XZ data", "audit.jsonl.xz", append([]byte("\xfd7zXZ\x00\x00\x04\xe6\xd6\xb4\x46"), noisyBytes(4096)...), "binary input is not supported: the content is XZ data"},
		{"Bzip2 data", "audit.jsonl.bz2", append([]byte("BZh91AY&SY"), noisyBytes(4096)...), "binary input is not supported: the content is Bzip2 data"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := writeLogFile(t, test.file, string(test.content))
			if _, err := DetectFormat(path); !errors.Is(err, ErrBinaryInput) {
				t.Errorf("DetectFormat() error = %v, want ErrBinaryInput", err)
			}
			valid := writeLogFile(t, "valid.jsonl", auditTrailLine+"\n")
			for _, run := range []struct {
				label  string
				inputs []string
			}{
				{"alone", []string{path}},
				{"next to a log", []string{valid, path}},
			} {
				parent, _, err := runSniffingImport(t, run.inputs...)
				if err == nil || !strings.Contains(err.Error(), path+": "+test.want) {
					t.Errorf("%s: Run() error = %v; want it to name the file and say %q", run.label, err, test.want)
				}
				requireNothingStaged(t, parent, "sniffing")
			}
		})
	}
}

// What stays text: zero bytes at the start or the end of a line, as tape and
// block-device copies pad a log and as a torn write leaves it (the receiver
// keeps such a tail in its spool, ends it with a line feed and appends the
// next records), a NUL byte past the start of a log, and text whose bytes are
// not valid UTF-8. They import as before, the zero bytes and the line with the
// NUL byte as unparsed records.
func TestImportKeepsTextWithZeroBytesOfTornOrPaddedWrites(t *testing.T) {
	logLines := numberedAuditTrailLines(100) // about 22 KiB
	zeros := func(count int) string { return strings.Repeat("\x00", count) }
	for _, test := range []struct {
		name       string
		content    string
		normalized int64
		fallback   int64
	}{
		{"a short log padded to a 512-byte block", auditTrailLine + "\n" + zeros(512-len(auditTrailLine)-1), 1, 1},
		{"a short log and a 64 KiB block of zero bytes", auditTrailLine + "\n" + zeros(64*1024), 1, 1},
		{"zeros of a torn write, a line feed and more records", auditTrailLine + "\n" + zeros(700) + "\n" + untimedAuditTrailLine + "\n", 2, 1},
		{"a cut-off record filled up with zeros, then more records", auditTrailLine + "\n" + auditTrailLine[:60] + zeros(400) + "\n" + untimedAuditTrailLine + "\n", 2, 1},
		{"a log that starts with a line of zeros", zeros(512) + "\n" + auditTrailLine + "\n", 1, 1},
		{"a NUL byte after the first 8 KiB", logLines + "broken \x00 line\n", 100, 1},
		{"bytes that are not UTF-8 at the start", "\xc3\x28 \xff not UTF-8\n" + auditTrailLine + "\n", 1, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, result, err := runSniffingImport(t, writeLogFile(t, "input.jsonl", test.content))
			if err != nil {
				t.Fatalf("Run() error = %v", err)
			}
			if result.NormalizedLines != test.normalized || result.FallbackLines != test.fallback {
				t.Fatalf("normalized=%d fallback=%d; want %d, %d",
					result.NormalizedLines, result.FallbackLines, test.normalized, test.fallback)
			}
		})
	}
}
