package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// The tests in this file pin what the server makes of a receiver snapshot:
// the /api/ingest answer, compared without regard to key order because clients
// decode it by key, and the ingestion metadata of the case, compared byte for
// byte because live batch IDs are SHA-256 digests of its encoding and recovery
// verifies them again.

// goldenIngestionState is the /api/ingest answer for goldenIngestionSnapshot.
const goldenIngestionState = `{
	"enabled": true,
	"accepting": true,
	"case_automatic": true,
	"session_resumed": true,
	"case_name": "incoming",
	"transport": "tls",
	"listen_address": "127.0.0.1:9443",
	"sender_address": "lens.example.org:9443",
	"display_address": "tls://lens.example.org:9443",
	"allowed_sender_cidrs": [
		"192.168.178.0/24"
	],
	"log_timezone": "Europe/Berlin",
	"max_connections": 37,
	"session": {
		"session_id": "session-golden",
		"case_name": "incoming",
		"sessions": 1,
		"connections_accepted": 3,
		"denied_connections": 4,
		"transport_errors": 5,
		"lifecycle": "open",
		"health": "degraded",
		"completeness": "partial_unknown",
		"coverage": "count_mismatch",
		"records": 21,
		"bytes": 4400,
		"rejected": 6,
		"diagnostics": 7,
		"identified_scans": 2,
		"reported_complete_scans": 8,
		"population_eligible_scans": 9,
		"unidentified_records": 10,
		"first_received_at": "2026-10-01T09:00:01Z",
		"last_received_at": "2026-10-01T09:00:59Z",
		"finalized_at": "2026-10-01T09:00:58Z",
		"allow_partial": true,
		"sources": [
			{
				"name": "HOST-A_scan-a_00aa.jsonl",
				"hostname": "HOST-A",
				"scan_id": "scan-a",
				"records": 20,
				"bytes": 4000,
				"diagnostics": 11,
				"fallback": true,
				"sample_scan_ids": true
			},
			{
				"name": "HOST-B_scan-b_00bb.jsonl",
				"hostname": "HOST-B",
				"scan_id": "scan-b",
				"records": 1,
				"bytes": 400
			}
		],
		"scans": [
			{
				"scan_ref": "scan-00aa",
				"hostname": "HOST-A",
				"scan_id": "scan-a",
				"kind": "thunderstorm_collection",
				"service_hostname": "HOST-S",
				"records": 20,
				"first_received_at": "2026-10-01T09:00:02Z",
				"last_received_at": "2026-10-01T09:00:50Z",
				"startup_observed_at": "2026-10-01T09:00:03Z",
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
				"last_error_at": "2026-10-01T09:00:40Z",
				"last_error_time_basis": "thor_record_meta_time",
				"connected": true,
				"active_connections": 12,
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
				"completion_marker_count": 13,
				"finish_observed_at": "2026-10-01T09:00:45Z",
				"finish_end_time": "2026-10-01T09:00:44Z",
				"post_finish_records": 14,
				"conflicting_finish": true,
				"first_peer": "192.0.2.10",
				"last_peer": "198.51.100.7",
				"several_peers": true,
				"rejected_frames": 26,
				"coverage": "count_mismatch",
				"population_eligible": true
			},
			{
				"scan_ref": "scan-00bb",
				"hostname": "HOST-B",
				"scan_id": "scan-b",
				"records": 0,
				"connected": false,
				"active_connections": 0,
				"finish_observed": false,
				"completion_marker_count": 0,
				"coverage": "unknown",
				"population_eligible": false
			}
		],
		"unattributed_frames": 27,
		"health_causes": {
			"refused_records": 28
		},
		"health_acknowledgements": [
			{
				"acknowledged_at": "2026-10-01T09:00:57Z",
				"by": "analyst",
				"client": "web",
				"health": "degraded",
				"causes": {
					"unidentified_records": 29
				}
			}
		],
		"transport": "receiving",
		"listen_address": "127.0.0.1:9443",
		"active_connections": 15,
		"error": "a sender sent an oversized frame",
		"source_limit_refusals": 26,
		"idle_connections": 27,
		"receipt_stopped": true,
		"limits": {
			"max_scans": 18,
			"max_scans_per_connection": 19,
			"max_diagnostic_bytes": 20,
			"max_session_bytes": 22,
			"min_free_bytes": 23,
			"refused_records": 24,
			"unstored_diagnostics": 25,
			"paused": true,
			"pause_reason": "the disk of the cases directory is full"
		},
		"case_available": true,
		"data_revision": 16,
		"materialized_records": 17,
		"projection_status": "degraded",
		"projection_error": "projection failed once",
		"projection_failures": 18,
		"projection_retry_at": "2026-10-01T09:01:00Z"
	}
}`

// goldenIngestionMeta is the case ingestion metadata of goldenIngestionSnapshot.
const goldenIngestionMeta = `{
	"network_received": true,
	"transport": "tls",
	"session_id": "session-golden",
	"sessions": 1,
	"connections_accepted": 3,
	"denied_connections": 4,
	"transport_errors": 5,
	"lifecycle": "open",
	"health": "degraded",
	"completeness": "partial_unknown",
	"coverage": "count_mismatch",
	"records": 21,
	"bytes": 4400,
	"rejected": 6,
	"diagnostics": 7,
	"identified_scans": 2,
	"reported_complete_scans": 8,
	"population_eligible_scans": 1,
	"unidentified_records": 10,
	"first_received_at": "2026-10-01T09:00:01Z",
	"last_received_at": "2026-10-01T09:00:59Z",
	"finalization": {
		"status": "open",
		"finalized_at": "2026-10-01T09:00:58Z",
		"allow_partial": true
	},
	"sources": [
		{
			"name": "HOST-A_scan-a_00aa.jsonl",
			"hostname": "HOST-A",
			"scan_id": "scan-a",
			"records": 20,
			"bytes": 4000,
			"diagnostics": 11,
			"fallback": true,
			"sample_scan_ids": true
		},
		{
			"name": "HOST-B_scan-b_00bb.jsonl",
			"hostname": "HOST-B",
			"scan_id": "scan-b",
			"records": 1,
			"bytes": 400
		}
	],
	"scans": [
		{
			"scan_ref": "scan-00aa",
			"hostname": "HOST-A",
			"scan_id": "scan-a",
			"kind": "thunderstorm_collection",
			"service_hostname": "HOST-S",
			"records": 20,
			"first_received_at": "2026-10-01T09:00:02Z",
			"last_received_at": "2026-10-01T09:00:50Z",
			"startup_observed_at": "2026-10-01T09:00:03Z",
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
			"last_error_at": "2026-10-01T09:00:40Z",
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
			"completion_marker_count": 13,
			"finish_observed_at": "2026-10-01T09:00:45Z",
			"finish_end_time": "2026-10-01T09:00:44Z",
			"post_finish_records": 14,
			"conflicting_finish": true,
			"first_peer": "192.0.2.10",
			"last_peer": "198.51.100.7",
			"several_peers": true,
			"rejected_frames": 26,
			"coverage": "count_mismatch",
			"population_eligible": true
		},
		{
			"scan_ref": "scan-00bb",
			"hostname": "HOST-B",
			"scan_id": "scan-b",
			"records": 0,
			"finish_observed": false,
			"completion_marker_count": 0,
			"coverage": "unknown",
			"population_eligible": false
		}
	],
	"unattributed_frames": 27,
	"health_causes": {
		"refused_records": 28
	},
	"health_acknowledgements": [
		{
			"acknowledged_at": "2026-10-01T09:00:57Z",
			"by": "analyst",
			"client": "web",
			"health": "degraded",
			"causes": {
				"unidentified_records": 29
			}
		}
	]
}`

func goldenIngestionTime(second int) *time.Time {
	value := time.Date(2026, 10, 1, 9, 0, second, 0, time.UTC)
	return &value
}

// goldenIngestionSnapshot returns a receiver snapshot whose first source and
// scan have every field set, each to a value that no other field of its type
// has, and whose second source and scan have only their identity.
func goldenIngestionSnapshot() ingest.Snapshot {
	return ingest.Snapshot{
		Summary: ingest.Summary{
			SessionID: "session-golden", CaseName: "incoming", Sessions: 1,
			ConnectionsAccepted: 3, DeniedConnections: 4, TransportErrors: 5,
			Lifecycle: ingest.LifecycleOpen, Health: ingest.HealthDegraded,
			Completeness: ingest.CompletenessPartialUnknown, Coverage: ingest.CoverageMismatch,
			Records: 21, Bytes: 4400, Rejected: 6, Diagnostics: 7,
			IdentifiedScans: 2, ReportedCompleteScans: 8, PopulationEligibleScans: 9, UnidentifiedRecords: 10,
			FirstReceivedAt: goldenIngestionTime(1), LastReceivedAt: goldenIngestionTime(59),
			FinalizedAt: goldenIngestionTime(58), AllowPartial: true,
			Sources: []ingest.SourceSummary{
				{SourceEvidence: timeline.SourceEvidence{
					Name: "HOST-A_scan-a_00aa.jsonl", Hostname: "HOST-A", ScanID: "scan-a",
					Records: 20, Bytes: 4000, Diagnostics: 11, Fallback: true, SampleScanIDs: true,
				}},
				{SourceEvidence: timeline.SourceEvidence{
					Name: "HOST-B_scan-b_00bb.jsonl", Hostname: "HOST-B", ScanID: "scan-b", Records: 1, Bytes: 400,
				}},
			},
			Scans: []ingest.ScanSummary{
				{
					ScanRef: "scan-00aa",
					ScanEvidence: timeline.ScanEvidence{
						Hostname: "HOST-A", ScanID: "scan-a", Records: 20,
						Kind: timeline.ScanKindThunderstormCollection, ServiceHostname: "HOST-S",
						FirstReceivedAt: goldenIngestionTime(2), LastReceivedAt: goldenIngestionTime(50),
						StartupObservedAt: goldenIngestionTime(3), StartupTimeBasis: ingest.ScanTimeBasisTHORStartupRecord,
						LastModule: "Filescan", ActiveModules: []string{"Autoruns", "Filescan"},
						RunningModules: []string{"Filescan"}, FinishedModules: []string{"Autoruns"},
						OSFamily: "windows", OSName: "Windows Server 2025", THORVersion: "11.0.0",
						LastErrorMessage: "lock failed", LastErrorAt: goldenIngestionTime(40),
						LastErrorTimeBasis: ingest.ScanTimeBasisTHORRecord,
						Assessments:        map[string]int64{"alerts": 2, "warnings": 1}, Messages: map[string]int64{"infos": 4},
						ReportedAssessments: map[string]int64{"alerts": 2, "warnings": 1},
						ReportedMessages:    map[string]int64{"infos": 5},
						FinishObserved:      true, CompletionMarkerCount: 13,
						FinishObservedAt: goldenIngestionTime(45), FinishEndTime: goldenIngestionTime(44),
						PostFinishRecords: 14, ConflictingFinish: true,
						FirstPeer: "192.0.2.10", LastPeer: "198.51.100.7", SeveralPeers: true, RejectedFrames: 26,
					},
					Connected: true, ActiveConnections: 12,
					Coverage:           ingest.CoverageMismatch,
					PopulationEligible: true,
				},
				{
					ScanRef: "scan-00bb",
					ScanEvidence: timeline.ScanEvidence{
						Hostname: "HOST-B", ScanID: "scan-b",
					},
					Coverage: ingest.CoverageUnknown,
				},
			},
			UnattributedFrames: 27, HealthCauses: map[string]int64{"refused_records": 28},
			HealthAcknowledgements: []timeline.IngestionHealthAcknowledgement{{
				AcknowledgedAt: *goldenIngestionTime(57), By: "analyst", Client: "web", Health: "degraded",
				Causes: map[string]int64{"unidentified_records": 29},
			}},
		},
		Transport: ingest.TransportReceiving, ListenAddress: "127.0.0.1:9443", ActiveConnections: 15,
		Error: "a sender sent an oversized frame", AutoManaged: true, Resumed: true,
		SourceLimitRefusals: 26, IdleConnections: 27, ReceiptStopped: true,
		Limits: ingest.Limits{
			MaxScans: 18, MaxScansPerConnection: 19, MaxDiagnosticBytes: 20, MaxSessionBytes: 22, MinFreeBytes: 23,
			RefusedRecords: 24, UnstoredDiagnostics: 25, Paused: true, PauseReason: "the disk of the cases directory is full",
		},
	}
}

// newGoldenIngestionHost serves /api/ingest for goldenIngestionSnapshot with
// every field of the answer set.
func newGoldenIngestionHost(t *testing.T) http.Handler {
	t.Helper()
	host, handler := newSetupTestHost(t)
	host.cfg.IngestAllowCIDRs = []string{"192.168.178.0/24"}
	host.cfg.IngestLogTimezone = "Europe/Berlin"
	host.cfg.IngestMaxConnections = 37
	host.ingestion = &ingestionService{
		receiver: &stubNetworkIngestionReceiver{snapshot: goldenIngestionSnapshot()}, host: host,
		caseName: "incoming", listenAddress: "127.0.0.1:9443", senderAddress: "lens.example.org:9443", transport: "tls",
		liveSnapshot:     importer.LiveSnapshot{Materialized: true, Revision: 16, ProjectedRecords: 17},
		projectionStatus: "degraded", projectionError: "projection failed once",
		projectionFailures: 18, projectionRetryAt: *goldenIngestionTime(60),
	}
	return handler
}

func TestIngestionStateGolden(t *testing.T) {
	snapshot := goldenIngestionSnapshot()
	snapshot.Sources, snapshot.Scans = snapshot.Sources[:1], snapshot.Scans[:1]
	requireEveryFieldSet(t, "snapshot", reflect.ValueOf(snapshot))

	response := serveSetupRequest(newGoldenIngestionHost(t), httptest.NewRequest(http.MethodGet, "/api/ingest", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET /api/ingest status = %d: %s", response.Code, response.Body.String())
	}
	var state ingestionServiceDTO
	decodeSetupResponse(t, response, &state)
	state.Session.Sources, state.Session.Scans = state.Session.Sources[:1], state.Session.Scans[:1]
	requireEveryFieldSet(t, "state", reflect.ValueOf(state))
	if got, want := canonicalJSON(t, response.Body.Bytes()), canonicalJSON(t, []byte(goldenIngestionState)); got != want {
		t.Errorf("GET /api/ingest\n%s\nwant\n%s", got, want)
	}
}

func TestIngestionMetaGolden(t *testing.T) {
	summary := goldenIngestionSnapshot().Summary
	meta := ingestionMetaFromSummary(summary, true)
	encoded, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(encoded), compactGolden(t, goldenIngestionMeta); got != want {
		t.Errorf("ingestion metadata\n%s\nwant\n%s", got, want)
	}
	if shared := sharedMemory(summary, meta); len(shared) > 0 {
		t.Errorf("the metadata shares memory with the summary: %v", shared)
	}

	clone := timeline.CloneIngestionMeta(meta)
	if cloned, err := json.Marshal(clone); err != nil || !bytes.Equal(cloned, encoded) {
		t.Errorf("clone = %s, %v; want %s", cloned, err, encoded)
	}
	if shared := sharedMemory(meta, clone); len(shared) > 0 {
		t.Errorf("the clone shares memory with the metadata: %v", shared)
	}
}

// TestIngestionMetaHoldsUTCTimes moves every time of the golden summary to
// another zone: the case metadata still holds the golden UTC times.
func TestIngestionMetaHoldsUTCTimes(t *testing.T) {
	summary := goldenIngestionSnapshot().Summary
	moveTimesToZone(reflect.ValueOf(&summary).Elem(), time.FixedZone("", 2*60*60))
	encoded, err := json.Marshal(ingestionMetaFromSummary(summary, true))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(encoded), compactGolden(t, goldenIngestionMeta); got != want {
		t.Errorf("ingestion metadata\n%s\nwant\n%s", got, want)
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

// sharedMemory returns the paths of the pointers, maps and slices that left
// and right both reach, through exported fields, with the same address.
func sharedMemory(left, right any) []string {
	addresses := map[uintptr]string{}
	visitMemory(reflect.ValueOf(left), "left", func(path string, address uintptr) { addresses[address] = path })
	var shared []string
	visitMemory(reflect.ValueOf(right), "right", func(path string, address uintptr) {
		if other, ok := addresses[address]; ok {
			shared = append(shared, other+" = "+path)
		}
	})
	return shared
}

func visitMemory(value reflect.Value, path string, visit func(string, uintptr)) {
	switch value.Kind() {
	case reflect.Pointer:
		if !value.IsNil() {
			visit(path, value.Pointer())
			visitMemory(value.Elem(), path, visit)
		}
	case reflect.Map:
		if !value.IsNil() {
			visit(path, value.Pointer())
		}
	case reflect.Slice:
		if value.Len() > 0 {
			visit(path, value.Pointer())
		}
		for index := range value.Len() {
			visitMemory(value.Index(index), fmt.Sprintf("%s[%d]", path, index), visit)
		}
	case reflect.Struct:
		for index := range value.NumField() {
			if field := value.Type().Field(index); field.IsExported() {
				visitMemory(value.Field(index), path+"."+field.Name, visit)
			}
		}
	}
}
