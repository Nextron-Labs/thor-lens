package importer

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
)

func TestAuditV3LinuxKernelModuleFileTimestampBasis(t *testing.T) {
	line := `{"type":"THOR audit record","id":"module:example","object":{"type":"Linux kernel module","name":"example","file":{"type":"file","file_times":{"accessed":"2026-10-01T12:00:00Z","changed":"2026-10-01T12:00:01Z","created":"2026-10-01T12:00:02Z","modified":"2026-10-01T12:00:03Z"}}},"timestamps":{"FILE_ACCESSED":"2026-10-01T12:00:00Z","FILE_CHANGED":"2026-10-01T12:00:01Z","FILE_CREATED":"2026-10-01T12:00:02Z","FILE_MODIFIED":"2026-10-01T12:00:03Z"},"log_version":"v3.0.0"}`
	parsed := parseInputLine("linux-kernel", FormatAuditTrail, lineWork{line: line}, types.NewRegistry())
	if parsed.fallback || parsed.diagnostic != nil || len(parsed.events) != 4 {
		t.Fatalf("kernel module parse = %#v", parsed)
	}
	for index, event := range parsed.events {
		wantKind := []string{"FILE_ACCESSED", "FILE_CHANGED", "FILE_CREATED", "FILE_MODIFIED"}[index]
		if event.TimeKind != wantKind || event.TimeBasis != timeline.TimeBasisArtifact ||
			event.ObjectType != "Linux kernel module" || event.RawRecord != line || timeline.IsUntimedEvent(event) {
			t.Fatalf("kernel module event = %#v", event)
		}
	}
}

func TestAuditV3EventlogNativeTimeHasOccurrenceBasis(t *testing.T) {
	const nativeTime = "2026-09-01T10:00:00.1234567Z"
	const line = `{"type":"THOR audit record","id":"eventlog:example","object":{"type":"eventlog entry","time":"2026-09-01T12:00:00Z","entry":{"EventID":1,"TimeCreated_SystemTime":"2026-09-01T10:00:00.1234567Z"}},"timestamps":{"EVENT_TIME":"2026-09-01T12:00:00Z"},"log_version":"v3.0.0"}`
	for _, legacy := range []bool{false, true} {
		input := line
		wantBasis := timeline.TimeBasisOccurrence
		if legacy {
			input = strings.Replace(input, `"type":"THOR audit record",`, "", 1)
			wantBasis = ""
		}
		parsed := parseInputLine("native-audit", FormatAuditTrail, lineWork{line: input}, types.NewRegistry())
		if parsed.fallback || parsed.diagnostic != nil || len(parsed.events) != 1 {
			t.Fatalf("native eventlog parse (legacy %v) = %#v", legacy, parsed)
		}
		event := parsed.events[0]
		wantTime, err := time.Parse(time.RFC3339Nano, nativeTime)
		if err != nil {
			t.Fatal(err)
		}
		if event.TimeKind != "EVENT_TIME_NATIVE" || event.TimeBasis != wantBasis || !event.Ts.Equal(wantTime) ||
			event.EventID != timeline.GenerateEventID("native-audit", "eventlog:example", "eventlog entry", "EVENT_TIME_NATIVE", wantTime) ||
			event.RawRecord != input || timeline.IsUntimedEvent(event) {
			t.Fatalf("native eventlog semantics (legacy %v) = %#v", legacy, event)
		}
	}
}

func TestAuditV3SentinelTimestampsPreserveEvidenceAndLegacySemantics(t *testing.T) {
	const epoch = "1970-01-01T00:00:00Z"
	const observed = "2026-10-04T08:01:00Z"
	const modified = "2026-10-01T12:00:00Z"
	for _, test := range []struct {
		name       string
		legacy     bool
		timestamps map[string]string
		wantKinds  []string
	}{
		{name: "epoch-only", timestamps: map[string]string{"ACCESSED": epoch, "CHANGED": epoch, "CREATED": epoch, "MODIFIED": epoch}, wantKinds: []string{timeline.UntimedTimeKind}},
		{name: "other-sentinels-only", timestamps: map[string]string{"ACCESSED": "0001-01-01T00:00:00Z", "CHANGED": "1601-01-01T00:00:00Z", "CREATED": "1899-12-30T00:00:00Z", "MODIFIED": "1999-11-30T00:00:00Z"}, wantKinds: []string{timeline.UntimedTimeKind}},
		{name: "sentinel-with-observation", timestamps: map[string]string{"CREATED": epoch, "OBSERVED": observed}, wantKinds: []string{timeline.UntimedTimeKind}},
		{name: "mixed-valid-sentinel", timestamps: map[string]string{"CREATED": epoch, "MODIFIED": modified, "OBSERVED": observed}, wantKinds: []string{"MODIFIED"}},
		{name: "legacy-epoch-unchanged", legacy: true, timestamps: map[string]string{"ACCESSED": epoch, "CHANGED": epoch, "CREATED": epoch, "MODIFIED": epoch}, wantKinds: []string{"ACCESSED", "CHANGED", "CREATED", "MODIFIED"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := map[string]interface{}{
				"id": "file:sentinel", "object": map[string]interface{}{"type": "file", "path": "/example"},
				"timestamps": test.timestamps,
			}
			if !test.legacy {
				record["type"] = auditRecordType
				record["log_version"] = "v3.0.0"
			}
			raw, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			line := string(raw)
			parsed := parseInputLine("sentinel-audit", FormatAuditTrail, lineWork{line: line}, types.NewRegistry())
			if parsed.fallback || parsed.diagnostic != nil || len(parsed.events) != len(test.wantKinds) {
				t.Fatalf("sentinel parse = %#v", parsed)
			}
			for index, event := range parsed.events {
				wantKind := test.wantKinds[index]
				if event.TimeKind != wantKind || event.RawRecord != line {
					t.Fatalf("sentinel event = %#v", event)
				}
				wantObserved := test.timestamps["OBSERVED"]
				if wantObserved == "" {
					if event.ObservedAt != nil {
						t.Fatalf("invented observation time: %#v", event)
					}
				} else if event.ObservedAt == nil || event.ObservedAt.Format(time.RFC3339) != wantObserved {
					t.Fatalf("lost observation time: %#v", event)
				}
				if wantKind == timeline.UntimedTimeKind {
					if !timeline.IsUntimedEvent(event) || event.TimeBasis != timeline.TimeBasisNone || !event.Ts.Equal(timeline.UntimedTimestamp()) {
						t.Fatalf("sentinel-only record placed on timeline: %#v", event)
					}
					continue
				}
				wantTs, err := time.Parse(time.RFC3339, test.timestamps[wantKind])
				if err != nil {
					t.Fatal(err)
				}
				if timeline.IsUntimedEvent(event) || !event.Ts.Equal(wantTs) ||
					event.EventID != timeline.GenerateEventID("sentinel-audit", "file:sentinel", "file", wantKind, wantTs) {
					t.Fatalf("changed valid or legacy timestamp identity: %#v", event)
				}
				if test.legacy && (event.TimeBasis != "" || event.RecordKind != "") {
					t.Fatalf("changed legacy semantics: %#v", event)
				}
				if !test.legacy && event.TimeBasis != timeline.TimeBasisArtifact {
					t.Fatalf("lost artifact basis: %#v", event)
				}
			}
		})
	}
}

// Synthetic envelopes mirror the pre-release schema without storing scan data.
const auditV3Startup = `{"type":"THOR audit message","time":"2026-10-04T10:00:00+02:00","level":"Info","module":"Startup","message":"Thor Version: example","fields":{},"log_version":"v3.0.0"}`
const auditV3System = `{"type":"THOR audit message","time":"2026-10-04T10:00:01+02:00","level":"Info","module":"Init","message":"System Information","fields":{"object":{"type":"system information","hostname":"HOST-A","platform":{"type":"Linux platform information","name":"Linux","arch":"amd64"},"cpu_count":4}},"log_version":"v3.0.0"}`
const auditV3Invocation = `{"type":"THOR audit message","time":"2026-10-04T10:00:02+02:00","level":"Info","module":"Init","message":"Scan Information","fields":{"object":{"type":"THOR invocation information","scan_id":"scan-a","versions":{"thor":"example"},"arguments":["--audit-trail"],"active_modules":["Filescan"]}},"log_version":"v3.0.0"}`
const auditV3Observed = `{"type":"THOR audit record","id":"pipe:example","object":{"type":"named pipe","pipe":"example"},"timestamps":{"OBSERVED":"2026-10-04T08:01:00Z"},"reasons":[{"signature":{"score":70}}],"references":null,"log_version":"v3.0.0"}`
const auditV3File = `{"type":"THOR audit record","id":"file:example","object":{"type":"file","path":"/tmp/example"},"timestamps":{"MODIFIED":"2026-09-01T12:00:00Z","OBSERVED":"2026-10-04T08:01:00Z"},"reasons":null,"references":null,"log_version":"v3.0.0"}`

func TestDetectExplicitAuditEnvelopesBeforeLogVersion(t *testing.T) {
	for _, line := range []string{auditV3Startup, auditV3System, auditV3Observed} {
		path := writeLogFile(t, "input.jsonl", line+"\n")
		format, err := DetectFormat(path)
		if err != nil || format != FormatAuditTrail {
			t.Fatalf("DetectFormat = %v, %v; want audit trail", format, err)
		}
	}
}

func TestAuditV3ObservationTimestampDoesNotPositionEvidence(t *testing.T) {
	for _, format := range []LogFormat{FormatAuditTrail, FormatThorLog} {
		parsed := parseInputLine("audit-v3", format, lineWork{line: auditV3Observed}, types.NewRegistry())
		if parsed.fallback || parsed.diagnostic != nil || len(parsed.events) != 1 {
			t.Fatalf("parse observed assessment: %#v", parsed)
		}
		event := parsed.events[0]
		if !timeline.IsUntimedEvent(event) || event.ObservedAt == nil ||
			event.ObservedAt.Format(time.RFC3339) != "2026-10-04T08:01:00Z" ||
			event.TimeBasis != timeline.TimeBasisNone || event.RecordKind != "assessment" ||
			event.ObjectType != "named pipe" || event.Score != 70 || event.RawRecord != auditV3Observed {
			t.Fatalf("observation semantics = %#v", event)
		}
	}
	parsed := parseInputLine("audit-v3", FormatAuditTrail, lineWork{line: auditV3File}, types.NewRegistry())
	if len(parsed.events) != 1 || parsed.events[0].TimeKind != "MODIFIED" ||
		parsed.events[0].TimeBasis != timeline.TimeBasisArtifact || parsed.events[0].ObservedAt == nil ||
		parsed.events[0].Ts.Format(time.RFC3339) != "2026-09-01T12:00:00Z" {
		t.Fatalf("mixed artifact/observation semantics = %#v", parsed)
	}
}

func TestAuditV3InvalidAndSentinelObservations(t *testing.T) {
	for _, value := range []string{"invalid", "0001-01-01T00:00:00Z", "1601-01-01T00:00:00Z"} {
		line := strings.Replace(auditV3Observed, "2026-10-04T08:01:00Z", value, 1)
		parsed := parseInputLine("audit-v3", FormatAuditTrail, lineWork{line: line}, types.NewRegistry())
		if parsed.fallback || len(parsed.events) != 1 || parsed.events[0].ObservedAt != nil ||
			!timeline.IsUntimedEvent(parsed.events[0]) || parsed.events[0].RawRecord != line {
			t.Fatalf("invalid observation %q: %#v", value, parsed)
		}
		if value == "invalid" && (parsed.diagnostic == nil || parsed.diagnostic.kind != diagnosticInvalidTimestamp) {
			t.Fatalf("invalid observation missing diagnostic: %#v", parsed)
		}
	}
}

func TestAuditV3InitObjectsRemainStructured(t *testing.T) {
	for _, test := range []struct{ line, objectType, hostname, scanID, evidence string }{
		{auditV3System, "system information", "HOST-A", "", `"cpu_count":4`},
		{auditV3Invocation, "THOR invocation information", "", "scan-a", `"active_modules":["Filescan"]`},
	} {
		parsed := parseInputLine("audit-v3", FormatAuditTrail, lineWork{line: test.line}, types.NewRegistry())
		if parsed.fallback || parsed.diagnostic != nil || len(parsed.events) != 1 {
			t.Fatalf("Init parse = %#v", parsed)
		}
		event := parsed.events[0]
		if event.ObjectType != test.objectType || event.Hostname != test.hostname || event.ScanID != test.scanID ||
			event.Module != "Init" || event.RecordKind != "message" || event.ObservedAt == nil ||
			!timeline.IsUntimedEvent(event) || !strings.Contains(event.RawObject, test.evidence) || event.RawRecord != test.line {
			t.Fatalf("Init normalization = %#v", event)
		}
	}
}

func TestRunAuditV3PreservesIdentityAndConservativeCoverage(t *testing.T) {
	lines := []string{auditV3Startup, auditV3System, auditV3Invocation, auditV3Observed, auditV3File,
		`{"type":"THOR audit message","time":"2026-10-04T08:02:00Z","level":"Info","module":"Report","message":"Assessments","fields":{"assessments":{"warnings":1}},"log_version":"v3.0.0"}`,
		`{"type":"THOR audit message","time":"2026-10-04T08:02:01Z","level":"Info","module":"Report","message":"Messages","fields":{"messages":{"infos":3}},"log_version":"v3.0.0"}`,
		`{"type":"THOR audit message","time":"2026-10-04T08:02:02Z","level":"Info","module":"Report","message":"Thor Scan finished","fields":{"end_time":"2026-10-04T08:02:02Z"},"log_version":"v3.0.0"}`,
	}
	caseDir := filepath.Join(t.TempDir(), "case")
	path := writeLogFile(t, "audit.jsonl", strings.Join(lines, "\n")+"\n")
	result, err := Run(Config{LogPaths: []string{path}, CaseName: "audit-v3", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 4})
	if err != nil {
		t.Fatal(err)
	}
	if result.SourceRecords != 8 || result.NormalizedLines != 8 || result.Diagnostics != 0 || result.FallbackLines != 0 ||
		result.AssessmentSourceRecords != 2 || result.TimedAssessmentRecords != 1 || result.DetectionBearingSourceRecords != 1 ||
		result.TimelineTimedRows != 1 || result.ObservationOnlyRows != 6 || result.FullyUntimedRows != 1 {
		t.Fatalf("audit counts = %#v", result)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(meta.Hostnames) != 1 || meta.Hostnames[0] != "HOST-A" || meta.SourceFormat != "audit_trail" ||
		meta.Ingestion == nil || meta.Ingestion.Coverage != fileScanCoverageUnknown ||
		meta.Ingestion.Health != fileScanHealthHealthy || meta.Ingestion.Completeness != fileScanCompletenessReported ||
		meta.Ingestion.PopulationEligibleScans != 0 || meta.Ingestion.ReportedCompleteScans != 1 || len(meta.Ingestion.Scans) != 1 {
		t.Fatalf("audit metadata = %#v", meta)
	}
	scan := meta.Ingestion.Scans[0]
	if scan.ScanID != "scan-a" || scan.Hostname != "HOST-A" || !scan.FinishObserved || scan.PopulationEligible ||
		scan.ReportedAssessments["warnings"] != 1 || scan.Coverage != fileScanCoverageUnknown {
		t.Fatalf("audit scan evidence = %#v", scan)
	}
	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	events, err := engine.GetEvents(storage.EventsFilter{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events.Events {
		if event.SourceLine == 1 {
			if event.Hostname != "" || event.ScanID != "" {
				t.Fatalf("attributed startup before Init: %#v", event)
			}
		} else if event.SourceLine >= 3 && (event.Hostname != "HOST-A" || event.ScanID != "scan-a") {
			t.Fatalf("missing inherited Init identity: %#v", event)
		}
	}
}

func TestAuditV3IdentityDoesNotLeakAcrossScans(t *testing.T) {
	var identity auditSourceIdentity
	identity.Observe(auditV3System)
	identity.Observe(auditV3Invocation)
	identity.Observe(auditV3Startup)
	if identity != (auditSourceIdentity{}) {
		t.Fatalf("new startup inherited previous scan identity: %#v", identity)
	}
	identity.Observe(auditV3System)
	identity.Observe(auditV3Invocation)
	identity.Observe(strings.Replace(auditV3System, "HOST-A", "HOST-B", 1))
	if identity.Hostname != "HOST-B" || identity.ScanID != "" {
		t.Fatalf("new system inherited previous scan ID: %#v", identity)
	}
}
