package ingest

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// THOR writes RFC 3339 times with an offset. The receiver stores the times it
// accepts in the manifest, and JSON encodes only the years 0 to 9999 in UTC,
// so a time that parses but lies outside them is as invalid as an unreadable
// one.
func TestParseV3TimeAcceptsOnlyTimesTheManifestCanStore(t *testing.T) {
	for _, test := range []struct {
		value string
		// want is the accepted time in UTC, or empty when the time is invalid.
		want string
	}{
		{value: "2026-08-22T12:00:00+02:00", want: "2026-08-22T10:00:00Z"},
		{value: " 2026-08-22T12:00:00Z ", want: "2026-08-22T12:00:00Z"},
		{value: ""},
		{value: "not a time"},
		// The first instant of year 0 in UTC, with and without an offset.
		{value: "0000-01-01T00:00:00Z", want: "0000-01-01T00:00:00Z"},
		{value: "0000-01-01T01:00:00+01:00", want: "0000-01-01T00:00:00Z"},
		{value: "0000-01-01T00:00:00-01:00", want: "0000-01-01T01:00:00Z"},
		// A positive offset moves the start of year 0 into year -1.
		{value: "0000-01-01T00:00:00+01:00"},
		{value: "0000-01-01T00:59:59.999999999+01:00"},
		{value: "0000-01-01T00:00:00+23:59"},
		// The last instant of year 9999 in UTC, with and without an offset.
		{value: "9999-12-31T23:59:59.999999999Z", want: "9999-12-31T23:59:59.999999999Z"},
		{value: "9999-12-31T23:59:59+01:00", want: "9999-12-31T22:59:59Z"},
		{value: "9999-12-31T22:59:59.999999999-01:00", want: "9999-12-31T23:59:59.999999999Z"},
		// A negative offset moves the end of year 9999 into year 10000.
		{value: "9999-12-31T23:00:00-01:00"},
		{value: "9999-12-31T23:59:59-01:00"},
		{value: "9999-12-31T23:59:59-23:59"},
		// THOR's unset times (#136) are sentinels for subject timestamps in
		// the importer. The receiver has no sentinel table and keeps them.
		{value: "0001-01-01T00:00:00Z", want: "0001-01-01T00:00:00Z"},
		{value: "2185-07-21T23:34:33.709551616Z", want: "2185-07-21T23:34:33.709551616Z"},
	} {
		got, valid := parseV3Time(test.value)
		if test.want == "" {
			if valid {
				t.Errorf("parseV3Time(%q) = %s, valid; want invalid", test.value, got.Format(time.RFC3339Nano))
			}
			continue
		}
		if !valid || got.Location() != time.UTC || got.Format(time.RFC3339Nano) != test.want {
			t.Errorf("parseV3Time(%q) = %s (%s), valid=%t; want %s in UTC", test.value, got.Format(time.RFC3339Nano), got.Location(), valid, test.want)
			continue
		}
		if _, err := json.Marshal(got); err != nil {
			t.Errorf("parseV3Time(%q) accepted a time the manifest cannot store: %v", test.value, err)
		}
	}
}

// One record whose THOR time parses but lies outside the years 0 to 9999 in
// UTC must not stop receipt. Before, the manifest could not encode the time:
// the next checkpoint failed and the receiver closed every sender's
// connection and its listener. The record is received like one whose time is
// unreadable, and "not a time" shows what that is.
func TestOutOfRangeTHORTimeDoesNotStopReceipt(t *testing.T) {
	records := []struct {
		name   string
		record func(at string) string
	}{
		{name: "startup", record: func(at string) string {
			return v3RecordAt(at, "THOR message", "Info", "Startup", "HOST-A", "scan-a", "started", `{}`)
		}},
		{name: "error", record: func(at string) string {
			return v3RecordAt(at, "THOR message", "Error", "Files", "HOST-A", "scan-a", "could not read", `{}`)
		}},
		{name: "finish meta.time", record: func(at string) string {
			return v3RecordAt(at, "THOR message", "Info", "Report", "HOST-A", "scan-a", "Thor Scan finished", `{"end_time":"2026-08-22T12:00:00Z"}`)
		}},
		{name: "finish end_time", record: func(at string) string {
			return finishRecord("HOST-A", "scan-a", at)
		}},
	}
	for _, kind := range records {
		for _, at := range []string{"0000-01-01T00:00:00+01:00", "9999-12-31T23:59:59-01:00", "not a time"} {
			t.Run(kind.name+" "+at, func(t *testing.T) {
				captureLogs(t)
				cfg := Config{CasesDir: t.TempDir(), CaseName: "out-of-range-time", ListenAddress: "127.0.0.1:0"}
				receiver, cancel, serveDone := startTestReceiver(t, cfg)
				running := true
				stop := func() {
					if running {
						running = false
						cancel()
						_ = receiver.Close()
						<-serveDone
					}
				}
				defer stop()
				sender := dialReceiver(t, receiver)
				defer sender.Close()
				other := dialReceiver(t, receiver)
				defer other.Close()
				fmt.Fprintf(sender, "%s\n", v3Record("THOR assessment", "Info", "Files", "HOST-A", "scan-a", "before", `{}`))
				fmt.Fprintf(other, "%s\n", v3Record("THOR assessment", "Info", "Files", "HOST-B", "scan-b", "before", `{}`))
				waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 2 })

				fmt.Fprintf(sender, "%s\n%s\n", kind.record(at), v3Record("THOR assessment", "Info", "Files", "HOST-A", "scan-a", "after", `{}`))
				// Wait for the periodic checkpoint that includes both records.
				deadline := time.Now().Add(3 * time.Second)
				for readManifest(t, receiver.sessionDir).Records < 4 && receiver.Snapshot().Lifecycle == LifecycleOpen &&
					time.Now().Before(deadline) {
					time.Sleep(5 * time.Millisecond)
				}
				if received := receiver.Snapshot(); received.Lifecycle != LifecycleOpen || received.Records != 4 {
					t.Fatalf("after the record: lifecycle=%s error=%q records=%d, want an open session with 4 records",
						received.Lifecycle, received.Error, received.Records)
				}
				if disk := readManifest(t, receiver.sessionDir); disk.Records != 4 {
					t.Fatalf("checkpoint after the record: %d records, want 4", disk.Records)
				}

				// The other sender, and a sender that connects now, are still received.
				fmt.Fprintf(other, "%s\n", v3Record("THOR assessment", "Info", "Files", "HOST-B", "scan-b", "after", `{}`))
				late := dialReceiver(t, receiver)
				defer late.Close()
				fmt.Fprintf(late, "%s\n", v3Record("THOR assessment", "Info", "Files", "HOST-C", "scan-c", "late", `{}`))
				snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 6 })
				if snapshot.Lifecycle != LifecycleOpen || snapshot.Health != HealthHealthy || snapshot.Error != "" {
					t.Errorf("session: lifecycle=%s health=%s error=%q, want open, healthy, no error", snapshot.Lifecycle, snapshot.Health, snapshot.Error)
				}
				scan := scanByID(snapshot, "scan-a")
				if scan == nil || scan.Records != 3 {
					t.Fatalf("scan-a = %#v, want 3 records", scan)
				}
				// An unreadable time is no evidence: no startup time, no
				// completion, and an error is dated by its receipt.
				if scan.StartupObservedAt != nil || scan.FinishObserved || scan.CompletionMarkerCount != 0 ||
					scan.FinishObservedAt != nil || scan.FinishEndTime != nil {
					t.Errorf("scan-a took evidence from the time: startup=%v finish=%t markers=%d observed=%v end=%v",
						scan.StartupObservedAt, scan.FinishObserved, scan.CompletionMarkerCount, scan.FinishObservedAt, scan.FinishEndTime)
				}
				if kind.name == "error" && (scan.LastErrorAt == nil || scan.LastErrorTimeBasis != ScanTimeBasisReceiverReceipt) {
					t.Errorf("error time = %v (%s), want the receipt time", scan.LastErrorAt, scan.LastErrorTimeBasis)
				}

				stop()
				resumed, err := Open(cfg)
				if err != nil {
					t.Fatalf("Open after a restart: %v", err)
				}
				defer resumed.Close()
				if snapshot := resumed.Snapshot(); snapshot.Lifecycle != LifecycleOpen || snapshot.Records != 6 {
					t.Errorf("after a restart: lifecycle=%s records=%d error=%q, want open with 6 records",
						snapshot.Lifecycle, snapshot.Records, snapshot.Error)
				}
			})
		}
	}
}

// A restart replays the records a crash left beyond the last checkpoint.
// Before, replaying a record with an out-of-range time failed Open, so the
// session could not be resumed at all.
func TestRecoveryReplaysRecordWithOutOfRangeTHORTime(t *testing.T) {
	cfg := Config{CasesDir: t.TempDir(), CaseName: "replay-out-of-range-time", ListenAddress: "127.0.0.1:0"}
	_, spool := committedTestSession(t, cfg)
	file, err := openAppendNoFollow(spool, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	tail := v3RecordAt("0000-01-01T00:00:00+01:00", "THOR message", "Info", "Startup", "HOST", "scan", "started", `{}`)
	if _, err := file.WriteString(tail + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	recovered, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open with the record in the spool tail: %v", err)
	}
	defer recovered.Close()
	snapshot := recovered.Snapshot()
	scan := scanByID(snapshot, "scan")
	if snapshot.Lifecycle != LifecycleOpen || snapshot.Records != 2 || scan == nil || scan.StartupObservedAt != nil {
		t.Fatalf("recovered: lifecycle=%s records=%d error=%q scan=%#v, want open with 2 records and no startup time",
			snapshot.Lifecycle, snapshot.Records, snapshot.Error, scan)
	}
}

// v3RecordAt is v3Record with the given meta.time.
func v3RecordAt(metaTime, recordType, level, module, hostname, scanID, message, fields string) string {
	return fmt.Sprintf(`{"log_version":"v3.0.0","type":%q,"meta":{"time":%q,"level":%q,"module":%q,"hostname":%q,"scan_id":%q},"message":%q,"fields":%s}`,
		recordType, metaTime, level, module, hostname, scanID, message, fields)
}
