package importer

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestRunReplaceDiscardPreviousRemovesPreviousCase(t *testing.T) {
	fx := newReplaceFixture(t)
	cfg := fx.config()
	cfg.DiscardPrevious = true
	cfg.OnPreviousCaseKept = func(kept string) {
		t.Errorf("OnPreviousCaseKept(%q) called although the previous case is discarded", kept)
	}

	if _, err := Run(cfg); err != nil {
		t.Fatalf("Run(replace, discard previous) error = %v", err)
	}

	if meta, err := timeline.LoadCaseMeta(fx.caseDir); err != nil || meta.InputLines != 1 {
		t.Fatalf("replacement metadata = %#v, error %v; want the fresh import", meta, err)
	}
	for _, store := range []string{"annotations.sqlite", "agent_status.sqlite"} {
		if _, err := os.Lstat(filepath.Join(fx.caseDir, store)); !os.IsNotExist(err) {
			t.Errorf("replacement case already has %s: %v", store, err)
		}
	}
	// Nothing of the previous case is left: not renamed, not as a backup.
	requireDirEntries(t, fx.dir, "case", "input.jsonl")
}

func TestRunReplaceReportsKeptDirectory(t *testing.T) {
	fx := newReplaceFixture(t)
	var reported []string
	cfg := fx.config()
	cfg.OnPreviousCaseKept = func(dir string) { reported = append(reported, dir) }

	if _, err := Run(cfg); err != nil {
		t.Fatalf("Run(replace) error = %v", err)
	}

	kept := keptCaseDirs(t, fx.dir, "case")
	if len(kept) != 1 || len(reported) != 1 || reported[0] != kept[0] {
		t.Fatalf("OnPreviousCaseKept calls = %v, kept directories = %v; want the one kept directory reported once", reported, kept)
	}
	if filepath.Dir(reported[0]) != fx.dir {
		t.Errorf("kept directory %s is not a sibling of %s", reported[0], fx.caseDir)
	}
}

func TestRunReplaceDoesNotReportAnythingWithoutPreviousCase(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "input.jsonl")
	if err := os.WriteFile(logPath, []byte(auditTrailLine+"\n"), 0o644); err != nil {
		t.Fatalf("write fixture log: %v", err)
	}
	caseDir := filepath.Join(dir, "case")

	if _, err := Run(Config{
		LogPaths: []string{logPath}, CaseName: "case", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1, Replace: true,
		OnPreviousCaseKept: func(kept string) { t.Errorf("OnPreviousCaseKept(%q) called without a previous case", kept) },
	}); err != nil {
		t.Fatalf("Run(replace) error = %v", err)
	}
}

func TestPreviousCasePathNamesTheHiddenSibling(t *testing.T) {
	cases := filepath.Join(t.TempDir(), "cases")
	local := time.FixedZone("CEST", 2*60*60)
	at := time.Date(2026, time.October, 22, 12, 15, 0, 0, local)

	tests := []struct {
		caseName string
		want     string
	}{
		{"investigation1", ".replaced-investigation1-20261022T101500Z"},
		{"Incident 42", ".replaced-Incident 42-20261022T101500Z"},
		{"host.audit", ".replaced-host.audit-20261022T101500Z"},
	}
	for _, test := range tests {
		got, err := previousCasePath(filepath.Join(cases, test.caseName), at)
		if err != nil {
			t.Fatalf("previousCasePath(%q) error = %v", test.caseName, err)
		}
		if want := filepath.Join(cases, test.want); got != want {
			t.Errorf("previousCasePath(%q) = %s, want %s (UTC time, hidden sibling)", test.caseName, got, want)
		}
	}
}

func TestPreviousCasePathAddsNumericSuffixWhenNameIsTaken(t *testing.T) {
	cases := t.TempDir()
	caseDir := filepath.Join(cases, "demo")
	at := time.Date(2026, time.October, 22, 10, 15, 0, 0, time.UTC)

	for _, want := range []string{
		".replaced-demo-20261022T101500Z",
		".replaced-demo-20261022T101500Z-2",
		".replaced-demo-20261022T101500Z-3",
	} {
		got, err := previousCasePath(caseDir, at)
		if err != nil {
			t.Fatalf("previousCasePath() error = %v", err)
		}
		if got != filepath.Join(cases, want) {
			t.Fatalf("previousCasePath() = %s, want %s", got, filepath.Join(cases, want))
		}
		// Taking the name, as a replacement does, makes the next one use a suffix.
		if err := os.Mkdir(got, 0o755); err != nil {
			t.Fatalf("create %s: %v", got, err)
		}
	}

	// A different second gets its own name again.
	got, err := previousCasePath(caseDir, at.Add(time.Second))
	if err != nil || got != filepath.Join(cases, ".replaced-demo-20261022T101501Z") {
		t.Fatalf("previousCasePath(+1s) = %s, error %v; want the name for 10:15:01", got, err)
	}
}

func TestPreviousCasePathGivesUpWhenEveryNameIsTaken(t *testing.T) {
	cases := t.TempDir()
	caseDir := filepath.Join(cases, "demo")
	at := time.Date(2026, time.October, 22, 10, 15, 0, 0, time.UTC)
	base := filepath.Join(cases, ".replaced-demo-20261022T101500Z")
	taken := []string{base}
	for suffix := 2; suffix <= maxPreviousCaseNames; suffix++ {
		taken = append(taken, base+"-"+strconv.Itoa(suffix))
	}
	for _, path := range taken {
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatalf("create %s: %v", path, err)
		}
	}

	got, err := previousCasePath(caseDir, at)
	if err == nil || !strings.Contains(err.Error(), "are taken") {
		t.Fatalf("previousCasePath() = %q, error %v; want an error that every name is taken", got, err)
	}
}
