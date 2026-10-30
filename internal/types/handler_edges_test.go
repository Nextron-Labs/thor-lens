package types

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Handler branches that TestHandlersMatchGoldenOutput does not reach: reason
// match values of every JSON kind, how repeated and overlapping matches merge,
// the length bound of a reason entity, which references name a log source, and
// the order and de-duplication of object timestamps.

// A reason match value is shown as text: numbers without exponent, booleans
// as words, the data of a nested object, whitespace collapsed. Arrays, null,
// empty values and "-" are left out, as are event-log metadata fields.
func TestReasonEntityReadsMatchValuesOfEveryJSONKind(t *testing.T) {
	reasons := json.RawMessage(`[{"summary":"Sigma rule Kinds","signature":{"score":70},"matched":[
		{"data":4688,"field":"/entry/Data_1"},
		{"data":2.5,"field":"/entry/Data_2"},
		{"data":1e21,"field":"/entry/Data_3"},
		{"data":true,"field":"/entry/Data_4"},
		{"data":{"data":{"data":"  nested   value "}},"field":"/entry/Data_5"},
		{"data":["array"],"field":"/entry/Data_6"},
		{"data":null,"field":"/entry/Data_7"},
		{"data":"-","field":"/entry/Data_8"},
		{"data":"","field":"/entry/Data_9"},
		{"data":"Security","field":"/entry/Channel"},
		{"data":"HOST-1","field":"entry.Computer"}
	]}]`)
	got := (&EventlogHandler{}).ExtractEntityWithReasons(nil, reasons)
	want := "Sigma rule Kinds · 4688 · 2.5 · 1000000000000000000000 · true · nested value"
	if got != want {
		t.Fatalf("ExtractEntityWithReasons() = %q, want %q", got, want)
	}
}

// Reasons without any summary give no reason entity, so an event-log entry
// falls back to the entity of its object.
func TestReasonEntityNeedsASummary(t *testing.T) {
	object := NewObject(json.RawMessage(`{"type":"eventlog entry","entry":{"Computer":"HOST-1"}}`))
	reasons := json.RawMessage(`[{"summary":"  ","signature":{"score":70},"matched":[{"data":"cmd.exe","field":"/entry/CommandLine"}]},{"signature":{"score":10}}]`)
	if got := (&EventlogHandler{}).ExtractEntityWithReasons(object, reasons); got != "HOST-1" {
		t.Fatalf("ExtractEntityWithReasons() = %q, want the object entity HOST-1", got)
	}
}

// Matches that differ only in case are one match. Of two matches of four or
// more characters where one contains the other, the longer one is kept, at
// the place of the first fragment it replaces. Shorter matches never merge.
func TestReasonEntityMergesRepeatedAndContainedMatches(t *testing.T) {
	reasons := json.RawMessage(`[{"summary":"YARA rule Merge","signature":{"score":70},"matched":[
		{"data":"cmd.exe","field":"/entry/CommandLine"},
		{"data":"Add-MpPreference","field":"/entry/CommandLine"},
		{"data":"CMD.EXE","field":"/entry/CommandLine"},
		{"data":"ExclusionPath","field":"/entry/CommandLine"},
		{"data":"Add-MpPreference -ExclusionPath","field":"/entry/CommandLine"},
		{"data":"Exclusion","field":"/entry/CommandLine"},
		{"data":"abc","field":"/entry/CommandLine"},
		{"data":"abcd","field":"/entry/CommandLine"}
	]}]`)
	got := (&EventlogHandler{}).ExtractEntityWithReasons(nil, reasons)
	want := "YARA rule Merge · cmd.exe · Add-MpPreference -ExclusionPath · abc · abcd"
	if got != want {
		t.Fatalf("ExtractEntityWithReasons() = %q, want %q", got, want)
	}
}

// A reason entity stays within 200 characters: the summary is cut to 120 and
// each match to 60, and matches that still do not fit are dropped from the end
// and counted as omitted.
func TestReasonEntityStaysWithinItsLengthBound(t *testing.T) {
	match := func(letter string) string {
		return `{"data":"` + strings.Repeat(letter, 70) + `","field":"/entry/CommandLine"}`
	}
	summary := strings.Repeat("S", 130)
	for _, test := range []struct {
		name    string
		reasons string
		want    string
	}{
		{
			name:    "one reason",
			reasons: `[{"summary":"` + summary + `","signature":{"score":70},"matched":[` + strings.Join([]string{match("a"), match("b"), match("c"), match("d"), match("e")}, ",") + `]}]`,
			want:    strings.Repeat("S", 117) + "... · " + strings.Repeat("a", 57) + "... · +4 matches",
		},
		{
			name: "two reasons",
			reasons: `[{"summary":"` + summary + `","signature":{"score":70},"matched":[` + strings.Join([]string{match("a"), match("b"), match("c"), match("d"), match("e")}, ",") + `]},` +
				`{"summary":"Second","signature":{"score":10},"matched":[]}]`,
			want: strings.Repeat("S", 117) + "... · +1 reasons, +5 matches",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := (&EventlogHandler{}).ExtractEntityWithReasons(nil, json.RawMessage(test.reasons))
			if got != test.want || len([]rune(got)) > matchedEntityMaxLength {
				t.Fatalf("ExtractEntityWithReasons() = %q (%d characters), want %q", got, len([]rune(got)), test.want)
			}
		})
	}
}

// Only an origin reference names the source of a log line, matched without
// regard to case, surrounding space or the path separator. Unreadable
// references and other relations name none, so a source-specific grammar
// such as AnyDesk's UTC trace time is not applied.
func TestLogLineSourceComesOnlyFromAnOriginReference(t *testing.T) {
	object := NewObject(json.RawMessage(`{"type":"log line","line_index":1,"line":"   info 2026-08-03 18:54:22.141  installer   3596   8596  main - Command Line params"}`))
	handler := &LogLineHandler{defaultLocation: time.FixedZone("Test+02", 2*60*60)}
	for _, test := range []struct {
		name       string
		references string
		want       string
	}{
		{"origin", `[{"target_id":"File:C:\\ProgramData\\AnyDesk\\ad_svc.trace","relation_name":"origin"}]`, "2026-08-03T18:54:22.141Z"},
		{"origin in other case and space", `[{"target_id":" File:C:/PROGRAMDATA/AnyDesk/AD.TRACE ","relation_name":" Origin "}]`, "2026-08-03T18:54:22.141Z"},
		{"origin after another relation", `[{"target_id":"File:C:\\Temp\\other.log","relation_name":"parent"},{"target_id":"File:C:\\ProgramData\\AnyDesk\\ad.trace","relation_name":"origin"}]`, "2026-08-03T18:54:22.141Z"},
		{"another relation", `[{"target_id":"File:C:\\ProgramData\\AnyDesk\\ad_svc.trace","relation_name":"parent"}]`, ""},
		{"unreadable references", `{"target_id":"File:C:\\ProgramData\\AnyDesk\\ad_svc.trace","relation_name":"origin"}`, ""},
		{"no references", `null`, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := handler.ExtractTimestampsWithReferences(object, map[string]string{}, json.RawMessage(test.references))
			if test.want == "" {
				if len(got) != 0 {
					t.Fatalf("ExtractTimestampsWithReferences() = %#v, want no candidates", got)
				}
				return
			}
			if len(got) != 1 || got[0].Value.UTC().Format(time.RFC3339Nano) != test.want {
				t.Fatalf("ExtractTimestampsWithReferences() = %#v, want one candidate at %s", got, test.want)
			}
		})
	}
}

// The generic object search returns its timestamps by time, equal times by
// kind, and one candidate for a kind found twice at the same time, such as the
// same field in two array elements. A kind joins the path segments, trimmed and
// upper-cased, with "-" as "_".
func TestObjectTimestampsAreOrderedAndRepeatsDropped(t *testing.T) {
	object := NewObject(json.RawMessage(`{
		"type":"file",
		"b_time":"2026-01-01T00:00:00Z",
		"a_time":"2026-01-01T00:00:00Z",
		"entries":[{"modified":"2025-01-01T00:00:00Z"},{"modified":"2025-01-01T00:00:00Z"},{"modified":"2025-06-01T00:00:00Z"}],
		" link-info ":{"created":130960800000000000},
		"note":"2020-01-01T00:00:00Z"
	}`))
	var got []string
	for _, candidate := range ExtractObjectTimestamps(object) {
		got = append(got, candidate.TimeKind+"@"+candidate.Value.UTC().Format(time.RFC3339))
	}
	want := []string{
		"LINK_INFO_CREATED@2016-01-01T00:00:00Z",
		"ENTRIES_MODIFIED@2025-01-01T00:00:00Z",
		"ENTRIES_MODIFIED@2025-06-01T00:00:00Z",
		"A_TIME@2026-01-01T00:00:00Z",
		"B_TIME@2026-01-01T00:00:00Z",
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("ExtractObjectTimestamps() = %v, want %v", got, want)
	}
}
