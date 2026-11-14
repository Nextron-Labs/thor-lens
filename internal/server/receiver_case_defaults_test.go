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
		// A published session without its case is not resumed, see
		// TestAutomaticReceiverStartSkipsPublishedSessionsWhoseCaseIsGone.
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

// TestReceiverCaseIdentityReadsThePublishedMarker checks that a same-session
// case whose metadata marks it published is never resumed. Metadata from
// before live cases has neither marker and counts as published.
func TestReceiverCaseIdentityReadsThePublishedMarker(t *testing.T) {
	for _, test := range []struct {
		lifecycle, finalization string
		published               bool
	}{
		{"", "", true},
		{" ", "\t", true},
		{"published", "", true},
		{"", "published", true},
		{"Published", "open", true},
		{"open", " PUBLISHED ", true},
		{"open", "open", false},
		{"open", "", false},
		{"", "open", false},
		{"finalization_failed", "finalization_failed", false},
		{"receive_failed", "", false},
	} {
		casesDir := t.TempDir()
		name := "live-thor-network-2026-08-23"
		writeReceiverCaseMeta(t, casesDir, name, "session-a", test.lifecycle, test.finalization)
		want := receiverCaseResumable
		if test.published {
			want = receiverCaseOccupied
		}
		names := map[string][]string{name: {name}}
		if got := inspectReceiverCaseIdentity(casesDir, names, name, "session-a"); got != want {
			t.Errorf("lifecycle %q, finalization %q: case state = %d, want %d", test.lifecycle, test.finalization, got, want)
		}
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

// receivedAutomaticSessionManifest is a manifest.json as the receiver of
// THOR Lens 0.7 writes it for an automatic session that has received a
// complete scan from one host and the start of a scan from another.
const receivedAutomaticSessionManifest = `{"version":1,"session_id":"3d3c782be8d6890401c49daa179d8ad2","case_name":"live-thor-network-2026-08-22","auto_managed":true,"connections_accepted":0,"denied_connections":0,"transport_errors":0,"lifecycle":"open","health":"healthy","records":6,"bytes":1300,"rejected":0,"diagnostics":0,"first_received_at":"2026-10-25T18:34:00.549017Z","last_received_at":"2026-10-25T18:34:00.570045Z","allow_partial":false,"sources":{"host-a\u0000scan-a":{"key":"host-a\u0000scan-a","name":"HOST-A_scan-a_73e053095b39a970.jsonl","relative_path":"sources/HOST-A_scan-a_73e053095b39a970.jsonl","hostname":"HOST-A","scan_id":"scan-a","records":5,"bytes":1109},"host-b\u0000scan-b":{"key":"host-b\u0000scan-b","name":"HOST-B_scan-b_0736f4eaaf6a784d.jsonl","relative_path":"sources/HOST-B_scan-b_0736f4eaaf6a784d.jsonl","hostname":"HOST-B","scan_id":"scan-b","records":1,"bytes":191}},"scans":{"host-a\u0000scan-a":{"key":"host-a\u0000scan-a","scan_ref":"scan-ac1578b0f1f5e1db7d5a6f717ed62b47","hostname":"HOST-A","scan_id":"scan-a","records":5,"first_received_at":"2026-10-25T18:34:00.549017Z","last_received_at":"2026-10-25T18:34:00.549424Z","startup_observed_at":"2026-08-22T12:00:00Z","startup_time_basis":"thor_startup_record_meta_time","assessments":{"alerts":1},"messages":{"infos":1},"reported_assessments":{"alerts":1,"infos":0,"notices":0,"warnings":0},"reported_messages":{"errors":0,"infos":1,"notices":0},"footer_started":true,"finish_observed":true,"completion_marker_count":1,"finish_observed_at":"2026-08-22T12:00:00Z","finish_end_time":"2026-08-22T12:00:00Z"},"host-b\u0000scan-b":{"key":"host-b\u0000scan-b","scan_ref":"scan-54088697ef0c000b3b520ba8a825298d","hostname":"HOST-B","scan_id":"scan-b","records":1,"first_received_at":"2026-10-25T18:34:00.570045Z","last_received_at":"2026-10-25T18:34:00.570045Z","startup_observed_at":"2026-08-22T12:00:00Z","startup_time_basis":"thor_startup_record_meta_time","messages":{"infos":1},"finish_observed":false}}}`

func TestAutomaticReceiverCaseResumesPersistedReceiverManifest(t *testing.T) {
	casesDir := t.TempDir()
	name := "live-thor-network-2026-08-22"
	sessionDir := filepath.Join(casesDir, ".incoming", name)
	if err := os.MkdirAll(sessionDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessionDir, "manifest.json"), []byte(receivedAutomaticSessionManifest), 0o600); err != nil {
		t.Fatal(err)
	}

	identity, ok := readReceiverManifestIdentity(sessionDir, name)
	if !ok || identity.SessionID != "3d3c782be8d6890401c49daa179d8ad2" || !identity.AutoManaged || identity.Lifecycle != ingest.LifecycleOpen {
		t.Fatalf("manifest identity = %+v, %v; want the open automatic session 3d3c782be8d6890401c49daa179d8ad2", identity, ok)
	}
	got, err := selectAutomaticReceiverCase(casesDir, receiverCaseTestTime())
	if err != nil {
		t.Fatalf("selectAutomaticReceiverCase() error = %v", err)
	}
	if got != name {
		t.Fatalf("selected case = %q, want persisted session %q", got, name)
	}
}

// TestAutomaticReceiverCaseResumesTheManifestTheReceiverWrites keeps the
// preflight and the receiver on one manifest format: the preflight resumes
// the session whose manifest this build's receiver has just written.
func TestAutomaticReceiverCaseResumesTheManifestTheReceiverWrites(t *testing.T) {
	casesDir := t.TempDir()
	name := "live-thor-network-2026-08-22"
	receiver, err := ingest.Open(ingest.Config{
		CasesDir: casesDir, CaseName: name, CaseNameAutomatic: true, ListenAddress: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := receiver.Snapshot().SessionID
	if err := receiver.Close(); err != nil {
		t.Fatal(err)
	}

	identity, ok := readReceiverManifestIdentity(filepath.Join(casesDir, ".incoming", name), name)
	if !ok || identity.SessionID != sessionID || !identity.AutoManaged || identity.Lifecycle != ingest.LifecycleOpen {
		t.Fatalf("manifest identity = %+v, %v; want the open automatic session %q", identity, ok, sessionID)
	}
	got, err := selectAutomaticReceiverCase(casesDir, receiverCaseTestTime())
	if err != nil {
		t.Fatalf("selectAutomaticReceiverCase() error = %v", err)
	}
	if got != name {
		t.Fatalf("selected case = %q, want the receiver's session %q", got, name)
	}
}

func TestAutomaticReceiverCaseSkipsSessionsWithoutUsableManifest(t *testing.T) {
	const name = "live-thor-network-2026-08-22"
	writeManifest := func(manifest string) func(*testing.T, string) {
		return func(t *testing.T, sessionDir string) {
			if err := os.WriteFile(filepath.Join(sessionDir, "manifest.json"), []byte(manifest), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, test := range []struct {
		name    string
		prepare func(*testing.T, string)
		// readable: the manifest identity is read, but the lifecycle
		// cannot be resumed.
		readable bool
	}{
		{name: "unsupported version", prepare: writeManifest(`{"version":2,"session_id":"s","case_name":"` + name + `","auto_managed":true,"lifecycle":"open"}`)},
		{name: "no version", prepare: writeManifest(`{"session_id":"s","case_name":"` + name + `","auto_managed":true,"lifecycle":"open"}`)},
		{name: "other case", prepare: writeManifest(`{"version":1,"session_id":"s","case_name":"live-thor-network-2026-08-21","auto_managed":true,"lifecycle":"open"}`)},
		{name: "no session ID", prepare: writeManifest(`{"version":1,"session_id":"","case_name":"` + name + `","auto_managed":true,"lifecycle":"open"}`)},
		{name: "blank session ID", prepare: writeManifest(`{"version":1,"session_id":"  ","case_name":"` + name + `","auto_managed":true,"lifecycle":"open"}`)},
		{name: "unknown lifecycle", prepare: writeManifest(`{"version":1,"session_id":"s","case_name":"` + name + `","auto_managed":true,"lifecycle":"sealed"}`), readable: true},
		{name: "no lifecycle", prepare: writeManifest(`{"version":1,"session_id":"s","case_name":"` + name + `","auto_managed":true}`), readable: true},
		{name: "malformed", prepare: writeManifest(`{"version":1,"session_id":"s",`)},
		{name: "no manifest", prepare: func(*testing.T, string) {}},
		{name: "manifest is a directory", prepare: func(t *testing.T, sessionDir string) {
			if err := os.Mkdir(filepath.Join(sessionDir, "manifest.json"), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "manifest is a symlink", prepare: func(t *testing.T, sessionDir string) {
			target := filepath.Join(t.TempDir(), "manifest.json")
			if err := os.WriteFile(target, []byte(receivedAutomaticSessionManifest), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(sessionDir, "manifest.json")); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
		}},
		{name: "session is a symlink", prepare: func(t *testing.T, sessionDir string) {
			target := t.TempDir()
			writeManifest(receivedAutomaticSessionManifest)(t, target)
			if err := os.Remove(sessionDir); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, sessionDir); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			casesDir := t.TempDir()
			sessionDir := filepath.Join(casesDir, ".incoming", name)
			if err := os.MkdirAll(sessionDir, 0o700); err != nil {
				t.Fatal(err)
			}
			test.prepare(t, sessionDir)

			if identity, ok := readReceiverManifestIdentity(sessionDir, name); ok != test.readable {
				t.Fatalf("manifest identity = %+v, %v; want read %v", identity, ok, test.readable)
			}
			got, err := selectAutomaticReceiverCase(casesDir, receiverCaseTestTime())
			if err != nil {
				t.Fatalf("selectAutomaticReceiverCase() error = %v", err)
			}
			if want := "live-thor-network-2026-08-23"; got != want {
				t.Fatalf("selected case = %q, want a new session %q", got, want)
			}
		})
	}
}

// TestAutomaticReceiverCaseSkipsSessionTheReceiverCannotOpen: the identity
// fields of this manifest are intact, but the receiver cannot decode its
// sources and refuses the session. Resuming it would stop the service from
// starting on every attempt.
func TestAutomaticReceiverCaseSkipsSessionTheReceiverCannotOpen(t *testing.T) {
	casesDir := t.TempDir()
	name := "live-thor-network-2026-08-22"
	sessionDir := filepath.Join(casesDir, ".incoming", name)
	if err := os.MkdirAll(sessionDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"version":1,"session_id":"s","case_name":"` + name + `","auto_managed":true,"lifecycle":"open","sources":[]}`
	if err := os.WriteFile(filepath.Join(sessionDir, "manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := selectAutomaticReceiverCase(casesDir, receiverCaseTestTime())
	if err != nil {
		t.Fatalf("selectAutomaticReceiverCase() error = %v", err)
	}
	if want := "live-thor-network-2026-08-23"; got != want {
		t.Errorf("selected case = %q, want a new session %q", got, want)
	}
	receiver, err := ingest.Open(ingest.Config{
		CasesDir: casesDir, CaseName: name, CaseNameAutomatic: true, ListenAddress: "127.0.0.1:0",
	})
	if err == nil {
		_ = receiver.Close()
		t.Fatal("the receiver opened a session whose manifest it cannot decode")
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
