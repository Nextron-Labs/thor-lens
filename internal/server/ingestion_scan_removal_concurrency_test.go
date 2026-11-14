package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

type pausingScanRemovalReceiver struct {
	*ingest.Receiver
	beforeRemove func()
}

func (r *pausingScanRemovalReceiver) RemoveScansIfUnchanged(expected []ingest.ScanRemoval) ([]ingest.ScanRemoval, error) {
	r.beforeRemove()
	return r.Receiver.RemoveScansIfUnchanged(expected)
}

// pauseTagSave makes the first tag request that runtime's case API serves
// wait, once it holds its query-generation lease and before it saves the tag,
// until resume is closed. entered is closed when it starts to wait.
func pauseTagSave(runtime *caseRuntime) (entered, resume chan struct{}) {
	entered, resume = make(chan struct{}), make(chan struct{})
	routes := http.NewServeMux()
	registerCaseAPIRoutes(routes, runtime.api, runtime.agentService != nil)
	var once sync.Once
	runtime.apiHandler = runtime.api.WithQuerySnapshot(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/tags") {
			once.Do(func() {
				close(entered)
				<-resume
			})
		}
		routes.ServeHTTP(w, r)
	}))
	return entered, resume
}

func newConcurrentScanRemovalFixture(t *testing.T) (*ingestionService, *caseRuntime, *ingest.Receiver, http.Handler, string, scanRemovalPreviewDTO) {
	t.Helper()
	casesDir := filepath.Join(t.TempDir(), "cases")
	host, err := newCaseHost(Config{
		CasesDir: casesDir, IngestCase: "concurrent-removal", IngestLogTimezone: "UTC",
		MCPPort: 0, ScenarioDir: filepath.Join(t.TempDir(), "scenarios"),
	})
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := ingest.Open(ingest.Config{
		CasesDir: casesDir, CaseName: "concurrent-removal", ListenAddress: "127.0.0.1:0",
		Finalize: host.finalizeReceivedCase,
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := newIngestionService(host, receiver, "concurrent-removal", receiver.Snapshot().ListenAddress, "", "tcp")
	if err != nil {
		_ = receiver.Close()
		t.Fatal(err)
	}
	host.ingestion = service
	ctx, cancel := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() { serveDone <- receiver.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		host.Close()
		select {
		case <-serveDone:
		case <-time.After(testWaitTimeout):
			t.Error("receiver did not stop")
		}
	})

	sendReceivedScanTestRecords(t, receiver.Snapshot().ListenAddress, receivedCompleteScanTestRecords("RUNE", "scan-remove"))
	sendReceivedScanTestRecords(t, receiver.Snapshot().ListenAddress, receivedCompleteScanTestRecords("OTHER", "scan-keep"))
	deadline := time.Now().Add(testWaitTimeout)
	for {
		snapshot := receiver.Snapshot()
		checkpoint, checkpointErr := receiver.CommittedCheckpoint()
		if checkpointErr == nil && snapshot.ActiveConnections == 0 && len(snapshot.Scans) == 2 && checkpoint.Summary.Records == 10 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("receiver did not commit both scans: %#v", snapshot)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := service.projectCommitted(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := host.activateCase(filepath.Join(casesDir, "concurrent-removal")); err != nil {
		t.Fatal(err)
	}
	runtime := host.runtime
	events, err := runtime.query.GetEvents(storage.EventsFilter{Limit: 100, IncludeUntimed: true})
	if err != nil {
		t.Fatal(err)
	}
	var eventID, scanRef string
	for _, event := range events.Events {
		if event.ScanID == "scan-remove" {
			eventID = event.EventID
			break
		}
	}
	for _, scan := range receiver.Snapshot().Scans {
		if scan.ScanID == "scan-remove" {
			scanRef = scan.ScanRef
		}
	}
	if eventID == "" || scanRef == "" {
		t.Fatal("removal fixture is missing the target evidence")
	}
	preview, err := service.previewScanRemoval(context.Background(), scanRef, true)
	if err != nil || !preview.Removable || preview.ConfirmationToken == "" {
		t.Fatalf("removal preview = %#v, %v", preview, err)
	}
	mux := http.NewServeMux()
	host.registerRoutes(mux)
	return service, runtime, receiver, mux, eventID, preview
}

func TestScanRemovalSerializesConcurrentAnnotations(t *testing.T) {
	for _, batch := range []bool{false, true} {
		name := "single"
		if batch {
			name = "finalize-cleanup"
		}
		for _, annotationFirst := range []bool{false, true} {
			order := "removal-first"
			if annotationFirst {
				order = "annotation-first"
			}
			t.Run(name+"/"+order, func(t *testing.T) {
				service, runtime, receiver, mux, eventID, preview := newConcurrentScanRemovalFixture(t)
				generation := runtime.query.CurrentQueryGeneration()
				removalEntered, resumeRemoval := make(chan struct{}), make(chan struct{})
				var resumeRemovalOnce sync.Once
				releaseRemoval := func() { resumeRemovalOnce.Do(func() { close(resumeRemoval) }) }
				t.Cleanup(releaseRemoval)
				service.receiver = &pausingScanRemovalReceiver{Receiver: receiver, beforeRemove: func() {
					close(removalEntered)
					<-resumeRemoval
				}}
				removeDone := make(chan error, 1)
				remove := func() {
					if batch {
						removeDone <- service.cleanupScansForFinalize(context.Background(), true, []finalizeScanCleanupRequest{
							{ScanRef: preview.Scan.ScanRef, ConfirmationToken: preview.ConfirmationToken},
						})
					} else {
						_, _, err := service.removeScan(context.Background(), preview.Scan.ScanRef, preview.ConfirmationToken)
						removeDone <- err
					}
				}
				tagEntered, tagResume := pauseTagSave(runtime)
				var resumeAnnotationOnce sync.Once
				releaseAnnotation := func() { resumeAnnotationOnce.Do(func() { close(tagResume) }) }
				t.Cleanup(releaseAnnotation)
				tagStarted := make(chan struct{})
				tagDone := make(chan *httptest.ResponseRecorder, 1)
				annotate := func() {
					request := httptest.NewRequest(http.MethodPost, "/api/event/"+eventID+"/tags", strings.NewReader(`{"tag":"keep-evidence"}`))
					close(tagStarted)
					tagDone <- serveSetupRequest(mux, request)
				}

				if annotationFirst {
					go annotate()
					select {
					case <-tagEntered: // The HTTP request already owns a query lease.
					case <-time.After(testWaitTimeout):
						t.Fatal("annotation did not acquire its snapshot")
					}
					go remove()
					select {
					case <-removalEntered:
						t.Fatal("removal passed validation while an annotation was still saving")
					case <-time.After(100 * time.Millisecond):
					}
					releaseAnnotation()
				} else {
					go remove()
					select {
					case <-removalEntered: // Reference validation has finished.
					case <-time.After(testWaitTimeout):
						t.Fatal("removal did not reach receiver mutation")
					}
					releaseAnnotation()
					go annotate()
					<-tagStarted
					select {
					case result := <-tagDone:
						t.Fatalf("annotation bypassed removal: %d %s", result.Code, result.Body.String())
					case <-time.After(100 * time.Millisecond):
					}
					releaseRemoval()
				}
				select {
				case response := <-tagDone:
					want := http.StatusNotFound
					if annotationFirst {
						want = http.StatusOK
					}
					if response.Code != want {
						t.Fatalf("annotation = %d %s, want %d", response.Code, response.Body.String(), want)
					}
				case <-time.After(testWaitTimeout):
					t.Fatal("annotation did not finish")
				}
				select {
				case err := <-removeDone:
					if annotationFirst && !errors.Is(err, errScanRemovalBlocked) || !annotationFirst && err != nil {
						t.Fatalf("removal = %v (annotation first: %v)", err, annotationFirst)
					}
				case <-time.After(testWaitTimeout):
					t.Fatal("removal did not finish")
				}
				exists, err := runtime.query.EventExists(eventID)
				if err != nil || exists != annotationFirst {
					t.Fatalf("evidence exists = %v, %v; want %v", exists, err, annotationFirst)
				}
				tags, err := runtime.annotations.GetTags(eventID)
				if err != nil || (len(tags) > 0) != annotationFirst {
					t.Fatalf("saved tags = %v, %v", tags, err)
				}
				wantGeneration := generation + 1
				if annotationFirst {
					wantGeneration = generation
				}
				if got := runtime.query.CurrentQueryGeneration(); got != wantGeneration {
					t.Fatalf("generation = %d, want %d", got, wantGeneration)
				}
			})
		}
	}
}
