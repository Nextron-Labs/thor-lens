//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package importer

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// runWithTimeout fails the test instead of hanging when an import blocks, as
// opening a named pipe does until a writer appears.
func runWithTimeout(t *testing.T, cfg Config) error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := Run(cfg)
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatalf("Run(%v) blocked instead of rejecting a non-regular input", cfg.LogPaths)
		return nil
	}
}

func TestRunRejectsNamedPipeAndDeviceInputs(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "input.jsonl")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("named pipes are unavailable: %v", err)
	}
	if _, err := os.Stat(os.DevNull); err != nil {
		t.Skipf("%s is unavailable: %v", os.DevNull, err)
	}

	for _, test := range []struct {
		name string
		path string
	}{
		{"named pipe", fifo},
		{"character device", os.DevNull},
	} {
		t.Run(test.name, func(t *testing.T) {
			caseDir := filepath.Join(t.TempDir(), "cases", "pipe")
			err := runWithTimeout(t, Config{
				LogPaths: []string{test.path}, CaseName: "pipe", CaseDir: caseDir,
				EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
			})
			want := test.path + " is not a regular file (pipes and devices are not supported)"
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("Run() error = %v, want it to contain %q", err, want)
			}
			if _, statErr := os.Stat(caseDir); !os.IsNotExist(statErr) {
				t.Fatalf("rejected import published a case: %v", statErr)
			}
		})
	}
}
