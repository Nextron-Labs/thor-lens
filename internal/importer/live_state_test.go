package importer

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// The goldens below were captured before Result's counters were extracted
// into Counters. A live batch ID is a SHA-256 digest of the re-encoded batch
// metadata and is verified again whenever a live case is recovered, so a
// batch persisted by an earlier release only verifies if the encoding of its
// Result delta stays byte-for-byte identical.
const (
	goldenLiveBatchID       = "r000000000001-59cd060a7360982552019201"
	goldenLiveBatchMetadata = `{"version":1,"schema_version":1,"session_id":"session-golden","case_name":"golden","batch_id":"","previous_revision":0,"revision":1,"import_time":"2026-08-22T10:41:00Z","log_timezone":"UTC",` +
		`"ranges":[{"name":"one.jsonl","start_byte":0,"end_byte":3456,"start_line":0,"end_line":15,"receiver_records_after":15,"caught_up":true},` +
		`{"name":"two.jsonl","start_byte":0,"end_byte":1819,"start_line":0,"end_line":12,"receiver_records_after":12,"fallback":true,"caught_up":true}],` +
		`"delta":{"result":{"InputLines":27,"InputBytes":5275,"NormalizedLines":20,"FallbackLines":7,"TimelineRows":30,"UntimedRows":17,"SourceRecords":27,"TimelineTimedRows":13,"ObservationOnlyRows":1,"FullyUntimedRows":16,"AssessmentSourceRecords":8,"TimedAssessmentRecords":4,"DetectionBearingSourceRecords":6,` +
		`"SourceObjectTypeCounts":{"FileCheck":3,"file":8,"log line":2,"message":1,"named pipe":2,"shim cache entry":4,"unparsed record":7},"TimeBasisCounts":{"artifact":6,"none":14,"occurrence":1},"RecordKindCounts":{"assessment":10,"diagnostic":7,"log":3,"message":1},` +
		`"ExtractedLogTimes":2,"ParseErrors":7,"TimestampErrors":3,"Diagnostics":10,"ParseErrorReport":"import_diagnostics.jsonl","SkippedFiles":null,"FileResults":null},` +
		`"object_type_counts":{"FileCheck":3,"file":11,"log line":2,"message":1,"named pipe":2,"shim cache entry":4,"unparsed record":7},"hostnames":["HOST1"],"min_ts":"2026-01-07T10:00:00Z","max_ts":"2026-08-21T09:00:00Z"}}`

	// goldenLiveState is .live/state.json after that batch was applied.
	goldenLiveState = `{
  "version": 1,
  "schema_version": 1,
  "session_id": "session-golden",
  "case_name": "golden",
  "lifecycle": "open",
  "revision": 1,
  "import_time": "2026-08-22T10:41:00Z",
  "log_timezone": "UTC",
  "sources": {
    "one.jsonl": {
      "name": "one.jsonl",
      "bytes": 3456,
      "lines": 15,
      "receiver_records": 15
    },
    "two.jsonl": {
      "name": "two.jsonl",
      "bytes": 1819,
      "lines": 12,
      "receiver_records": 12,
      "fallback": true
    }
  },
  "result": {
    "InputLines": 27,
    "InputBytes": 5275,
    "NormalizedLines": 20,
    "FallbackLines": 7,
    "TimelineRows": 30,
    "UntimedRows": 17,
    "SourceRecords": 27,
    "TimelineTimedRows": 13,
    "ObservationOnlyRows": 1,
    "FullyUntimedRows": 16,
    "AssessmentSourceRecords": 8,
    "TimedAssessmentRecords": 4,
    "DetectionBearingSourceRecords": 6,
    "SourceObjectTypeCounts": {
      "FileCheck": 3,
      "file": 8,
      "log line": 2,
      "message": 1,
      "named pipe": 2,
      "shim cache entry": 4,
      "unparsed record": 7
    },
    "TimeBasisCounts": {
      "artifact": 6,
      "none": 14,
      "occurrence": 1
    },
    "RecordKindCounts": {
      "assessment": 10,
      "diagnostic": 7,
      "log": 3,
      "message": 1
    },
    "ExtractedLogTimes": 2,
    "ParseErrors": 7,
    "TimestampErrors": 3,
    "Diagnostics": 10,
    "ParseErrorReport": "import_diagnostics.jsonl",
    "SkippedFiles": null,
    "FileResults": null
  },
  "object_type_counts": {
    "FileCheck": 3,
    "file": 11,
    "log line": 2,
    "message": 1,
    "named pipe": 2,
    "shim cache entry": 4,
    "unparsed record": 7
  },
  "hostnames": {
    "HOST1": true
  },
  "min_ts": "2026-01-07T10:00:00Z",
  "max_ts": "2026-08-21T09:00:00Z",
  "batches": [
    "r000000000001-59cd060a7360982552019201"
  ]
}`

	// goldenLiveMeta is meta.json derived from that state, with the build
	// dependent tool_version replaced by TOOL.
	goldenLiveMeta = `{
  "format_version": 1,
  "case_name": "golden",
  "source_file": "one.jsonl, two.jsonl",
  "import_time": "2026-08-22T10:41:00Z",
  "tool_version": "TOOL",
  "input_lines": 27,
  "input_bytes": 5275,
  "normalized_lines": 20,
  "fallback_lines": 7,
  "parse_errors": 7,
  "timestamp_errors": 3,
  "import_diagnostics": 10,
  "parse_error_report": "import_diagnostics.jsonl",
  "timeline_rows": 30,
  "untimed_rows": 17,
  "source_records": 27,
  "timeline_timed_rows": 13,
  "observation_only_rows": 1,
  "fully_untimed_rows": 16,
  "assessment_source_records": 8,
  "timed_assessment_records": 4,
  "detection_bearing_source_records": 6,
  "extracted_log_times": 2,
  "log_timezone": "UTC",
  "log_timezone_resolved": "UTC",
  "object_type_counts": {
    "FileCheck": 3,
    "file": 11,
    "log line": 2,
    "message": 1,
    "named pipe": 2,
    "shim cache entry": 4,
    "unparsed record": 7
  },
  "source_object_type_counts": {
    "FileCheck": 3,
    "file": 8,
    "log line": 2,
    "message": 1,
    "named pipe": 2,
    "shim cache entry": 4,
    "unparsed record": 7
  },
  "time_basis_counts": {
    "artifact": 6,
    "none": 14,
    "occurrence": 1
  },
  "record_kind_counts": {
    "assessment": 10,
    "diagnostic": 7,
    "log": 3,
    "message": 1
  },
  "min_ts": "2026-01-07T10:00:00Z",
  "max_ts": "2026-08-21T09:00:00Z",
  "source_files": [
    "one.jsonl",
    "two.jsonl"
  ],
  "source_format": "mixed",
  "hostnames": [
    "HOST1"
  ]
}`
)

func TestLiveBatchMetadataEncodingMatchesPersistedBatches(t *testing.T) {
	var metadata liveBatchMetadata
	if err := json.Unmarshal([]byte(goldenLiveBatchMetadata), &metadata); err != nil {
		t.Fatalf("decode golden batch metadata: %v", err)
	}
	assertJSON(t, "liveBatchMetadata", metadata, goldenLiveBatchMetadata)

	id, err := liveBatchID(metadata)
	if err != nil || id != goldenLiveBatchID {
		t.Fatalf("liveBatchID() = %q, %v; want %q", id, err, goldenLiveBatchID)
	}

	// Recovery re-verifies every persisted batch against the ID it carries.
	metadata.BatchID = goldenLiveBatchID
	state := newLiveProjectionState(
		LiveConfig{CaseName: "golden", SessionID: "session-golden", LogTimezone: "UTC"}, metadata.ImportTime,
	)
	if err := applyLiveBatchMetadata(&state, metadata); err != nil {
		t.Fatalf("applyLiveBatchMetadata() rejected a batch persisted by an earlier release: %v", err)
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatalf("encode live state: %v", err)
	}
	if string(data) != goldenLiveState {
		t.Errorf("live state JSON changed:\n got: %s\nwant: %s", data, goldenLiveState)
	}
}

// The ID of a version 2 batch is pinned like that of a version 1 batch. Each
// version holds the receiver's ingestion metadata only its own way: version 1
// inline, version 2 by SHA-256.
func TestLiveBatchMetadataVersionsHoldIngestionTheirOwnWay(t *testing.T) {
	const goldenNamedBatchID = "r000000000001-fc861311594a55516f3e4683"
	const ingestionSHA256 = "8f434346648f6b96df89dda901c5176b10a6d83961dd3c1ac88b59b2dc327aa4"
	golden := `{"version":2,` + strings.TrimSuffix(strings.TrimPrefix(goldenLiveBatchMetadata, `{"version":1,`), "}") +
		`,"ingestion_sha256":"` + ingestionSHA256 + `"}`
	var metadata liveBatchMetadata
	if err := json.Unmarshal([]byte(golden), &metadata); err != nil {
		t.Fatalf("decode golden batch metadata: %v", err)
	}
	assertJSON(t, "liveBatchMetadata", metadata, golden)
	id, err := liveBatchID(metadata)
	if err != nil || id != goldenNamedBatchID {
		t.Fatalf("liveBatchID() = %q, %v; want %q", id, err, goldenNamedBatchID)
	}

	tests := []struct {
		name   string
		mutate func(*liveBatchMetadata)
		valid  bool
	}{
		{name: "version 2 naming its ingestion", valid: true},
		{name: "version 2 without ingestion", mutate: func(m *liveBatchMetadata) { m.IngestionSHA256 = "" }, valid: true},
		{name: "version 1 with inline ingestion", mutate: func(m *liveBatchMetadata) {
			m.Version, m.IngestionSHA256, m.Ingestion = 1, "", &timeline.IngestionMeta{SessionID: "session-golden"}
		}, valid: true},
		{name: "version 2 with inline ingestion", mutate: func(m *liveBatchMetadata) {
			m.Ingestion = &timeline.IngestionMeta{SessionID: "session-golden"}
		}},
		{name: "version 1 naming its ingestion", mutate: func(m *liveBatchMetadata) { m.Version = 1 }},
		{name: "version 3", mutate: func(m *liveBatchMetadata) { m.Version = 3 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			batch := metadata
			if tt.mutate != nil {
				tt.mutate(&batch)
			}
			var err error
			if batch.BatchID, err = liveBatchID(batch); err != nil {
				t.Fatal(err)
			}
			state := newLiveProjectionState(
				LiveConfig{CaseName: "golden", SessionID: "session-golden", LogTimezone: "UTC"}, batch.ImportTime,
			)
			if err := applyLiveBatchMetadata(&state, batch); (err == nil) != tt.valid ||
				(err != nil && !errors.Is(err, ErrLiveStateCorrupt)) {
				t.Fatalf("applyLiveBatchMetadata() error = %v, want valid = %t", err, tt.valid)
			}
		})
	}
}

func TestLiveStateFileKeepsItsEncoding(t *testing.T) {
	caseDir := t.TempDir()
	statePath := filepath.Join(caseDir, ".live", liveStateFileName)
	if err := os.MkdirAll(filepath.Dir(statePath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, []byte(goldenLiveState), 0o600); err != nil {
		t.Fatal(err)
	}

	state, exists, err := loadLiveState(caseDir)
	if err != nil || !exists {
		t.Fatalf("loadLiveState() exists = %t, error = %v", exists, err)
	}
	if state.Result.InputLines != 27 || state.Result.ExtractedLogTimes != 2 || state.Result.Diagnostics != 10 ||
		state.Result.TimelineTimedRows != 13 || state.Sources["two.jsonl"].Lines != 12 {
		t.Fatalf("loaded state = %#v", state)
	}
	if err := writeAtomicJSON(statePath, state, 0o600); err != nil {
		t.Fatalf("writeAtomicJSON() error = %v", err)
	}
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != goldenLiveState {
		t.Errorf("rewritten state.json changed:\n got: %s\nwant: %s", data, goldenLiveState)
	}

	meta := liveMetaFromState(state)
	meta.ToolVersion = "TOOL"
	data, err = json.MarshalIndent(meta, "", "  ")
	if err != nil {
		t.Fatalf("encode live meta: %v", err)
	}
	if string(data) != goldenLiveMeta {
		t.Errorf("live meta.json changed:\n got: %s\nwant: %s", data, goldenLiveMeta)
	}
}

func TestAddLiveResultAddsEveryCounter(t *testing.T) {
	const target = `{"InputLines":1,"InputBytes":2,"NormalizedLines":3,"FallbackLines":4,"TimelineRows":5,"UntimedRows":6,"SourceRecords":7,"TimelineTimedRows":8,"ObservationOnlyRows":9,"FullyUntimedRows":10,"AssessmentSourceRecords":11,"TimedAssessmentRecords":12,"DetectionBearingSourceRecords":13,` +
		`"SourceObjectTypeCounts":{"file":1},"TimeBasisCounts":{"artifact":2},"RecordKindCounts":{"assessment":3},"ExtractedLogTimes":14,"ParseErrors":15,"TimestampErrors":16,"Diagnostics":17,"ParseErrorReport":"report.jsonl"}`
	const delta = `{"InputLines":100,"InputBytes":200,"NormalizedLines":300,"FallbackLines":400,"TimelineRows":500,"UntimedRows":600,"SourceRecords":700,"TimelineTimedRows":800,"ObservationOnlyRows":900,"FullyUntimedRows":1000,"AssessmentSourceRecords":1100,"TimedAssessmentRecords":1200,"DetectionBearingSourceRecords":1300,` +
		`"SourceObjectTypeCounts":{"file":10,"pipe":20},"TimeBasisCounts":{"artifact":20,"none":30},"RecordKindCounts":{"assessment":30,"message":40},"ExtractedLogTimes":1400,"ParseErrors":1500,"TimestampErrors":1600,"Diagnostics":1700,"ParseErrorReport":"ignored.jsonl"}`
	const want = `{"InputLines":101,"InputBytes":202,"NormalizedLines":303,"FallbackLines":404,"TimelineRows":505,"UntimedRows":606,"SourceRecords":707,"TimelineTimedRows":808,"ObservationOnlyRows":909,"FullyUntimedRows":1010,"AssessmentSourceRecords":1111,"TimedAssessmentRecords":1212,"DetectionBearingSourceRecords":1313,` +
		`"SourceObjectTypeCounts":{"file":11,"pipe":20},"TimeBasisCounts":{"artifact":22,"none":30},"RecordKindCounts":{"assessment":33,"message":40},"ExtractedLogTimes":1414,"ParseErrors":1515,"TimestampErrors":1616,"Diagnostics":1717,"ParseErrorReport":"report.jsonl","SkippedFiles":null,"FileResults":null}`

	var accumulated, increment Result
	if err := json.Unmarshal([]byte(target), &accumulated); err != nil {
		t.Fatalf("decode target: %v", err)
	}
	if err := json.Unmarshal([]byte(delta), &increment); err != nil {
		t.Fatalf("decode delta: %v", err)
	}
	addLiveResult(&accumulated, increment)
	assertJSON(t, "accumulated Result", accumulated, want)
}

// TestLiveProjectionMatchesWholeFileImportForEveryCounter projects the
// accounting fixture through several live batches and expects exactly the
// accounting, in result and in meta.json, that the whole-file importer
// produces for the same inputs.
func TestLiveProjectionMatchesWholeFileImportForEveryCounter(t *testing.T) {
	root := t.TempDir()
	fixture := writeAccountingFixture(t, root)
	wholeDir := filepath.Join(root, "whole")
	whole, err := Run(Config{
		LogPaths: fixture.paths, CaseName: "whole", CaseDir: wholeDir,
		EventsDir: filepath.Join(wholeDir, "events"), Workers: 2, LogTimezone: "UTC",
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	const sessionID = "session-every-counter"
	liveDir := filepath.Join(root, "live")
	live, err := OpenLive(LiveConfig{
		CaseName: "live", CaseDir: liveDir, SessionID: sessionID, LogTimezone: "UTC", MaxBatchBytes: 2048,
	})
	if err != nil {
		t.Fatalf("OpenLive() error = %v", err)
	}
	now := time.Now().UTC()
	checkpoint := LiveCheckpoint{
		SessionID: sessionID,
		Sources: []LiveSource{
			{Name: "one.jsonl", Path: fixture.paths[0], CommittedBytes: fixture.sizes[0], CommittedRecords: 15},
			{Name: "two.jsonl", Path: fixture.paths[1], CommittedBytes: fixture.sizes[1], CommittedRecords: 12, Fallback: true},
		},
		Ingestion: &timeline.IngestionMeta{
			NetworkReceived: true, SessionID: sessionID, Lifecycle: "finalizing",
			Records: 27, Bytes: fixture.sizes[0] + fixture.sizes[1], LastReceivedAt: &now,
			Finalization: timeline.IngestionFinalizationMeta{Status: "finalizing"},
		},
	}
	liveResult, err := live.Finalize(context.Background(), checkpoint)
	if err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
	if revision := live.Snapshot().Revision; revision < 3 {
		t.Fatalf("live projection took %d batches, want several so that deltas are accumulated", revision)
	}

	wholeJSON := resultWithoutFiles(t, whole)
	liveJSON := resultWithoutFiles(t, liveResult)
	for key, want := range wholeJSON {
		if got := compactJSON(t, liveJSON[key]); got != compactJSON(t, want) {
			t.Errorf("live Result.%s = %s, whole-file import = %s", key, got, compactJSON(t, want))
		}
	}
	if len(liveJSON) != len(wholeJSON) {
		t.Errorf("live Result has %d keys, whole-file import has %d", len(liveJSON), len(wholeJSON))
	}

	wholeMeta := readMetaKeys(t, wholeDir)
	liveMeta := readMetaKeys(t, liveDir)
	for _, key := range []string{
		"input_lines", "input_bytes", "normalized_lines", "fallback_lines", "parse_errors", "timestamp_errors",
		"import_diagnostics", "parse_error_report", "timeline_rows", "untimed_rows", "source_records",
		"timeline_timed_rows", "observation_only_rows", "fully_untimed_rows", "assessment_source_records",
		"timed_assessment_records", "detection_bearing_source_records", "extracted_log_times",
		"object_type_counts", "source_object_type_counts", "time_basis_counts", "record_kind_counts",
		"min_ts", "max_ts", "hostnames", "source_files", "source_format", "format_version",
	} {
		if wholeMeta[key] == "" {
			t.Fatalf("whole-file meta.json has no %s", key)
		}
		if liveMeta[key] != wholeMeta[key] {
			t.Errorf("live meta.json %s = %s, whole-file import = %s", key, liveMeta[key], wholeMeta[key])
		}
	}
}

func resultWithoutFiles(t *testing.T, result *Result) map[string]json.RawMessage {
	t.Helper()
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("encode Result: %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatalf("decode Result: %v", err)
	}
	delete(fields, "FileResults")
	return fields
}

func readMetaKeys(t *testing.T, caseDir string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(caseDir, "meta.json"))
	if err != nil {
		t.Fatalf("read meta.json: %v", err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("decode meta.json: %v", err)
	}
	keys := make(map[string]string, len(raw))
	for key, value := range raw {
		keys[key] = compactJSON(t, value)
	}
	return keys
}
