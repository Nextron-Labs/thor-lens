package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// TestImportJobJSON pins the encoding of an import job, its result and its
// file results, keys and their order included. Every count has its own
// value, so a count copied into the wrong field fails.
func TestImportJobJSON(t *testing.T) {
	job := &importJobState{
		job: importJobDTO{
			ID: "job-1", Status: "importing", CaseName: "case-a", FileName: "host-a.jsonl",
			FileNames: []string{"host-a.jsonl", "host-b.jsonl.gz"}, FileCount: 2, TotalBytes: 900,
		},
		sourceNames: []string{"host-a.jsonl", "host-b.jsonl.gz"},
	}
	job.applyProgress(importer.Progress{
		Phase: importer.ProgressPhaseProcessing, CurrentFile: "/staging/host-b.jsonl.gz", FileIndex: 2, FileCount: 2,
		ProcessedBytes: 300, TotalBytes: 1000,
		InputLines: 11, TimelineRows: 12, SourceRecords: 13, TimelineTimedRows: 14, ObservationOnlyRows: 15,
		FullyUntimedRows: 16, AssessmentSourceRecords: 17, TimedAssessmentRecords: 18,
		DetectionBearingSourceRecords: 19, Diagnostics: 20,
	})
	assertJSON(t, "import job in progress", job.snapshot(), `{"id":"job-1","status":"importing","phase":"processing",`+
		`"case_name":"case-a","file_name":"host-a.jsonl","file_names":["host-a.jsonl","host-b.jsonl.gz"],"file_count":2,`+
		`"current_file":"host-b.jsonl.gz","current_file_index":2,"total_bytes":1000,"processed_bytes":300,`+
		`"input_lines":11,"timeline_rows":12,"source_records":13,"timeline_timed_rows":14,"observation_only_rows":15,`+
		`"fully_untimed_rows":16,"assessment_source_records":17,"timed_assessment_records":18,`+
		`"detection_bearing_source_records":19,"diagnostics":20}`)

	fileCounters := func(base int64) importer.Counters {
		return importer.Counters{
			InputLines: base + 1, InputBytes: base + 2, NormalizedLines: base + 3, FallbackLines: base + 4,
			TimelineRows: base + 5, UntimedRows: base + 6, SourceRecords: base + 7, TimelineTimedRows: base + 8,
			ObservationOnlyRows: base + 9, FullyUntimedRows: base + 10, AssessmentSourceRecords: base + 11,
			TimedAssessmentRecords: base + 12, DetectionBearingSourceRecords: base + 13, ExtractedLogTimes: base + 14,
			ParseErrors: base + 15, TimestampErrors: base + 16, Diagnostics: base + 17, BlankLines: base + 18,
		}
	}
	result := buildImportResult(&importer.Result{
		Counters: importer.Counters{
			InputLines: 300, InputBytes: 301, NormalizedLines: 250, FallbackLines: 20, TimelineRows: 304,
			UntimedRows: 305, SourceRecords: 306, TimelineTimedRows: 307, ObservationOnlyRows: 308,
			FullyUntimedRows: 309, AssessmentSourceRecords: 310, TimedAssessmentRecords: 311,
			DetectionBearingSourceRecords: 312, ExtractedLogTimes: 313, ParseErrors: 314, TimestampErrors: 315,
			Diagnostics: 30, BlankLines: 10,
		},
		FileResults: []importer.FileResult{
			{Path: "/staging/upload-1/host-a.jsonl", Format: importer.FormatAuditTrail, Counters: fileCounters(100)},
			{Path: "/staging/upload-1/host-b.jsonl.gz", Format: importer.FormatThorLog, Counters: fileCounters(200)},
		},
	}, 1500*time.Millisecond)
	job.update(func(current *importJobDTO) {
		current.Status = "completed"
		current.Phase = "completed"
		current.Result = result
	})
	assertJSON(t, "completed import job", job.snapshot(), `{"id":"job-1","status":"completed","phase":"completed",`+
		`"case_name":"case-a","file_name":"host-a.jsonl","file_names":["host-a.jsonl","host-b.jsonl.gz"],"file_count":2,`+
		`"current_file":"host-b.jsonl.gz","current_file_index":2,"total_bytes":1000,"processed_bytes":300,`+
		`"input_lines":11,"timeline_rows":12,"source_records":13,"timeline_timed_rows":14,"observation_only_rows":15,`+
		`"fully_untimed_rows":16,"assessment_source_records":17,"timed_assessment_records":18,`+
		`"detection_bearing_source_records":19,"diagnostics":20,`+
		`"result":{"input_lines":300,"imported_normally":240,"imported_with_warnings":10,"unparsed":20,"lost":20,`+
		`"timeline_rows":304,"untimed_rows":305,"source_records":306,"timeline_timed_rows":307,"observation_only_rows":308,`+
		`"fully_untimed_rows":309,"assessment_source_records":310,"timed_assessment_records":311,`+
		`"detection_bearing_source_records":312,"diagnostics":30,"duration_ms":1500,"file_results":[`+
		`{"file_name":"host-a.jsonl","format":"audit_trail","input_lines":101,"timeline_rows":105,"untimed_rows":106,`+
		`"source_records":107,"timeline_timed_rows":108,"observation_only_rows":109,"fully_untimed_rows":110,`+
		`"assessment_source_records":111,"timed_assessment_records":112,"detection_bearing_source_records":113,"unparsed":104},`+
		`{"file_name":"host-b.jsonl.gz","format":"thor_log","input_lines":201,"timeline_rows":205,"untimed_rows":206,`+
		`"source_records":207,"timeline_timed_rows":208,"observation_only_rows":209,"fully_untimed_rows":210,`+
		`"assessment_source_records":211,"timed_assessment_records":212,"detection_bearing_source_records":213,"unparsed":204}]}}`)

	// A new job encodes every count, including the zero ones.
	queued := &importJobState{job: importJobDTO{ID: "job-2", Status: "queued", Phase: "queued", CaseName: "case-b",
		FileName: "audit.jsonl", FileNames: []string{"audit.jsonl"}, FileCount: 1, TotalBytes: 42}}
	assertJSON(t, "queued import job", queued.snapshot(), `{"id":"job-2","status":"queued","phase":"queued",`+
		`"case_name":"case-b","file_name":"audit.jsonl","file_names":["audit.jsonl"],"file_count":1,"total_bytes":42,`+
		`"processed_bytes":0,"input_lines":0,"timeline_rows":0,"source_records":0,"timeline_timed_rows":0,`+
		`"observation_only_rows":0,"fully_untimed_rows":0,"assessment_source_records":0,"timed_assessment_records":0,`+
		`"detection_bearing_source_records":0,"diagnostics":0}`)
}

// TestCaseSummaryJSON pins the encoding of a listed case: its keys and their
// order, the counts left out when zero, and the counts derived for metadata
// written before the source-record counts existed.
func TestCaseSummaryJSON(t *testing.T) {
	importTime := time.Date(2026, 8, 22, 10, 41, 33, 0, time.UTC)
	tests := []struct {
		name string
		meta *timeline.CaseMeta
		want string
	}{
		{
			name: "current metadata",
			meta: &timeline.CaseMeta{
				CaseName: "renamed-since", ImportTime: importTime, InputLines: 21, InputBytes: 22, TimelineRows: 23,
				UntimedRows: 24, SourceRecords: 25, TimelineTimedRows: 26, ObservationOnlyRows: 27, FullyUntimedRows: 28,
				AssessmentSourceRecords: 29, TimedAssessmentRecords: 30, DetectionBearingSourceRecords: 31,
				SourceFiles: []string{"host-a.jsonl", "host-b.jsonl"}, Hostnames: []string{"HOST-A", "HOST-B"},
			},
			want: `{"name":"case-a","import_time":"2026-08-22T10:41:33Z","input_lines":21,"timeline_rows":23,` +
				`"source_records":25,"timeline_timed_rows":26,"observation_only_rows":27,"fully_untimed_rows":28,` +
				`"assessment_source_records":29,"timed_assessment_records":30,"detection_bearing_source_records":31,` +
				`"source_files":["host-a.jsonl","host-b.jsonl"],"hostnames":["HOST-A","HOST-B"]}`,
		},
		{
			name: "metadata without source-record counts",
			meta: &timeline.CaseMeta{ImportTime: importTime, InputLines: 40, TimelineRows: 50, UntimedRows: 8},
			want: `{"name":"case-a","import_time":"2026-08-22T10:41:33Z","input_lines":40,"timeline_rows":50,` +
				`"source_records":40,"timeline_timed_rows":42,"fully_untimed_rows":8}`,
		},
		{
			name: "empty metadata",
			meta: &timeline.CaseMeta{},
			want: `{"name":"case-a","import_time":"0001-01-01T00:00:00Z"}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertJSON(t, "case summary", summaryFromMeta("case-a", test.meta, caseListIngestionLists), test.want)
		})
	}
}

// TestBrowserImportCountsMatchTheCase imports a file whose counts all differ
// and compares the counts of the finished job, its result, its file result
// and the active case's summary with the imported case's metadata.
func TestBrowserImportCountsMatchTheCase(t *testing.T) {
	const assessment = `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:33Z","hostname":"HOST-A","level":"Notice","module":"FileScan","scan_id":"scan-a"},"message":"File assessment","score":25,"subject":{"type":"file","path":"C:\\Temp\\NAME","file_times":TIMES},"reasons":REASONS}`
	assessmentOf := func(name, times, reasons string) string {
		return strings.NewReplacer("NAME", name, "TIMES", times, "REASONS", reasons).Replace(assessment)
	}
	const twoTimes = `{"modified":"2020-01-02T03:04:05Z","created":"2019-01-02T03:04:05Z"}`
	const oneTime = `{"modified":"2020-01-02T03:04:05Z"}`
	const detection = `[{"summary":"match","signature":{"score":70}}]`
	lines := []string{
		assessmentOf("a.exe", twoTimes, detection),
		assessmentOf("b.exe", twoTimes, detection),
		assessmentOf("c.exe", oneTime, "[]"),
		assessmentOf("d.exe", oneTime, "[]"),
		assessmentOf("e.exe", "{}", "[]"),
		`{"log_version":"v3.0.0","type":"THOR message","meta":{"time":"2026-08-22T10:43:33Z","hostname":"HOST-A","level":"Info","module":"Startup","scan_id":"scan-a"},"message":"Scan started"}`,
	}
	for index := range 7 {
		lines = append(lines, "not a THOR record "+string(rune('a'+index)))
	}
	lines = append(lines, "")
	host, handler := newSetupTestHost(t)

	response := serveSetupRequest(handler, newMultipartImportRequest(t, "counted", "host.jsonl", strings.Join(lines, "\n")+"\n", true))
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body = %s", response.Code, response.Body.String())
	}
	var accepted importJobDTO
	decodeSetupResponse(t, response, &accepted)
	if job := waitForSetupImport(t, handler, accepted.ID); job.Status != "completed" {
		t.Fatalf("import = %#v, want completed", job)
	}
	meta, err := timeline.LoadCaseMeta(filepath.Join(host.casesDir, "counted"))
	if err != nil {
		t.Fatal(err)
	}

	sourceCounts := map[string]int64{
		"input_lines": meta.InputLines, "timeline_rows": meta.TimelineRows, "source_records": meta.SourceRecords,
		"timeline_timed_rows": meta.TimelineTimedRows, "observation_only_rows": meta.ObservationOnlyRows,
		"fully_untimed_rows": meta.FullyUntimedRows, "assessment_source_records": meta.AssessmentSourceRecords,
		"timed_assessment_records":         meta.TimedAssessmentRecords,
		"detection_bearing_source_records": meta.DetectionBearingSourceRecords,
	}
	with := func(extra map[string]int64) map[string]int64 {
		counts := map[string]int64{}
		for key, value := range sourceCounts {
			counts[key] = value
		}
		for key, value := range extra {
			counts[key] = value
		}
		return counts
	}
	distinct := map[int64]string{}
	for key, value := range with(map[string]int64{"untimed_rows": meta.UntimedRows, "diagnostics": meta.ImportDiagnostics}) {
		if other, taken := distinct[value]; taken {
			t.Fatalf("the fixture gives %s and %s the same count %d; it must tell them apart", key, other, value)
		}
		distinct[value] = key
	}

	jobResponse := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/imports/"+accepted.ID, nil))
	var encodedJob struct {
		Result json.RawMessage `json:"result"`
	}
	decodeSetupResponse(t, jobResponse, &encodedJob)
	var encodedResult struct {
		FileResults []json.RawMessage `json:"file_results"`
	}
	if err := json.Unmarshal(encodedJob.Result, &encodedResult); err != nil || len(encodedResult.FileResults) != 1 {
		t.Fatalf("import result = %s (%v), want one file result", encodedJob.Result, err)
	}
	assertCounts(t, "import job", countsOf(t, jobResponse.Body.Bytes()), with(map[string]int64{
		"diagnostics": meta.ImportDiagnostics,
	}))
	assertCounts(t, "import result", countsOf(t, encodedJob.Result), with(map[string]int64{
		"untimed_rows": meta.UntimedRows, "unparsed": meta.FallbackLines, "diagnostics": meta.ImportDiagnostics,
	}))
	assertCounts(t, "import file result", countsOf(t, encodedResult.FileResults[0]), with(map[string]int64{
		"untimed_rows": meta.UntimedRows, "unparsed": meta.FallbackLines,
	}))

	var state struct {
		ActiveCase json.RawMessage `json:"active_case"`
	}
	decodeSetupResponse(t, serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/app-state", nil)), &state)
	assertCounts(t, "active case", countsOf(t, state.ActiveCase), sourceCounts)
}

// countsOf returns the numeric members of a JSON object.
func countsOf(t *testing.T, object []byte) map[string]int64 {
	t.Helper()
	var members map[string]any
	if err := json.Unmarshal(object, &members); err != nil {
		t.Fatalf("decode %s: %v", object, err)
	}
	counts := map[string]int64{}
	for key, value := range members {
		if number, ok := value.(float64); ok {
			counts[key] = int64(number)
		}
	}
	return counts
}

func assertCounts(t *testing.T, what string, counts, want map[string]int64) {
	t.Helper()
	for key, value := range want {
		if got, ok := counts[key]; !ok || got != value {
			t.Errorf("%s %s = %d (present: %v), want %d", what, key, got, ok, value)
		}
	}
}

func assertJSON(t *testing.T, what string, value any, want string) {
	t.Helper()
	got, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode %s: %v", what, err)
	}
	if string(got) != want {
		t.Fatalf("%s encodes as\n%s\nwant\n%s", what, got, want)
	}
}
