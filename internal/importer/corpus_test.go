package importer

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestReferenceLogCorpusLossless(t *testing.T) {
	if os.Getenv("THOR_LENS_RUN_REFERENCE_CORPUS") != "1" {
		t.Skip("set THOR_LENS_RUN_REFERENCE_CORPUS=1 to import every references/logs fixture")
	}

	logDir := filepath.Clean(filepath.Join("..", "..", "references", "logs"))
	entries, err := os.ReadDir(logDir)
	if err != nil {
		t.Fatalf("read reference log directory: %v", err)
	}

	var paths []string
	for _, entry := range entries {
		if !entry.IsDir() {
			paths = append(paths, filepath.Join(logDir, entry.Name()))
		}
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		t.Fatal("reference log directory is empty")
	}

	type summary struct {
		InputLines       int64
		NormalizedLines  int64
		FallbackLines    int64
		TimelineRows     int64
		UntimedRows      int64
		ParseErrors      int64
		TimestampErrors  int64
		Diagnostics      int64
		ObjectTypeCounts map[string]int64
	}
	summaries := make(map[string][]summary)

	for index, path := range paths {
		path := path
		index := index
		t.Run(filepath.Base(path), func(t *testing.T) {
			caseDir := filepath.Join(t.TempDir(), "case")
			result, err := Run(Config{
				LogPaths:  []string{path},
				CaseName:  "reference-corpus",
				CaseDir:   caseDir,
				EventsDir: filepath.Join(caseDir, "events"),
				Workers:   4,
			})
			if err != nil {
				t.Fatalf("import reference log: %v", err)
			}
			if result.InputLines != result.NormalizedLines+result.FallbackLines {
				t.Fatalf(
					"unaccounted lines: input=%d normalized=%d fallback=%d",
					result.InputLines,
					result.NormalizedLines,
					result.FallbackLines,
				)
			}
			if result.TimelineRows < result.InputLines {
				t.Fatalf("timeline rows %d are less than input lines %d", result.TimelineRows, result.InputLines)
			}

			meta, err := timeline.LoadCaseMeta(caseDir)
			if err != nil {
				t.Fatalf("load case metadata: %v", err)
			}
			if meta.InputLines != result.InputLines ||
				meta.NormalizedLines != result.NormalizedLines ||
				meta.FallbackLines != result.FallbackLines ||
				meta.TimelineRows != result.TimelineRows {
				t.Fatalf("published metadata does not match import result")
			}
			if meta.ObjectTypeCounts[unparsedObjectType] != result.FallbackLines {
				t.Fatalf(
					"unparsed event count=%d, want fallback lines=%d",
					meta.ObjectTypeCounts[unparsedObjectType],
					result.FallbackLines,
				)
			}
			if result.Diagnostics > 0 {
				reportPath := filepath.Join(caseDir, result.ParseErrorReport)
				if count := countJSONLLines(t, reportPath); count != result.Diagnostics {
					t.Fatalf("diagnostic records=%d, want %d", count, result.Diagnostics)
				}
			}

			key := logicalSourceName(path)
			summaries[key] = append(summaries[key], summary{
				InputLines:       result.InputLines,
				NormalizedLines:  result.NormalizedLines,
				FallbackLines:    result.FallbackLines,
				TimelineRows:     result.TimelineRows,
				UntimedRows:      result.UntimedRows,
				ParseErrors:      result.ParseErrors,
				TimestampErrors:  result.TimestampErrors,
				Diagnostics:      result.Diagnostics,
				ObjectTypeCounts: meta.ObjectTypeCounts,
			})

			t.Logf(
				"[%d/%d] lines=%d normalized=%d fallback=%d events=%d untimed=%d diagnostics=%d",
				index+1,
				len(paths),
				result.InputLines,
				result.NormalizedLines,
				result.FallbackLines,
				result.TimelineRows,
				result.UntimedRows,
				result.Diagnostics,
			)
		})
	}

	for source, sourceSummaries := range summaries {
		if len(sourceSummaries) < 2 {
			continue
		}
		for i := 1; i < len(sourceSummaries); i++ {
			if !reflect.DeepEqual(sourceSummaries[0], sourceSummaries[i]) {
				t.Fatalf("compressed and uncompressed summaries differ for %s", source)
			}
		}
	}
}

func countJSONLLines(t *testing.T, path string) int64 {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open JSONL file %s: %v", path, err)
	}
	defer file.Close()

	reader := bufio.NewReaderSize(file, 1024*1024)
	var count int64
	for {
		line, err := reader.ReadString('\n')
		if strings.TrimRight(line, "\r\n") != "" {
			count++
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read JSONL file %s: %v", path, err)
		}
	}
	return count
}
