package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestCaseDirectorySizeCountsRegularFilesWithoutFollowingSymlinks(t *testing.T) {
	caseDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(caseDir, "root.bin"), []byte("root"), 0o600); err != nil {
		t.Fatal(err)
	}
	nestedDir := filepath.Join(caseDir, "nested")
	if err := os.Mkdir(nestedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nestedDir, "data.bin"), []byte("nested-data"), 0o600); err != nil {
		t.Fatal(err)
	}

	externalDir := t.TempDir()
	externalFile := filepath.Join(externalDir, "external.bin")
	if err := os.WriteFile(externalFile, []byte("must-not-be-counted"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(externalFile, filepath.Join(caseDir, "file-link")); err != nil {
		t.Skipf("symlinks are unavailable on this platform: %v", err)
	}
	if err := os.Symlink(externalDir, filepath.Join(caseDir, "directory-link")); err != nil {
		t.Fatal(err)
	}

	got, err := caseDirectorySize(context.Background(), caseDir)
	if err != nil {
		t.Fatalf("caseDirectorySize() error = %v", err)
	}
	const want = int64(len("root") + len("nested-data"))
	if got != want {
		t.Fatalf("caseDirectorySize() = %d, want %d", got, want)
	}
}

func TestCaseDirectorySizeHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := caseDirectorySize(ctx, t.TempDir()); err != context.Canceled {
		t.Fatalf("caseDirectorySize() error = %v, want context.Canceled", err)
	}
}

func TestHandleOperationsReturnsCaseMetricsAndCachesFilesystemMeasurement(t *testing.T) {
	caseDir := t.TempDir()
	meta := &timeline.CaseMeta{
		CaseName: "operations-case", InputBytes: 12345, SourceFormat: "thor_log",
		Hostnames: []string{" HOST-A ", "host-a", "HOST-B", ""},
	}
	if err := meta.Save(caseDir); err != nil {
		t.Fatal(err)
	}
	dataPath := filepath.Join(caseDir, "data.bin")
	if err := os.WriteFile(dataPath, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}

	handler := NewAPIHandler(nil, nil, caseDir, nil)
	mux := http.NewServeMux()
	registerCaseAPIRoutes(mux, handler, false)

	first := requestOperations(t, mux)
	wantSize, err := caseDirectorySize(context.Background(), caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if first.CaseName != meta.CaseName {
		t.Errorf("case_name = %q, want %q", first.CaseName, meta.CaseName)
	}
	if first.InputBytes != meta.InputBytes {
		t.Errorf("input_bytes = %d, want %d", first.InputBytes, meta.InputBytes)
	}
	if first.CaseStorageBytes != wantSize {
		t.Errorf("case_storage_bytes = %d, want %d", first.CaseStorageBytes, wantSize)
	}
	if first.MeasuredAt.IsZero() {
		t.Error("measured_at is zero")
	}
	if first.ObservedHostCount == nil || *first.ObservedHostCount != 2 {
		t.Errorf("observed_host_count = %v, want 2", first.ObservedHostCount)
	}
	if first.HostCountBasis != operationsHostCountBasisMetadata {
		t.Errorf("host_count_basis = %q, want %q", first.HostCountBasis, operationsHostCountBasisMetadata)
	}
	if first.StorageVolume != nil {
		if first.StorageVolume.TotalBytes == 0 {
			t.Error("storage_volume.total_bytes is zero")
		}
		if first.StorageVolume.FreeBytes > first.StorageVolume.TotalBytes {
			t.Errorf("storage_volume.free_bytes = %d exceeds total_bytes = %d", first.StorageVolume.FreeBytes, first.StorageVolume.TotalBytes)
		}
		if first.StorageVolume.AvailableBytes > first.StorageVolume.FreeBytes {
			t.Errorf("storage_volume.available_bytes = %d exceeds free_bytes = %d", first.StorageVolume.AvailableBytes, first.StorageVolume.FreeBytes)
		}
	}

	if err := os.WriteFile(dataPath, []byte("a substantially larger replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	meta.InputBytes = 67890
	if err := meta.Save(caseDir); err != nil {
		t.Fatal(err)
	}
	second := requestOperations(t, mux)
	if second.CaseStorageBytes != first.CaseStorageBytes {
		t.Errorf("cached case_storage_bytes = %d, want %d", second.CaseStorageBytes, first.CaseStorageBytes)
	}
	if !second.MeasuredAt.Equal(first.MeasuredAt) {
		t.Errorf("cached measured_at = %v, want %v", second.MeasuredAt, first.MeasuredAt)
	}
	if second.InputBytes != meta.InputBytes {
		t.Errorf("input_bytes = %d after metadata update, want %d", second.InputBytes, meta.InputBytes)
	}

	handler.operationsMu.Lock()
	handler.operationsUntil = time.Time{}
	handler.operationsMu.Unlock()
	third := requestOperations(t, mux)
	if third.CaseStorageBytes <= second.CaseStorageBytes {
		t.Errorf("refreshed case_storage_bytes = %d, want greater than cached %d", third.CaseStorageBytes, second.CaseStorageBytes)
	}
}

func TestHandleOperationsInfersAuditHostsWithoutChangingHostnameFacets(t *testing.T) {
	caseDir := t.TempDir()
	meta := &timeline.CaseMeta{
		CaseName: "audit-operations", InputBytes: 42, SourceFormat: "audit_trail",
		SourceFiles: []string{"source-a.jsonl", "source-b.jsonl"},
	}
	if err := meta.Save(caseDir); err != nil {
		t.Fatal(err)
	}
	writer, err := storage.NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range []timeline.Event{
		operationsAuditHostEvent("a-one", "source-a.jsonl", "COMPUTERNAME", " HOST-A "),
		operationsAuditHostEvent("a-two", "source-a.jsonl", "computername", "host-a"),
		operationsAuditHostEvent("b-one", "source-b.jsonl", "HOSTNAME", "Host-B"),
	} {
		if err := writer.Write(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	handler := NewAPIHandler(engine, nil, caseDir, nil)
	mux := http.NewServeMux()
	registerCaseAPIRoutes(mux, handler, false)

	operations := requestOperations(t, mux)
	if operations.ObservedHostCount == nil || *operations.ObservedHostCount != 2 {
		t.Fatalf("observed_host_count = %v, want 2", operations.ObservedHostCount)
	}
	if operations.HostCountBasis != operationsHostCountBasisAuditEnvironment {
		t.Fatalf("host_count_basis = %q, want %q", operations.HostCountBasis, operationsHostCountBasisAuditEnvironment)
	}

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/hostname-counts", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET /api/hostname-counts status = %d, body = %s", response.Code, response.Body.String())
	}
	var hostnameCounts map[string]int64
	if err := json.Unmarshal(response.Body.Bytes(), &hostnameCounts); err != nil {
		t.Fatal(err)
	}
	if len(hostnameCounts) != 1 || hostnameCounts["(unknown)"] != 3 {
		t.Fatalf("hostname counts = %#v, want unchanged unknown-host facet", hostnameCounts)
	}
}

func TestHandleOperationsOmitsAmbiguousAuditHostCount(t *testing.T) {
	caseDir := t.TempDir()
	meta := &timeline.CaseMeta{
		CaseName: "ambiguous-audit", SourceFormat: "audit_trail",
		SourceFiles: []string{"source-a.jsonl"},
	}
	if err := meta.Save(caseDir); err != nil {
		t.Fatal(err)
	}
	writer, err := storage.NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range []timeline.Event{
		operationsAuditHostEvent("a", "source-a.jsonl", "COMPUTERNAME", "HOST-A"),
		operationsAuditHostEvent("b", "source-a.jsonl", "HOSTNAME", "HOST-B"),
	} {
		if err := writer.Write(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	handler := NewAPIHandler(engine, nil, caseDir, nil)

	response := httptest.NewRecorder()
	handler.HandleOperations(response, httptest.NewRequest(http.MethodGet, "/api/operations", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET /api/operations status = %d, body = %s", response.Code, response.Body.String())
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if _, present := body["observed_host_count"]; present {
		t.Errorf("observed_host_count present for ambiguous source: %s", response.Body.String())
	}
	if _, present := body["host_count_basis"]; present {
		t.Errorf("host_count_basis present for ambiguous source: %s", response.Body.String())
	}
}

func TestHandleOperationsOmitsUnavailableStorageVolume(t *testing.T) {
	caseDir := t.TempDir()
	if err := (&timeline.CaseMeta{CaseName: "operations-case", InputBytes: 42}).Save(caseDir); err != nil {
		t.Fatal(err)
	}
	handler := NewAPIHandler(nil, nil, caseDir, nil)
	handler.operationsVolume = func(string) (*operationsStorageVolume, error) {
		return nil, errors.New("volume unavailable")
	}

	response := httptest.NewRecorder()
	handler.HandleOperations(response, httptest.NewRequest(http.MethodGet, "/api/operations", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET /api/operations status = %d, body = %s", response.Code, response.Body.String())
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if _, present := body["storage_volume"]; present {
		t.Errorf("storage_volume present despite lookup failure: %s", response.Body.String())
	}
}

func requestOperations(t *testing.T, handler http.Handler) operationsResponse {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/api/operations", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("GET /api/operations status = %d, body = %s", response.Code, response.Body.String())
	}
	var decoded operationsResponse
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode GET /api/operations response: %v", err)
	}
	return decoded
}

func operationsAuditHostEvent(id, sourceFile, variable, value string) timeline.Event {
	rawObject, err := json.Marshal(map[string]string{
		"type": "environment variable", "variable": variable, "value": value,
	})
	if err != nil {
		panic(err)
	}
	return timeline.Event{
		EventID: id, ObjectID: id,
		Ts:          time.Date(2026, 9, 8, 12, 0, 0, 0, time.UTC),
		TsPrecision: "second", TimeKind: "OBSERVED",
		ObjectType: "environment variable", Title: id, Entity: value,
		RawObject: string(rawObject), SourceFile: sourceFile,
	}
}
