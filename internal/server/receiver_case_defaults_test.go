package server

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
)

func TestAutomaticReceiverCaseResumesDurableSessionAcrossMidnight(t *testing.T) {
	casesDir := t.TempDir()
	name := "live-thor-network-2026-08-22"
	writeAutomaticReceiverManifest(t, casesDir, name, "session-yesterday", ingest.LifecycleOpen, true)

	got, err := selectAutomaticReceiverCase(casesDir, receiverCaseTestTime())
	if err != nil {
		t.Fatalf("selectAutomaticReceiverCase() error = %v", err)
	}
	if got != name {
		t.Fatalf("selected case = %q, want unfinished %q", got, name)
	}
}

func TestAutomaticReceiverCaseResumesRecoverableLifecycleTransitions(t *testing.T) {
	for _, lifecycle := range []ingest.LifecycleState{
		ingest.LifecycleReceiveFailed,
		ingest.LifecycleFinalizing,
		ingest.LifecycleFinalizationFailed,
		ingest.LifecyclePublished, // Manifest committed but case publication is missing.
	} {
		t.Run(string(lifecycle), func(t *testing.T) {
			casesDir := t.TempDir()
			name := "live-thor-network-2026-08-21-2"
			writeAutomaticReceiverManifest(t, casesDir, name, "recoverable", lifecycle, true)

			got, err := selectAutomaticReceiverCase(casesDir, receiverCaseTestTime())
			if err != nil {
				t.Fatalf("selectAutomaticReceiverCase() error = %v", err)
			}
			if got != name {
				t.Fatalf("selected case = %q, want recoverable %q", got, name)
			}
		})
	}
}

func TestAutomaticReceiverCaseResumesSameSessionLiveProjection(t *testing.T) {
	casesDir := t.TempDir()
	name := "live-thor-network-2026-08-22"
	writeAutomaticReceiverManifest(t, casesDir, name, "same-session", ingest.LifecycleOpen, true)
	writeReceiverCaseMeta(t, casesDir, name, "same-session", string(ingest.LifecycleOpen), string(ingest.LifecycleOpen))

	got, err := selectAutomaticReceiverCase(casesDir, receiverCaseTestTime())
	if err != nil {
		t.Fatalf("selectAutomaticReceiverCase() error = %v", err)
	}
	if got != name {
		t.Fatalf("selected case = %q, want live projection %q", got, name)
	}
}

func TestAutomaticReceiverCaseNeverReusesSealedOrForeignCase(t *testing.T) {
	tests := []struct {
		name         string
		caseSession  string
		lifecycle    string
		finalization string
	}{
		{name: "sealed same session", caseSession: "session-a", lifecycle: string(ingest.LifecyclePublished), finalization: string(ingest.LifecyclePublished)},
		{name: "legacy sealed same session", caseSession: "session-a"},
		{name: "foreign live case", caseSession: "session-b", lifecycle: string(ingest.LifecycleOpen), finalization: string(ingest.LifecycleOpen)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			casesDir := t.TempDir()
			base := "live-thor-network-2026-08-23"
			writeAutomaticReceiverManifest(t, casesDir, base, "session-a", ingest.LifecycleOpen, true)
			writeReceiverCaseMeta(t, casesDir, base, test.caseSession, test.lifecycle, test.finalization)

			got, err := selectAutomaticReceiverCase(casesDir, receiverCaseTestTime())
			if err != nil {
				t.Fatalf("selectAutomaticReceiverCase() error = %v", err)
			}
			if got != base+"-2" {
				t.Fatalf("selected case = %q, want collision-free suffix", got)
			}
		})
	}
}

func TestAutomaticReceiverCaseAllocatesFirstCollisionFreeSuffix(t *testing.T) {
	casesDir := t.TempDir()
	base := "live-thor-network-2026-08-23"
	if err := os.Mkdir(filepath.Join(casesDir, base), 0o700); err != nil {
		t.Fatal(err)
	}
	writeAutomaticReceiverManifest(t, casesDir, base+"-2", "sealed-2", ingest.LifecyclePublished, true)
	writeReceiverCaseMeta(t, casesDir, base+"-2", "sealed-2", string(ingest.LifecyclePublished), string(ingest.LifecyclePublished))

	got, err := selectAutomaticReceiverCase(casesDir, receiverCaseTestTime())
	if err != nil {
		t.Fatalf("selectAutomaticReceiverCase() error = %v", err)
	}
	if got != base+"-3" {
		t.Fatalf("selected case = %q, want %q", got, base+"-3")
	}
}

func TestAutomaticReceiverCaseHonorsCaseFoldedIncomingCollision(t *testing.T) {
	casesDir := t.TempDir()
	incomingName := "LIVE-THOR-NETWORK-2026-08-23"
	if err := os.MkdirAll(filepath.Join(casesDir, ".incoming", incomingName), 0o700); err != nil {
		t.Fatal(err)
	}

	got, err := selectAutomaticReceiverCase(casesDir, receiverCaseTestTime())
	if err != nil {
		t.Fatalf("selectAutomaticReceiverCase() error = %v", err)
	}
	if want := "live-thor-network-2026-08-23-2"; got != want {
		t.Fatalf("selected case = %q, want %q after case-fold collision", got, want)
	}
}

func TestAutomaticReceiverCaseDoesNotAdoptExplicitPrefixShapedSession(t *testing.T) {
	casesDir := t.TempDir()
	base := "live-thor-network-2026-08-23"
	writeAutomaticReceiverManifest(t, casesDir, base, "explicit-session", ingest.LifecycleOpen, false)

	got, err := selectAutomaticReceiverCase(casesDir, receiverCaseTestTime())
	if err != nil {
		t.Fatalf("selectAutomaticReceiverCase() error = %v", err)
	}
	if got != base+"-2" {
		t.Fatalf("selected case = %q, explicit prefix-shaped session was adopted", got)
	}
}

func TestAutomaticReceiverCaseRejectsAmbiguousRecovery(t *testing.T) {
	casesDir := t.TempDir()
	writeAutomaticReceiverManifest(t, casesDir, "live-thor-network-2026-08-22", "session-a", ingest.LifecycleOpen, true)
	writeAutomaticReceiverManifest(t, casesDir, "live-thor-network-2026-08-23", "session-b", ingest.LifecycleFinalizationFailed, true)

	_, err := selectAutomaticReceiverCase(casesDir, receiverCaseTestTime())
	if err == nil || !strings.Contains(err.Error(), "multiple unfinished") || !strings.Contains(err.Error(), "--ingest-case") {
		t.Fatalf("selectAutomaticReceiverCase() error = %v, want explicit ambiguity guidance", err)
	}
}

func TestApplyReceiverDefaultsPreservesExplicitAndResolvedCaseIdentity(t *testing.T) {
	t.Run("explicit", func(t *testing.T) {
		cfg, err := applyReceiverDefaults(Config{
			CasesDir: t.TempDir(), IngestListen: "127.0.0.1:9443", IngestCase: "live-thor-network-2026-08-23",
			IngestMaxConnections: 1024,
		}, receiverCaseTestTime())
		if err != nil {
			t.Fatal(err)
		}
		if cfg.IngestCaseAutomatic {
			t.Fatal("explicit prefix-shaped case was marked automatic")
		}
	})

	t.Run("resolved call is idempotent", func(t *testing.T) {
		casesDir := t.TempDir()
		cfg, err := applyReceiverDefaults(Config{
			CasesDir: casesDir, IngestListen: "127.0.0.1:9443", IngestMaxConnections: 1024,
		}, receiverCaseTestTime())
		if err != nil {
			t.Fatal(err)
		}
		if !cfg.IngestCaseAutomatic || cfg.IngestCase != "live-thor-network-2026-08-23" {
			t.Fatalf("first defaults = %#v", cfg)
		}
		// A collision appearing after the CLI preflight must not make Run print or
		// use a different name on its second ApplyReceiverDefaults call.
		if err := os.Mkdir(filepath.Join(casesDir, cfg.IngestCase), 0o700); err != nil {
			t.Fatal(err)
		}
		again, err := applyReceiverDefaults(cfg, receiverCaseTestTime().Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if again.IngestCase != cfg.IngestCase || !again.IngestCaseAutomatic {
			t.Fatalf("second defaults = %#v, first = %#v", again, cfg)
		}
	})
}

func TestAutomaticReceiverCaseRejectsUnsafeIncomingRoot(t *testing.T) {
	casesDir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(casesDir, ".incoming")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, err := selectAutomaticReceiverCase(casesDir, receiverCaseTestTime())
	if err == nil || !strings.Contains(err.Error(), ".incoming is not a protected directory") {
		t.Fatalf("selectAutomaticReceiverCase() error = %v", err)
	}
}

func TestAutomaticReceiverCaseNameValidation(t *testing.T) {
	for _, test := range []struct {
		name string
		want bool
	}{
		{name: "live-thor-network-2026-08-23", want: true},
		{name: "live-thor-network-2026-08-23-2", want: true},
		{name: "live-thor-network-2026-02-29", want: false},
		{name: "live-thor-network-2026-08-23-1", want: false},
		{name: "live-thor-network-2026-08-23-02", want: false},
		{name: "incident", want: false},
	} {
		if got := isAutomaticReceiverCaseName(test.name); got != test.want {
			t.Errorf("isAutomaticReceiverCaseName(%q) = %v, want %v", test.name, got, test.want)
		}
	}
}

func writeAutomaticReceiverManifest(
	t *testing.T,
	casesDir, caseName, sessionID string,
	lifecycle ingest.LifecycleState,
	autoManaged bool,
) {
	t.Helper()
	sessionDir := filepath.Join(casesDir, ".incoming", caseName)
	if err := os.MkdirAll(sessionDir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{
		"version": 1, "session_id": sessionID, "case_name": caseName,
		"auto_managed": autoManaged, "lifecycle": lifecycle,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessionDir, "manifest.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeReceiverCaseMeta(t *testing.T, casesDir, caseName, sessionID, lifecycle, finalization string) {
	t.Helper()
	caseDir := filepath.Join(casesDir, caseName)
	if err := os.MkdirAll(caseDir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{
		"ingestion": map[string]any{
			"session_id":   sessionID,
			"lifecycle":    lifecycle,
			"finalization": map[string]any{"status": finalization},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(caseDir, "meta.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func receiverCaseTestTime() time.Time {
	return time.Date(2026, time.August, 23, 17, 0, 0, 0, time.FixedZone("CEST", 2*60*60))
}

func TestAutomaticReceiverOpenRejectsRaceWithExplicitManifest(t *testing.T) {
	casesDir := t.TempDir()
	caseName := "live-thor-network-2026-08-23"
	explicit, err := ingest.Open(ingest.Config{
		CasesDir: casesDir, CaseName: caseName, ListenAddress: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := explicit.Close(); err != nil {
		t.Fatal(err)
	}
	automatic, err := ingest.Open(ingest.Config{
		CasesDir: casesDir, CaseName: caseName, CaseNameAutomatic: true, ListenAddress: "127.0.0.1:0",
	})
	if automatic != nil {
		_ = automatic.Close()
	}
	if !errors.Is(err, ingest.ErrAutomaticCaseConflict) {
		t.Fatalf("automatic Open() error = %v, want ErrAutomaticCaseConflict", err)
	}
}

func TestAutomaticReceiverOpenRejectsRaceWithSealedCase(t *testing.T) {
	casesDir := t.TempDir()
	caseName := "live-thor-network-2026-08-23"
	receiver, err := ingest.Open(ingest.Config{
		CasesDir: casesDir, CaseName: caseName, CaseNameAutomatic: true, ListenAddress: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := receiver.Snapshot().SessionID
	if err := receiver.Close(); err != nil {
		t.Fatal(err)
	}
	writeReceiverCaseMeta(t, casesDir, caseName, sessionID, string(ingest.LifecyclePublished), string(ingest.LifecyclePublished))

	reopened, err := ingest.Open(ingest.Config{
		CasesDir: casesDir, CaseName: caseName, CaseNameAutomatic: true, ListenAddress: "127.0.0.1:0",
	})
	if reopened != nil {
		_ = reopened.Close()
	}
	if !errors.Is(err, ingest.ErrAutomaticCaseConflict) {
		t.Fatalf("automatic Open() error = %v, want ErrAutomaticCaseConflict", err)
	}
}
