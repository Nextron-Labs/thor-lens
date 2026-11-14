package ingest

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A spool is named after its scan by a digest of the scan's key. Should two
// scans map to one name, the scan that has the spool keeps it and every
// record of the other is refused and kept as a receiver diagnostic that says
// why. Before, the second scan's records were appended to the first scan's
// spool, and projection stopped at two sources of one name until the
// manifest was edited by hand.
func TestARecordOfAScanWhoseSpoolNameIsTakenIsRefused(t *testing.T) {
	receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: "spool-names", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = receiver.Close() })
	firstA := v3Record("THOR message", "Info", "Startup", "HOST-A", "scan-a", "first of a", `{}`)
	secondA := v3Record("THOR message", "Info", "Startup", "HOST-A", "scan-a", "second of a", `{}`)
	recordB := v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "of b", `{}`)
	receiver.processFrame([]byte(firstA))

	// Give scan-a's spool the name that scan-b's spool gets, as a collision
	// of their digests would, after a checkpoint, which leaves no spool to
	// sync under the old name.
	keyA, _, _, _ := canonicalIdentity("HOST-A", "scan-a")
	keyB, hostB, scanB, _ := canonicalIdentity("HOST-B", "scan-b")
	taken := sourceForIdentity(keyB, hostB, scanB, false)
	receiver.mu.Lock()
	if err := receiver.flushLocked(); err != nil {
		receiver.mu.Unlock()
		t.Fatalf("checkpoint: %v", err)
	}
	sourceA := receiver.state.Sources[keyA]
	if sourceA == nil {
		receiver.mu.Unlock()
		t.Fatal("scan-a has no source after its first record")
	}
	if err := os.Rename(filepath.Join(receiver.sessionDir, sourceA.RelativePath), filepath.Join(receiver.sessionDir, taken.RelativePath)); err != nil {
		receiver.mu.Unlock()
		t.Fatal(err)
	}
	sourceA.RelativePath, sourceA.Name = taken.RelativePath, taken.Name
	receiver.mu.Unlock()

	receiver.processFrame([]byte(recordB))
	receiver.processFrame([]byte(secondA))

	if got, want := string(readSessionFile(t, filepath.Join(receiver.sessionDir, taken.RelativePath))), firstA+"\n"+secondA+"\n"; got != want {
		t.Fatalf("spool %s holds\n%s\nwant scan-a's two records only:\n%s", taken.Name, got, want)
	}
	receiver.mu.Lock()
	sourceB, pendingB := receiver.state.Sources[keyB], receiver.newSources[keyB]
	flushErr := receiver.flushLocked()
	receiver.mu.Unlock()
	if sourceB != nil || pendingB != nil {
		t.Fatalf("scan-b has a source %+v (pending %+v), want none", sourceB, pendingB)
	}
	if flushErr != nil {
		t.Fatalf("flushLocked: %v", flushErr)
	}

	var envelope struct {
		Object struct {
			Reason    string `json:"reason"`
			RawBase64 []byte `json:"raw_base64"`
		} `json:"object"`
	}
	diagnostics := bytes.TrimSpace(readSessionFile(t, filepath.Join(receiver.sessionDir, diagnosticFileName)))
	if err := json.Unmarshal(diagnostics, &envelope); err != nil {
		t.Fatalf("receiver diagnostics %q: %v", diagnostics, err)
	}
	if string(envelope.Object.RawBase64) != recordB || !strings.Contains(envelope.Object.Reason, "spool") {
		t.Fatalf("receiver diagnostic keeps %q because %q, want scan-b's record because of its spool name", envelope.Object.RawBase64, envelope.Object.Reason)
	}

	checkpoint, err := receiver.CommittedCheckpoint()
	if err != nil {
		t.Fatalf("CommittedCheckpoint: %v", err)
	}
	names := make(map[string]bool)
	for _, source := range checkpoint.Sources {
		if names[source.Name] {
			t.Fatalf("checkpoint lists source %s twice: %+v", source.Name, checkpoint.Sources)
		}
		names[source.Name] = true
	}
	if !names[taken.Name] || !names[diagnosticFileName] || len(names) != 2 {
		t.Fatalf("checkpoint sources = %v, want scan-a's spool and the receiver diagnostics", names)
	}
	if checkpoint.Summary.Rejected != 1 || checkpoint.Summary.Health != HealthDegraded {
		t.Fatalf("checkpoint summary rejected %d, health %s; want 1 rejected record and a degraded session",
			checkpoint.Summary.Rejected, checkpoint.Summary.Health)
	}
}
