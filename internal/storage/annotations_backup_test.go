package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func annotationBackups(t *testing.T, dir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "annotations-backup-*"))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

// The backup has the content and schema version from before the upgrade, so
// that an older build opens it once it is renamed.
func TestAnnotationsUpgradeKeepsABackupOfTheOldDatabase(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "it's a case")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	createAnnotationDatabaseAtVersion(t, dir, 2,
		`INSERT INTO comments (event_id, comment, category) VALUES ('event-1', 'analyst note', 'human')`)
	before := dumpAnnotationFile(t, dir)

	for range 2 { // the second opening has nothing to upgrade
		store, err := NewAnnotationsStore(dir)
		if err != nil {
			t.Fatalf("NewAnnotationsStore() error = %v", err)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}
	backups := annotationBackups(t, dir)
	if len(backups) != 1 || !strings.HasPrefix(filepath.Base(backups[0]), "annotations-backup-v2-") || !strings.HasSuffix(backups[0], ".sqlite") {
		t.Fatalf("backups = %q, want one of schema version 2", backups)
	}

	restored := t.TempDir()
	data, err := os.ReadFile(backups[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(restored, "annotations.sqlite"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	requireSameDump(t, "the backup", dumpAnnotationFile(t, restored), before)
}

func TestNewAnnotationsDatabaseHasNoBackup(t *testing.T) {
	dir := t.TempDir()
	store, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if backups := annotationBackups(t, dir); len(backups) != 0 {
		t.Fatalf("backups of a new database = %q", backups)
	}
}

// Without the backup there is no way back, so the upgrade must not happen.
func TestAnnotationsUpgradeWithoutBackupChangesNothing(t *testing.T) {
	dir := t.TempDir()
	createAnnotationDatabaseAtVersion(t, dir, 2)
	before := dumpAnnotationFile(t, dir)
	injector := &statementFailureInjector{}
	store := openStatementFailureStore(t, dir, injector)

	// The case directory of the backup does not exist.
	err := store.migrate(filepath.Join(dir, "missing"))
	if err == nil || !strings.Contains(err.Error(), "back up annotations.sqlite") {
		t.Fatalf("migrate() error = %v, want a failed backup", err)
	}
	_ = store.db.Close()
	requireSameDump(t, "the refused upgrade", dumpAnnotationFile(t, dir), before)
}
