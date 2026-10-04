package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/klauspost/compress/zstd"
)

func TestCaseHostImportsZstandardUpload(t *testing.T) {
	for _, suffix := range []string{".zst", ".ZSTD"} {
		t.Run(suffix, func(t *testing.T) {
			encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
			if err != nil {
				t.Fatal(err)
			}
			defer encoder.Close()
			content := encoder.EncodeAll([]byte(setupTestAuditTrailLine+"\n"), nil)
			host, handler := newSetupTestHost(t)
			name := "host.jsonl" + suffix
			response := serveSetupRequest(handler, newMultipartImportRequest(t, "zstandard", name, string(content), true))
			if response.Code != http.StatusAccepted {
				t.Fatalf("status=%d body=%s; want 202", response.Code, response.Body.String())
			}
			var accepted importJobDTO
			decodeSetupResponse(t, response, &accepted)
			completed := waitForSetupImport(t, handler, accepted.ID)
			if completed.Status != "completed" || completed.Result == nil || completed.Result.InputLines != 1 || completed.Result.TimelineRows != 1 {
				t.Fatalf("unexpected import result: %#v", completed)
			}
			meta, err := timeline.LoadCaseMeta(filepath.Join(host.casesDir, "zstandard"))
			if err != nil {
				t.Fatal(err)
			}
			if len(meta.SourceFiles) != 1 || meta.SourceFiles[0] != name {
				t.Fatalf("source provenance = %v; want %s", meta.SourceFiles, name)
			}
		})
	}
}

func TestCaseHostRejectsZstandardDuplicateSources(t *testing.T) {
	for _, pair := range [][2]string{
		{"host.jsonl", "host.jsonl.zst"},
		{"host.jsonl.gz", "HOST.JSONL.ZSTD"},
		{"host.jsonl.zst", "host.jsonl.zstd"},
	} {
		t.Run(strings.Join(pair[:], "+"), func(t *testing.T) {
			host, handler := newSetupTestHost(t)
			response := serveSetupRequest(handler, newMultipartImportRequestWithFiles(t, "duplicates", []setupUpload{
				{name: pair[0], content: "placeholder"}, {name: pair[1], content: "placeholder"},
			}, true))
			if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "same logical source") {
				t.Fatalf("status=%d body=%s; want logical-source collision", response.Code, response.Body.String())
			}
			if host.hasActiveImport() {
				t.Fatal("duplicate upload created an import job")
			}
			waitForUploadStagingCleanup(t, host.casesDir)
		})
	}
}

func TestCaseHostCorruptZstandardUploadDoesNotPublish(t *testing.T) {
	host, handler := newSetupTestHost(t)
	response := serveSetupRequest(handler, newMultipartImportRequest(t, "broken-zstd", "broken.jsonl.zst", "not Zstandard data", true))
	if response.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s; want 202", response.Code, response.Body.String())
	}
	var accepted importJobDTO
	decodeSetupResponse(t, response, &accepted)
	failed := waitForSetupImport(t, handler, accepted.ID)
	if failed.Status != "failed" || failed.Error == "" {
		t.Fatalf("unexpected import result: %#v", failed)
	}
	if _, err := os.Stat(filepath.Join(host.casesDir, "broken-zstd")); !os.IsNotExist(err) {
		t.Fatalf("failed import published case: %v", err)
	}
}
