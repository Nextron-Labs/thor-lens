package ingest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadSessionIdentityOfReceiverSessions(t *testing.T) {
	for _, automatic := range []bool{true, false} {
		casesDir := t.TempDir()
		caseName := "live-thor-network-2026-08-26"
		receiver, err := Open(Config{
			CasesDir: casesDir, CaseName: caseName, CaseNameAutomatic: automatic, ListenAddress: "127.0.0.1:0",
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, record := range completeScan("HOST-A", "scan-a") {
			receiver.processFrame([]byte(record))
		}
		sessionID := receiver.Snapshot().SessionID
		if err := receiver.Close(); err != nil {
			t.Fatal(err)
		}

		identity, err := ReadSessionIdentity(filepath.Join(casesDir, ".incoming", caseName), caseName)
		want := SessionIdentity{SessionID: sessionID, AutoManaged: automatic, Lifecycle: LifecycleOpen}
		if err != nil || identity != want {
			t.Fatalf("automatic %v: ReadSessionIdentity() = %+v, %v; want %+v", automatic, identity, err, want)
		}
	}
}

// TestReadSessionIdentityRefusesWhatOpenRefuses checks every manifest against
// Open, which ReadSessionIdentity must agree with.
func TestReadSessionIdentityRefusesWhatOpenRefuses(t *testing.T) {
	const caseName = "incident"
	for _, test := range []struct {
		name     string
		manifest string
		want     SessionIdentity
	}{
		{
			name:     "identity only",
			manifest: `{"version":1,"session_id":"s-1","case_name":"incident","lifecycle":"finalization_failed"}`,
			want:     SessionIdentity{SessionID: "s-1", Lifecycle: LifecycleFinalizationFailed},
		},
		{name: "unsupported version", manifest: `{"version":2,"session_id":"s-1","case_name":"incident","lifecycle":"open"}`},
		{name: "other case", manifest: `{"version":1,"session_id":"s-1","case_name":"other","lifecycle":"open"}`},
		{name: "no session ID", manifest: `{"version":1,"session_id":"","case_name":"incident","lifecycle":"open"}`},
		{name: "undecodable sources", manifest: `{"version":1,"session_id":"s-1","case_name":"incident","lifecycle":"open","sources":[]}`},
		{name: "malformed", manifest: `{"version":1,`},
		{name: "directory"},
	} {
		t.Run(test.name, func(t *testing.T) {
			casesDir := t.TempDir()
			sessionDir := filepath.Join(casesDir, ".incoming", caseName)
			if err := os.MkdirAll(sessionDir, 0o700); err != nil {
				t.Fatal(err)
			}
			manifestPath := filepath.Join(sessionDir, manifestFileName)
			var err error
			if test.manifest == "" {
				err = os.Mkdir(manifestPath, 0o700)
			} else {
				err = os.WriteFile(manifestPath, []byte(test.manifest), 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}

			identity, readErr := ReadSessionIdentity(sessionDir, caseName)
			accepted := test.want != SessionIdentity{}
			if accepted && (readErr != nil || identity != test.want) {
				t.Fatalf("ReadSessionIdentity() = %+v, %v; want %+v", identity, readErr, test.want)
			}
			if !accepted && readErr == nil {
				t.Fatalf("ReadSessionIdentity() = %+v, want an error", identity)
			}
			receiver, openErr := Open(Config{CasesDir: casesDir, CaseName: caseName, ListenAddress: "127.0.0.1:0"})
			if openErr == nil {
				_ = receiver.Close()
			}
			if (openErr == nil) != accepted {
				t.Fatalf("Open() error = %v, ReadSessionIdentity() error = %v; want both to accept or both to refuse", openErr, readErr)
			}
		})
	}
}

func TestReadSessionIdentityWithoutManifest(t *testing.T) {
	if identity, err := ReadSessionIdentity(t.TempDir(), "incident"); err == nil {
		t.Fatalf("ReadSessionIdentity() = %+v, want an error for a session without manifest", identity)
	}
}
