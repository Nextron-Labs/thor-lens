package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

// peerConnection is a sender connection from address, for driving the
// receiver without a network. Only its identity and RemoteAddr matter.
type peerConnection struct {
	net.Conn
	remote net.Addr
}

func (c *peerConnection) RemoteAddr() net.Addr { return c.remote }
func (c *peerConnection) Close() error         { return nil }

// connectPeer registers a connection from address, as Serve does for an
// accepted one, and returns it with a function that ends it.
func connectPeer(t *testing.T, receiver *Receiver, address string) (net.Conn, func()) {
	t.Helper()
	remote, err := net.ResolveTCPAddr("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	connection := &peerConnection{remote: remote}
	if added, _ := receiver.addConnection(connection); !added {
		t.Fatalf("the receiver did not take a connection from %s", address)
	}
	ended := false
	end := func() {
		if ended {
			return
		}
		ended = true
		receiver.connectionsMu.Lock()
		delete(receiver.connections, connection)
		receiver.connectionsMu.Unlock()
		receiver.connectionsWG.Done()
	}
	t.Cleanup(end)
	return connection, end
}

// sendFrames processes frames as the handler of connection does.
func sendFrames(receiver *Receiver, connection net.Conn, frames ...string) {
	receiver.processMu.RLock()
	defer receiver.processMu.RUnlock()
	for _, frame := range frames {
		receiver.processFrameFrom(connection, []byte(frame))
	}
}

func openProvenanceReceiver(t *testing.T, casesDir string, maxScans int) *Receiver {
	t.Helper()
	receiver, err := Open(Config{
		CasesDir: casesDir, CaseName: "provenance", ListenAddress: "127.0.0.1:0", MaxScans: maxScans,
		Finalize: func(context.Context, FinalizeRequest) error { return nil },
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = receiver.Close() })
	return receiver
}

// encodedSnapshot is the receiver's status as GET /api/ingest encodes it.
type encodedSnapshot struct {
	Health                  string           `json:"health"`
	PopulationEligibleScans int              `json:"population_eligible_scans"`
	IdentifiedScans         int              `json:"identified_scans"`
	Rejected                int64            `json:"rejected"`
	UnattributedFrames      int64            `json:"unattributed_frames"`
	HealthCauses            map[string]int64 `json:"health_causes"`
	HealthAcknowledgements  []map[string]any `json:"health_acknowledgements"`
	Scans                   []encodedScan    `json:"scans"`
}

type encodedScan struct {
	ScanRef            string `json:"scan_ref"`
	ScanID             string `json:"scan_id"`
	FirstPeer          string `json:"first_peer"`
	LastPeer           string `json:"last_peer"`
	SeveralPeers       bool   `json:"several_peers"`
	RejectedFrames     int64  `json:"rejected_frames"`
	PopulationEligible bool   `json:"population_eligible"`
}

func encodeSnapshot(t *testing.T, receiver *Receiver) encodedSnapshot {
	t.Helper()
	data, err := json.Marshal(receiver.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var snapshot encodedSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func (s encodedSnapshot) scan(t *testing.T, scanID string) encodedScan {
	t.Helper()
	for _, scan := range s.Scans {
		if scan.ScanID == scanID {
			return scan
		}
	}
	t.Fatalf("no scan %s in %#v", scanID, s.Scans)
	return encodedScan{}
}

// The receiver keeps the address of the first and the last sender of each
// scan, and flags a scan whose records came from more than one address. A
// sender that reconnects from the same address is still one sender.
func TestReceiverRecordsTheSendersOfEachScan(t *testing.T) {
	casesDir := t.TempDir()
	receiver := openProvenanceReceiver(t, casesDir, 0)
	scanA := completeScan("HOST-A", "scan-a")
	scanB := completeScan("HOST-B", "scan-b")

	first, endFirst := connectPeer(t, receiver, "192.0.2.10:40000")
	sendFrames(receiver, first, scanA[:2]...)
	endFirst()
	again, endAgain := connectPeer(t, receiver, "192.0.2.10:40001")
	sendFrames(receiver, again, scanA[2:]...)
	endAgain()

	owner, endOwner := connectPeer(t, receiver, "[::ffff:192.0.2.20]:5000")
	sendFrames(receiver, owner, scanB[:3]...)
	endOwner()
	other, endOther := connectPeer(t, receiver, "198.51.100.7:6000")
	sendFrames(receiver, other, scanB[3:]...)
	endOther()

	check := func(snapshot encodedSnapshot) {
		t.Helper()
		a := snapshot.scan(t, "scan-a")
		if a.FirstPeer != "192.0.2.10" || a.LastPeer != "192.0.2.10" || a.SeveralPeers {
			t.Fatalf("scan-a senders = %#v, want 192.0.2.10 only", a)
		}
		if !a.PopulationEligible {
			t.Fatalf("scan-a of one sender is not eligible: %#v", a)
		}
		b := snapshot.scan(t, "scan-b")
		if b.FirstPeer != "192.0.2.20" || b.LastPeer != "198.51.100.7" || !b.SeveralPeers {
			t.Fatalf("scan-b senders = %#v, want first 192.0.2.20, last 198.51.100.7 and several", b)
		}
		// Its completion came from another sender than its start, which the
		// receiver cannot authenticate.
		if b.PopulationEligible {
			t.Fatalf("scan-b of several senders is eligible: %#v", b)
		}
	}
	check(encodeSnapshot(t, receiver))

	if err := receiver.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := openProvenanceReceiver(t, casesDir, 0)
	check(encodeSnapshot(t, reopened))
}

// A frame that is not a THOR record, on a connection that carried no scan,
// is noise: it is kept and counted, and no scan or seal depends on it.
func TestRejectedFrameOnAConnectionWithoutScansIsNoise(t *testing.T) {
	receiver := openProvenanceReceiver(t, t.TempDir(), 0)
	sender, _ := connectPeer(t, receiver, "192.0.2.10:40000")
	sendFrames(receiver, sender, completeScan("HOST-A", "scan-a")...)
	probe, endProbe := connectPeer(t, receiver, "203.0.113.5:1234")
	sendFrames(receiver, probe, "GET / HTTP/1.0")
	endProbe()

	snapshot := encodeSnapshot(t, receiver)
	if snapshot.Health != string(HealthHealthy) || snapshot.PopulationEligibleScans != 1 {
		t.Fatalf("after noise: health %q, eligible scans %d; want healthy and 1", snapshot.Health, snapshot.PopulationEligibleScans)
	}
	if snapshot.Rejected != 1 || snapshot.UnattributedFrames != 1 {
		t.Fatalf("rejected %d, unattributed %d; want both 1", snapshot.Rejected, snapshot.UnattributedFrames)
	}
	if scan := snapshot.scan(t, "scan-a"); scan.RejectedFrames != 0 {
		t.Fatalf("noise was attributed to scan-a: %#v", scan)
	}
	receiver.connectionsMu.Lock()
	clear(receiver.connections)
	receiver.connectionsMu.Unlock()
	if err := receiver.CheckFinalize(false, nil); err != nil {
		t.Fatalf("a seal after noise is refused: %v", err)
	}
}

// A rejected frame on a connection that carried a scan makes that scan, and
// no other, ineligible. Removing the scan removes the cause with it.
func TestRejectedFrameMarksTheScansOfItsConnection(t *testing.T) {
	receiver := openProvenanceReceiver(t, t.TempDir(), 0)
	senderA, endA := connectPeer(t, receiver, "192.0.2.10:40000")
	sendFrames(receiver, senderA, completeScan("HOST-A", "scan-a")...)
	sendFrames(receiver, senderA, "not-json")
	senderB, endB := connectPeer(t, receiver, "192.0.2.11:40000")
	sendFrames(receiver, senderB, completeScan("HOST-B", "scan-b")...)
	endA()
	endB()

	snapshot := encodeSnapshot(t, receiver)
	if snapshot.Health != string(HealthHealthy) || snapshot.UnattributedFrames != 0 {
		t.Fatalf("health %q, unattributed %d; want healthy and 0", snapshot.Health, snapshot.UnattributedFrames)
	}
	a, b := snapshot.scan(t, "scan-a"), snapshot.scan(t, "scan-b")
	if a.RejectedFrames != 1 || a.PopulationEligible {
		t.Fatalf("scan-a = %#v, want one rejected frame and not eligible", a)
	}
	if b.RejectedFrames != 0 || !b.PopulationEligible {
		t.Fatalf("scan-b = %#v, want eligible", b)
	}
	if err := receiver.CheckFinalize(false, nil); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("a clean seal with scan-a = %v, want ErrIncomplete", err)
	}

	removal, err := receiver.PreviewScanRemoval(a.ScanRef)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := receiver.RemoveScansIfUnchanged([]ScanRemoval{removal}); err != nil {
		t.Fatal(err)
	}
	after := encodeSnapshot(t, receiver)
	if after.IdentifiedScans != 1 || after.PopulationEligibleScans != 1 || after.Health != string(HealthHealthy) {
		t.Fatalf("after removing scan-a: %d scans, %d eligible, health %q; want 1, 1, healthy",
			after.IdentifiedScans, after.PopulationEligibleScans, after.Health)
	}
	if err := receiver.CheckFinalize(false, nil); err != nil {
		t.Fatalf("a clean seal after removing scan-a: %v", err)
	}
}

// Records refused by a scan limit are a cause of the session, not of a scan.
// Acknowledging the causes seen clears them, records who did it and when, and
// survives a restart; there is nothing left to acknowledge afterwards.
func TestAcknowledgeClearsTheSessionCausesAndIsRecorded(t *testing.T) {
	casesDir := t.TempDir()
	receiver := openProvenanceReceiver(t, casesDir, 1)
	senderA, endA := connectPeer(t, receiver, "192.0.2.10:40000")
	sendFrames(receiver, senderA, completeScan("HOST-A", "scan-a")...)
	senderB, endB := connectPeer(t, receiver, "192.0.2.11:40000")
	sendFrames(receiver, senderB, completeScan("HOST-B", "scan-b")[:2]...)
	endA()
	endB()

	before := encodeSnapshot(t, receiver)
	if before.Health != string(HealthDegraded) || before.PopulationEligibleScans != 0 ||
		before.HealthCauses["refused_records"] != 2 {
		t.Fatalf("before: health %q, eligible %d, causes %v; want degraded, 0, 2 refused records",
			before.Health, before.PopulationEligibleScans, before.HealthCauses)
	}
	started := time.Now().UTC().Add(-time.Second)
	if err := receiver.AcknowledgeHealth("analyst", "web", before.HealthCauses); err != nil {
		t.Fatalf("AcknowledgeHealth: %v", err)
	}
	check := func(snapshot encodedSnapshot) {
		t.Helper()
		if snapshot.Health != string(HealthHealthy) || snapshot.PopulationEligibleScans != 1 || len(snapshot.HealthCauses) != 0 {
			t.Fatalf("after: health %q, eligible %d, causes %v; want healthy, 1, none",
				snapshot.Health, snapshot.PopulationEligibleScans, snapshot.HealthCauses)
		}
		if len(snapshot.HealthAcknowledgements) != 1 {
			t.Fatalf("acknowledgements = %v, want one", snapshot.HealthAcknowledgements)
		}
		record := snapshot.HealthAcknowledgements[0]
		at, _ := time.Parse(time.RFC3339Nano, record["acknowledged_at"].(string))
		causes, _ := record["causes"].(map[string]any)
		if record["by"] != "analyst" || record["client"] != "web" || record["health"] != string(HealthDegraded) ||
			at.Before(started) || causes["refused_records"] != float64(2) {
			t.Fatalf("acknowledgement = %v", record)
		}
	}
	check(encodeSnapshot(t, receiver))
	if err := receiver.CheckFinalize(false, nil); err != nil {
		t.Fatalf("a clean seal after the acknowledgement: %v", err)
	}
	if err := receiver.AcknowledgeHealth("analyst", "web", nil); err == nil {
		t.Fatal("a second acknowledgement with nothing to acknowledge succeeded")
	}

	if err := receiver.Close(); err != nil {
		t.Fatal(err)
	}
	check(encodeSnapshot(t, openProvenanceReceiver(t, casesDir, 1)))
}

// Host names and scan IDs come from the sender and are shown to the analyst:
// control characters and invisible format characters, such as the
// bidirectional overrides that reorder what an analyst reads, are refused.
func TestRecordIdentityRefusesControlAndFormatCharacters(t *testing.T) {
	for _, value := range []string{
		"HOST\u202eA",    // right-to-left override (Cf)
		"HOST\u2066A",    // left-to-right isolate (Cf)
		"HOST\u200bA",    // zero width space (Cf)
		"\ufeffHOST-A",   // byte order mark (Cf)
		"HOST\u0085A",    // next line (Cc)
		"HOST\u009bA",    // control sequence introducer (Cc)
		"HOST\U000e0041", // tag latin capital letter A (Cf)
	} {
		for _, frame := range []string{identityRecord(t, value, "scan-a"), identityRecord(t, "HOST-A", value)} {
			if _, _, err := parseRecord([]byte(frame)); err == nil || !strings.Contains(err.Error(), "identity") {
				t.Errorf("identity %+q: error %v, want an identity refusal", value, err)
			}
		}
	}
	for _, value := range []string{"HÖST-Ä", "主机-01", "host.example.org", "scan id with spaces"} {
		if _, _, err := parseRecord([]byte(identityRecord(t, value, value))); err != nil {
			t.Errorf("identity %q was refused: %v", value, err)
		}
	}

	receiver := openProvenanceReceiver(t, t.TempDir(), 0)
	sender, _ := connectPeer(t, receiver, "192.0.2.10:40000")
	sendFrames(receiver, sender, v3Record("THOR message", "Info", "Startup", "HOST\u202eA", "scan-a", "started", `{}`))
	if snapshot := encodeSnapshot(t, receiver); snapshot.Rejected != 1 || len(snapshot.Scans) != 0 {
		t.Fatalf("a record with a bidirectional override in its host name: rejected %d, scans %d; want 1 and 0",
			snapshot.Rejected, len(snapshot.Scans))
	}
}

// identityRecord is a THOR record of this identity, encoded as JSON encodes
// any character.
func identityRecord(t *testing.T, hostname, scanID string) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"log_version": "v3.0.0", "type": "THOR message", "message": "started",
		"meta": map[string]string{"time": "2026-08-22T12:00:00Z", "level": "Info", "module": "Startup", "hostname": hostname, "scan_id": scanID},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The counts of denied connections and transport errors are kept with every
// checkpoint, so a crash loses at most those since the last one.
func TestTransportCountersPersistAtCheckpoints(t *testing.T) {
	receiver := openProvenanceReceiver(t, t.TempDir(), 0)
	receiver.recordDeniedConnection()
	receiver.recordDeniedConnection()
	receiver.recordTransportError()
	receiver.processFrame([]byte(completeScan("HOST-A", "scan-a")[0]))
	committed := waitForCommitted(t, receiver, func(summary Summary) bool { return summary.Records == 1 })
	if committed.DeniedConnections != 2 || committed.TransportErrors != 1 {
		t.Fatalf("committed with the record: %d denied connections, %d transport errors; want 2 and 1",
			committed.DeniedConnections, committed.TransportErrors)
	}
	// A denial alone reaches the next checkpoint of the flush loop too.
	receiver.recordDeniedConnection()
	waitForCommitted(t, receiver, func(summary Summary) bool { return summary.DeniedConnections == 3 })
}

func waitForCommitted(t *testing.T, receiver *Receiver, done func(Summary) bool) Summary {
	t.Helper()
	deadline := time.Now().Add(testWaitTimeout)
	for {
		checkpoint, err := receiver.CommittedCheckpoint()
		if err == nil && done(checkpoint.Summary) {
			return checkpoint.Summary
		}
		if time.Now().After(deadline) {
			t.Fatalf("the committed checkpoint did not get there: %#v, %v", checkpoint.Summary, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
