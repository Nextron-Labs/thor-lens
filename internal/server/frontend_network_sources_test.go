package server

import (
	"bytes"
	"io/fs"
	"path/filepath"
	"testing"
)

func embeddedJavaScript(t *testing.T) []byte {
	t.Helper()
	var combined []byte
	err := fs.WalkDir(staticFS, "static", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || filepath.Ext(path) != ".js" {
			return walkErr
		}
		data, err := staticFS.ReadFile(path)
		if err != nil {
			return err
		}
		combined = append(combined, data...)
		return nil
	})
	if err != nil {
		t.Fatalf("inspect embedded UI: %v", err)
	}
	return combined
}

func TestEmbeddedUIContainsReceivedScanManagement(t *testing.T) {
	data := embeddedJavaScript(t)
	for _, marker := range []string{
		"Collection setup",
		"Received case",
		"Received scans",
		"Each row is one THOR scan.",
		"thor-linux-64",
		"thor64.exe",
		"thor-macosx",
		"Stop receiving and seal case",
		"Remove received scan?",
		"Scans can only be removed while the receiver case is open.",
	} {
		if !bytes.Contains(data, []byte(marker)) {
			t.Fatalf("embedded UI does not contain %q", marker)
		}
	}
}

func TestEmbeddedUIContainsUnrestrictedReceiverWarning(t *testing.T) {
	data := embeddedJavaScript(t)
	for _, marker := range []string{"Any reachable source can connect", "--ingest-allow-cidr"} {
		if !bytes.Contains(data, []byte(marker)) {
			t.Fatalf("embedded UI does not contain the unrestricted-receiver warning marker %q", marker)
		}
	}
}

func TestEmbeddedUIExplainsResumedAutomaticReceiverCase(t *testing.T) {
	data := embeddedJavaScript(t)
	for _, marker := range []string{
		"Receive case resumed after service restart",
		"found the unfinished automatic receiver case",
		"stop receiving and seal this case",
		"--ingest-case",
	} {
		if !bytes.Contains(data, []byte(marker)) {
			t.Fatalf("embedded UI does not contain the receiver-resume explanation marker %q", marker)
		}
	}
}

func TestEmbeddedUIContainsStableReceiverSummary(t *testing.T) {
	data := embeddedJavaScript(t)
	for _, marker := range []string{
		"Receiver summary",
		"received · all available",
		"Receiver data status",
	} {
		if !bytes.Contains(data, []byte(marker)) {
			t.Fatalf("embedded UI does not contain the stable receiver-summary marker %q", marker)
		}
	}
}

func TestEmbeddedUIContainsHostCentricSealCleanupReview(t *testing.T) {
	data := embeddedJavaScript(t)
	for _, marker := range []string{
		"Review scan attempts before sealing",
		"Every observed host has a successful completed scan.",
		"Later successful scan",
		"Select cleanup candidates",
		"Keep attempts and seal",
		"and seal",
	} {
		if !bytes.Contains(data, []byte(marker)) {
			t.Fatalf("embedded UI does not contain the pre-seal cleanup marker %q", marker)
		}
	}
}

func TestEmbeddedUIExplainsHostBreakdown(t *testing.T) {
	data := embeddedJavaScript(t)
	for _, marker := range []string{
		"Host breakdown",
		"proportional share",
		"grouped as Other",
		"Event volume",
	} {
		if !bytes.Contains(data, []byte(marker)) {
			t.Fatalf("embedded UI does not contain the host-breakdown marker %q", marker)
		}
	}
	if bytes.Contains(data, []byte("host lanes")) {
		t.Fatal("embedded UI still describes the removed host comparison lanes")
	}
}
