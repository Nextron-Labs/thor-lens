package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestAPIQuerySnapshotReadsFreshMetadataAndRejectsStaleVersion(t *testing.T) {
	handler := newAPIContractHandler(t)
	meta, err := timeline.LoadCaseMeta(handler.caseDir)
	if err != nil {
		t.Fatal(err)
	}
	meta.CaseName = "fresh-live-name"
	if err := meta.Save(handler.caseDir); err != nil {
		t.Fatal(err)
	}

	wrapped := handler.WithQuerySnapshot(http.HandlerFunc(handler.HandleMeta))
	response := httptest.NewRecorder()
	wrapped.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
	if response.Code != http.StatusOK || response.Header().Get(dataVersionHeader) != "1" {
		t.Fatalf("fresh request status/header = %d/%q", response.Code, response.Header().Get(dataVersionHeader))
	}
	var body struct {
		CaseName    string `json:"case_name"`
		DataVersion uint64 `json:"data_version"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.CaseName != "fresh-live-name" || body.DataVersion != 1 {
		t.Fatalf("fresh metadata response = %#v", body)
	}

	if _, err := handler.query.CommitQueryGeneration(nil); err != nil {
		t.Fatal(err)
	}
	stale := httptest.NewRecorder()
	wrapped.ServeHTTP(stale, httptest.NewRequest(http.MethodGet, "/api/meta?data_version=1", nil))
	if stale.Code != http.StatusConflict || stale.Header().Get(dataVersionHeader) != "2" {
		t.Fatalf("stale request status/header = %d/%q", stale.Code, stale.Header().Get(dataVersionHeader))
	}
}

func TestAPIQuerySnapshotReusesMetadataWithinAGeneration(t *testing.T) {
	handler := newAPIContractHandler(t)
	var snapshots []*apiQuerySnapshot
	wrapped := handler.WithQuerySnapshot(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		snapshot, err := handler.querySnapshot(r.Context())
		if err != nil {
			t.Errorf("querySnapshot() error = %v", err)
			return
		}
		snapshots = append(snapshots, snapshot)
	}))
	for range 2 {
		wrapped.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/time-kinds", nil))
	}
	if len(snapshots) != 2 {
		t.Fatalf("captured %d snapshots, want 2", len(snapshots))
	}
	if snapshots[0].meta != snapshots[1].meta || snapshots[0].scanStates != snapshots[1].scanStates {
		t.Fatal("two requests in one query generation with an unchanged meta.json decoded it twice; want the first decode reused")
	}
}

// TestAPIQuerySnapshotAnswersEachGenerationWithItsMetadata publishes while
// requests run. Each publication writes meta.json the way live ingestion does
// (a new file renamed into place), naming the generation it creates.
func TestAPIQuerySnapshotAnswersEachGenerationWithItsMetadata(t *testing.T) {
	handler := newAPIContractHandler(t)
	path := filepath.Join(handler.caseDir, "meta.json")
	meta, err := timeline.LoadCaseMeta(handler.caseDir)
	if err != nil {
		t.Fatal(err)
	}
	publishName := func(generation uint64) error {
		meta.CaseName = fmt.Sprintf("generation-%d", generation)
		data, err := json.MarshalIndent(meta, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(path+".tmp", data, 0o644); err != nil {
			return err
		}
		return os.Rename(path+".tmp", path)
	}
	if err := publishName(handler.query.CurrentQueryGeneration()); err != nil {
		t.Fatal(err)
	}

	wrapped := handler.WithQuerySnapshot(http.HandlerFunc(handler.HandleMeta))
	stop := make(chan struct{})
	failures := make(chan string, 8)
	var readers sync.WaitGroup
	for range 8 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				response := httptest.NewRecorder()
				wrapped.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
				var body struct {
					CaseName string `json:"case_name"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
					failures <- fmt.Sprintf("decode %q: %v", response.Body.String(), err)
					return
				}
				if want := "generation-" + response.Header().Get(dataVersionHeader); body.CaseName != want {
					failures <- fmt.Sprintf("case_name = %q in a response for %s", body.CaseName, want)
					return
				}
			}
		}()
	}
	for range 100 {
		next := handler.query.CurrentQueryGeneration() + 1
		if _, err := handler.query.CommitQueryGeneration(func() error { return publishName(next) }); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	readers.Wait()
	close(failures)
	for failure := range failures {
		t.Error(failure)
	}
}

// TestAPIQuerySnapshotSeesEveryMetadataChange changes one property of
// meta.json at a time, so each row fails if the snapshot ignores that one.
func TestAPIQuerySnapshotSeesEveryMetadataChange(t *testing.T) {
	writeInPlace := func(path string, data []byte) error { return os.WriteFile(path, data, 0o644) }
	replaceAtomically := func(path string, data []byte) error {
		temp := path + ".tmp"
		if err := os.WriteFile(temp, data, 0o644); err != nil {
			return err
		}
		return os.Rename(temp, path)
	}
	modTime := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		publish  bool
		write    func(path string, data []byte) error
		caseName string
		modTime  time.Time
	}{
		{"publication rewrites it in place with the same size and time", true, writeInPlace, "case-two", modTime},
		{"atomic replacement with the same size and time", false, replaceAtomically, "case-two", modTime},
		{"in-place rewrite with a new size", false, writeInPlace, "case-two-longer", modTime},
		{"in-place rewrite with a new modification time", false, writeInPlace, "case-two", modTime.Add(time.Second)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler := newAPIContractHandler(t)
			path := filepath.Join(handler.caseDir, "meta.json")
			meta, err := timeline.LoadCaseMeta(handler.caseDir)
			if err != nil {
				t.Fatal(err)
			}
			writeMeta := func(caseName string, write func(string, []byte) error, at time.Time) error {
				meta.CaseName = caseName
				data, err := json.MarshalIndent(meta, "", "  ")
				if err != nil {
					return err
				}
				if err := write(path, data); err != nil {
					return err
				}
				return os.Chtimes(path, at, at)
			}
			if err := writeMeta("case-one", writeInPlace, modTime); err != nil {
				t.Fatal(err)
			}
			wrapped := handler.WithQuerySnapshot(http.HandlerFunc(handler.HandleMeta))
			caseName := func() string {
				t.Helper()
				response := httptest.NewRecorder()
				wrapped.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
				var body struct {
					CaseName string `json:"case_name"`
				}
				if response.Code != http.StatusOK {
					t.Fatalf("GET /api/meta status = %d: %s", response.Code, response.Body.String())
				}
				if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
				return body.CaseName
			}
			if got := caseName(); got != "case-one" {
				t.Fatalf("first case_name = %q, want case-one", got)
			}

			change := func() error { return writeMeta(test.caseName, test.write, test.modTime) }
			if test.publish {
				_, err = handler.query.CommitQueryGeneration(change)
			} else {
				err = change()
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := caseName(); got != test.caseName {
				t.Fatalf("case_name after the change = %q, want %q", got, test.caseName)
			}
		})
	}
}
