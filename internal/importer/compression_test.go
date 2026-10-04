package importer

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func encodeZstandardLog(t *testing.T, content string) []byte {
	t.Helper()
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderCRC(true))
	if err != nil {
		t.Fatalf("create Zstandard encoder: %v", err)
	}
	defer encoder.Close()
	return encoder.EncodeAll([]byte(content), nil)
}

func TestDetectFormatZstandard(t *testing.T) {
	for _, test := range []struct {
		name    string
		content string
		want    LogFormat
	}{
		{"audit.jsonl.zst", auditTrailLine + "\n", FormatAuditTrail},
		{"audit.jsonl.zstd", auditTrailLine + "\n", FormatAuditTrail},
		{"standard.json.ZST", v3ThorFindingLine + "\n", FormatThorLog},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := writeLogFile(t, test.name, string(encodeZstandardLog(t, test.content)))
			got, err := DetectFormat(path)
			if err != nil || got != test.want {
				t.Fatalf("DetectFormat() = %s, %v; want %s", got, err, test.want)
			}
		})
	}
}

func TestZstandardImportsPreservePlainEventIdentity(t *testing.T) {
	content := auditTrailLine + "\n" + untimedAuditTrailLine + "\n"
	inputs := []string{
		writeLogFile(t, "input.jsonl", content),
		writeGzipLogFile(t, "input.jsonl.gz", content),
		writeLogFile(t, "input.jsonl.zst", string(encodeZstandardLog(t, content))),
		writeLogFile(t, "input.jsonl.ZSTD", string(encodeZstandardLog(t, content))),
	}
	var plainEvents []string
	for _, input := range inputs {
		t.Run(filepath.Base(input), func(t *testing.T) {
			caseDir := filepath.Join(t.TempDir(), "case")
			result, err := Run(Config{
				LogPaths: []string{input}, CaseName: "equivalent", CaseDir: caseDir,
				EventsDir: filepath.Join(caseDir, "events"), Workers: 2,
			})
			if err != nil {
				t.Fatalf("Run() error = %v", err)
			}
			stat, err := os.Stat(input)
			if err != nil {
				t.Fatal(err)
			}
			if result.InputLines != 2 || result.InputBytes != stat.Size() || result.ParseErrors != 0 {
				t.Fatalf("import counts: lines=%d bytes=%d errors=%d; want 2, %d, 0", result.InputLines, result.InputBytes, result.ParseErrors, stat.Size())
			}
			events := readEventIdentity(t, caseDir)
			if plainEvents == nil {
				plainEvents = events
			} else if !reflect.DeepEqual(plainEvents, events) {
				t.Fatalf("compressed event identity differs: got %v; want %v", events, plainEvents)
			}
		})
	}
}

func TestCorruptZstandardImportDoesNotPublish(t *testing.T) {
	valid := encodeZstandardLog(t, auditTrailLine+"\n")
	badChecksum := append([]byte(nil), valid...)
	badChecksum[len(badChecksum)-1] ^= 0xff
	for _, test := range []struct {
		name string
		data []byte
	}{
		{"invalid header", []byte("not Zstandard data")},
		{"truncated frame", valid[:len(valid)-2]},
		{"bad checksum after valid frame", append(append([]byte(nil), valid...), badChecksum...)},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := writeLogFile(t, "broken.jsonl.zst", string(test.data))
			caseDir := filepath.Join(t.TempDir(), "case")
			_, err := Run(Config{
				LogPaths: []string{input}, CaseName: "broken", CaseDir: caseDir,
				EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
			})
			if err == nil {
				t.Fatal("corrupt compressed input was accepted")
			}
			if _, statErr := os.Stat(caseDir); !os.IsNotExist(statErr) {
				t.Fatalf("failed import published case: %v", statErr)
			}
		})
	}
}
