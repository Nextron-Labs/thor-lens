package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteFileAtomic(t *testing.T) {
	t.Run("replaces the content and leaves nothing else behind", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "settings.yaml")
		if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
			t.Fatalf("write old file: %v", err)
		}

		if err := writeFileAtomic(path, []byte("new"), 0o600); err != nil {
			t.Fatalf("writeFileAtomic() error = %v", err)
		}

		if got, err := os.ReadFile(path); err != nil || string(got) != "new" {
			t.Fatalf("file = %q (err %v), want the new content", got, err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read dir: %v", err)
		}
		if len(entries) != 1 {
			t.Fatalf("directory holds %d entries, want only the file: %v", len(entries), entries)
		}
	})

	t.Run("keeps the destination and leaves no temporary file when the rename fails", func(t *testing.T) {
		dir := t.TempDir()
		// A file cannot replace a directory, so the rename fails after the new
		// content has already been written to the temporary file.
		destination := filepath.Join(dir, "settings.yaml")
		if err := os.Mkdir(destination, 0o755); err != nil {
			t.Fatalf("create destination: %v", err)
		}
		kept := filepath.Join(destination, "kept.txt")
		if err := os.WriteFile(kept, []byte("old"), 0o600); err != nil {
			t.Fatalf("write kept file: %v", err)
		}

		if err := writeFileAtomic(destination, []byte("new"), 0o600); err == nil {
			t.Fatal("writeFileAtomic() replaced a directory")
		}

		if got, err := os.ReadFile(kept); err != nil || string(got) != "old" {
			t.Fatalf("destination changed: kept.txt = %q (err %v)", got, err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read dir: %v", err)
		}
		if len(entries) != 1 {
			t.Fatalf("temporary file left behind: %v", entries)
		}
	})

	t.Run("fails without a directory to write into", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing", "settings.yaml")
		if err := writeFileAtomic(missing, []byte("new"), 0o600); err == nil {
			t.Fatal("writeFileAtomic() succeeded without a directory")
		}
	})
}
