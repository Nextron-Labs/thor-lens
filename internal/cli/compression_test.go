package cli

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestCollectLogPathsIncludesZstandardLogs(t *testing.T) {
	reset := captureImportFlags()
	defer reset()
	dir := t.TempDir()
	names := []string{"a.jsonl.zst", "b.json.ZSTD", "c.log.zstd", "notes.txt.zst", "archive.zip"}
	for _, name := range names {
		writeEmptyFile(t, filepath.Join(dir, name))
	}
	importLogDir = dir
	paths, err := collectLogPaths()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(dir, names[0]), filepath.Join(dir, names[1]), filepath.Join(dir, names[2])}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("collectLogPaths() = %v; want %v", paths, want)
	}
}

func TestDedupeAllCompressionVariants(t *testing.T) {
	for _, test := range []struct {
		name  string
		paths []string
		want  []string
	}{
		{
			name:  "prefer plain regardless of order",
			paths: []string{"scan.jsonl.ZST", "scan.jsonl.gz", "scan.jsonl", "scan.jsonl.zstd"},
			want:  []string{"scan.jsonl"},
		},
		{
			name:  "keep first compressed variant",
			paths: []string{"scan.jsonl.zstd", "scan.jsonl.gz", "scan.jsonl.ZST", "scan.jsonl.zstd"},
			want:  []string{"scan.jsonl.zstd"},
		},
		{
			name:  "preserve distinct directory sources",
			paths: []string{"host-a/scan.jsonl.zst", "host-b/scan.jsonl.gz"},
			want:  []string{"host-a/scan.jsonl.zst", "host-b/scan.jsonl.gz"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := dedupeCompressedLogPairs(test.paths); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("dedupeCompressedLogPairs() = %v; want %v", got, test.want)
			}
		})
	}
}
