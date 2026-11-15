package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/ingest"
)

// scanRemovalPath removes one previewed scan with its confirmation token, as
// DELETE /api/ingest/scans/{scanRef} does or as the cleanup step of a seal
// does. Only the single removal reports a warning. request builds the HTTP
// request a browser sends for it.
type scanRemovalPath struct {
	name    string
	remove  func(ctx context.Context, service *ingestionService, scanRef, token string) (warning string, err error)
	request func(scanRef, token string) *http.Request
}

var scanRemovalPaths = []scanRemovalPath{
	{
		name: "single",
		remove: func(ctx context.Context, service *ingestionService, scanRef, token string) (string, error) {
			_, warning, err := service.removeScan(ctx, scanRef, token)
			return warning, err
		},
		request: func(scanRef, token string) *http.Request {
			request := httptest.NewRequest(http.MethodDelete, "/api/ingest/scans/"+url.PathEscape(scanRef), nil)
			request.Header.Set(setupRequestHeader, "1")
			request.Header.Set("If-Match", fmt.Sprintf("%q", token))
			return request
		},
	},
	{
		name: "finalize-cleanup",
		remove: func(ctx context.Context, service *ingestionService, scanRef, token string) (string, error) {
			// The kept scan never finished: only a partial seal accepts it.
			return "", service.cleanupScansForFinalize(ctx, true, []finalizeScanCleanupRequest{
				{ScanRef: scanRef, ConfirmationToken: token},
			})
		},
		request: func(scanRef, token string) *http.Request {
			body, _ := json.Marshal(finalizeIngestionRequest{
				AllowPartial: boolPointer(false),
				CleanupScans: []finalizeScanCleanupRequest{{ScanRef: scanRef, ConfirmationToken: token}},
			})
			request := httptest.NewRequest(http.MethodPost, "/api/ingest/finalize", bytes.NewReader(body))
			request.Header.Set(setupRequestHeader, "1")
			return request
		},
	},
}

var errInjectedCheckpointRead = errors.New("injected committed checkpoint read failure")

// confirmRemoval previews the removal of a scan and returns its confirmation
// token.
func (s *projectionReconcileStack) confirmRemoval(t *testing.T, scanRef string) string {
	t.Helper()
	preview, err := s.service.previewScanRemoval(context.Background(), scanRef, true)
	if err != nil || !preview.Removable || preview.ConfirmationToken == "" {
		t.Fatalf("removal preview = %#v, %v", preview, err)
	}
	return preview.ConfirmationToken
}

// committedSpool returns the spool path of a committed receiver source.
func (s *projectionReconcileStack) committedSpool(t *testing.T, scanID string) string {
	t.Helper()
	checkpoint, err := s.receiver.CommittedCheckpoint()
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range checkpoint.Sources {
		if source.ScanID == scanID {
			return source.Path
		}
	}
	t.Fatalf("committed checkpoint has no source for %s: %#v", scanID, checkpoint.Sources)
	return ""
}

// requireReceiverKeepsBothScans checks that the receiver and its committed
// checkpoint still hold both scans and their 7 records.
func (s *projectionReconcileStack) requireReceiverKeepsBothScans(t *testing.T) {
	t.Helper()
	snapshot := s.receiver.Snapshot()
	checkpoint, err := s.receiver.CommittedCheckpoint()
	if err != nil {
		t.Fatalf("committed checkpoint after the failed removal: %v", err)
	}
	if len(snapshot.Scans) != 2 || snapshot.Records != 7 || len(checkpoint.Sources) != 2 || checkpoint.Summary.Records != 7 {
		t.Fatalf("receiver after the failed removal: scans=%d records=%d, checkpoint sources=%d records=%d; want both scans",
			len(snapshot.Scans), snapshot.Records, len(checkpoint.Sources), checkpoint.Summary.Records)
	}
}

// requireRemovalRolledBack checks that a failed removal left the receiver and
// the projection with both scans.
func (s *projectionReconcileStack) requireRemovalRolledBack(t *testing.T) {
	t.Helper()
	s.requireReceiverKeepsBothScans(t)
	if sources := s.projectedSources(); len(sources) != 2 {
		t.Fatalf("projection after the failed removal = %v, want both sources", sources)
	}
}

// requireRemovalFinished checks that the removed scan is gone from the
// receiver and the projection and that its retained spool was discarded.
func (s *projectionReconcileStack) requireRemovalFinished(t *testing.T, removedSpool string) {
	t.Helper()
	if scans := s.receiver.Snapshot().Scans; len(scans) != 1 || scans[0].ScanID != "scan-kept" {
		t.Fatalf("receiver scans after the removal = %#v", scans)
	}
	s.requireOnlyKeptScanProjected(t, 2)
	if _, err := os.Stat(removedSpool); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("retained spool of the removed scan: stat error = %v, want it discarded", err)
	}
}

// A removal that fails before the rebuilt case is published puts the
// receiver scan back and leaves the projection untouched. The confirmation
// stays valid: the same removal succeeds once the fault is gone.
func TestScanRemovalRollsBackWhenItFailsBeforePublication(t *testing.T) {
	faults := []struct {
		name string
		// inject arms the fault and returns what clears it.
		inject func(t *testing.T, stack *projectionReconcileStack, faults *interruptedScanRemovalReceiver) (clear func())
		check  func(error) bool
	}{
		{
			name: "checkpoint-read-fails",
			inject: func(_ *testing.T, _ *projectionReconcileStack, faults *interruptedScanRemovalReceiver) func() {
				faults.afterRemove = func() {
					faults.committedCheckpoint = func() (ingest.Checkpoint, error) {
						return ingest.Checkpoint{}, errInjectedCheckpointRead
					}
				}
				return func() { faults.afterRemove = nil }
			},
			check: func(err error) bool { return errors.Is(err, errInjectedCheckpointRead) },
		},
		{
			name: "checkpoint-still-lists-removed-scan",
			inject: func(t *testing.T, stack *projectionReconcileStack, faults *interruptedScanRemovalReceiver) func() {
				stale, err := stack.receiver.CommittedCheckpoint()
				if err != nil {
					t.Fatal(err)
				}
				faults.afterRemove = func() {
					faults.committedCheckpoint = func() (ingest.Checkpoint, error) { return stale, nil }
				}
				return func() { faults.afterRemove = nil }
			},
			check: func(err error) bool {
				return err != nil && strings.Contains(err.Error(), "removed scan remained in committed checkpoint")
			},
		},
		{
			// A leftover staging directory makes the rebuild refuse to start;
			// reopening the projection discards it and finds the unchanged
			// generation, which still holds the removed source.
			name: "rebuild-fails-and-reopen-finds-source",
			inject: func(t *testing.T, stack *projectionReconcileStack, _ *interruptedScanRemovalReceiver) func() {
				stage := filepath.Join(stack.service.caseDir, ".live", "rebuild-stage")
				if err := os.Mkdir(stage, 0o700); err != nil {
					t.Fatal(err)
				}
				return func() {
					if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("reopening the projection did not discard the leftover stage: %v", err)
					}
				}
			},
			check: func(err error) bool { return errors.Is(err, importer.ErrLiveProjectionFail) },
		},
		{
			// An unreadable rebuild journal makes both the rebuild and the
			// reopen fail.
			name: "rebuild-and-reopen-fail",
			inject: func(t *testing.T, stack *projectionReconcileStack, _ *interruptedScanRemovalReceiver) func() {
				journal := filepath.Join(stack.service.caseDir, ".live", "rebuild.json")
				if err := os.WriteFile(journal, []byte("{"), 0o600); err != nil {
					t.Fatal(err)
				}
				return func() {
					if err := os.Remove(journal); err != nil {
						t.Fatal(err)
					}
				}
			},
			check: func(err error) bool {
				return errors.Is(err, importer.ErrLiveProjectionFail) && errors.Is(err, importer.ErrLiveStateCorrupt)
			},
		},
	}
	for _, path := range scanRemovalPaths {
		for _, fault := range faults {
			t.Run(path.name+"/"+fault.name, func(t *testing.T) {
				ctx := context.Background()
				var interposed *interruptedScanRemovalReceiver
				stack := openProjectionReconcileStack(t, filepath.Join(t.TempDir(), "cases"),
					func(receiver *ingest.Receiver) networkIngestionReceiver {
						interposed = &interruptedScanRemovalReceiver{Receiver: receiver}
						return interposed
					})
				removedRef := stack.receiveAndProjectTwoScans(t)
				removedSpool := stack.committedSpool(t, "scan-removed")
				token := stack.confirmRemoval(t, removedRef)

				clear := fault.inject(t, stack, interposed)
				_, err := path.remove(ctx, stack.service, removedRef, token)
				if !fault.check(err) {
					t.Fatalf("failed removal error = %v", err)
				}
				stack.requireRemovalRolledBack(t)

				clear()
				if warning, err := path.remove(ctx, stack.service, removedRef, token); err != nil || warning != "" {
					t.Fatalf("removal after the fault cleared = %q, %v", warning, err)
				}
				stack.requireRemovalFinished(t, removedSpool)
			})
		}
	}
}

// The live projection cannot be opened when a removal starts: after a
// restart, an unreadable rebuild journal keeps it closed. The removal is
// rolled back before the receiver tombstone could leave the projection
// behind, and the projection catches up once the journal is gone.
func TestScanRemovalRollsBackWhenTheProjectionCannotBeOpened(t *testing.T) {
	for _, path := range scanRemovalPaths {
		t.Run(path.name, func(t *testing.T) {
			ctx := context.Background()
			casesDir := filepath.Join(t.TempDir(), "cases")
			first := openProjectionReconcileStack(t, casesDir, nil)
			removedRef := first.receiveAndProjectTwoScans(t)
			first.stop()
			journal := filepath.Join(casesDir, projectionReconcileCase, ".live", "rebuild.json")
			if err := os.WriteFile(journal, []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}

			second := openProjectionReconcileStack(t, casesDir, nil)
			token := second.confirmRemoval(t, removedRef)
			if _, err := path.remove(ctx, second.service, removedRef, token); !errors.Is(err, importer.ErrLiveStateCorrupt) {
				t.Fatalf("removal without an open projection = %v", err)
			}
			second.requireReceiverKeepsBothScans(t)

			if err := os.Remove(journal); err != nil {
				t.Fatal(err)
			}
			if err := second.service.projectCommitted(ctx); err != nil {
				t.Fatalf("projection after the journal is gone: %v", err)
			}
			if sources := second.projectedSources(); len(sources) != 2 {
				t.Fatalf("projection after the rolled-back removal = %v, want both sources", sources)
			}
			if session := second.service.state().Session; session == nil || session.ProjectionStatus != "current" ||
				session.MaterializedRecords != 7 {
				t.Fatalf("projection state after the rolled-back removal = %#v", session)
			}
		})
	}
}

// A rebuild can fail after its replacement generation was committed. The
// removal reopens the projection, finds the removed source gone and finishes
// instead of putting back a scan whose evidence is no longer projected.
func TestScanRemovalAdoptsARebuildThatCommittedBeforeItFailed(t *testing.T) {
	for _, path := range scanRemovalPaths {
		t.Run(path.name, func(t *testing.T) {
			var interposed *interruptedScanRemovalReceiver
			stack := openProjectionReconcileStack(t, filepath.Join(t.TempDir(), "cases"),
				func(receiver *ingest.Receiver) networkIngestionReceiver {
					interposed = &interruptedScanRemovalReceiver{Receiver: receiver}
					return interposed
				})
			removedRef := stack.receiveAndProjectTwoScans(t)
			removedSpool := stack.committedSpool(t, "scan-removed")
			token := stack.confirmRemoval(t, removedRef)

			// Commit the filtered generation on disk, then end the removal's
			// time budget so that its own rebuild fails.
			removalCtx, endRemoval := context.WithCancel(context.Background())
			defer endRemoval()
			interposed.afterRemove = func() {
				checkpoint, err := stack.receiver.CommittedCheckpoint()
				if err != nil {
					t.Errorf("filtered checkpoint: %v", err)
					return
				}
				committer, err := importer.OpenLive(stack.service.liveConfig)
				if err != nil {
					t.Errorf("open a second live case: %v", err)
					return
				}
				if _, err := committer.Rebuild(context.Background(), liveCheckpointFromReceiver(checkpoint, false)); err != nil {
					t.Errorf("commit the filtered generation: %v", err)
				}
				endRemoval()
			}
			if warning, err := path.remove(removalCtx, stack.service, removedRef, token); err != nil || warning != "" {
				t.Fatalf("removal whose rebuild committed before it failed = %q, %v", warning, err)
			}
			stack.requireRemovalFinished(t, removedSpool)
		})
	}
}

// A retained spool that cannot be discarded does not fail the removal: the
// tombstone and the rebuilt case are already durable. Only the single
// removal reports it.
func TestScanRemovalFinishesWhenTheRetainedSpoolCannotBeDiscarded(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permissions cannot make spool deletion fail here")
	}
	for _, path := range scanRemovalPaths {
		t.Run(path.name, func(t *testing.T) {
			casesDir := filepath.Join(t.TempDir(), "cases")
			stack := openProjectionReconcileStack(t, casesDir, nil)
			removedRef := stack.receiveAndProjectTwoScans(t)
			removedSpool := stack.committedSpool(t, "scan-removed")
			token := stack.confirmRemoval(t, removedRef)
			sources := filepath.Dir(removedSpool)
			if err := os.Chmod(sources, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(sources, 0o700) })

			warning, err := path.remove(context.Background(), stack.service, removedRef, token)
			if err != nil || (warning != "") != (path.name == "single") {
				t.Fatalf("removal with an undeletable spool = %q, %v", warning, err)
			}
			if scans := stack.receiver.Snapshot().Scans; len(scans) != 1 || scans[0].ScanID != "scan-kept" {
				t.Fatalf("receiver scans after the removal = %#v", scans)
			}
			stack.requireOnlyKeptScanProjected(t, 2)
			if _, err := os.Stat(removedSpool); err != nil {
				t.Fatalf("undeletable spool: %v", err)
			}
		})
	}
}

// The checkpoint of a removal can only fail to encode (as the projection's
// checkpoint identity) with a time outside the years 0 to 9999. The receiver
// never writes such a manifest itself: a record time it cannot encode stops
// receipt at the next checkpoint instead. A manifest edited by hand reaches
// it, here with a kept scan's error time at year 0 with a UTC offset. The
// rebuild encodes the same times, so the removal fails before anything is
// published and changes nothing: the receiver keeps both scans and the
// projection is not rebuilt.
func TestScanRemovalWithAnUnencodableCheckpointChangesNothing(t *testing.T) {
	for _, path := range scanRemovalPaths {
		t.Run(path.name, func(t *testing.T) {
			casesDir := filepath.Join(t.TempDir(), "cases")
			first := openProjectionReconcileStack(t, casesDir, nil)
			removedRef := first.receiveAndProjectTwoScans(t)
			first.stop()

			editReceiverScan(t, filepath.Join(casesDir, ".incoming", projectionReconcileCase), "scan-kept", func(scan map[string]any) {
				scan["last_error_at"] = "0000-01-01T00:30:00+01:00"
			})

			second := openProjectionReconcileStack(t, casesDir, nil)
			token := second.confirmRemoval(t, removedRef)
			_, err := path.remove(context.Background(), second.service, removedRef, token)
			if err == nil || !strings.Contains(err.Error(), "year outside of range") {
				t.Fatalf("removal with an unencodable checkpoint = %v", err)
			}
			second.requireRemovalRolledBack(t)
		})
	}
}

// A record of the scan can arrive after the removal checked its confirmation
// and before the receiver removes the scan. That record was in no preview the
// analyst confirmed, so the removal is refused as changed, and nothing is
// removed. A fresh confirmation then removes the scan with the new record.
func TestScanRemovalRefusesAScanThatChangedAfterItsCheckedPreview(t *testing.T) {
	for _, path := range scanRemovalPaths {
		t.Run(path.name, func(t *testing.T) {
			var interposed *interruptedScanRemovalReceiver
			stack := openProjectionReconcileStack(t, filepath.Join(t.TempDir(), "cases"),
				func(receiver *ingest.Receiver) networkIngestionReceiver {
					interposed = &interruptedScanRemovalReceiver{Receiver: receiver}
					return interposed
				})
			removedRef := stack.receiveAndProjectTwoScans(t)
			token := stack.confirmRemoval(t, removedRef)
			mux := http.NewServeMux()
			stack.host.registerRoutes(mux)

			// The removal's own preview still matches the confirmation; the
			// sender of the scan delivers one more record right after it. It
			// connected before the removal began: a seal takes no sender
			// that connects during its cleanup.
			sender, err := net.DialTimeout("tcp", stack.receiver.Snapshot().ListenAddress, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = sender.Close() })
			deadline := time.Now().Add(5 * time.Second)
			for stack.receiver.Snapshot().ActiveConnections != 1 {
				if time.Now().After(deadline) {
					t.Fatal("the receiver did not take the sender")
				}
				time.Sleep(10 * time.Millisecond)
			}
			interposed.afterPreview = func() {
				record := receivedScanTestRecord("THOR message", "Info", "Files", "RUNE", "scan-removed", "Late record", `{}`)
				if _, err := sender.Write([]byte(record + "\n")); err != nil {
					t.Fatal(err)
				}
				if err := sender.Close(); err != nil {
					t.Fatal(err)
				}
				stack.waitForCommittedRecords(t, 8)
			}
			response := serveSetupRequest(mux, path.request(removedRef, token))
			if response.Code != http.StatusPreconditionFailed {
				t.Fatalf("removal of a scan that changed after its checked preview = %d %s, want 412",
					response.Code, response.Body.String())
			}
			snapshot := stack.receiver.Snapshot()
			if snapshot.Lifecycle != ingest.LifecycleOpen || len(snapshot.Scans) != 2 || snapshot.Records != 8 {
				t.Fatalf("receiver after the refused removal: lifecycle=%s scans=%d records=%d, want both scans with the late record",
					snapshot.Lifecycle, len(snapshot.Scans), snapshot.Records)
			}
			if sources := stack.projectedSources(); len(sources) != 2 {
				t.Fatalf("projection after the refused removal = %v, want both sources", sources)
			}

			removedSpool := stack.committedSpool(t, "scan-removed")
			fresh := stack.confirmRemoval(t, removedRef)
			if _, err := path.remove(context.Background(), stack.service, removedRef, fresh); err != nil {
				t.Fatalf("removal with a fresh confirmation: %v", err)
			}
			stack.requireRemovalFinished(t, removedSpool)
		})
	}
}

// editReceiverScan edits, as a person editing the files by hand would, the
// stored state of the scan with scanID in the receive session at sessionDir:
// its line in the scan log that the manifest names, and the committed length
// of that log in the manifest.
func editReceiverScan(t *testing.T, sessionDir, scanID string, edit func(scan map[string]any)) {
	t.Helper()
	manifestPath := filepath.Join(sessionDir, "manifest.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	scanLog := manifest["scan_log"].(map[string]any)
	logPath := filepath.Join(sessionDir, scanLog["file"].(string))
	data, err = os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	var edited bytes.Buffer
	count := 0
	for line := range bytes.Lines(data[:int(scanLog["bytes"].(float64))]) {
		var entry map[string]any
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatal(err)
		}
		if scan, ok := entry["scan"].(map[string]any); ok && scan["scan_id"] == scanID {
			edit(scan)
			count++
		}
		encoded, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		edited.Write(append(encoded, '\n'))
	}
	if count == 0 {
		t.Fatalf("the scan log holds no scan %s", scanID)
	}
	scanLog["bytes"] = edited.Len()
	if data, err = json.Marshal(manifest); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, edited.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
