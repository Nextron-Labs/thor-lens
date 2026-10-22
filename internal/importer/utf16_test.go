package importer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

// encodeUTF16 returns text as UTF-16 with a byte order mark, the way Windows
// PowerShell writes a redirected file.
func encodeUTF16(text string, bigEndian bool) []byte {
	units := utf16.Encode([]rune(text))
	encoded := make([]byte, 0, 2+2*len(units))
	if bigEndian {
		encoded = append(encoded, 0xFE, 0xFF)
	} else {
		encoded = append(encoded, 0xFF, 0xFE)
	}
	for _, unit := range units {
		if bigEndian {
			encoded = append(encoded, byte(unit>>8), byte(unit))
		} else {
			encoded = append(encoded, byte(unit), byte(unit>>8))
		}
	}
	return encoded
}

func TestDetectFormatRejectsUTF16Input(t *testing.T) {
	record := auditTrailLine + "\n"
	for _, test := range []struct {
		name    string
		file    string
		content []byte
	}{
		{"UTF-16LE with byte order mark", "input.jsonl", encodeUTF16(record, false)},
		{"UTF-16BE with byte order mark", "input.jsonl", encodeUTF16(record, true)},
		{"UTF-16LE inside gzip", "input.jsonl.gz", gzipBytes(t, encodeUTF16(record, false))},
		{"UTF-16LE byte order mark alone", "input.jsonl", []byte{0xFF, 0xFE}},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := writeLogFile(t, test.file, string(test.content))
			got, err := DetectFormat(path)
			if !errors.Is(err, ErrUnsupportedUTF16) {
				t.Fatalf("DetectFormat() error = %v, want ErrUnsupportedUTF16", err)
			}
			if got != FormatUnknown {
				t.Fatalf("DetectFormat() = %s, want %s", got, FormatUnknown)
			}
		})
	}
}

func TestDetectFormatAcceptsInputThatOnlyResemblesUTF16(t *testing.T) {
	for _, test := range []struct {
		name    string
		content string
	}{
		{"empty file", ""},
		{"single 0xFF byte", "\xff"},
		{"single 0xFE byte", "\xfe"},
		{"0xFF 0xFF", "\xff\xff\n"},
		{"0xFE 0xFE", "\xfe\xfe\n"},
		{"UTF-8 byte order mark", "\xef\xbb\xbf" + auditTrailLine + "\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := writeLogFile(t, "input.jsonl", test.content)
			if _, err := DetectFormat(path); err != nil {
				t.Fatalf("DetectFormat() error = %v, want none", err)
			}
		})
	}
}

func TestRunRejectsUTF16InputWithoutPublishingACase(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "cases", "utf16")
	valid := writeLogFile(t, "valid.jsonl", auditTrailLine+"\n")
	utf16Path := filepath.Join(dir, "powershell-redirect.jsonl")
	if err := os.WriteFile(utf16Path, encodeUTF16(auditTrailLine+"\n", false), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := Run(Config{
		LogPaths: []string{valid, utf16Path}, CaseName: "utf16", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1, LogTimezone: "UTC",
	})
	if err == nil {
		t.Fatal("Run() accepted a UTF-16 input file")
	}
	want := utf16Path + ": UTF-16 input is not supported; convert to UTF-8"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("Run() error = %q, want it to contain %q", err, want)
	}
	if _, statErr := os.Stat(caseDir); !os.IsNotExist(statErr) {
		t.Fatalf("failed import published a case: %v", statErr)
	}
	entries, readErr := os.ReadDir(filepath.Dir(caseDir))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("failed import left %d entries behind in %s", len(entries), filepath.Dir(caseDir))
	}
}
