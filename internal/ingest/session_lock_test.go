package ingest

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// A second receiver for a session that one already holds names the holder,
// so that an operator can find the process. On Windows the session lock is a
// byte-range lock, which other handles cannot read through, so this also
// checks that the holder's text is readable there. Each holder writes its
// own text: the second round names the second holder.
func TestSecondOpenNamesTheSessionLockHolder(t *testing.T) {
	cfg := Config{CasesDir: t.TempDir(), CaseName: "held-session", ListenAddress: "127.0.0.1:0"}
	for round := range 2 {
		opening := time.Now()
		holder, err := Open(cfg)
		if err != nil {
			t.Fatalf("round %d: Open: %v", round, err)
		}
		opened := time.Now()

		_, err = Open(cfg)
		if !errors.Is(err, ErrSessionLocked) {
			_ = holder.Close()
			t.Fatalf("round %d: second Open error = %v, want ErrSessionLocked", round, err)
		}
		prefix := fmt.Sprintf("held by pid=%d started=", os.Getpid())
		_, after, found := strings.Cut(err.Error(), prefix)
		started, parseErr := time.Parse(time.RFC3339Nano, strings.TrimSuffix(after, ")"))
		if !found || parseErr != nil || started.Before(opening) || started.After(opened) {
			_ = holder.Close()
			t.Fatalf("round %d: second Open error = %q, want it to name this process and the time it took the lock (%q...)",
				round, err, prefix)
		}
		if err := holder.Close(); err != nil {
			t.Fatalf("round %d: Close: %v", round, err)
		}
	}
}
