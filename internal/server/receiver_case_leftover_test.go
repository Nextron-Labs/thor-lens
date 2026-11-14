package server

import (
	"testing"

	"github.com/NextronSystems/thor-lens/internal/ingest"
)

// A receive session whose manifest says it published its case, while the case
// is gone, was left by a case deletion of an earlier version (or by deleting
// the case folder by hand). The default receiver start does not adopt it: it
// would stop listening and offer to seal the session again, which recreates
// the deleted case. It starts a new session and listens instead.
func TestAutomaticReceiverStartSkipsPublishedSessionsWhoseCaseIsGone(t *testing.T) {
	for _, test := range []struct {
		name      string
		leftovers []string
	}{
		{"one leftover", []string{"live-thor-network-2026-08-22"}},
		// Two used to fail the start as an ambiguous recovery.
		{"two leftovers", []string{"live-thor-network-2026-08-21", "live-thor-network-2026-08-22"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			casesDir := t.TempDir()
			for _, name := range test.leftovers {
				writeAutomaticReceiverManifest(t, casesDir, name, "deleted-"+name, ingest.LifecyclePublished, true)
			}

			got, err := selectAutomaticReceiverCase(casesDir, receiverCaseTestTime())
			if err != nil {
				t.Fatalf("selectAutomaticReceiverCase() error = %v, want a new session", err)
			}
			if want := "live-thor-network-2026-08-23"; got != want {
				t.Fatalf("selected case = %q, want the new session %q", got, want)
			}
			receiver, err := ingest.Open(ingest.Config{
				CasesDir: casesDir, CaseName: got, CaseNameAutomatic: true, ListenAddress: "127.0.0.1:0",
			})
			if err != nil {
				t.Fatalf("open the selected session: %v", err)
			}
			defer receiver.Close()
			if snapshot := receiver.Snapshot(); snapshot.Lifecycle != ingest.LifecycleOpen || snapshot.ListenAddress == "" {
				t.Fatalf("receiver = %s listening on %q, want an open session that listens", snapshot.Lifecycle, snapshot.ListenAddress)
			}
		})
	}
}
