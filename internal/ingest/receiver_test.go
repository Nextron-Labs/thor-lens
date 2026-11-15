package ingest

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestOpenEnforcesNetworkSafetySessionLockAndPermissions(t *testing.T) {
	casesDir := t.TempDir()
	base := Config{CasesDir: casesDir, CaseName: "network-case", ListenAddress: "0.0.0.0:0"}
	if _, err := Open(base); err == nil || !strings.Contains(err.Error(), "allowed CIDR") {
		t.Fatalf("non-loopback without CIDR error = %v", err)
	}
	base.AllowedCIDRs = []string{"127.0.0.0/8"}
	receiver, err := Open(base)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	if _, err := Open(base); !errors.Is(err, ErrSessionLocked) {
		t.Fatalf("second Open error = %v, want ErrSessionLocked", err)
	}
	if runtime.GOOS != "windows" {
		for _, path := range []string{
			filepath.Join(casesDir, ".incoming"),
			filepath.Join(casesDir, ".incoming", "network-case"),
		} {
			info, statErr := os.Stat(path)
			if statErr != nil {
				t.Fatalf("stat %s: %v", filepath.Base(path), statErr)
			}
			if info.Mode().Perm() != 0o700 {
				t.Fatalf("%s permissions = %o, want 700", filepath.Base(path), info.Mode().Perm())
			}
		}
		manifestInfo, statErr := os.Stat(filepath.Join(casesDir, ".incoming", "network-case", manifestFileName))
		if statErr != nil {
			t.Fatalf("stat manifest: %v", statErr)
		}
		if manifestInfo.Mode().Perm() != 0o600 {
			t.Fatalf("manifest permissions = %v", manifestInfo.Mode().Perm())
		}
	}
}

func TestOpenValidatesTLSPairCIDRsAndLimits(t *testing.T) {
	base := Config{CasesDir: t.TempDir(), CaseName: "case", ListenAddress: "127.0.0.1:0"}
	for name, mutate := range map[string]func(*Config){
		"certificate pair": func(cfg *Config) { cfg.TLSCertFile = "cert.pem" },
		"bad cidr":         func(cfg *Config) { cfg.AllowedCIDRs = []string{"not-a-cidr"} },
		"tiny record":      func(cfg *Config) { cfg.MaxRecordBytes = 32 },
		"huge record":      func(cfg *Config) { cfg.MaxRecordBytes = maximumRecordBytes + 1 },
		"too many senders": func(cfg *Config) { cfg.MaxConnections = maximumConnections + 1 },
		"frame byte budget": func(cfg *Config) {
			cfg.MaxRecordBytes = maximumRecordBytes
			cfg.MaxInFlightFrames = 3
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := base
			mutate(&cfg)
			if receiver, err := Open(cfg); err == nil {
				receiver.Close()
				t.Fatal("invalid configuration accepted")
			}
		})
	}
	receiver, err := Open(base)
	if err != nil {
		t.Fatalf("Open defaults: %v", err)
	}
	defer receiver.Close()
	if receiver.cfg.MaxConnections != 1024 || receiver.cfg.MaxRecordBytes != 4<<20 ||
		receiver.cfg.MaxInFlightFrames != 8 || cap(receiver.framePermits) != 8 {
		t.Fatalf("resource defaults = connections=%d record=%d frames=%d permits=%d",
			receiver.cfg.MaxConnections, receiver.cfg.MaxRecordBytes, receiver.cfg.MaxInFlightFrames, cap(receiver.framePermits))
	}
}

func TestReceiverMultiHostFramingCoverageAndExplicitFinalize(t *testing.T) {
	var callbacks atomic.Int64
	requests := make(chan FinalizeRequest, 1)
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "multi-host", ListenAddress: "127.0.0.1:0",
		Finalize: func(_ context.Context, request FinalizeRequest) error {
			callbacks.Add(1)
			requests <- request
			return nil
		},
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()

	connectionA := dialReceiver(t, receiver)
	for _, record := range completeScan("HOST-A", "scan-a") {
		if _, err := fmt.Fprintf(connectionA, "%s\n", record); err != nil {
			t.Fatalf("write host A: %v", err)
		}
	}
	_ = connectionA.Close()

	connectionB := dialReceiver(t, receiver)
	for _, record := range completeScan("HOST-B", "scan-b") {
		if _, err := fmt.Fprintf(connectionB, "%d %s", len(record), record); err != nil {
			t.Fatalf("write host B: %v", err)
		}
	}
	_ = connectionB.Close()
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 10 && snapshot.ActiveConnections == 0 })

	snapshot := receiver.Snapshot()
	if snapshot.Lifecycle != LifecycleOpen || snapshot.Completeness != CompletenessReportedComplete ||
		snapshot.Coverage != CoverageConsistent || snapshot.IdentifiedScans != 2 || snapshot.PopulationEligibleScans != 2 {
		t.Fatalf("pre-finalize snapshot = %#v", snapshot)
	}
	if callbacks.Load() != 0 {
		t.Fatal("finish markers or EOF auto-finalized the receiver")
	}
	if err := receiver.Finalize(context.Background(), false); err != nil {
		t.Fatalf("Finalize: %v", err)
	}
	request := <-requests
	if len(request.Sources) != 2 || request.IngestionSummary.SessionID == "" || request.IngestionSummary.FinalizedAt == nil {
		t.Fatalf("finalize request = %#v", request)
	}
	for _, source := range request.Sources {
		if !filepath.IsAbs(source.Path) {
			t.Fatalf("trusted callback path is not absolute: %q", source.Path)
		}
		info, err := os.Stat(source.Path)
		if err != nil {
			t.Fatalf("source was not retained: %v", err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("source permissions = %o, want 600", info.Mode().Perm())
		}
	}
	final := receiver.Snapshot()
	if final.Lifecycle != LifecyclePublished || final.Transport != TransportClosed || final.Error != "" {
		t.Fatalf("final snapshot = %#v", final)
	}
	encoded, err := json.Marshal(final)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if strings.Contains(string(encoded), receiver.sessionDir) {
		t.Fatalf("snapshot leaked spool path: %s", encoded)
	}
}

func TestReceiverPersistsInvalidFramesAndRequiresPartialConfirmation(t *testing.T) {
	requests := make(chan FinalizeRequest, 1)
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "partial", ListenAddress: "127.0.0.1:0",
		Finalize: func(_ context.Context, request FinalizeRequest) error { requests <- request; return nil },
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()
	connection := dialReceiver(t, receiver)
	frames := []string{
		"not-json",
		`{"log_version":"v2.0.0","type":"THOR message","meta":{"hostname":"OLD","scan_id":"old"}}`,
		v3Record("THOR assessment", "Info", "Module", "", "", "ambiguous", `{}`),
		v3Record("THOR assessment", "Alert", "Files", "HOST", "scan", "finding", `{}`),
	}
	for _, frame := range frames {
		fmt.Fprintf(connection, "%s\n", frame)
	}
	_ = connection.Close()
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
		return snapshot.Rejected == 2 && snapshot.Records == 2 && snapshot.ActiveConnections == 0
	})
	snapshot := receiver.Snapshot()
	if snapshot.Health != HealthDegraded || snapshot.Diagnostics < 3 || snapshot.UnidentifiedRecords != 1 {
		t.Fatalf("partial snapshot = %#v", snapshot)
	}
	if err := receiver.Finalize(context.Background(), false); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("Finalize without partial error = %v", err)
	}
	if err := receiver.Finalize(context.Background(), true); err != nil {
		t.Fatalf("Finalize partial: %v", err)
	}
	request := <-requests
	var fallback *Source
	for index := range request.Sources {
		if request.Sources[index].Fallback {
			fallback = &request.Sources[index]
		}
	}
	if fallback == nil || fallback.Name != diagnosticFileName || fallback.Diagnostics != 2 {
		t.Fatalf("fallback source = %#v; all sources=%#v", fallback, request.Sources)
	}
	data, err := os.ReadFile(fallback.Path)
	if err != nil {
		t.Fatalf("read fallback: %v", err)
	}
	var recovered [][]byte
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		var diagnostic struct {
			Object struct {
				RawBase64 string `json:"raw_base64"`
			} `json:"object"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &diagnostic); err != nil {
			t.Fatalf("decode diagnostic envelope: %v", err)
		}
		raw, err := base64.StdEncoding.DecodeString(diagnostic.Object.RawBase64)
		if err != nil {
			t.Fatalf("decode diagnostic raw bytes: %v", err)
		}
		recovered = append(recovered, raw)
	}
	if len(recovered) != 2 || string(recovered[0]) != frames[0] || string(recovered[1]) != frames[1] {
		t.Fatalf("fallback raw frames = %q, want %q", recovered, frames[:2])
	}
}

func TestOctetCountedMultilineRejectedFrameIsOneLosslessDiagnostic(t *testing.T) {
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "multiline-diagnostic", ListenAddress: "127.0.0.1:0",
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()
	raw := "{\n  \"log_version\": \"v2.0.0\",\n  \"hostname\": \"SHOULD-NOT-NORMALIZE\"\n}"
	connection := dialReceiver(t, receiver)
	fmt.Fprintf(connection, "%d %s", len(raw), raw)
	_ = connection.Close()
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Rejected == 1 && snapshot.ActiveConnections == 0 })
	receiver.mu.RLock()
	diagnosticPath, err := receiver.sourcePath(receiver.state.Diagnostic.RelativePath)
	receiver.mu.RUnlock()
	if err != nil {
		t.Fatalf("diagnostic path: %v", err)
	}
	data, err := os.ReadFile(diagnosticPath)
	if err != nil {
		t.Fatalf("read diagnostic: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("diagnostic lines = %d, want one: %q", len(lines), data)
	}
	var envelope struct {
		ID     string `json:"id"`
		Object struct {
			Type      string `json:"type"`
			RawBase64 string `json:"raw_base64"`
		} `json:"object"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &envelope); err != nil {
		t.Fatalf("decode diagnostic envelope: %v", err)
	}
	recovered, err := base64.StdEncoding.DecodeString(envelope.Object.RawBase64)
	if err != nil || string(recovered) != raw || envelope.Object.Type != "receiver ingestion diagnostic" {
		t.Fatalf("diagnostic envelope = %#v recovered=%q error=%v", envelope, recovered, err)
	}
	if strings.Contains(lines[0], "SHOULD-NOT-NORMALIZE") {
		t.Fatal("raw v2 hostname leaked into top-level diagnostic JSON")
	}
}

func TestTruncatedOctetTailDegradesOtherwiseCompleteScan(t *testing.T) {
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "truncated-octet", ListenAddress: "127.0.0.1:0",
		Finalize: func(context.Context, FinalizeRequest) error { return nil },
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()
	connection := dialReceiver(t, receiver)
	for _, record := range completeScan("HOST", "scan") {
		fmt.Fprintf(connection, "%s\n", record)
	}
	fmt.Fprint(connection, "20 {bad")
	_ = connection.Close()
	snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
		return snapshot.Records == 5 && snapshot.Rejected == 1 && snapshot.ActiveConnections == 0
	})
	// The truncated frame is charged to the scan its connection carried.
	if snapshot.Diagnostics == 0 || len(snapshot.Scans) != 1 || snapshot.Scans[0].RejectedFrames != 1 ||
		snapshot.Scans[0].PopulationEligible {
		t.Fatalf("truncated-tail snapshot = %#v", snapshot)
	}
	if err := receiver.Finalize(context.Background(), false); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("Finalize after truncated tail error = %v", err)
	}
}

func TestFinishEvidenceIsExactAndPostFinishIsTracked(t *testing.T) {
	receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: "markers", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	lookalikes := []string{
		v3Record("THOR message", "Warning", "Report", "HOST", "scan", "Thor Scan finished", `{"end_time":"2026-08-22T12:00:00Z"}`),
		v3Record("THOR message", "Info", "Report", "HOST", "scan", "Thor Scan finished", `{"end_time":"invalid"}`),
		v3Record("THOR message", "Info", "Other", "HOST", "scan", "Thor Scan finished", `{"end_time":"2026-08-22T12:00:00Z"}`),
	}
	for _, frame := range lookalikes {
		receiver.processFrame([]byte(frame))
	}
	if receiver.Snapshot().ReportedCompleteScans != 0 {
		t.Fatal("lookalike marker was accepted")
	}
	receiver.processFrame([]byte(finishRecord("HOST", "scan", "2026-08-22T12:00:00Z")))
	receiver.processFrame([]byte(finishRecord("HOST", "scan", "2026-08-22T12:00:00Z")))
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "After", "HOST", "scan", "later", `{}`)))
	receiver.processFrame([]byte(finishRecord("HOST", "scan", "2026-08-22T12:00:01Z")))
	snapshot := receiver.Snapshot()
	if len(snapshot.Scans) != 1 || !snapshot.Scans[0].FinishObserved || snapshot.Scans[0].CompletionMarkerCount != 3 ||
		snapshot.Scans[0].PostFinishRecords != 1 || !snapshot.Scans[0].ConflictingFinish {
		t.Fatalf("marker snapshot = %#v", snapshot.Scans)
	}
	// The conflict is this scan's, not the session's.
	if snapshot.Completeness != CompletenessPartialUnknown || snapshot.Health != HealthHealthy ||
		snapshot.Scans[0].PopulationEligible {
		t.Fatalf("conflicting marker status = %#v", snapshot)
	}
}

func TestPostFinishRecordRequiresExplicitPartialFinalization(t *testing.T) {
	receiver, err := Open(Config{
		CasesDir: t.TempDir(), CaseName: "post-finish", ListenAddress: "127.0.0.1:0",
		Finalize: func(context.Context, FinalizeRequest) error { return nil },
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	for _, record := range completeScan("HOST", "scan") {
		receiver.processFrame([]byte(record))
	}
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "After", "HOST", "scan", "later", `{}`)))
	snapshot := receiver.Snapshot()
	if snapshot.Health != HealthHealthy || snapshot.Coverage != CoverageConsistent ||
		snapshot.Completeness != CompletenessPartialUnknown || snapshot.PopulationEligibleScans != 0 {
		t.Fatalf("post-finish summary = %#v", snapshot)
	}
	if err := receiver.Finalize(context.Background(), false); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("normal Finalize error = %v", err)
	}
	if err := receiver.Finalize(context.Background(), true); err != nil {
		t.Fatalf("partial Finalize: %v", err)
	}
}

func TestReceiverRecoveryPreservesUncommittedTailAndFailsShortSpool(t *testing.T) {
	casesDir := t.TempDir()
	cfg := Config{CasesDir: casesDir, CaseName: "recover", ListenAddress: "127.0.0.1:0"}
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "one", `{}`)))
	receiver.mu.RLock()
	source := *receiver.state.Sources[strings.ToLower("HOST")+"\x00scan"]
	receiver.mu.RUnlock()
	path, _ := receiver.sourcePath(source.RelativePath)
	if err := receiver.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open tail: %v", err)
	}
	_, _ = file.WriteString("uncommitted-tail")
	_ = file.Close()
	recovered, err := Open(cfg)
	if err != nil {
		t.Fatalf("recover extra tail: %v", err)
	}
	info, _ := os.Stat(path)
	if info.Size() != source.Bytes+int64(len("uncommitted-tail"))+1 {
		t.Fatalf("recovered size = %d, want preserved tail", info.Size())
	}
	preserved, readErr := os.ReadFile(path)
	if readErr != nil || !strings.HasSuffix(string(preserved), "uncommitted-tail\n") {
		t.Fatalf("recovered partial tail was not durably delimited: error=%v tail=%q", readErr, preserved)
	}
	// The torn tail is charged to the scan of its spool.
	if snapshot := recovered.Snapshot(); snapshot.Diagnostics == 0 || len(snapshot.Scans) != 1 ||
		snapshot.Scans[0].RejectedFrames != 1 {
		t.Fatalf("recovered incomplete tail snapshot = %#v", snapshot)
	}
	_ = recovered.Close()
	if err := os.Truncate(path, source.Bytes-1); err != nil {
		t.Fatalf("truncate committed spool: %v", err)
	}
	short, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open short spool: %v", err)
	}
	defer short.Close()
	snapshot := short.Snapshot()
	if snapshot.Health != HealthFailed || snapshot.Lifecycle != LifecycleReceiveFailed || snapshot.Transport != TransportClosed {
		t.Fatalf("short-spool snapshot = %#v", snapshot)
	}
}

func TestFinalizeFailureRetainsSpoolsAndCanBeRetried(t *testing.T) {
	var attempts atomic.Int64
	receiver, err := Open(Config{
		CasesDir: t.TempDir(), CaseName: "retry", ListenAddress: "127.0.0.1:0",
		Finalize: func(_ context.Context, _ FinalizeRequest) error {
			if attempts.Add(1) == 1 {
				return errors.New("injected finalizer failure")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	for _, record := range completeScan("HOST", "scan") {
		receiver.processFrame([]byte(record))
	}
	if err := receiver.Finalize(context.Background(), false); err == nil {
		t.Fatal("first finalization unexpectedly succeeded")
	}
	failed := receiver.Snapshot()
	if failed.Lifecycle != LifecycleFinalizationFailed || failed.Error == "" || failed.Health != HealthHealthy {
		t.Fatalf("failed snapshot = %#v", failed)
	}
	if err := receiver.Finalize(context.Background(), false); err != nil {
		t.Fatalf("retry finalize: %v", err)
	}
	if receiver.Snapshot().Lifecycle != LifecyclePublished {
		t.Fatal("retry did not publish")
	}
}

func TestFinalizeRejectsActiveConnectionAtAtomicAdmissionBoundary(t *testing.T) {
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "active-finalize", ListenAddress: "127.0.0.1:0",
		Finalize: func(context.Context, FinalizeRequest) error { return nil },
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()
	connection := dialReceiver(t, receiver)
	for _, record := range completeScan("HOST", "scan") {
		fmt.Fprintf(connection, "%s\n", record)
	}
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 5 && snapshot.ActiveConnections == 1 })
	if err := receiver.Finalize(context.Background(), false); !errors.Is(err, ErrActiveConnections) {
		t.Fatalf("Finalize with active sender error = %v", err)
	}
	if receiver.Snapshot().Lifecycle != LifecycleOpen {
		t.Fatal("active-connection rejection changed lifecycle")
	}
	_ = connection.Close()
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.ActiveConnections == 0 })
	if err := receiver.Finalize(context.Background(), false); err != nil {
		t.Fatalf("Finalize after sender closed: %v", err)
	}
}

func TestRecoveryReplaysCompleteTailAndDelimitsPartialBeforeContinuedIngest(t *testing.T) {
	casesDir := t.TempDir()
	cfg := Config{CasesDir: casesDir, CaseName: "tail-replay", ListenAddress: "127.0.0.1:0"}
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	first := v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "first", `{}`)
	receiver.processFrame([]byte(first))
	receiver.mu.RLock()
	source := *receiver.state.Sources[strings.ToLower("HOST")+"\x00scan"]
	receiver.mu.RUnlock()
	path, _ := receiver.sourcePath(source.RelativePath)
	if err := receiver.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	second := v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "second", `{}`)
	file, err := openAppendNoFollow(path, 0o600)
	if err != nil {
		t.Fatalf("open simulated tail: %v", err)
	}
	if _, err := file.WriteString(second + "\npartial-tail"); err != nil {
		t.Fatalf("write simulated tail: %v", err)
	}
	if err := file.Sync(); err != nil {
		t.Fatalf("sync simulated tail: %v", err)
	}
	_ = file.Close()

	recovered, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open recovered: %v", err)
	}
	defer recovered.Close()
	snapshot := recovered.Snapshot()
	if snapshot.Records != 2 || snapshot.Diagnostics == 0 || len(snapshot.Scans) != 1 || snapshot.Scans[0].RejectedFrames != 1 {
		t.Fatalf("replayed snapshot = %#v", snapshot)
	}
	third := v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "third", `{}`)
	recovered.processFrame([]byte(third))
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read recovered spool: %v", err)
	}
	if !strings.Contains(string(contents), "partial-tail\n"+third+"\n") {
		t.Fatalf("continued record was concatenated with recovery tail: %q", contents)
	}
	if recovered.Snapshot().Records != 3 {
		t.Fatalf("continued record count = %d", recovered.Snapshot().Records)
	}
}

func TestCloseWaitsForInFlightFinalizationBeforeReleasingSessionLock(t *testing.T) {
	casesDir := t.TempDir()
	entered := make(chan struct{})
	release := make(chan struct{})
	cfg := Config{
		CasesDir: casesDir, CaseName: "finalize-barrier", ListenAddress: "127.0.0.1:0",
		Finalize: func(context.Context, FinalizeRequest) error {
			close(entered)
			<-release
			return nil
		},
	}
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for _, record := range completeScan("HOST", "scan") {
		receiver.processFrame([]byte(record))
	}
	finalizeDone := make(chan error, 1)
	go func() { finalizeDone <- receiver.Finalize(context.Background(), false) }()
	<-entered
	closeDone := make(chan error, 1)
	go func() { closeDone <- receiver.Close() }()
	select {
	case err := <-closeDone:
		t.Fatalf("Close returned during callback: %v", err)
	case <-time.After(40 * time.Millisecond):
	}
	if second, err := Open(cfg); !errors.Is(err, ErrSessionLocked) {
		if second != nil {
			second.Close()
		}
		t.Fatalf("second Open during callback error = %v", err)
	}
	close(release)
	if err := <-finalizeDone; err != nil {
		t.Fatalf("Finalize: %v", err)
	}
	if err := <-closeDone; err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestActiveButQuietConnectionRemainsReceivingWithoutInferredScanState(t *testing.T) {
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "quiet", ListenAddress: "127.0.0.1:0",
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()
	connection := dialReceiver(t, receiver)
	first := v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "first", `{}`)
	fmt.Fprintf(connection, "%s\n", first)
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 1 })
	time.Sleep(30 * time.Millisecond)
	quiet := receiver.Snapshot()
	if quiet.Transport != TransportReceiving || quiet.ActiveConnections != 1 ||
		quiet.LastReceivedAt == nil || quiet.Completeness != CompletenessPartialUnknown {
		t.Fatalf("quiet connected snapshot = %#v", quiet)
	}
	encoded, err := json.Marshal(quiet)
	if err != nil {
		t.Fatalf("marshal quiet snapshot: %v", err)
	}
	if strings.Contains(string(encoded), `"stale"`) {
		t.Fatalf("quiet snapshot inferred stale scan state: %s", encoded)
	}
	second := v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "second", `{}`)
	fmt.Fprintf(connection, "%s\n", second)
	_ = connection.Close()
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 2 && snapshot.ActiveConnections == 0 })
}

func TestConnectionCapIsTransportTelemetryNotEvidenceDegradation(t *testing.T) {
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "connection-cap", ListenAddress: "127.0.0.1:0", MaxConnections: 1,
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()
	first := dialReceiver(t, receiver)
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.ActiveConnections == 1 })
	second := dialReceiver(t, receiver)
	defer second.Close()
	snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.TransportErrors == 1 })
	if snapshot.Health != HealthHealthy || snapshot.Rejected != 0 || snapshot.Diagnostics != 0 || snapshot.ActiveConnections != 1 {
		t.Fatalf("connection cap snapshot = %#v", snapshot)
	}
	fmt.Fprintf(first, "%s\n", v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "one", `{}`))
	_ = first.Close()
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 1 && snapshot.ActiveConnections == 0 })
}

func TestServeKeepsAcceptingAfterTransientAcceptErrors(t *testing.T) {
	receiver, listener, cancel, serveDone := serveWithAcceptFailures(t, "accept-retry", 3)
	connection := dialReceiver(t, receiver)
	defer connection.Close()
	fmt.Fprintf(connection, "%s\n", v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "one", `{}`))
	deadline := time.After(testWaitTimeout)
	for receiver.Snapshot().Records != 1 {
		select {
		case err := <-serveDone:
			t.Fatalf("Serve returned after %d accept calls (3 injected EMFILE failures): %v", listener.calls(), err)
		case <-deadline:
			t.Fatalf("record was not received after %d accept calls: %#v", listener.calls(), receiver.Snapshot())
		case <-time.After(5 * time.Millisecond):
		}
	}
	if snapshot := receiver.Snapshot(); snapshot.Transport != TransportReceiving || snapshot.Health != HealthHealthy {
		t.Fatalf("snapshot after recovered accept = %#v", snapshot)
	}
	cancel()
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("Serve after cancellation = %v, want nil", err)
		}
	case <-time.After(testWaitTimeout):
		t.Fatal("Serve did not return after cancellation")
	}
}

func TestServeReturnsPromptlyWhenStoppedDuringAcceptBackoff(t *testing.T) {
	for _, test := range []struct {
		name string
		stop func(*Receiver, context.CancelFunc)
	}{
		{name: "context cancelled", stop: func(_ *Receiver, cancel context.CancelFunc) { cancel() }},
		{name: "receiver closed", stop: func(receiver *Receiver, _ context.CancelFunc) { _ = receiver.Close() }},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			receiver, listener, cancel, serveDone := serveWithAcceptFailures(t, "accept-backoff", -1)
			// Waits of 5, 10, ..., 640 ms precede the ninth failure, which
			// starts a wait at the 1 s ceiling.
			const failuresBeforeCeiling = 9
			deadline := time.After(testWaitTimeout)
			for listener.calls() < failuresBeforeCeiling {
				select {
				case err := <-serveDone:
					t.Fatalf("Serve returned after %d accept calls, all EMFILE: %v", listener.calls(), err)
				case <-deadline:
					t.Fatalf("only %d accept calls before the deadline", listener.calls())
				case <-time.After(5 * time.Millisecond):
				}
			}
			times := listener.callTimes()
			for index, want := 1, 5*time.Millisecond; index < failuresBeforeCeiling; index, want = index+1, want*2 {
				if gap := times[index].Sub(times[index-1]); gap < want {
					t.Fatalf("accept call %d followed call %d after %v, want a backoff of at least %v", index+1, index, gap, want)
				}
			}
			// Close returns only after it has synced the manifest, which can take
			// most of a second on a busy disk, so it runs beside the wait and only
			// Serve's return is timed. The Close in the cleanup waits for this one.
			go test.stop(receiver, cancel)
			select {
			case err := <-serveDone:
				if err != nil {
					t.Fatalf("Serve after stop = %v, want nil", err)
				}
				// A Serve that waited out the backoff would return
				// maxAcceptRetryDelay after the latest failure at the earliest.
				if elapsed := time.Since(times[len(times)-1]); elapsed >= maxAcceptRetryDelay {
					t.Fatalf("Serve returned %s after the latest accept failure, want it to interrupt the %s backoff",
						elapsed.Round(time.Millisecond), maxAcceptRetryDelay)
				}
			case <-time.After(testWaitTimeout):
				t.Fatal("Serve did not return after stop")
			}
			if calls := listener.calls(); calls > failuresBeforeCeiling+1 {
				t.Fatalf("accept was called %d times, want no retry after stop", calls)
			}
		})
	}
}

func TestManagedIngestionPathsRejectSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink permissions are platform-specific")
	}
	t.Run("incoming", func(t *testing.T) {
		casesDir := t.TempDir()
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(casesDir, ".incoming")); err != nil {
			t.Fatal(err)
		}
		if receiver, err := Open(Config{CasesDir: casesDir, CaseName: "case", ListenAddress: "127.0.0.1:0"}); err == nil {
			receiver.Close()
			t.Fatal("symlinked incoming directory accepted")
		}
	})
	t.Run("session", func(t *testing.T) {
		casesDir := t.TempDir()
		outside := t.TempDir()
		if err := os.Mkdir(filepath.Join(casesDir, ".incoming"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(casesDir, ".incoming", "case")); err != nil {
			t.Fatal(err)
		}
		if receiver, err := Open(Config{CasesDir: casesDir, CaseName: "case", ListenAddress: "127.0.0.1:0"}); err == nil {
			receiver.Close()
			t.Fatal("symlinked session directory accepted")
		}
	})
	t.Run("sources", func(t *testing.T) {
		casesDir := t.TempDir()
		outside := t.TempDir()
		receiver, cancel, serveDone := startTestReceiver(t, Config{CasesDir: casesDir, CaseName: "case", ListenAddress: "127.0.0.1:0"})
		defer func() { cancel(); receiver.Close(); <-serveDone }()
		if err := os.Symlink(outside, filepath.Join(receiver.sessionDir, "sources")); err != nil {
			t.Fatal(err)
		}
		trigger := dialReceiver(t, receiver)
		idle := dialReceiver(t, receiver)
		waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.ActiveConnections == 2 })
		fmt.Fprintf(trigger, "%s\n", v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "one", `{}`))
		snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
			return snapshot.Lifecycle == LifecycleReceiveFailed && snapshot.ActiveConnections == 0
		})
		_ = trigger.Close()
		_ = idle.Close()
		if snapshot.Health != HealthFailed {
			t.Fatalf("symlinked sources snapshot = %#v", snapshot)
		}
		entries, _ := os.ReadDir(outside)
		if len(entries) != 0 {
			t.Fatalf("outside symlink target was modified: %#v", entries)
		}
	})
}

func TestOpenRecoversPublishedAndInterruptedFinalizationStates(t *testing.T) {
	t.Run("matching published case", func(t *testing.T) {
		casesDir := t.TempDir()
		cfg := Config{CasesDir: casesDir, CaseName: "published", ListenAddress: "127.0.0.1:0"}
		receiver, err := Open(cfg)
		if err != nil {
			t.Fatal(err)
		}
		receiver.mu.Lock()
		receiver.state.Lifecycle = LifecycleFinalizing
		sessionID := receiver.state.SessionID
		if err := saveManifest(receiver.sessionDir, receiver.state); err != nil {
			receiver.mu.Unlock()
			t.Fatal(err)
		}
		receiver.mu.Unlock()
		if err := receiver.Close(); err != nil {
			t.Fatal(err)
		}
		writePublishedCaseMeta(t, casesDir, cfg.CaseName, sessionID)
		recovered, err := Open(cfg)
		if err != nil {
			t.Fatalf("Open matching case: %v", err)
		}
		defer recovered.Close()
		if snapshot := recovered.Snapshot(); snapshot.Lifecycle != LifecyclePublished || snapshot.Health != HealthHealthy {
			t.Fatalf("matching recovery snapshot = %#v", snapshot)
		}
	})

	t.Run("published manifest missing case", func(t *testing.T) {
		casesDir := t.TempDir()
		cfg := Config{CasesDir: casesDir, CaseName: "missing", ListenAddress: "127.0.0.1:0"}
		receiver, err := Open(cfg)
		if err != nil {
			t.Fatal(err)
		}
		receiver.mu.Lock()
		receiver.state.Lifecycle = LifecyclePublished
		if err := saveManifest(receiver.sessionDir, receiver.state); err != nil {
			receiver.mu.Unlock()
			t.Fatal(err)
		}
		receiver.mu.Unlock()
		_ = receiver.Close()
		recovered, err := Open(cfg)
		if err != nil {
			t.Fatalf("Open missing published case: %v", err)
		}
		defer recovered.Close()
		if snapshot := recovered.Snapshot(); snapshot.Lifecycle != LifecycleFinalizationFailed || snapshot.Health != HealthHealthy {
			t.Fatalf("missing case recovery snapshot = %#v", snapshot)
		}
	})

	t.Run("foreign published case", func(t *testing.T) {
		casesDir := t.TempDir()
		cfg := Config{CasesDir: casesDir, CaseName: "foreign", ListenAddress: "127.0.0.1:0"}
		receiver, err := Open(cfg)
		if err != nil {
			t.Fatal(err)
		}
		receiver.mu.Lock()
		receiver.state.Lifecycle = LifecycleFinalizing
		if err := saveManifest(receiver.sessionDir, receiver.state); err != nil {
			receiver.mu.Unlock()
			t.Fatal(err)
		}
		receiver.mu.Unlock()
		_ = receiver.Close()
		writePublishedCaseMeta(t, casesDir, cfg.CaseName, "another-session")
		if recovered, err := Open(cfg); !errors.Is(err, ErrCaseConflict) {
			if recovered != nil {
				recovered.Close()
			}
			t.Fatalf("Open foreign case error = %v", err)
		}
	})

	t.Run("case-fold collision", func(t *testing.T) {
		casesDir := t.TempDir()
		if err := os.Mkdir(filepath.Join(casesDir, "Incoming"), 0o700); err != nil {
			t.Fatal(err)
		}
		if receiver, err := Open(Config{CasesDir: casesDir, CaseName: "incoming", ListenAddress: "127.0.0.1:0"}); !errors.Is(err, ErrCaseConflict) {
			if receiver != nil {
				receiver.Close()
			}
			t.Fatalf("case-fold collision error = %v", err)
		}
	})
}

func TestSnapshotDistinguishesNewAndResumedAutomaticSessions(t *testing.T) {
	casesDir := t.TempDir()
	automatic := Config{
		CasesDir: casesDir, CaseName: "live-thor-network-2026-08-26",
		CaseNameAutomatic: true, ListenAddress: "127.0.0.1:0",
	}

	first, err := Open(automatic)
	if err != nil {
		t.Fatal(err)
	}
	firstSnapshot := first.Snapshot()
	if !firstSnapshot.AutoManaged || firstSnapshot.Resumed {
		t.Fatalf("new automatic session snapshot = %#v", firstSnapshot)
	}
	firstSessionID := firstSnapshot.SessionID
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(automatic)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	resumedSnapshot := reopened.Snapshot()
	if !resumedSnapshot.AutoManaged || !resumedSnapshot.Resumed || resumedSnapshot.SessionID != firstSessionID {
		t.Fatalf("resumed automatic session snapshot = %#v, want session %q", resumedSnapshot, firstSessionID)
	}

	explicitCasesDir := t.TempDir()
	explicit := Config{CasesDir: explicitCasesDir, CaseName: "incident", ListenAddress: "127.0.0.1:0"}
	explicitFirst, err := Open(explicit)
	if err != nil {
		t.Fatal(err)
	}
	if err := explicitFirst.Close(); err != nil {
		t.Fatal(err)
	}
	explicitReopened, err := Open(explicit)
	if err != nil {
		t.Fatal(err)
	}
	defer explicitReopened.Close()
	if snapshot := explicitReopened.Snapshot(); snapshot.AutoManaged || snapshot.Resumed {
		t.Fatalf("explicit receiver session was reported as automatically resumed: %#v", snapshot)
	}
}

func writePublishedCaseMeta(t *testing.T, casesDir, caseName, sessionID string) {
	t.Helper()
	caseDir := filepath.Join(casesDir, caseName)
	if err := os.MkdirAll(caseDir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{"ingestion": map[string]any{"session_id": sessionID}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(caseDir, "meta.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func startTestReceiver(t *testing.T, cfg Config) (*Receiver, context.CancelFunc, <-chan error) {
	t.Helper()
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- receiver.Serve(ctx) }()
	return receiver, cancel, done
}

// failingAcceptListener fails Accept with EMFILE, the error a process at its
// file descriptor limit sees, before it delegates to the real listener. A
// negative failure count fails every Accept until the listener is closed.
type failingAcceptListener struct {
	net.Listener
	failures int
	closed   atomic.Bool
	mu       sync.Mutex
	times    []time.Time
}

func (l *failingAcceptListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	l.times = append(l.times, time.Now())
	call := len(l.times)
	l.mu.Unlock()
	if !l.closed.Load() && (l.failures < 0 || call <= l.failures) {
		return nil, &net.OpError{Op: "accept", Net: "tcp", Addr: l.Addr(), Err: os.NewSyscallError("accept", syscall.EMFILE)}
	}
	return l.Listener.Accept()
}

func (l *failingAcceptListener) Close() error {
	l.closed.Store(true)
	return l.Listener.Close()
}

func (l *failingAcceptListener) calls() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.times)
}

func (l *failingAcceptListener) callTimes() []time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]time.Time(nil), l.times...)
}

// serveWithAcceptFailures starts Serve on a receiver whose listener fails the
// given number of Accept calls first, see failingAcceptListener.
func serveWithAcceptFailures(t *testing.T, caseName string, failures int) (*Receiver, *failingAcceptListener, context.CancelFunc, <-chan error) {
	t.Helper()
	receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: caseName, ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	receiver.mu.Lock()
	listener := &failingAcceptListener{Listener: receiver.listener, failures: failures}
	receiver.listener = listener
	receiver.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- receiver.Serve(ctx) }()
	t.Cleanup(func() { cancel(); _ = receiver.Close() })
	return receiver, listener, cancel, done
}

func dialReceiver(t *testing.T, receiver *Receiver) net.Conn {
	t.Helper()
	connection, err := net.DialTimeout("tcp", receiver.Snapshot().ListenAddress, time.Second)
	if err != nil {
		t.Fatalf("dial receiver: %v", err)
	}
	return connection
}

func waitSnapshot(t *testing.T, receiver *Receiver, ready func(Snapshot) bool) Snapshot {
	t.Helper()
	deadline := time.Now().Add(testWaitTimeout)
	for time.Now().Before(deadline) {
		snapshot := receiver.Snapshot()
		if ready(snapshot) {
			return snapshot
		}
		time.Sleep(5 * time.Millisecond)
	}
	snapshot := receiver.Snapshot()
	t.Fatalf("receiver did not reach expected state: %#v", snapshot)
	return Snapshot{}
}

func completeScan(hostname, scanID string) []string {
	return []string{
		v3Record("THOR message", "Info", "Startup", hostname, scanID, "started", `{}`),
		v3Record("THOR assessment", "Alert", "Files", hostname, scanID, "finding", `{}`),
		v3Record("THOR message", "Info", "Report", hostname, scanID, "Assessments", `{"assessments":{"alerts":1,"warnings":0,"notices":0,"infos":0}}`),
		v3Record("THOR message", "Info", "Report", hostname, scanID, "Messages", `{"messages":{"errors":0,"notices":0,"infos":1}}`),
		finishRecord(hostname, scanID, "2026-08-22T12:00:00Z"),
	}
}

func finishRecord(hostname, scanID, endTime string) string {
	return v3Record("THOR message", "Info", "Report", hostname, scanID, "Thor Scan finished", `{"end_time":"`+endTime+`"}`)
}

func v3Record(recordType, level, module, hostname, scanID, message, fields string) string {
	return fmt.Sprintf(`{"log_version":"v3.0.0","type":%q,"meta":{"time":"2026-08-22T12:00:00Z","level":%q,"module":%q,"hostname":%q,"scan_id":%q},"message":%q,"fields":%s}`,
		recordType, level, module, hostname, scanID, message, fields)
}
