package ingest

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// The receiver manifest is the durable state of a receive session, and a new
// receiver must read every manifest an older one wrote. The tests in this file
// pin its keys and values, and the summary the receiver derives from it. They
// compare without regard to key order: the manifest is only ever decoded by
// key, and neither it nor the summary is hashed.

// goldenManifest is goldenManifestFixture as the receiver encoded it when this
// test was written, indented. The decode test reads it as an existing manifest.
const goldenManifest = `{
	"version": 1,
	"session_id": "session-golden",
	"case_name": "golden-case",
	"auto_managed": true,
	"connections_accepted": 3,
	"denied_connections": 4,
	"transport_errors": 5,
	"lifecycle": "finalization_failed",
	"health": "degraded",
	"records": 11,
	"bytes": 4096,
	"rejected": 6,
	"diagnostics": 7,
	"first_received_at": "2026-10-01T08:00:01Z",
	"last_received_at": "2026-10-01T08:00:59Z",
	"finalized_at": "2026-10-01T08:00:58Z",
	"allow_partial": true,
	"error": "finalization did not complete and must be retried",
	"sources": {
		"host-a\u0000scan-a": {
			"key": "host-a\u0000scan-a",
			"name": "HOST-A_scan-a_00aa.jsonl",
			"relative_path": "sources/HOST-A_scan-a_00aa.jsonl",
			"hostname": "HOST-A",
			"scan_id": "scan-a",
			"records": 10,
			"bytes": 4000,
			"diagnostics": 1,
			"fallback": true
		}
	},
	"scans": {
		"host-a\u0000scan-a": {
			"key": "host-a\u0000scan-a",
			"scan_ref": "scan-00aa",
			"hostname": "HOST-A",
			"scan_id": "scan-a",
			"records": 10,
			"first_received_at": "2026-10-01T08:00:02Z",
			"last_received_at": "2026-10-01T08:00:50Z",
			"startup_observed_at": "2026-10-01T08:00:03Z",
			"startup_time_basis": "thor_startup_record_meta_time",
			"last_error_message": "lock failed",
			"last_error_at": "2026-10-01T08:00:40Z",
			"last_error_time_basis": "thor_record_meta_time",
			"assessments": {
				"alerts": 2,
				"warnings": 1
			},
			"messages": {
				"infos": 4
			},
			"reported_assessments": {
				"alerts": 2,
				"warnings": 1
			},
			"reported_messages": {
				"infos": 5
			},
			"footer_started": true,
			"finish_observed": true,
			"completion_marker_count": 2,
			"finish_observed_at": "2026-10-01T08:00:45Z",
			"finish_end_time": "2026-10-01T08:00:44Z",
			"post_finish_records": 8,
			"conflicting_finish": true
		}
	},
	"removed_scans": {
		"host-b\u0000scan-b": {
			"key": "host-b\u0000scan-b",
			"scan_ref": "scan-00bb",
			"hostname": "HOST-B",
			"scan_id": "scan-b",
			"records": 12,
			"bytes": 900,
			"first_received_at": "2026-10-01T08:00:05Z",
			"last_received_at": "2026-10-01T08:00:09Z",
			"removed_at": "2026-10-01T08:00:30Z",
			"source_name": "HOST-B_scan-b_00bb.jsonl",
			"source_relative_path": "sources/HOST-B_scan-b_00bb.jsonl",
			"source_discarded": true,
			"ignored_records": 13,
			"last_ignored_at": "2026-10-01T08:00:31Z"
		}
	},
	"diagnostic_source": {
		"key": "diagnostic",
		"name": "receiver-diagnostics.jsonl",
		"relative_path": "receiver-diagnostics.jsonl",
		"hostname": "HOST-C",
		"scan_id": "scan-c",
		"records": 14,
		"bytes": 96,
		"diagnostics": 15,
		"fallback": true
	}
}`

// goldenManifestSummary is the summary the receiver derives from goldenManifest.
const goldenManifestSummary = `{
	"session_id": "session-golden",
	"case_name": "golden-case",
	"sessions": 1,
	"connections_accepted": 3,
	"denied_connections": 4,
	"transport_errors": 5,
	"lifecycle": "finalization_failed",
	"health": "degraded",
	"completeness": "partial_unknown",
	"coverage": "count_mismatch",
	"records": 11,
	"bytes": 4096,
	"rejected": 6,
	"diagnostics": 7,
	"identified_scans": 1,
	"reported_complete_scans": 1,
	"population_eligible_scans": 0,
	"unidentified_records": 0,
	"first_received_at": "2026-10-01T08:00:01Z",
	"last_received_at": "2026-10-01T08:00:59Z",
	"finalized_at": "2026-10-01T08:00:58Z",
	"allow_partial": true,
	"sources": [
		{
			"name": "HOST-A_scan-a_00aa.jsonl",
			"hostname": "HOST-A",
			"scan_id": "scan-a",
			"records": 10,
			"bytes": 4000,
			"diagnostics": 1,
			"fallback": true
		},
		{
			"name": "receiver-diagnostics.jsonl",
			"hostname": "HOST-C",
			"scan_id": "scan-c",
			"records": 14,
			"bytes": 96,
			"diagnostics": 15,
			"fallback": true
		}
	],
	"scans": [
		{
			"scan_ref": "scan-00aa",
			"hostname": "HOST-A",
			"scan_id": "scan-a",
			"records": 10,
			"first_received_at": "2026-10-01T08:00:02Z",
			"last_received_at": "2026-10-01T08:00:50Z",
			"startup_observed_at": "2026-10-01T08:00:03Z",
			"startup_time_basis": "thor_startup_record_meta_time",
			"last_error_message": "lock failed",
			"last_error_at": "2026-10-01T08:00:40Z",
			"last_error_time_basis": "thor_record_meta_time",
			"connected": false,
			"active_connections": 0,
			"assessments": {
				"alerts": 2,
				"warnings": 1
			},
			"messages": {
				"infos": 4
			},
			"reported_assessments": {
				"alerts": 2,
				"warnings": 1
			},
			"reported_messages": {
				"infos": 5
			},
			"finish_observed": true,
			"completion_marker_count": 2,
			"finish_observed_at": "2026-10-01T08:00:45Z",
			"finish_end_time": "2026-10-01T08:00:44Z",
			"post_finish_records": 8,
			"conflicting_finish": true,
			"coverage": "count_mismatch",
			"population_eligible": false
		}
	]
}`

// goldenMinimalManifest is a session with one scan that sent only a startup
// record, as the receiver encoded it when this test was written: the keys of
// zero values that it leaves out are missing.
const goldenMinimalManifest = `{
	"version": 1,
	"session_id": "session-minimal",
	"case_name": "golden-case",
	"connections_accepted": 0,
	"denied_connections": 0,
	"transport_errors": 0,
	"lifecycle": "open",
	"health": "healthy",
	"records": 1,
	"bytes": 300,
	"rejected": 0,
	"diagnostics": 0,
	"first_received_at": "2026-10-01T08:00:01Z",
	"last_received_at": "2026-10-01T08:00:01Z",
	"allow_partial": false,
	"sources": {
		"host-a\u0000scan-a": {
			"key": "host-a\u0000scan-a",
			"name": "HOST-A_scan-a_00aa.jsonl",
			"relative_path": "sources/HOST-A_scan-a_00aa.jsonl",
			"hostname": "HOST-A",
			"scan_id": "scan-a",
			"records": 1,
			"bytes": 300
		}
	},
	"scans": {
		"host-a\u0000scan-a": {
			"key": "host-a\u0000scan-a",
			"scan_ref": "scan-00aa",
			"hostname": "HOST-A",
			"scan_id": "scan-a",
			"records": 1,
			"first_received_at": "2026-10-01T08:00:01Z",
			"last_received_at": "2026-10-01T08:00:01Z",
			"startup_observed_at": "2026-10-01T08:00:01Z",
			"startup_time_basis": "thor_startup_record_meta_time",
			"finish_observed": false
		}
	}
}`

// goldenMinimalManifestSummary is the summary derived from goldenMinimalManifest.
const goldenMinimalManifestSummary = `{
	"session_id": "session-minimal",
	"case_name": "golden-case",
	"sessions": 1,
	"connections_accepted": 0,
	"denied_connections": 0,
	"transport_errors": 0,
	"lifecycle": "open",
	"health": "healthy",
	"completeness": "partial_unknown",
	"coverage": "unknown",
	"records": 1,
	"bytes": 300,
	"rejected": 0,
	"diagnostics": 0,
	"identified_scans": 1,
	"reported_complete_scans": 0,
	"population_eligible_scans": 0,
	"unidentified_records": 0,
	"first_received_at": "2026-10-01T08:00:01Z",
	"last_received_at": "2026-10-01T08:00:01Z",
	"allow_partial": false,
	"sources": [
		{
			"name": "HOST-A_scan-a_00aa.jsonl",
			"hostname": "HOST-A",
			"scan_id": "scan-a",
			"records": 1,
			"bytes": 300
		}
	],
	"scans": [
		{
			"scan_ref": "scan-00aa",
			"hostname": "HOST-A",
			"scan_id": "scan-a",
			"records": 1,
			"first_received_at": "2026-10-01T08:00:01Z",
			"last_received_at": "2026-10-01T08:00:01Z",
			"startup_observed_at": "2026-10-01T08:00:01Z",
			"startup_time_basis": "thor_startup_record_meta_time",
			"connected": false,
			"active_connections": 0,
			"finish_observed": false,
			"completion_marker_count": 0,
			"coverage": "unknown",
			"population_eligible": false
		}
	]
}`

func goldenTime(second int) *time.Time {
	value := time.Date(2026, 10, 1, 8, 0, second, 0, time.UTC)
	return &value
}

// goldenManifestFixture returns a manifest with every field set, each to a
// value that no other field of its type has.
func goldenManifestFixture() manifest {
	const key = "host-a\x00scan-a"
	const removedKey = "host-b\x00scan-b"
	return manifest{
		Version: manifestVersion, SessionID: "session-golden", CaseName: "golden-case", AutoManaged: true,
		ConnectionsAccepted: 3, DeniedConnections: 4, TransportErrors: 5,
		Lifecycle: LifecycleFinalizationFailed, Health: HealthDegraded,
		Records: 11, Bytes: 4096, Rejected: 6, Diagnostics: 7,
		FirstReceivedAt: goldenTime(1), LastReceivedAt: goldenTime(59), FinalizedAt: goldenTime(58),
		AllowPartial: true, Error: "finalization did not complete and must be retried",
		Sources: map[string]*manifestSource{key: {
			Key: key, RelativePath: "sources/HOST-A_scan-a_00aa.jsonl", SourceEvidence: timeline.SourceEvidence{
				Name: "HOST-A_scan-a_00aa.jsonl", Hostname: "HOST-A", ScanID: "scan-a",
				Records: 10, Bytes: 4000, Diagnostics: 1, Fallback: true,
			},
		}},
		Scans: map[string]*manifestScan{key: {
			Key: key, ScanRef: "scan-00aa",
			ScanEvidence: timeline.ScanEvidence{
				Hostname: "HOST-A", ScanID: "scan-a", Records: 10,
				FirstReceivedAt: goldenTime(2), LastReceivedAt: goldenTime(50),
				StartupObservedAt: goldenTime(3), StartupTimeBasis: ScanTimeBasisTHORStartupRecord,
				LastErrorMessage: "lock failed", LastErrorAt: goldenTime(40), LastErrorTimeBasis: ScanTimeBasisTHORRecord,
				Assessments: map[string]int64{"alerts": 2, "warnings": 1}, Messages: map[string]int64{"infos": 4},
				ReportedAssessments: map[string]int64{"alerts": 2, "warnings": 1}, ReportedMessages: map[string]int64{"infos": 5},
				FinishObserved: true, CompletionMarkerCount: 2,
				FinishObservedAt: goldenTime(45), FinishEndTime: goldenTime(44), PostFinishRecords: 8, ConflictingFinish: true,
			},
			FooterStarted: true,
		}},
		RemovedScans: map[string]*manifestRemovedScan{removedKey: {
			Key: removedKey, ScanRef: "scan-00bb", Hostname: "HOST-B", ScanID: "scan-b", Records: 12, Bytes: 900,
			FirstReceivedAt: goldenTime(5), LastReceivedAt: goldenTime(9), RemovedAt: goldenTime(30),
			SourceName: "HOST-B_scan-b_00bb.jsonl", SourceRelativePath: "sources/HOST-B_scan-b_00bb.jsonl",
			SourceDiscarded: true, IgnoredRecords: 13, LastIgnoredAt: goldenTime(31),
		}},
		Diagnostic: &manifestSource{
			Key: "diagnostic", RelativePath: diagnosticFileName, SourceEvidence: timeline.SourceEvidence{
				Name: diagnosticFileName, Hostname: "HOST-C", ScanID: "scan-c",
				Records: 14, Bytes: 96, Diagnostics: 15, Fallback: true,
			},
		},
	}
}

// goldenMinimalManifestFixture returns what decoding goldenMinimalManifest
// yields: the keys it leaves out decode to zero values.
func goldenMinimalManifestFixture() manifest {
	const key = "host-a\x00scan-a"
	return manifest{
		Version: manifestVersion, SessionID: "session-minimal", CaseName: "golden-case",
		Lifecycle: LifecycleOpen, Health: HealthHealthy, Records: 1, Bytes: 300,
		FirstReceivedAt: goldenTime(1), LastReceivedAt: goldenTime(1),
		Sources: map[string]*manifestSource{key: {
			Key: key, RelativePath: "sources/HOST-A_scan-a_00aa.jsonl", SourceEvidence: timeline.SourceEvidence{
				Name: "HOST-A_scan-a_00aa.jsonl", Hostname: "HOST-A", ScanID: "scan-a", Records: 1, Bytes: 300,
			},
		}},
		Scans: map[string]*manifestScan{key: {
			Key: key, ScanRef: "scan-00aa",
			ScanEvidence: timeline.ScanEvidence{
				Hostname: "HOST-A", ScanID: "scan-a", Records: 1,
				FirstReceivedAt: goldenTime(1), LastReceivedAt: goldenTime(1),
				StartupObservedAt: goldenTime(1), StartupTimeBasis: ScanTimeBasisTHORStartupRecord,
			},
		}},
		RemovedScans: map[string]*manifestRemovedScan{},
	}
}

func TestManifestEncodingKeepsEveryKeyAndValue(t *testing.T) {
	fixture := goldenManifestFixture()
	requireEveryFieldSet(t, "manifest", reflect.ValueOf(fixture))
	data, err := encodeManifest(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := canonicalJSON(t, data), canonicalJSON(t, []byte(goldenManifest)); got != want {
		t.Errorf("manifest encoding\n%s\nwant\n%s", got, want)
	}
}

// TestExistingManifestsDecodeToTheSameState reads manifests in the encoding of
// the receiver that wrote the goldens through every reader of a manifest: Open,
// the committed checkpoint and ReadSessionIdentity.
func TestExistingManifestsDecodeToTheSameState(t *testing.T) {
	for _, test := range []struct {
		name, manifest, summary string
		want                    manifest
	}{
		{"every field set", goldenManifest, goldenManifestSummary, goldenManifestFixture()},
		{"zero values left out", goldenMinimalManifest, goldenMinimalManifestSummary, goldenMinimalManifestFixture()},
	} {
		t.Run(test.name, func(t *testing.T) {
			sessionDir := t.TempDir()
			path := filepath.Join(sessionDir, manifestFileName)
			if err := os.WriteFile(path, []byte(test.manifest), 0o600); err != nil {
				t.Fatal(err)
			}
			committed, err := readCommittedManifest(sessionDir, test.want.CaseName)
			if err != nil {
				t.Fatalf("read committed manifest: %v", err)
			}
			if !reflect.DeepEqual(committed, test.want) {
				t.Errorf("committed manifest = %#v\nwant %#v", committed, test.want)
			}
			identity, err := ReadSessionIdentity(sessionDir, test.want.CaseName)
			wantIdentity := SessionIdentity{SessionID: test.want.SessionID, AutoManaged: test.want.AutoManaged, Lifecycle: test.want.Lifecycle}
			if err != nil || identity != wantIdentity {
				t.Errorf("session identity = %#v, %v; want %#v", identity, err, wantIdentity)
			}
			summary, err := json.Marshal(summaryFromManifest(committed, committed.DeniedConnections, committed.TransportErrors))
			if err != nil {
				t.Fatal(err)
			}
			if got, want := canonicalJSON(t, summary), canonicalJSON(t, []byte(test.summary)); got != want {
				t.Errorf("summary\n%s\nwant\n%s", got, want)
			}

			loaded, created, err := loadOrCreateManifest(sessionDir, test.want.CaseName, test.want.AutoManaged)
			if err != nil || created {
				t.Fatalf("load manifest: created=%v err=%v", created, err)
			}
			if !reflect.DeepEqual(loaded, test.want) {
				t.Errorf("loaded manifest = %#v\nwant %#v", loaded, test.want)
			}
		})
	}
}

// TestReceiverCopiesScanTimesInUTC moves every time of the golden manifest to
// another zone. The receiver writes only UTC times, but it converts a time it
// reads in another zone: the summary is still the golden one, and the copy of
// a scan that a removal keeps for its restore holds the same UTC times.
func TestReceiverCopiesScanTimesInUTC(t *testing.T) {
	const key = "host-a\x00scan-a"
	state := goldenManifestFixture()
	moveTimesToZone(reflect.ValueOf(&state).Elem(), time.FixedZone("", 2*60*60))
	summary, err := json.Marshal(summaryFromManifest(state, state.DeniedConnections, state.TransportErrors))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := canonicalJSON(t, summary), canonicalJSON(t, []byte(goldenManifestSummary)); got != want {
		t.Errorf("summary\n%s\nwant\n%s", got, want)
	}
	restore, err := json.Marshal(cloneManifestScan(state.Scans[key]))
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(goldenManifestFixture().Scans[key])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(restore, want) {
		t.Errorf("restore copy = %s, want %s", restore, want)
	}
}

// moveTimesToZone replaces every time that value reaches through a pointer
// with the same instant in zone.
func moveTimesToZone(value reflect.Value, zone *time.Location) {
	switch value.Kind() {
	case reflect.Pointer:
		if value.IsNil() {
			return
		}
		if moment, ok := value.Interface().(*time.Time); ok {
			moved := moment.In(zone)
			value.Set(reflect.ValueOf(&moved))
			return
		}
		moveTimesToZone(value.Elem(), zone)
	case reflect.Struct:
		for index := range value.NumField() {
			if value.Type().Field(index).IsExported() {
				moveTimesToZone(value.Field(index), zone)
			}
		}
	case reflect.Slice:
		for index := range value.Len() {
			moveTimesToZone(value.Index(index), zone)
		}
	case reflect.Map:
		for _, key := range value.MapKeys() {
			moveTimesToZone(value.MapIndex(key), zone)
		}
	}
}

// canonicalJSON re-encodes data with sorted keys, so that two encodings are
// equal when they hold the same keys and values in any order.
func canonicalJSON(t *testing.T, data []byte) string {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatalf("decode %s: %v", data, err)
	}
	canonical, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(canonical)
}

// requireEveryFieldSet fails unless every exported field reachable from value,
// apart from those JSON leaves out, holds a value that is not zero, so that a
// golden of value has every key.
func requireEveryFieldSet(t *testing.T, path string, value reflect.Value) {
	t.Helper()
	switch value.Kind() {
	case reflect.Pointer:
		if value.IsNil() {
			t.Errorf("%s is nil", path)
			return
		}
		requireEveryFieldSet(t, path, value.Elem())
	case reflect.Struct:
		if value.Type() == reflect.TypeFor[time.Time]() {
			if value.IsZero() {
				t.Errorf("%s is zero", path)
			}
			return
		}
		for index := range value.NumField() {
			field := value.Type().Field(index)
			if field.IsExported() && field.Tag.Get("json") != "-" {
				requireEveryFieldSet(t, path+"."+field.Name, value.Field(index))
			}
		}
	case reflect.Slice, reflect.Map:
		if value.Len() == 0 {
			t.Errorf("%s is empty", path)
			return
		}
		if value.Kind() == reflect.Slice {
			for index := range value.Len() {
				requireEveryFieldSet(t, path, value.Index(index))
			}
			return
		}
		for _, key := range value.MapKeys() {
			requireEveryFieldSet(t, path, value.MapIndex(key))
		}
	default:
		if value.IsZero() {
			t.Errorf("%s is zero", path)
		}
	}
}
