package importer

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
)

// distinctCounters returns Counters whose fields hold the distinct values
// start, start+1, ... in declaration order.
func distinctCounters(t *testing.T, start int64) Counters {
	t.Helper()
	var counters Counters
	value := reflect.ValueOf(&counters).Elem()
	for index := 0; index < value.NumField(); index++ {
		if value.Field(index).Kind() != reflect.Int64 {
			t.Fatalf("Counters.%s is %s; every counter must be an int64 sum", value.Type().Field(index).Name, value.Field(index).Kind())
		}
		value.Field(index).SetInt(start + int64(index))
	}
	return counters
}

func TestCountersAddCoversEveryField(t *testing.T) {
	target := distinctCounters(t, 1)
	other := distinctCounters(t, 1000)
	otherBefore := other
	target.Add(other)

	got := reflect.ValueOf(target)
	for index := 0; index < got.NumField(); index++ {
		want := int64(1+index) + int64(1000+index)
		if got.Field(index).Int() != want {
			t.Errorf("Add did not sum Counters.%s: got %d, want %d", got.Type().Field(index).Name, got.Field(index).Int(), want)
		}
	}
	if other != otherBefore {
		t.Errorf("Add modified its argument: %+v, was %+v", other, otherBefore)
	}
}

// Counters that Progress does not carry. Adding a counter to Counters forces
// a decision here: report it in Progress or list it.
var countersNotInProgress = map[string]bool{
	"UntimedRows":       true,
	"NormalizedLines":   true,
	"FallbackLines":     true,
	"ExtractedLogTimes": true,
	"ParseErrors":       true,
	"TimestampErrors":   true,
	"BlankLines":        true,
}

func TestCountersProgressReportsEveryCounterProgressCarries(t *testing.T) {
	counters := distinctCounters(t, 1)
	progress := counters.progress(ProgressPhaseFinalizing, 7)
	if progress.Phase != ProgressPhaseFinalizing || progress.FileCount != 7 || progress.CurrentFile != "" || progress.FileIndex != 0 {
		t.Fatalf("progress() header = %+v", progress)
	}
	if progress.TotalBytes != 0 {
		t.Fatalf("progress() set TotalBytes = %d; the reporter owns it", progress.TotalBytes)
	}

	source := reflect.ValueOf(counters)
	snapshot := reflect.ValueOf(progress)
	for index := 0; index < source.NumField(); index++ {
		name := source.Type().Field(index).Name
		target := name
		if name == "InputBytes" {
			target = "ProcessedBytes"
		}
		field := snapshot.FieldByName(target)
		if !field.IsValid() {
			if !countersNotInProgress[name] {
				t.Errorf("Counters.%s is neither reported in Progress nor listed in countersNotInProgress", name)
			}
			continue
		}
		if countersNotInProgress[name] {
			t.Errorf("Counters.%s is listed in countersNotInProgress but Progress carries it", name)
		}
		if field.Int() != source.Field(index).Int() {
			t.Errorf("Progress.%s = %d, want Counters.%s = %d", target, field.Int(), name, source.Field(index).Int())
		}
	}
}

func TestCountersFileProgressNamesTheFile(t *testing.T) {
	counters := distinctCounters(t, 1)
	snapshot := counters.fileProgress(ProgressPhaseDetecting, 3, 1, "/evidence/b.jsonl")
	want := counters.progress(ProgressPhaseDetecting, 3)
	want.CurrentFile = "/evidence/b.jsonl"
	want.FileIndex = 2
	if snapshot != want {
		t.Fatalf("fileProgress() = %+v, want %+v", snapshot, want)
	}
}

func TestCountersFillMetaCopiesEveryCounter(t *testing.T) {
	counters := distinctCounters(t, 1)
	var meta timeline.CaseMeta
	counters.fillMeta(&meta)

	source := reflect.ValueOf(counters)
	target := reflect.ValueOf(meta)
	for index := 0; index < source.NumField(); index++ {
		name := source.Type().Field(index).Name
		metaName := name
		if name == "Diagnostics" {
			metaName = "ImportDiagnostics"
		}
		field := target.FieldByName(metaName)
		if !field.IsValid() {
			t.Errorf("CaseMeta has no field %s for Counters.%s", metaName, name)
			continue
		}
		if field.Int() != source.Field(index).Int() {
			t.Errorf("CaseMeta.%s = %d, want Counters.%s = %d", metaName, field.Int(), name, source.Field(index).Int())
		}
	}
	// Everything fillMeta set is a counter: nothing else in the metadata moved.
	counted := meta
	for index := 0; index < source.NumField(); index++ {
		name := source.Type().Field(index).Name
		if name == "Diagnostics" {
			name = "ImportDiagnostics"
		}
		reflect.ValueOf(&counted).Elem().FieldByName(name).SetInt(0)
	}
	if !reflect.DeepEqual(counted, timeline.CaseMeta{}) {
		t.Errorf("fillMeta set fields other than the counters: %+v", counted)
	}
}

// Result.MarshalJSON writes an explicit wire struct. This guards it against
// silently dropping a field that is added to Result or Counters later.
func TestResultJSONRoundTripKeepsEveryField(t *testing.T) {
	var original Result
	next := int64(0)
	fillWithDistinctValues(t, reflect.ValueOf(&original).Elem(), &next)
	if len(original.FileResults) != 1 || original.SkippedFiles == nil || original.SourceObjectTypeCounts == nil {
		t.Fatalf("fillWithDistinctValues left fields empty: %#v", original)
	}

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal Result: %v", err)
	}
	var decoded Result
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal Result: %v", err)
	}
	if !reflect.DeepEqual(decoded, original) {
		t.Fatalf("Result changed in a JSON round trip (a field is missing from Result.MarshalJSON?):\noriginal: %#v\ndecoded:  %#v\njson: %s", original, decoded, data)
	}
}

// fillWithDistinctValues sets every settable field below value to a distinct
// non-zero value: counters, strings, string slices, int64 maps, nested
// structs and one-element slices of structs.
func fillWithDistinctValues(t *testing.T, value reflect.Value, next *int64) {
	t.Helper()
	switch value.Kind() {
	case reflect.Int, reflect.Int64:
		*next++
		value.SetInt(*next)
	case reflect.String:
		*next++
		value.SetString("value-" + strconv.FormatInt(*next, 10))
	case reflect.Map:
		if value.Type().Key().Kind() != reflect.String || value.Type().Elem().Kind() != reflect.Int64 {
			t.Fatalf("unsupported map type %s", value.Type())
		}
		*next++
		value.Set(reflect.MakeMap(value.Type()))
		value.SetMapIndex(reflect.ValueOf("key-"+strconv.FormatInt(*next, 10)), reflect.ValueOf(*next))
	case reflect.Slice:
		element := reflect.New(value.Type().Elem()).Elem()
		fillWithDistinctValues(t, element, next)
		value.Set(reflect.Append(reflect.MakeSlice(value.Type(), 0, 1), element))
	case reflect.Struct:
		for index := 0; index < value.NumField(); index++ {
			if value.Type().Field(index).IsExported() {
				fillWithDistinctValues(t, value.Field(index), next)
			}
		}
	default:
		t.Fatalf("unsupported kind %s", value.Kind())
	}
}

// TestRecordAccountingMatchesTheLiveProjection counts every line of the
// accounting, golden and benchmark fixtures as a whole-file import does
// (Counters.addRecord, importAggregates.addRecord) and as the live projection
// does (accumulateLiveParsedLine), and expects the same counters, counts by
// type, basis and kind, host names and time range. The lines include
// fallback and diagnostic lines of both formats.
func TestRecordAccountingMatchesTheLiveProjection(t *testing.T) {
	inputs := []struct {
		format LogFormat
		lines  []string
	}{
		{FormatThorLog, append(accountingThorLogLines(), benchmarkThorLogLines(300)...)},
		{FormatAuditTrail, append(append(accountingAuditTrailLines(), importGoldenAuditLines()...), benchmarkAuditTrailLines(300)...)},
	}
	run := &importRun{cfg: Config{CaseName: "accounting"}, registry: types.NewRegistryWithLogLocation(time.UTC)}
	var counts Counters
	aggregates := newImportAggregates()
	delta := newLiveDelta()
	hostnames := make(map[string]struct{})
	for _, input := range inputs {
		for index, line := range input.lines {
			if strings.TrimSpace(line) == "" {
				continue
			}
			parsed := run.parseLine(inputFile{format: input.format}, lineWork{lineNum: int64(index + 1), line: line, sourceFile: "accounting.jsonl"})
			counts.InputLines++
			counts.addRecord(parsed)
			aggregates.addRecord(parsed)
			accumulateLiveParsedLine(&delta, hostnames, parsed)
		}
	}

	if counts != delta.Result.Counters {
		t.Errorf("counters differ:\nimport %+v\nlive   %+v", counts, delta.Result.Counters)
	}
	for _, field := range []struct {
		name      string
		got, want any
	}{
		{"object type counts", aggregates.objectTypeCounts, delta.ObjectTypeCounts},
		{"source object type counts", aggregates.sourceObjectTypeCounts, delta.Result.SourceObjectTypeCounts},
		{"time basis counts", aggregates.timeBasisCounts, delta.Result.TimeBasisCounts},
		{"record kind counts", aggregates.recordKindCounts, delta.Result.RecordKindCounts},
		{"host names", aggregates.hostnameSet, hostnames},
		{"first time", aggregates.minTs, delta.MinTs.UTC()},
		{"last time", aggregates.maxTs, delta.MaxTs.UTC()},
	} {
		if !reflect.DeepEqual(field.got, field.want) {
			t.Errorf("%s differ:\nimport %v\nlive   %v", field.name, field.got, field.want)
		}
	}
	// Every counter that addRecord adds to is exercised.
	value := reflect.ValueOf(counts)
	for index := 0; index < value.NumField(); index++ {
		name := value.Type().Field(index).Name
		if name != "InputBytes" && name != "BlankLines" && value.Field(index).Int() == 0 {
			t.Errorf("no line adds to %s", name)
		}
	}
	if len(aggregates.hostnameSet) < 2 || len(aggregates.timeBasisCounts) < 3 {
		t.Errorf("host names %v, time bases %v: want several of each", aggregates.hostnameSet, aggregates.timeBasisCounts)
	}
}
