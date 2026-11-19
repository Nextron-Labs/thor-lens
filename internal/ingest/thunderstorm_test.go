package ingest

import (
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// The records below have the shape of the two Thunderstorm streams the
// receiver reads; see thunderstorm.go.

// thunderstormV2Service is what a THOR 10 Thunderstorm service logs of itself
// before it takes samples.
func thunderstormV2Service(host, scanID string) []string {
	return []string{
		v2TestRecord("Info", "Startup", host, scanID, "Thor Version: 10.7.30", ""),
		v2TestRecord("Info", "Init", host, scanID, "Selected modules: Thunderstorm", ""),
		v2TestRecord("Info", "Thunderstorm", host, scanID, "Starting module", ""),
	}
}

func thunderstormV2Finding(source, scanID string) string {
	return v2TestRecord("Warning", "Filescan", source, scanID, "Malware file found", `"score":80,"file":"/tmp/upload.php"`)
}

// thunderstormV3Service is what a THOR 11 Thunderstorm service logs of itself.
func thunderstormV3Service(host, scanID string) []string {
	return []string{
		v3Record("THOR message", "Info", "Startup", host, scanID, "Thor Version: 11.0.0", `{}`),
		v3Record("THOR message", "Info", "HTTPServer", host, scanID, "Starting module", `{}`),
	}
}

func thunderstormV3Finding(source, scanID string, sample int) string {
	return v3Record("THOR assessment", "Warning", "Filescan", source, fmt.Sprintf("%s-%d", scanID, sample), "Suspicious file found", `{}`)
}

func openThunderstormReceiver(t *testing.T, cfg Config) *Receiver {
	t.Helper()
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = receiver.Close() })
	return receiver
}

func scanOf(snapshot Snapshot, hostname, scanID string) *ScanSummary {
	for index := range snapshot.Scans {
		if snapshot.Scans[index].Hostname == hostname && snapshot.Scans[index].ScanID == scanID {
			return &snapshot.Scans[index]
		}
	}
	return nil
}

func requireKind(t *testing.T, snapshot Snapshot, hostname, scanID, kind, service string, records int64) {
	t.Helper()
	scan := scanOf(snapshot, hostname, scanID)
	if scan == nil {
		t.Errorf("no scan %s/%s in %d scans", hostname, scanID, len(snapshot.Scans))
		return
	}
	if scan.Kind != kind || scan.ServiceHostname != service || scan.Records != records || scan.PopulationEligible {
		t.Errorf("scan %s/%s: kind=%q service=%q records=%d eligible=%t, want kind=%q service=%q records=%d, not eligible",
			hostname, scanID, scan.Kind, scan.ServiceHostname, scan.Records, scan.PopulationEligible, kind, service, records)
	}
}

// A THOR 10 service logs every finding under its own scan ID and the name of
// the submitting host. Each host is one collection of the service.
func TestThunderstormV2FindingsAreCollectionsOfTheirService(t *testing.T) {
	receiver := openThunderstormReceiver(t, Config{CasesDir: t.TempDir(), CaseName: "thunderstorm-v2", ListenAddress: "127.0.0.1:0"})
	const scanID = "S-2Szf9wVyXQk"
	records := append(thunderstormV2Service("storm.example", scanID),
		thunderstormV2Finding("web-01", scanID), thunderstormV2Finding("web-01", scanID), thunderstormV2Finding("db-03", scanID))
	for _, record := range records {
		receiver.processFrame([]byte(record))
	}
	snapshot := receiver.Snapshot()
	if snapshot.IdentifiedScans != 3 || snapshot.PopulationEligibleScans != 0 || snapshot.Health != HealthHealthy {
		t.Errorf("scans=%d eligible=%d health=%s, want 3 scans, none eligible, healthy",
			snapshot.IdentifiedScans, snapshot.PopulationEligibleScans, snapshot.Health)
	}
	requireKind(t, snapshot, "storm.example", scanID, timeline.ScanKindThunderstormService, "", 3)
	requireKind(t, snapshot, "web-01", scanID, timeline.ScanKindThunderstormCollection, "storm.example", 2)
	requireKind(t, snapshot, "db-03", scanID, timeline.ScanKindThunderstormCollection, "storm.example", 1)
}

// A THOR 11 service appends a counter per sample to its scan ID. The findings
// of a host are one collection under the service's scan ID, however many
// samples it sent, so the scan limits count hosts and not samples. The spool
// keeps each record as it was received.
func TestThunderstormV3SampleScanIDsFoldIntoOneCollectionPerHost(t *testing.T) {
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "thunderstorm-v3", ListenAddress: "127.0.0.1:0",
		MaxScans: 4, MaxScansPerConnection: 4,
	})
	defer func() {
		cancel()
		_ = receiver.Close()
		<-serveDone
	}()
	const scanID = "S-e6Zf4XwENfo"
	connection := dialReceiver(t, receiver)
	defer connection.Close()
	records := thunderstormV3Service("storm.example", scanID)
	for sample := 1; sample <= 20; sample++ {
		source := "web-01"
		if sample%4 == 0 {
			source = "db-03"
		}
		records = append(records, thunderstormV3Finding(source, scanID, sample))
	}
	// The form alone folds nothing: no service has the scan ID "S-other".
	records = append(records, v3Record("THOR assessment", "Notice", "Filescan", "app-07", "S-other-9", "found", `{}`))
	for _, record := range records {
		fmt.Fprintln(connection, record)
	}
	snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records+snapshot.Rejected == int64(len(records)) })
	if snapshot.IdentifiedScans != 4 || snapshot.Rejected != 0 || snapshot.Limits.RefusedRecords != 0 {
		t.Fatalf("scans=%d rejected=%d refused=%d, want the service, two collections and one scan, nothing refused",
			snapshot.IdentifiedScans, snapshot.Rejected, snapshot.Limits.RefusedRecords)
	}
	requireKind(t, snapshot, "storm.example", scanID, timeline.ScanKindThunderstormService, "", 2)
	requireKind(t, snapshot, "web-01", scanID, timeline.ScanKindThunderstormCollection, "storm.example", 15)
	requireKind(t, snapshot, "db-03", scanID, timeline.ScanKindThunderstormCollection, "storm.example", 5)
	requireKind(t, snapshot, "app-07", "S-other-9", "", "", 1)
	for _, source := range snapshot.Sources {
		if want := source.Hostname == "web-01" || source.Hostname == "db-03"; source.SampleScanIDs != want {
			t.Errorf("source %s: sample scan IDs = %t, want %t", source.Name, source.SampleScanIDs, want)
		}
	}
	spool, err := os.ReadFile(spoolOf(t, receiver, "db-03", scanID))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(spool), "\n"); lines != 5 || !strings.Contains(string(spool), `"scan_id":"`+scanID+`-4"`) {
		t.Errorf("spool of db-03 has %d lines, want the 5 records as received:\n%s", lines, spool)
	}
}

// A sender that connects again sends no startup: findings can precede the
// record that shows the service. They become its collections once it shows.
func TestThunderstormServiceFoundLaterClaimsItsCollections(t *testing.T) {
	receiver := openThunderstormReceiver(t, Config{CasesDir: t.TempDir(), CaseName: "thunderstorm-late", ListenAddress: "127.0.0.1:0"})
	const scanID = "S-2Szf9wVyXQk"
	receiver.processFrame([]byte(thunderstormV2Finding("web-01", scanID)))
	receiver.processFrame([]byte(v2TestRecord("Info", "Startup", "other-host", "S-unrelated", "Thor Version: 10.7.30", "")))
	if scan := scanOf(receiver.Snapshot(), "web-01", scanID); scan == nil || scan.Kind != "" {
		t.Fatalf("before the service shows: %+v, want a scan without a kind", scan)
	}
	for _, record := range thunderstormV2Service("storm.example", scanID) {
		receiver.processFrame([]byte(record))
	}
	snapshot := receiver.Snapshot()
	requireKind(t, snapshot, "web-01", scanID, timeline.ScanKindThunderstormCollection, "storm.example", 1)
	requireKind(t, snapshot, "other-host", "S-unrelated", "", "", 1)
}

// A service that logs a complete report is still no scan of a host, and
// neither is a collection that somehow shows a finish marker. Their report
// totals are not compared with their records: a service totals the findings
// of all samples, which are in the collections.
func TestThunderstormScansAreNeverPopulationEligible(t *testing.T) {
	receiver := openThunderstormReceiver(t, Config{CasesDir: t.TempDir(), CaseName: "thunderstorm-eligible", ListenAddress: "127.0.0.1:0"})
	for _, record := range completeScan("HOST-A", "scan-a") {
		receiver.processFrame([]byte(record))
	}
	service := completeScan("storm.example", "S-service")
	// The module record comes before the report, so the totals still match.
	service = append([]string{service[0], v3Record("THOR message", "Info", "HTTPServer", "storm.example", "S-service", "Starting module", `{}`)}, service[1:]...)
	service[4] = v3Record("THOR message", "Info", "Report", "storm.example", "S-service", "Messages", `{"messages":{"errors":0,"notices":0,"infos":2}}`)
	for _, record := range service {
		receiver.processFrame([]byte(record))
	}
	for _, record := range completeScan("web-01", "S-service") {
		receiver.processFrame([]byte(record))
	}
	snapshot := receiver.Snapshot()
	if host := scanOf(snapshot, "HOST-A", "scan-a"); host == nil || !host.PopulationEligible {
		t.Fatalf("the scan of a host is not eligible: %+v", host)
	}
	for _, hostname := range []string{"storm.example", "web-01"} {
		scan := scanOf(snapshot, hostname, "S-service")
		if scan == nil || !scan.FinishObserved || scan.Coverage != CoverageUnknown || scan.PopulationEligible {
			t.Errorf("%s: %+v, want a finished scan of unknown coverage that is not eligible", hostname, scan)
		}
	}
	if snapshot.PopulationEligibleScans != 1 {
		t.Errorf("eligible scans = %d, want 1", snapshot.PopulationEligibleScans)
	}
	// What the service reports does not match what it sent under its own
	// name, and that is no mismatch of the session.
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Report", "storm.example", "S-service", "Assessments",
		`{"assessments":{"alerts":0,"warnings":1025,"notices":0,"infos":0}}`)))
	if snapshot = receiver.Snapshot(); snapshot.Coverage == CoverageMismatch {
		t.Errorf("session coverage = %s after a service reported the findings of its samples", snapshot.Coverage)
	}
}

// The kinds and the folding survive a restart and a crash: a sample that
// arrives after either joins the collection of its host, and the tail of a
// collection's spool that no checkpoint lists is replayed into it.
func TestThunderstormCollectionsSurviveRestartAndCrash(t *testing.T) {
	cfg := Config{CasesDir: t.TempDir(), CaseName: "thunderstorm-recovery", ListenAddress: "127.0.0.1:0"}
	const scanID = "S-e6Zf4XwENfo"
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	for _, record := range append(thunderstormV3Service("storm.example", scanID), thunderstormV3Finding("web-01", scanID, 1)) {
		receiver.processFrame([]byte(record))
	}
	if err := receiver.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	restarted, err := Open(cfg)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer restarted.Close()
	restarted.mu.Lock()
	err = restarted.flushLocked()
	restarted.mu.Unlock()
	if err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	restarted.stopFlushLoop()
	// No checkpoint lists these: the tail of a listed spool and a new spool
	// whose first record has a sample scan ID.
	restarted.processFrame([]byte(thunderstormV3Finding("web-01", scanID, 2)))
	restarted.processFrame([]byte(thunderstormV3Finding("db-03", scanID, 3)))
	restarted.processFrame([]byte(thunderstormV3Finding("db-03", scanID, 4)))
	crash(t, restarted)

	recovered, err := Open(cfg)
	if err != nil {
		t.Fatalf("reopen after the crash: %v", err)
	}
	defer recovered.Close()
	recovered.processFrame([]byte(thunderstormV3Finding("db-03", scanID, 5)))
	snapshot := recovered.Snapshot()
	if snapshot.Lifecycle != LifecycleOpen || snapshot.Health != HealthHealthy || snapshot.Diagnostics != 0 ||
		snapshot.Records != 7 || snapshot.IdentifiedScans != 3 {
		t.Fatalf("recovered: lifecycle=%s health=%s diagnostics=%d records=%d scans=%d error=%q, want open, healthy, 7 records of 3 scans",
			snapshot.Lifecycle, snapshot.Health, snapshot.Diagnostics, snapshot.Records, snapshot.IdentifiedScans, snapshot.Error)
	}
	requireKind(t, snapshot, "storm.example", scanID, timeline.ScanKindThunderstormService, "", 2)
	requireKind(t, snapshot, "web-01", scanID, timeline.ScanKindThunderstormCollection, "storm.example", 2)
	requireKind(t, snapshot, "db-03", scanID, timeline.ScanKindThunderstormCollection, "storm.example", 3)
	for _, source := range snapshot.Sources {
		if want := source.Hostname != "storm.example"; source.SampleScanIDs != want {
			t.Errorf("source %s: sample scan IDs = %t, want %t", source.Name, source.SampleScanIDs, want)
		}
	}
}

// A Thunderstorm service sends the collections of every submitting host over
// one connection, so the scan limit per connection does not apply to it. The
// session limit does, and so does the connection limit for any other sender.
func TestThunderstormConnectionIsBoundBySessionLimitOnly(t *testing.T) {
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "thunderstorm-limits", ListenAddress: "127.0.0.1:0",
		MaxScans: 7, MaxScansPerConnection: 2,
	})
	defer func() {
		cancel()
		_ = receiver.Close()
		<-serveDone
	}()
	const scanID = "S-2Szf9wVyXQk"
	service := dialReceiver(t, receiver)
	defer service.Close()
	sent := 0
	send := func(connection io.Writer, records ...string) Snapshot {
		for _, record := range records {
			fmt.Fprintln(connection, record)
		}
		sent += len(records)
		return waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records+snapshot.Rejected == int64(sent) })
	}
	send(service, thunderstormV2Service("storm.example", scanID)...)
	snapshot := send(service,
		thunderstormV2Finding("host-1", scanID), thunderstormV2Finding("host-2", scanID),
		thunderstormV2Finding("host-3", scanID), thunderstormV2Finding("host-4", scanID))
	if snapshot.IdentifiedScans != 5 || snapshot.Limits.RefusedRecords != 0 || snapshot.Health != HealthHealthy {
		t.Fatalf("scans=%d refused=%d health=%s, want the service and 4 collections past the connection limit of 2, nothing refused",
			snapshot.IdentifiedScans, snapshot.Limits.RefusedRecords, snapshot.Health)
	}

	// Another sender keeps its limit of 2 scans.
	other := dialReceiver(t, receiver)
	defer other.Close()
	snapshot = send(other,
		v3Record("THOR message", "Info", "Startup", "HOST-A", "scan-a", "started", `{}`),
		v3Record("THOR assessment", "Notice", "Files", "host-1", scanID+"x", "found", `{}`),
		v3Record("THOR message", "Info", "Startup", "HOST-C", "scan-c", "started", `{}`))
	if snapshot.IdentifiedScans != 7 || snapshot.Limits.RefusedRecords != 1 || scanByID(snapshot, "scan-c") != nil {
		t.Fatalf("scans=%d refused=%d, want 7 scans and the third scan of the other connection refused",
			snapshot.IdentifiedScans, snapshot.Limits.RefusedRecords)
	}

	// The session is full: a further collection is refused on the service's
	// connection too.
	snapshot = send(service, thunderstormV2Finding("host-5", scanID), thunderstormV2Finding("host-1", scanID))
	if snapshot.IdentifiedScans != 7 || snapshot.Limits.RefusedRecords != 2 || scanOf(snapshot, "host-5", scanID) != nil {
		t.Errorf("scans=%d refused=%d, want the collection past the session limit of 7 refused",
			snapshot.IdentifiedScans, snapshot.Limits.RefusedRecords)
	}
	if scan := scanOf(snapshot, "host-1", scanID); scan == nil || scan.Records != 2 {
		t.Errorf("host-1: %+v, want the record of a collection the session holds taken", scan)
	}
}
