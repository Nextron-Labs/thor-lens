package ingest

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// The receiver manifest and its scan log are the durable state of a receive
// session, and a new receiver must read every manifest an older one wrote. The
// tests in this file pin their keys and values, and the summary the receiver
// derives from them. They compare without regard to key order: the manifest
// and the log are only ever decoded by key, and none of them is hashed.

// goldenScanLogFile is the name of the scan log in the goldens.
const goldenScanLogFile = "manifest-scans-00000000000000aa.jsonl"

// goldenManifestFile is the manifest file (version 2) of goldenManifestFixture,
// indented, and goldenScanLog the lines of its scan log, each indented.
const goldenManifestFile = `{
	"version": 2,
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
	"refused_records": 18,
	"unstored_diagnostics": 19,
	"scan_log": {
		"file": "manifest-scans-00000000000000aa.jsonl",
		"bytes": 1864,
		"base": 17
	},
	"diagnostic_source": {
		"key": "diagnostic",
		"relative_path": "receiver-diagnostics.jsonl",
		"name": "receiver-diagnostics.jsonl",
		"hostname": "HOST-C",
		"scan_id": "scan-c",
		"records": 14,
		"bytes": 96,
		"diagnostics": 15,
		"fallback": true,
		"sample_scan_ids": true
	},
	"unattributed_frames": 20,
	"health_causes": {
		"refused_records": 21
	},
	"health_acknowledgements": [
		{
			"acknowledged_at": "2026-10-01T08:00:57Z",
			"by": "analyst",
			"client": "web",
			"health": "degraded",
			"causes": {
				"unidentified_records": 22
			}
		}
	]
}`

const goldenScanLog = `{
	"key": "host-a\u0000scan-a",
	"source": {
		"key": "host-a\u0000scan-a",
		"relative_path": "sources/HOST-A_scan-a_00aa.jsonl",
		"name": "HOST-A_scan-a_00aa.jsonl",
		"hostname": "HOST-A",
		"scan_id": "scan-a",
		"records": 10,
		"bytes": 4000,
		"diagnostics": 1,
		"fallback": true,
		"sample_scan_ids": true
	},
	"scan": {
		"key": "host-a\u0000scan-a",
		"scan_ref": "scan-00aa",
		"hostname": "HOST-A",
		"scan_id": "scan-a",
		"kind": "thunderstorm_collection",
		"service_hostname": "HOST-S",
		"records": 10,
		"first_received_at": "2026-10-01T08:00:02Z",
		"last_received_at": "2026-10-01T08:00:50Z",
		"startup_observed_at": "2026-10-01T08:00:03Z",
		"startup_time_basis": "thor_startup_record_meta_time",
		"last_module": "Filescan",
		"active_modules": [
			"Autoruns",
			"Filescan"
		],
		"running_modules": [
			"Filescan"
		],
		"finished_modules": [
			"Autoruns"
		],
		"os_family": "windows",
		"os_name": "Windows Server 2025",
		"thor_version": "11.0.0",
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
		"finish_observed": true,
		"completion_marker_count": 2,
		"finish_observed_at": "2026-10-01T08:00:45Z",
		"finish_end_time": "2026-10-01T08:00:44Z",
		"post_finish_records": 8,
		"conflicting_finish": true,
		"first_peer": "192.0.2.10",
		"last_peer": "198.51.100.7",
		"several_peers": true,
		"rejected_frames": 23,
		"footer_started": true
	}
}
{
	"key": "host-b\u0000scan-b",
	"removed": {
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
}`

// goldenManifest is goldenManifestFixture as a version-1 receiver encoded it,
// in one file, indented. The decode test reads it as an existing manifest.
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
			"last_module": "Filescan",
			"active_modules": [
				"Autoruns",
				"Filescan"
			],
			"running_modules": [
				"Filescan"
			],
			"finished_modules": [
				"Autoruns"
			],
			"os_family": "windows",
			"os_name": "Windows Server 2025",
			"thor_version": "11.0.0",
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
	"coverage": "unknown",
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
			"fallback": true,
			"sample_scan_ids": true
		},
		{
			"name": "receiver-diagnostics.jsonl",
			"hostname": "HOST-C",
			"scan_id": "scan-c",
			"records": 14,
			"bytes": 96,
			"diagnostics": 15,
			"fallback": true,
			"sample_scan_ids": true
		}
	],
	"scans": [
		{
			"scan_ref": "scan-00aa",
			"hostname": "HOST-A",
			"scan_id": "scan-a",
			"kind": "thunderstorm_collection",
			"service_hostname": "HOST-S",
			"records": 10,
			"first_received_at": "2026-10-01T08:00:02Z",
			"last_received_at": "2026-10-01T08:00:50Z",
			"startup_observed_at": "2026-10-01T08:00:03Z",
			"startup_time_basis": "thor_startup_record_meta_time",
			"last_module": "Filescan",
			"active_modules": [
				"Autoruns",
				"Filescan"
			],
			"running_modules": [
				"Filescan"
			],
			"finished_modules": [
				"Autoruns"
			],
			"os_family": "windows",
			"os_name": "Windows Server 2025",
			"thor_version": "11.0.0",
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
			"first_peer": "192.0.2.10",
			"last_peer": "198.51.100.7",
			"several_peers": true,
			"rejected_frames": 23,
			"coverage": "unknown",
			"population_eligible": false
		}
	],
	"unattributed_frames": 20,
	"health_causes": {
		"refused_records": 21
	},
	"health_acknowledgements": [
		{
			"acknowledged_at": "2026-10-01T08:00:57Z",
			"by": "analyst",
			"client": "web",
			"health": "degraded",
			"causes": {
				"unidentified_records": 22
			}
		}
	]
}`

// goldenMinimalManifest is a session with one scan that sent only a startup
// record, as a version-1 receiver encoded it: the keys of zero values that it
// leaves out are missing.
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
		RefusedRecords: 18, UnstoredDiagnostics: 19,
		ScanLog: &manifestScanLog{File: goldenScanLogFile, Bytes: 1864, Base: 17},
		Sources: map[string]*manifestSource{key: {
			Key: key, RelativePath: "sources/HOST-A_scan-a_00aa.jsonl", SourceEvidence: timeline.SourceEvidence{
				Name: "HOST-A_scan-a_00aa.jsonl", Hostname: "HOST-A", ScanID: "scan-a",
				Records: 10, Bytes: 4000, Diagnostics: 1, Fallback: true, SampleScanIDs: true,
			},
		}},
		Scans: map[string]*manifestScan{key: {
			Key: key, ScanRef: "scan-00aa",
			ScanEvidence: timeline.ScanEvidence{
				Hostname: "HOST-A", ScanID: "scan-a", Records: 10,
				Kind: timeline.ScanKindThunderstormCollection, ServiceHostname: "HOST-S",
				FirstReceivedAt: goldenTime(2), LastReceivedAt: goldenTime(50),
				StartupObservedAt: goldenTime(3), StartupTimeBasis: ScanTimeBasisTHORStartupRecord,
				LastModule: "Filescan", ActiveModules: []string{"Autoruns", "Filescan"},
				RunningModules: []string{"Filescan"}, FinishedModules: []string{"Autoruns"},
				OSFamily: "windows", OSName: "Windows Server 2025", THORVersion: "11.0.0",
				LastErrorMessage: "lock failed", LastErrorAt: goldenTime(40), LastErrorTimeBasis: ScanTimeBasisTHORRecord,
				Assessments: map[string]int64{"alerts": 2, "warnings": 1}, Messages: map[string]int64{"infos": 4},
				ReportedAssessments: map[string]int64{"alerts": 2, "warnings": 1}, ReportedMessages: map[string]int64{"infos": 5},
				FinishObserved: true, CompletionMarkerCount: 2,
				FinishObservedAt: goldenTime(45), FinishEndTime: goldenTime(44), PostFinishRecords: 8, ConflictingFinish: true,
				FirstPeer: "192.0.2.10", LastPeer: "198.51.100.7", SeveralPeers: true, RejectedFrames: 23,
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
				Records: 14, Bytes: 96, Diagnostics: 15, Fallback: true, SampleScanIDs: true,
			},
		},
		UnattributedFrames: 20, HealthCauses: map[string]int64{"refused_records": 21},
		HealthAcknowledgements: []timeline.IngestionHealthAcknowledgement{{
			AcknowledgedAt: *goldenTime(57), By: "analyst", Client: "web", Health: "degraded",
			Causes: map[string]int64{"unidentified_records": 22},
		}},
	}
}

// goldenMinimalManifestFixture returns what decoding goldenMinimalManifest
// yields: the keys it leaves out decode to zero values.
func goldenMinimalManifestFixture() manifest {
	const key = "host-a\x00scan-a"
	return manifest{
		Version: manifestVersionSingleFile, SessionID: "session-minimal", CaseName: "golden-case",
		Lifecycle: LifecycleOpen, Health: HealthHealthy, Records: 1, Bytes: 300, ScanLog: &manifestScanLog{},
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

// singleFileFixture returns what reading state from a version-1 manifest
// yields: the receiver names no scan log for it until Open upgrades it, and
// the counters of the receiver limits came later, as did the senders, the
// rejected frames, the health causes and what the receiver keeps of a
// Thunderstorm service.
func singleFileFixture(state manifest) manifest {
	state.Version, state.ScanLog = manifestVersionSingleFile, &manifestScanLog{}
	state.RefusedRecords, state.UnstoredDiagnostics = 0, 0
	state.UnattributedFrames, state.HealthCauses, state.HealthAcknowledgements = 0, nil, nil
	scans := make(map[string]*manifestScan, len(state.Scans))
	for key, scan := range state.Scans {
		earlier := cloneManifestScan(scan)
		earlier.FirstPeer, earlier.LastPeer, earlier.SeveralPeers, earlier.RejectedFrames = "", "", false, 0
		earlier.Kind, earlier.ServiceHostname = "", ""
		scans[key] = &earlier
	}
	state.Scans = scans
	sources := make(map[string]*manifestSource, len(state.Sources))
	for key, source := range state.Sources {
		earlier := *source
		earlier.SampleScanIDs = false
		sources[key] = &earlier
	}
	state.Sources = sources
	if state.Diagnostic != nil {
		earlier := *state.Diagnostic
		earlier.SampleScanIDs = false
		state.Diagnostic = &earlier
	}
	return state
}

// singleFileSummary is the summary of a version-1 manifest: summary without
// the keys that came later. Its scan has no kind, so it is the scan of a
// host, whose report totals are compared with its records.
func singleFileSummary(t *testing.T, summary string) string {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal([]byte(summary), &value); err != nil {
		t.Fatal(err)
	}
	value["coverage"] = string(CoverageMismatch)
	for _, scan := range value["scans"].([]any) {
		scan.(map[string]any)["coverage"] = string(CoverageMismatch)
	}
	for _, key := range []string{"unattributed_frames", "health_causes", "health_acknowledgements"} {
		delete(value, key)
	}
	for _, scan := range value["scans"].([]any) {
		for _, key := range []string{"first_peer", "last_peer", "several_peers", "rejected_frames", "kind", "service_hostname"} {
			delete(scan.(map[string]any), key)
		}
	}
	for _, source := range value["sources"].([]any) {
		delete(source.(map[string]any), "sample_scan_ids")
	}
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestManifestEncodingKeepsEveryKeyAndValue(t *testing.T) {
	fixture := goldenManifestFixture()
	requireEveryFieldSet(t, "manifest", reflect.ValueOf(fixture))
	data, err := encodeManifest(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := canonicalJSON(t, data), canonicalJSON(t, []byte(goldenManifestFile)); got != want {
		t.Errorf("manifest encoding\n%s\nwant\n%s", got, want)
	}
	scanLog, err := encodeScanLogEntries(fixture, scanLogKeys(fixture))
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(scanLog)) != fixture.ScanLog.Bytes || string(scanLog) != compactJSONLines(t, goldenScanLog) {
		t.Errorf("scan log encoding (%d bytes)\n%s\nwant (%d bytes)\n%s", len(scanLog), scanLog, fixture.ScanLog.Bytes, goldenScanLog)
	}
}

// compactJSONLines returns the JSON values in text, compact, one per line.
func compactJSONLines(t *testing.T, text string) string {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(text))
	var lines bytes.Buffer
	for decoder.More() {
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			t.Fatal(err)
		}
		if err := json.Compact(&lines, value); err != nil {
			t.Fatal(err)
		}
		lines.WriteByte('\n')
	}
	return lines.String()
}

// TestExistingManifestsDecodeToTheSameState reads manifests in the encodings of
// the receivers that wrote the goldens through every reader of a manifest:
// Open, the committed checkpoint and ReadSessionIdentity. Open upgrades a
// version-1 manifest; what it saves reads back as the same state.
func TestExistingManifestsDecodeToTheSameState(t *testing.T) {
	for _, test := range []struct {
		name    string
		files   map[string]string
		summary string
		want    manifest
	}{
		{"every field set", map[string]string{manifestFileName: goldenManifestFile, goldenScanLogFile: compactJSONLines(t, goldenScanLog)},
			goldenManifestSummary, goldenManifestFixture()},
		{"version 1, every field set", map[string]string{manifestFileName: goldenManifest},
			singleFileSummary(t, goldenManifestSummary), singleFileFixture(goldenManifestFixture())},
		{"version 1, zero values left out", map[string]string{manifestFileName: goldenMinimalManifest},
			goldenMinimalManifestSummary, goldenMinimalManifestFixture()},
	} {
		t.Run(test.name, func(t *testing.T) {
			sessionDir := t.TempDir()
			for name, content := range test.files {
				if err := os.WriteFile(filepath.Join(sessionDir, name), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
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
			upgraded := test.want
			upgraded.Version, upgraded.ScanLog = manifestVersion, loaded.ScanLog
			if !reflect.DeepEqual(loaded, upgraded) || !validScanLogName(loaded.ScanLog.File) {
				t.Errorf("loaded manifest = %#v\nwant %#v", loaded, upgraded)
			}
			reread, err := readCommittedManifest(sessionDir, test.want.CaseName)
			if err != nil || !reflect.DeepEqual(reread, loaded) {
				t.Errorf("manifest read after Open = %#v, %v\nwant %#v", reread, err, loaded)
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
