package ingest

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"testing"
)

// CheckFinalize returns what removing the scans and then finalizing returns,
// and changes nothing itself.
func TestCheckFinalizeAgreesWithFinalizeAfterTheRemoval(t *testing.T) {
	failed := []string{
		v3Record("THOR message", "Info", "Startup", "HOST-A", "failed", "started", `{}`),
		v3Record("THOR message", "Error", "Init", "HOST-A", "failed", "lock failed", `{}`),
	}
	cases := []struct {
		name         string
		remove       []string
		allowPartial bool
		// rejectedFrame adds a diagnostic, and unidentified a record without
		// a scan identity, which degrades the session: no removal clears it.
		rejectedFrame bool
		unidentified  bool
		stalePreview  bool
		noFinalizer   bool
		// corrupt appends a byte to the spool of this kept scan.
		corrupt string
		want    error
	}{
		{name: "complete-without-failed", remove: []string{"failed"}},
		{name: "incomplete-without-complete", remove: []string{"complete"}, want: ErrIncomplete},
		{name: "partial-without-complete", remove: []string{"complete"}, allowPartial: true},
		{name: "nothing-left", remove: []string{"failed", "complete"}, allowPartial: true, want: ErrNoRecords},
		{name: "diagnostics-left", remove: []string{"failed", "complete"}, allowPartial: true, rejectedFrame: true},
		{name: "degraded-without-failed", remove: []string{"failed"}, unidentified: true, want: ErrIncomplete},
		{name: "stale-preview", remove: []string{"failed"}, stalePreview: true, want: ErrScanRemovalConflict},
		{name: "no-finalizer", remove: []string{"failed"}, noFinalizer: true, want: ErrNoFinalizer},
		{name: "kept-spool-changed", remove: []string{"failed"}, corrupt: "complete",
			want: fmt.Errorf("committed source does not match durable manifest")},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			cfg := Config{CasesDir: t.TempDir(), CaseName: "check-finalize", ListenAddress: "127.0.0.1:0"}
			if !test.noFinalizer {
				cfg.Finalize = func(context.Context, FinalizeRequest) error { return nil }
			}
			receiver, err := Open(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer receiver.Close()
			for _, record := range append(append([]string(nil), failed...), completeScan("HOST-B", "complete")...) {
				receiver.processFrame([]byte(record))
			}
			if test.rejectedFrame {
				receiver.processFrame([]byte("not a THOR record"))
			}
			if test.unidentified {
				receiver.processFrame([]byte(v3Record("THOR message", "Info", "Module", "", "", "no identity", `{}`)))
			}
			before := receiver.Snapshot()
			var removing []ScanRemoval
			for _, scanID := range test.remove {
				preview, err := receiver.PreviewScanRemoval(scanRefByID(t, before, scanID))
				if err != nil {
					t.Fatal(err)
				}
				if test.stalePreview {
					preview.Records++
				}
				removing = append(removing, preview)
			}
			if test.corrupt != "" {
				kept, err := receiver.PreviewScanRemoval(scanRefByID(t, before, test.corrupt))
				if err != nil {
					t.Fatal(err)
				}
				spool, err := os.OpenFile(kept.Source.Path, os.O_APPEND|os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				_, err = spool.Write([]byte("x"))
				if closeErr := spool.Close(); err == nil {
					err = closeErr
				}
				if err != nil {
					t.Fatal(err)
				}
			}

			checkErr := receiver.CheckFinalize(test.allowPartial, removing)
			if fmt.Sprint(checkErr) != fmt.Sprint(test.want) {
				t.Fatalf("CheckFinalize = %v, want %v", checkErr, test.want)
			}
			if after := receiver.Snapshot(); !reflect.DeepEqual(after, before) {
				t.Fatalf("CheckFinalize changed the receiver:\nbefore %#v\nafter  %#v", before, after)
			}

			_, outcome := receiver.RemoveScansIfUnchanged(removing)
			if outcome == nil {
				outcome = receiver.Finalize(context.Background(), test.allowPartial)
			}
			if fmt.Sprint(outcome) != fmt.Sprint(checkErr) {
				t.Fatalf("removal and Finalize = %v, CheckFinalize = %v", outcome, checkErr)
			}
		})
	}
}
