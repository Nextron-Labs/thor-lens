package ingest

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// The receiver checks its case name with the rules that every case name
// passes, and gives the same reason as the rest of THOR Lens.
func TestOpenRefusesCaseNamesWithTheSharedReasons(t *testing.T) {
	for _, name := range []string{"", " padded", ".hidden", "..", "nested/case", `nested\case`, "tab\tname", strings.Repeat("x", 129)} {
		want := timeline.ValidateCaseName(name)
		if want == nil {
			t.Fatalf("timeline.ValidateCaseName(%q) = nil, want an error", name)
		}
		receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: name, ListenAddress: "127.0.0.1:0"})
		if err == nil {
			receiver.Close()
			t.Errorf("Open(%q) accepted the case name", name)
			continue
		}
		if err.Error() != want.Error() {
			t.Errorf("Open(%q) error = %q, want %q", name, err, want)
		}
	}
}

// A receiver that starts a new case applies the Windows folder rules that
// import --case and browser imports apply, before it writes anything.
func TestOpenRefusesNewCaseNamesThatWindowsCannotStore(t *testing.T) {
	for _, name := range []string{"CON", "lpt1.log", "report.", "what?"} {
		want := timeline.ValidateNewCaseName(name)
		if want == nil {
			t.Fatalf("timeline.ValidateNewCaseName(%q) = nil, want an error", name)
		}
		casesDir := filepath.Join(t.TempDir(), "cases")
		receiver, err := Open(Config{CasesDir: casesDir, CaseName: name, ListenAddress: "127.0.0.1:0"})
		if err == nil {
			receiver.Close()
			t.Errorf("Open(%q) started a new receive session", name)
		} else if err.Error() != want.Error() {
			t.Errorf("Open(%q) error = %q, want %q", name, err, want)
		}
		if _, statErr := os.Lstat(casesDir); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("Open(%q) wrote below the cases directory: %v", name, statErr)
		}
	}
}

// A name that a receive session or a case directory already uses needs only
// the general rules, so a session that an older version started under a name
// Windows refuses can still receive and be sealed.
func TestOpenKeepsExistingCaseNamesThatWindowsRefuses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot create these directories")
	}
	t.Run("receive session", func(t *testing.T) {
		casesDir := t.TempDir()
		sessionDir := filepath.Join(casesDir, ".incoming", "CON")
		if err := os.MkdirAll(sessionDir, 0o700); err != nil {
			t.Fatal(err)
		}
		state, err := newManifest("CON")
		if err != nil {
			t.Fatal(err)
		}
		if err := saveManifest(sessionDir, state); err != nil {
			t.Fatal(err)
		}
		receiver, err := Open(Config{CasesDir: casesDir, CaseName: "CON", ListenAddress: "127.0.0.1:0"})
		if err != nil {
			t.Fatalf("Open the existing session: %v", err)
		}
		defer receiver.Close()
		if got := receiver.Snapshot().SessionID; got != state.SessionID {
			t.Fatalf("session = %q, want the existing session %q", got, state.SessionID)
		}
	})
	t.Run("case directory", func(t *testing.T) {
		casesDir := t.TempDir()
		writePublishedCaseMeta(t, casesDir, "a:b", "imported-earlier")
		receiver, err := Open(Config{CasesDir: casesDir, CaseName: "a:b", ListenAddress: "127.0.0.1:0"})
		if err == nil {
			receiver.Close()
		}
		// The clash with the existing case stops the receiver, not the name.
		if !errors.Is(err, ErrCaseConflict) {
			t.Fatalf("Open with an existing case directory: %v, want ErrCaseConflict", err)
		}
	})
}
