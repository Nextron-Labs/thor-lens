package timeline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// meta.json records the format it has. A file written before it did has
// today's format.
func TestCaseMetaFormatVersion(t *testing.T) {
	t.Run("save writes it", func(t *testing.T) {
		caseDir := t.TempDir()
		if err := (&CaseMeta{CaseName: "versioned"}).Save(caseDir); err != nil {
			t.Fatalf("Save() error = %v", err)
		}
		fields := readMetaFields(t, caseDir)
		if string(fields["format_version"]) != "1" {
			t.Fatalf("meta.json format_version = %s, want 1", fields["format_version"])
		}
	})

	t.Run("a file without it loads", func(t *testing.T) {
		caseDir := t.TempDir()
		writeMetaFile(t, caseDir, `{"case_name":"before","tool_version":"0.6.0","timeline_rows":3}`)
		meta, err := LoadCaseMeta(caseDir)
		if err != nil {
			t.Fatalf("LoadCaseMeta() error = %v", err)
		}
		if meta.CaseName != "before" || meta.TimelineRows != 3 {
			t.Fatalf("LoadCaseMeta() = %+v, want the stored fields", meta)
		}
	})

	t.Run("a newer one is refused", func(t *testing.T) {
		caseDir := t.TempDir()
		writeMetaFile(t, caseDir, `{"case_name":"later","format_version":99}`)
		_, err := LoadCaseMeta(caseDir)
		if err == nil {
			t.Fatal("LoadCaseMeta() read the meta.json of a newer format")
		}
		for _, want := range []string{"meta.json", "format version 99", "newer THOR Lens"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("LoadCaseMeta() error = %q, want it to contain %q", err, want)
			}
		}
	})
}

func writeMetaFile(t *testing.T, caseDir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(caseDir, "meta.json"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readMetaFields(t *testing.T, caseDir string) map[string]json.RawMessage {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(caseDir, "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	return fields
}
