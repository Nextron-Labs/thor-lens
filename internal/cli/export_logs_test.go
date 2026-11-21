package cli

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/pflag"

	"github.com/NextronSystems/thor-lens/internal/ingest"
)

func exportTestRecord(host, scanID, module, message string) string {
	return fmt.Sprintf(`{"type":"THOR message","meta":{"time":"2026-08-24T12:30:00Z","level":"Info","module":%q,"scan_id":%q,"hostname":%q},"message":%q,"fields":{},"log_version":"v3.0.0"}`,
		module, scanID, host, message)
}

// receiveForExportTest receives two records of each of two hosts into the
// case "received" below dataDir/cases and returns the records of each host.
func receiveForExportTest(t *testing.T, dataDir string) (hostA, hostB []string) {
	t.Helper()
	hostA = []string{exportTestRecord("HOST-A", "S-1", "Startup", "Thor Version: 11.0.0"), exportTestRecord("HOST-A", "S-1", "Filescan", "Scanning")}
	hostB = []string{exportTestRecord("HOST-B", "S-2", "Startup", "Thor Version: 11.0.0"), exportTestRecord("HOST-B", "S-2", "Filescan", "Scanning")}
	receiver, err := ingest.Open(ingest.Config{CasesDir: filepath.Join(dataDir, "cases"), CaseName: "received", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- receiver.Serve(ctx) }()
	connection, err := net.Dial("tcp", receiver.Snapshot().ListenAddress)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := connection.Write([]byte(strings.Join(append(append([]string(nil), hostA...), hostB...), "\n") + "\n")); err != nil {
		t.Fatal(err)
	}
	_ = connection.Close()
	deadline := time.Now().Add(time.Minute)
	for receiver.Snapshot().Records < 4 {
		if time.Now().After(deadline) {
			t.Fatal("the receiver did not take the records")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := receiver.Close(); err != nil {
		t.Fatal(err)
	}
	<-done
	return hostA, hostB
}

func runExportLogsForTest(t *testing.T, arguments ...string) (string, error) {
	t.Helper()
	t.Cleanup(func() {
		exportLogsCase, exportLogsOut, exportLogsDataDir, exportLogsCasesDir = "", "", "", ""
		exportLogsHosts, exportLogsOverwrite = nil, false
		exportLogsCmd.Flags().VisitAll(func(flag *pflag.Flag) { flag.Changed = false })
	})
	exportLogsHosts = nil
	if err := exportLogsCmd.ParseFlags(arguments); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	exportLogsCmd.SetOut(&output)
	defer exportLogsCmd.SetOut(nil)
	err := runExportLogs(exportLogsCmd, nil)
	return output.String(), err
}

func TestExportLogsWritesOneFilePerScan(t *testing.T) {
	dataDir := t.TempDir()
	hostA, hostB := receiveForExportTest(t, dataDir)
	out := filepath.Join(t.TempDir(), "export")

	output, err := runExportLogsForTest(t, "--case", "received", "--out", out, "--data-dir", dataDir)
	if err != nil {
		t.Fatalf("export-logs: %v\n%s", err, output)
	}
	for name, want := range map[string][]string{"HOST-A_S-1.jsonl": hostA, "HOST-B_S-2.jsonl": hostB} {
		data, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != strings.Join(want, "\n")+"\n" {
			t.Errorf("%s differs from the records sent:\n%s", name, data)
		}
	}
	if !strings.Contains(output, "Exported 2 logs with 4 records") {
		t.Errorf("output = %q", output)
	}
	entries, err := os.ReadDir(out)
	if err != nil || len(entries) != 2 {
		t.Fatalf("the folder holds %d entries (%v), want the 2 logs", len(entries), err)
	}

	// A second export refuses the files that exist, and writes none.
	if _, err := runExportLogsForTest(t, "--case", "received", "--out", out, "--data-dir", dataDir); err == nil ||
		!strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second export error = %v, want a refusal", err)
	}
	if _, err := runExportLogsForTest(t, "--case", "received", "--out", out, "--data-dir", dataDir, "--overwrite"); err != nil {
		t.Fatalf("export with --overwrite: %v", err)
	}
}

func TestExportLogsSelectsHostsAndExplainsWhatItCannotExport(t *testing.T) {
	dataDir := t.TempDir()
	receiveForExportTest(t, dataDir)
	out := filepath.Join(t.TempDir(), "export")

	if _, err := runExportLogsForTest(t, "--case", "received", "--out", out, "--data-dir", dataDir, "--host", "host-b"); err != nil {
		t.Fatalf("export of one host: %v", err)
	}
	entries, err := os.ReadDir(out)
	if err != nil || len(entries) != 1 || entries[0].Name() != "HOST-B_S-2.jsonl" {
		t.Fatalf("the folder holds %v (%v), want only the log of HOST-B", entries, err)
	}
	if _, err := runExportLogsForTest(t, "--case", "received", "--out", out, "--data-dir", dataDir, "--host", "HOST-C"); err == nil ||
		!strings.Contains(err.Error(), "HOST-A, HOST-B") {
		t.Fatalf("error for an unknown host = %v, want the hosts of the case", err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "cases", "imported"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := runExportLogsForTest(t, "--case", "imported", "--out", out, "--data-dir", dataDir); err == nil ||
		!strings.Contains(err.Error(), "was not received over the network") {
		t.Fatalf("error for an imported case = %v", err)
	}
}
