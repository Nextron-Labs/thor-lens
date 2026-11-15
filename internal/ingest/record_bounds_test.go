package ingest

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// A sender chooses meta.level, the keys of a Report record's counts and the
// text of an error. Levels that are not THOR's fold into one count, and the
// last error text is cut, so neither the receiver state nor the snapshot that
// GET /api/ingest serves grows with what a sender invents.
func TestSenderLevelsAndErrorTextStayBounded(t *testing.T) {
	receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: "bounded-fields", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	receiver.stopFlushLoop()
	const invented = 200
	long := strings.Repeat("L", 4000)
	for index := range invented {
		level := fmt.Sprintf("%s-%d", long, index)
		receiver.processFrame([]byte(v3Record("THOR assessment", level, "Files", "HOST", "scan", "found", `{}`)))
		receiver.processFrame([]byte(v3Record("THOR message", level, "Init", "HOST", "scan", "note", `{}`)))
	}
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Init", "HOST", "scan", "known", `{}`)))
	receiver.processFrame([]byte(v3Record("THOR message", "Error", "Init", "HOST", "scan", strings.Repeat("E", 64<<10), `{}`)))
	counts := make([]string, 0, invented)
	for index := range invented {
		counts = append(counts, fmt.Sprintf(`"%s-%d":1`, long, index))
	}
	report := `{"assessments":{` + strings.Join(counts, ",") + `}}`
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Report", "HOST", "scan", "Assessments", report)))
	receiver.mu.Lock()
	err = receiver.flushLocked()
	receiver.mu.Unlock()
	if err != nil {
		t.Fatalf("checkpoint: %v", err)
	}

	snapshot := receiver.Snapshot()
	scan := scanByID(snapshot, "scan")
	if scan == nil || snapshot.Records != 2*invented+3 {
		t.Fatalf("records=%d scan=%v, want %d records of the scan", snapshot.Records, scan, 2*invented+3)
	}
	thorLevels := map[string]bool{"alerts": true, "warnings": true, "notices": true, "infos": true, "errors": true, "unknown": true}
	for name, levels := range map[string]map[string]int64{
		"assessments": scan.Assessments, "messages": scan.Messages, "reported assessments": scan.ReportedAssessments,
	} {
		others, longest := 0, 0
		for level := range levels {
			if !thorLevels[level] {
				others++
				longest = max(longest, len(level))
			}
		}
		if others > 0 {
			t.Errorf("%s keep %d levels of up to %d bytes that are not THOR's, want them in unknown", name, others, longest)
		}
	}
	if scan.Assessments["unknown"] != invented || scan.Messages["unknown"] != invented || scan.Messages["infos"] != 1 ||
		scan.ReportedAssessments["unknown"] != invented {
		t.Errorf("assessments[unknown]=%d messages[unknown]=%d messages[infos]=%d reported[unknown]=%d, want %d, %d, 1 and %d",
			scan.Assessments["unknown"], scan.Messages["unknown"], scan.Messages["infos"], scan.ReportedAssessments["unknown"],
			invented, invented, invented)
	}
	if len(scan.LastErrorMessage) > 1100 || !strings.HasPrefix(scan.LastErrorMessage, "EEEE") {
		t.Errorf("last error message has %d bytes, want it cut to about 1 KiB", len(scan.LastErrorMessage))
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) > 8<<10 {
		t.Errorf("the snapshot encodes to %d bytes, want at most 8 KiB", len(encoded))
	}
	checkpoint, err := receiver.CommittedCheckpoint()
	if err != nil {
		t.Fatal(err)
	}
	if encoded, err = json.Marshal(checkpoint); err != nil || len(encoded) > 8<<10 {
		t.Errorf("the committed checkpoint encodes to %d bytes, %v; want at most 8 KiB", len(encoded), err)
	}
}
