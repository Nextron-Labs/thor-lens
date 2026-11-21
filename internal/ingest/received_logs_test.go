package ingest

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readReceivedLog(t *testing.T, received ReceivedLog) string {
	t.Helper()
	reader, err := received.Open()
	if err != nil {
		t.Fatalf("Open %s: %v", received.FileName, err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read %s: %v", received.FileName, err)
	}
	return string(data)
}

func TestReceivedLogsReturnTheRecordsOfEachScanAsTheyWereSent(t *testing.T) {
	first := completeV2Scan("HOST-A", "S-one", 1)
	second := completeV2Scan("HOST-B", "S-two", 0)
	receiver := receiverAfterFrames(t, append(append([]string(nil), first...), second...))
	if err := receiver.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	logs, err := ReceivedLogs(receiver.cfg.CasesDir, receiver.cfg.CaseName)
	if err != nil {
		t.Fatalf("ReceivedLogs: %v", err)
	}
	if len(logs) != 2 {
		t.Fatalf("logs = %d, want 2: %+v", len(logs), logs)
	}
	snapshot := receiver.Snapshot()
	for index, want := range []struct {
		host, scanID, name string
		frames             []string
	}{
		{"HOST-A", "S-one", "HOST-A_S-one.jsonl", first},
		{"HOST-B", "S-two", "HOST-B_S-two.jsonl", second},
	} {
		got := logs[index]
		if got.Hostname != want.host || got.ScanID != want.scanID || got.FileName != want.name ||
			got.Records != int64(len(want.frames)) {
			t.Fatalf("log %d = %+v, want %s %s %s with %d records", index, got, want.host, want.scanID, want.name, len(want.frames))
		}
		scanRef := ""
		for _, scan := range snapshot.Scans {
			if scan.Hostname == want.host {
				scanRef = scan.ScanRef
			}
		}
		if got.ScanRef == "" || got.ScanRef != scanRef {
			t.Fatalf("log %d scan ref = %q, want the snapshot's %q", index, got.ScanRef, scanRef)
		}
		// A frame is one compact JSON object, so the log is the frames, one a line.
		if content := readReceivedLog(t, got); content != strings.Join(want.frames, "\n")+"\n" {
			t.Fatalf("log %d content differs from the frames sent:\n%s", index, content)
		}
		if got.Bytes != int64(len(strings.Join(want.frames, "\n"))+1) {
			t.Fatalf("log %d bytes = %d", index, got.Bytes)
		}
	}
}

func TestReceivedLogOpenReadsOnlyTheCommittedRecords(t *testing.T) {
	frames := completeV2Scan("HOST-A", "S-one", 0)
	receiver := receiverAfterFrames(t, frames)
	if err := receiver.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	logs, err := ReceivedLogs(receiver.cfg.CasesDir, receiver.cfg.CaseName)
	if err != nil || len(logs) != 1 {
		t.Fatalf("ReceivedLogs = %+v, %v", logs, err)
	}
	// A record that arrives after the checkpoint is in the spool, in part or
	// in full, before a manifest lists it.
	spool, err := os.OpenFile(logs[0].path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := spool.WriteString(`{"cut":"off`); err != nil {
		t.Fatal(err)
	}
	if err := spool.Close(); err != nil {
		t.Fatal(err)
	}
	if content := readReceivedLog(t, logs[0]); content != strings.Join(frames, "\n")+"\n" {
		t.Fatalf("log holds bytes past its checkpoint:\n%s", content)
	}
}

func TestReceivedLogNamesAreUniqueWithoutCase(t *testing.T) {
	taken := make(map[string]struct{})
	for index, want := range []string{"host_S-1.jsonl", "HOST_S-1_2.jsonl", "host_s-1_3.jsonl"} {
		base := []string{"host_S-1.jsonl", "HOST_S-1.jsonl", "host_s-1.jsonl"}[index]
		if got := uniqueLogName(base, taken); got != want {
			t.Fatalf("uniqueLogName(%q) = %q, want %q", base, got, want)
		}
	}
}

func TestReceivedLogsOfACaseWithoutASession(t *testing.T) {
	casesDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(casesDir, "imported"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ReceivedLogs(casesDir, "imported"); !errors.Is(err, ErrNoReceiveSession) {
		t.Fatalf("error = %v, want ErrNoReceiveSession", err)
	}
	if _, err := ReceivedLogs(casesDir, "../escape"); err == nil || errors.Is(err, ErrNoReceiveSession) {
		t.Fatalf("error for an invalid case name = %v", err)
	}
}

func TestReceiverRecordsTheModuleOfAScansLastRecord(t *testing.T) {
	frames := completeV2Scan("HOST-A", "S-one", 0)
	running := receiverAfterFrames(t, frames[:4]).Snapshot()
	if len(running.Scans) != 1 || running.Scans[0].LastModule != "Filescan" {
		t.Fatalf("running scan = %+v, want last module Filescan", running.Scans)
	}
	finished := receiverAfterFrames(t, frames).Snapshot()
	if len(finished.Scans) != 1 || finished.Scans[0].LastModule != "Report" {
		t.Fatalf("finished scan = %+v, want last module Report", finished.Scans)
	}
}
