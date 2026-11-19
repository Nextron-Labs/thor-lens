package importer

import (
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
)

// Timestamp edge cases that other tests do not pin. DST gaps and overlaps
// (log_time_dst_test.go), offsets after a space and impossible log-line dates
// (internal/types), sentinels and unset times (unset_dates_test.go), the
// storage range and FILETIME overflow have their own tests.

// edgeCaseForm writes a time value into one input format.
type edgeCaseForm struct {
	name   string
	format LogFormat
	kind   string
	line   func(value string) string
}

// edgeCaseStructuredForms carry the value in a structured time field.
var edgeCaseStructuredForms = []edgeCaseForm{
	{"legacy audit", FormatAuditTrail, "MODIFIED", func(value string) string {
		return `{"id":"f","object":{"type":"file","path":"C:\\a.txt"},"timestamps":{"MODIFIED":"` + value + `"},"reasons":null,"references":null}`
	}},
	{"v3 audit", FormatAuditTrail, "MODIFIED", func(value string) string {
		return `{"type":"THOR audit record","id":"f","object":{"type":"file","path":"C:\\a.txt"},"timestamps":{"MODIFIED":"` + value + `","OBSERVED":"2026-10-04T08:01:00Z"},"reasons":null,"references":null,"log_version":"v3.0.0"}`
	}},
	{"standard v3", FormatThorLog, "MODIFIED", func(value string) string {
		return `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-10-04T08:01:00Z","hostname":"HOST1","module":"Filescan","scan_id":"scan-1"},"message":"File assessment","subject":{"type":"file","path":"C:\\a.txt","file_times":{"modified":"` + value + `"}}}`
	}},
	{"standard v2", FormatThorLog, "LOGGED", func(value string) string {
		return `{"time":"` + value + `","hostname":"HOST1","level":"Info","module":"Filescan","message":"File assessment","log_version":"v2.0.0"}`
	}},
	{"log line object time", FormatAuditTrail, "LOG_TIME", func(value string) string {
		return `{"id":"l","object":{"type":"log line","line_index":1,"time":"` + value + `","line":"no time here"},"timestamps":{},"reasons":null,"references":null}`
	}},
}

// edgeCaseLogLinePrefix carries the value as the prefix of a log line.
var edgeCaseLogLinePrefix = edgeCaseForm{"log line prefix", FormatAuditTrail, timeline.ExtractedLogTimeKind, func(prefix string) string {
	return `{"id":"l","object":{"type":"log line","line_index":1,"line":"` + prefix + ` Info CBS Starting TrustedInstaller initialization."},"timestamps":{},"reasons":null,"references":null}`
}}

// edgeCaseParse parses value in form with a Europe/Berlin log timezone and
// returns the record's single event and its diagnostic kind, if any.
func edgeCaseParse(t *testing.T, form edgeCaseForm, value string) (timeline.Event, string) {
	t.Helper()
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	parsed := parseInputLine("edge", form.format, lineWork{lineNum: 1, line: form.line(value), sourceFile: "edge.jsonl"}, types.NewRegistryWithLogLocation(berlin))
	if parsed.fallback || len(parsed.events) != 1 {
		t.Fatalf("fallback=%v events=%d, want one normalized event", parsed.fallback, len(parsed.events))
	}
	diagnostic := ""
	if parsed.diagnostic != nil {
		diagnostic = parsed.diagnostic.kind
	}
	return parsed.events[0], diagnostic
}

// A zone-less structured time is read as UTC in every format, whatever the
// log timezone; that timezone applies only to the prefix of a log line.
func TestZonelessStructuredTimeIsUTCAndOnlyLogLinePrefixesUseTheLogTimezone(t *testing.T) {
	for _, form := range edgeCaseStructuredForms {
		for _, value := range []string{"2026-07-20T11:41:18", "2026-07-20T11:41:18.5"} {
			t.Run(form.name+" "+value, func(t *testing.T) {
				event, diagnostic := edgeCaseParse(t, form, value)
				if got, want := event.Ts.UTC().Format(time.RFC3339Nano), value+"Z"; event.TimeKind != form.kind || got != want || diagnostic != "" {
					t.Fatalf("event %s %s, diagnostic %q; want %s %s and none", event.TimeKind, got, diagnostic, form.kind, want)
				}
			})
		}
	}
	event, _ := edgeCaseParse(t, edgeCaseLogLinePrefix, "2026-07-20 11:41:18,")
	if got := event.Ts.UTC().Format(time.RFC3339Nano); event.TimeKind != timeline.ExtractedLogTimeKind || got != "2026-07-20T09:41:18Z" {
		t.Fatalf("log line prefix event %s %s, want %s 2026-07-20T09:41:18Z (CEST)", event.TimeKind, got, timeline.ExtractedLogTimeKind)
	}
}

// A leap second, an impossible date and a space between date and time leave
// a record untimed. Structured fields report the value as invalid_timestamp,
// except the time of a log line object, which the handler skips silently.
func TestLeapSecondsAndImpossibleDatesLeaveTheRecordUntimed(t *testing.T) {
	for _, form := range edgeCaseStructuredForms {
		for _, value := range []string{"2026-07-20T23:59:60Z", "2026-02-30T12:00:00Z", "2026-07-20 11:41:18Z"} {
			t.Run(form.name+" "+value, func(t *testing.T) {
				event, diagnostic := edgeCaseParse(t, form, value)
				wantDiagnostic := diagnosticInvalidTimestamp
				if form.kind == "LOG_TIME" {
					wantDiagnostic = ""
				}
				if !timeline.IsUntimedEvent(event) || diagnostic != wantDiagnostic {
					t.Fatalf("event %s %s, diagnostic %q; want untimed and %q", event.TimeKind, event.Ts.UTC().Format(time.RFC3339Nano), diagnostic, wantDiagnostic)
				}
			})
		}
	}
	if event, diagnostic := edgeCaseParse(t, edgeCaseLogLinePrefix, "2026-07-20 23:59:60,"); !timeline.IsUntimedEvent(event) || diagnostic != "" {
		t.Fatalf("log line prefix with a leap second: event %s, diagnostic %q; want untimed and none", event.TimeKind, diagnostic)
	}
}

// Structured times keep up to nine fractional digits and drop the rest; a
// comma may separate them. A log line prefix with more than nine digits is
// not a time. Any fraction is labelled nanosecond precision, a whole second
// second precision.
func TestFractionalSecondsAndTheirPrecision(t *testing.T) {
	for _, test := range []struct {
		value, want, precision string
	}{
		{"2026-07-20T11:41:18Z", "2026-07-20T11:41:18Z", "second"},
		{"2026-07-20T11:41:18.5Z", "2026-07-20T11:41:18.5Z", "nanosecond"},
		{"2026-07-20T11:41:18,5Z", "2026-07-20T11:41:18.5Z", "nanosecond"},
		{"2026-07-20T11:41:18.123Z", "2026-07-20T11:41:18.123Z", "nanosecond"},
		{"2026-07-20T11:41:18.123456Z", "2026-07-20T11:41:18.123456Z", "nanosecond"},
		{"2026-07-20T11:41:18.1234567Z", "2026-07-20T11:41:18.1234567Z", "nanosecond"},
		{"2026-07-20T11:41:18.123456789Z", "2026-07-20T11:41:18.123456789Z", "nanosecond"},
		{"2026-07-20T11:41:18.1234567891Z", "2026-07-20T11:41:18.123456789Z", "nanosecond"},
		{"2026-07-20T11:41:18.000Z", "2026-07-20T11:41:18Z", "second"},
	} {
		for _, form := range edgeCaseStructuredForms {
			t.Run(form.name+" "+test.value, func(t *testing.T) {
				event, _ := edgeCaseParse(t, form, test.value)
				if got := event.Ts.UTC().Format(time.RFC3339Nano); got != test.want || event.TsPrecision != test.precision {
					t.Fatalf("event %s precision %s, want %s precision %s", got, event.TsPrecision, test.want, test.precision)
				}
			})
		}
	}

	for _, test := range []struct {
		prefix, want, precision string
	}{
		{"2026-07-20 11:41:18,", "2026-07-20T09:41:18Z", "second"},
		{"2026-07-20 11:41:18.1,", "2026-07-20T09:41:18.1Z", "nanosecond"},
		{"2026-07-20 11:41:18,123,", "2026-07-20T09:41:18.123Z", "nanosecond"},
		{"2026-07-20 11:41:18.123456789,", "2026-07-20T09:41:18.123456789Z", "nanosecond"},
		{"2026-07-20 11:41:18.1234567891,", "", timeline.UntimedTsPrecision},
	} {
		t.Run(edgeCaseLogLinePrefix.name+" "+test.prefix, func(t *testing.T) {
			event, _ := edgeCaseParse(t, edgeCaseLogLinePrefix, test.prefix)
			if test.want == "" {
				if !timeline.IsUntimedEvent(event) || event.TsPrecision != test.precision {
					t.Fatalf("event %s precision %s, want untimed", event.TimeKind, event.TsPrecision)
				}
				return
			}
			if got := event.Ts.UTC().Format(time.RFC3339Nano); got != test.want || event.TsPrecision != test.precision {
				t.Fatalf("event %s precision %s, want %s precision %s", got, event.TsPrecision, test.want, test.precision)
			}
		})
	}
}
