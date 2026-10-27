package ingest

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"
)

// These tests pin how records of different scans are received at the same
// time: what a crash leaves while a record is being received, what the checks
// that compare the spools with the receiver state see meanwhile, and that the
// records of one scan are counted in the order of its spool.

// appendWhileReading holds r.mu for reading, as Snapshot does, sends record
// on its own goroutine and waits until the record's bytes are in spool. It
// returns with r.mu still held for reading, and a channel that is closed once
// the record is processed, which is after the caller releases r.mu.
func appendWhileReading(t *testing.T, receiver *Receiver, record []byte, spool string) <-chan struct{} {
	t.Helper()
	size := func() int64 {
		info, err := os.Stat(spool)
		if err != nil {
			return -1
		}
		return info.Size()
	}
	want := size() + int64(len(record)) + 1
	receiver.mu.RLock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		receiver.processFrame(record)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for size() != want {
		if time.Now().After(deadline) {
			got := size()
			receiver.mu.RUnlock()
			<-done
			t.Fatalf("the record was not written while r.mu was held for reading: its spool holds %d bytes, want %d", got, want)
		}
		time.Sleep(time.Millisecond)
	}
	return done
}

// A record is written to its spool before the receiver counts it under r.mu,
// so a reader of the receiver state does not hold the write up. A crash
// between the write and the count recovers the record once from its spool,
// as does a crash after the count.
func TestCrashBetweenAnAppendAndItsCountRecoversTheRecordOnce(t *testing.T) {
	receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: "append-count", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-A", "scan-a", "started", `{}`)))
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "started", `{}`)))
	receiver.mu.Lock()
	err = receiver.flushLocked()
	receiver.mu.Unlock()
	if err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	// No checkpoint may wait for r.mu while the test holds it for reading:
	// a waiting writer would keep the record from reading the state too.
	receiver.stopFlushLoop()
	receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST-B", "scan-b", "pending", `{}`)))

	record := []byte(v3Record("THOR assessment", "Info", "Files", "HOST-A", "scan-a", "written", `{}`))
	done := appendWhileReading(t, receiver, record, spoolOf(t, receiver, "HOST-A", "scan-a"))
	written, want := crashImageLocked(t, receiver)
	receiver.mu.RUnlock()
	<-done
	if want.records != 3 {
		t.Fatalf("the image's state counts %d records, want the 3 before the written one", want.records)
	}
	want.records++
	want.scans["scan-a"]++
	want.sources["scan-a"]++
	t.Run("written, not counted", func(t *testing.T) {
		requireRecoveredTwice(t, written, want)
	})
	t.Run("counted", func(t *testing.T) {
		counted, countedWant := crashImage(t, receiver)
		if countedWant.records != want.records {
			t.Fatalf("the receiver counts %d records, want %d", countedWant.records, want.records)
		}
		requireRecoveredTwice(t, counted, countedWant)
	})
}

// PreviewScanRemoval and CheckFinalize compare each spool with the bytes the
// receiver state counts for it. Records that are written meanwhile, and not
// counted yet, must not make them report a spool that does not match.
func TestScanChecksWhileRecordsArrive(t *testing.T) {
	cfg := Config{
		CasesDir: t.TempDir(), CaseName: "checks-while-receiving", ListenAddress: "127.0.0.1:0",
		Finalize: func(context.Context, FinalizeRequest) error { return nil },
	}
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	const senders, perSender = 4, 250
	for sender := range senders {
		receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup",
			fmt.Sprintf("HOST-%d", sender), fmt.Sprintf("scan-%d", sender), "started", `{}`)))
	}
	scanRef := receiver.Snapshot().Scans[0].ScanRef
	var sending sync.WaitGroup
	for sender := range senders {
		sending.Add(1)
		go func() {
			defer sending.Done()
			for index := range perSender {
				receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files",
					fmt.Sprintf("HOST-%d", sender), fmt.Sprintf("scan-%d", sender), fmt.Sprintf("record %d", index), `{}`)))
			}
		}()
	}
	sent := make(chan struct{})
	go func() {
		sending.Wait()
		close(sent)
	}()
	var previewErr, checkErr error
	checks := 0
	for finished := false; !finished; checks++ {
		select {
		case <-sent:
			finished = true
		default:
		}
		if _, err := receiver.PreviewScanRemoval(scanRef); err != nil && previewErr == nil {
			previewErr = err
		}
		if err := receiver.CheckFinalize(true, nil); err != nil && checkErr == nil {
			checkErr = err
		}
	}
	if previewErr != nil || checkErr != nil {
		t.Errorf("while records arrived: PreviewScanRemoval = %v, CheckFinalize = %v (%d checks), want nil", previewErr, checkErr, checks)
	}
	if snapshot := receiver.Snapshot(); snapshot.Records != senders*(perSender+1) || snapshot.Lifecycle != LifecycleOpen {
		t.Errorf("received %d records, lifecycle %s, want %d, open", snapshot.Records, snapshot.Lifecycle, senders*(perSender+1))
	}
}

// Records of one scan that arrive on several connections at once are counted
// in the order of the scan's spool: the counts that depend on the order, such
// as the records after the completion marker, are those that replaying the
// spool gives.
func TestRecordsOfOneScanAreCountedInSpoolOrder(t *testing.T) {
	receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: "spool-order", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	const scans, sendersPerScan, perSender = 8, 2, 100
	var sending sync.WaitGroup
	for scan := range scans {
		hostname, scanID := fmt.Sprintf("HOST-%d", scan), fmt.Sprintf("scan-%d", scan)
		for sender := range sendersPerScan {
			sending.Add(1)
			go func() {
				defer sending.Done()
				for index := range perSender {
					record := v3Record("THOR assessment", "Info", "Files", hostname, scanID,
						fmt.Sprintf("sender %d record %d", sender, index), `{}`)
					if sender == 0 && index == perSender/2 {
						record = finishRecord(hostname, scanID, "2026-08-22T12:00:00Z")
					}
					receiver.processFrame([]byte(record))
				}
			}()
		}
	}
	sending.Wait()
	for scan := range scans {
		hostname, scanID := fmt.Sprintf("HOST-%d", scan), fmt.Sprintf("scan-%d", scan)
		data, err := os.ReadFile(spoolOf(t, receiver, hostname, scanID))
		if err != nil {
			t.Fatal(err)
		}
		var lines, afterFinish int64
		finished := false
		scanner := bufio.NewScanner(bytes.NewReader(data))
		for scanner.Scan() {
			_, envelope, err := parseRecord(scanner.Bytes())
			if err != nil {
				t.Fatalf("%s spool line %d: %v", scanID, lines+1, err)
			}
			lines++
			finish, _, _, _ := exactFinishEvidence(envelope)
			if finished && !finish {
				afterFinish++
			}
			finished = finished || finish
		}
		key, _, _, _ := canonicalIdentity(hostname, scanID)
		receiver.mu.RLock()
		counted, postFinish := receiver.state.Scans[key].Records, receiver.state.Scans[key].PostFinishRecords
		bytesCounted := receiver.state.Sources[key].Bytes
		receiver.mu.RUnlock()
		if counted != lines || postFinish != afterFinish || bytesCounted != int64(len(data)) {
			t.Errorf("%s: counted %d records, %d after the completion marker, %d bytes; its spool holds %d, %d, %d",
				scanID, counted, postFinish, bytesCounted, lines, afterFinish, len(data))
		}
	}
}
