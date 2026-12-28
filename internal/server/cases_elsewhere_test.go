package server

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func writeCaseMeta(t *testing.T, dataDir, name string, used time.Time) {
	t.Helper()
	caseDir := filepath.Join(dataDir, "cases", name)
	if err := os.MkdirAll(caseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := filepath.Join(caseDir, "meta.json")
	if err := os.WriteFile(meta, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(meta, used, used); err != nil {
		t.Fatal(err)
	}
}

func workstationIn(t *testing.T, dataDir string) Config {
	t.Helper()
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, err := ResolveRuntimePaths(Config{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestFindCasesElsewhereNamesTheFolderUsedLast(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	older, newer := filepath.Join(root, "thorlens_0.9.0_x"), filepath.Join(root, "thorlens_0.10.0_x")
	writeCaseMeta(t, older, "a", now.Add(-48*time.Hour))
	writeCaseMeta(t, newer, "a", now.Add(-time.Hour))
	writeCaseMeta(t, newer, "b", now.Add(-72*time.Hour))
	writeCaseMeta(t, filepath.Join(root, "unrelated"), "a", now)
	writeCaseMeta(t, filepath.Join(root, "thorlens_0.8.0_x"), ".replaced-a", now)
	cfg := workstationIn(t, filepath.Join(root, "thorlens_0.11.0_x"))

	found := FindCasesElsewhere(cfg)
	if len(found) != 2 || found[0].DataDir != newer || found[0].Cases != 2 || found[1].DataDir != older {
		t.Fatalf("FindCasesElsewhere() = %+v, want %s and then %s", found, newer, older)
	}

	service := cfg
	service.IngestListen = "127.0.0.1:9443"
	if found := FindCasesElsewhere(service); found != nil {
		t.Errorf("a service names %+v", found)
	}
	moved := cfg
	moved.CasesDir = filepath.Join(root, "chosen")
	if found := FindCasesElsewhere(moved); found != nil {
		t.Errorf("a chosen --cases-dir names %+v", found)
	}
	writeCaseMeta(t, cfg.DataDir, "own", now)
	if found := FindCasesElsewhere(cfg); found != nil {
		t.Errorf("a folder with cases names %+v", found)
	}
}

// Windows extracts thorlens_1.zip into thorlens_1\thorlens_1.
func TestFindCasesElsewhereInNestedReleaseFolders(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "thorlens_1", "thorlens_1")
	writeCaseMeta(t, old, "a", time.Now())
	found := FindCasesElsewhere(workstationIn(t, filepath.Join(root, "thorlens_2", "thorlens_2")))
	if len(found) != 1 || found[0].DataDir != old {
		t.Fatalf("FindCasesElsewhere() = %+v, want %s", found, old)
	}
}

func TestServeCommandQuotesTheFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		if got := serveCommand(`C:\my lens`); !strings.HasSuffix(got, `--data-dir "C:\my lens"`) {
			t.Fatal(got)
		}
		return
	}
	for dir, want := range map[string]string{
		"/opt/thorlens_0.10.0": "/opt/thorlens_0.10.0",
		"/my $lens":            "'/my $lens'",
		"/it's":                `'/it'\''s'`,
	} {
		if got := serveCommand(dir); got != "./thorlens serve --data-dir "+want {
			t.Errorf("serveCommand(%q) = %s", dir, got)
		}
	}
}
