package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPopulationCohortsKeepCompletedAndReceivingPopulationsSeparate(t *testing.T) {
	scans := make([]PopulationScanSummary, 0, 123)
	matches := make([]populationScanMatch, 0, 73)

	// Reusing the same scan ID across all hosts must not collapse identities.
	for index := 0; index < 100; index++ {
		hostname := fmt.Sprintf("COMPLETE-%03d", index)
		scans = append(scans, PopulationScanSummary{
			Hostname: hostname, ScanID: "shared-scan-id", ScanState: string(ScanStateComplete),
			PopulationEligible: true,
		})
		if index < 70 {
			matches = append(matches, populationSemanticMatch(hostname, "shared-scan-id"))
		}
	}
	for index := 0; index < 20; index++ {
		hostname := fmt.Sprintf("RECEIVING-%03d", index)
		scans = append(scans, PopulationScanSummary{
			Hostname: hostname, ScanID: "shared-scan-id", ScanState: string(ScanStateReceiving),
		})
		if index < 2 {
			matches = append(matches, populationSemanticMatch(hostname, "shared-scan-id"))
		}
	}
	for index := 0; index < 3; index++ {
		hostname := fmt.Sprintf("INELIGIBLE-%03d", index)
		scans = append(scans, PopulationScanSummary{
			Hostname: hostname, ScanID: "shared-scan-id", ScanState: string(ScanStateComplete),
			PopulationEligible: false,
		})
		if index == 0 {
			matches = append(matches, populationSemanticMatch(hostname, "shared-scan-id"))
		}
	}

	cohorts := buildPopulationCohorts(scans, matches)
	completed := populationTestCohort(t, cohorts, populationCohortCompletedEligible)
	if completed.TotalScans != 100 || completed.TotalHosts != 100 ||
		completed.Matches.AffectedScans != 70 || completed.Matches.AffectedHosts != 70 ||
		!completed.AbsenceIsNegativeEvidence {
		t.Fatalf("completed cohort = %#v, want 70/100 prevalence", completed)
	}
	receiving := populationTestCohort(t, cohorts, populationCohortReceiving)
	if receiving.TotalScans != 20 || receiving.TotalHosts != 20 ||
		receiving.Matches.AffectedScans != 2 || receiving.Matches.AffectedHosts != 2 ||
		receiving.AbsenceIsNegativeEvidence {
		t.Fatalf("receiving cohort = %#v, want 2/20 observed so far without negative evidence", receiving)
	}
	ineligible := populationTestCohort(t, cohorts, populationCohortCompletedIneligible)
	if ineligible.TotalScans != 3 || ineligible.Matches.AffectedScans != 1 ||
		ineligible.AbsenceIsNegativeEvidence {
		t.Fatalf("completed-ineligible cohort = %#v, want matches outside the prevalence denominator", ineligible)
	}

	noMatches := populationTestCohort(t, buildPopulationCohorts(scans, nil), populationCohortReceiving)
	if noMatches.TotalScans != 20 || noMatches.Matches.AffectedScans != 0 || noMatches.AbsenceIsNegativeEvidence {
		t.Fatalf("zero-match receiving cohort = %#v, want 0/20 observed so far without negative evidence", noMatches)
	}
}

func TestPopulationCohortsReportRepeatedHostScansInBothUnits(t *testing.T) {
	scans := []PopulationScanSummary{
		{Hostname: "HOST-A", ScanID: "scan-old", ScanState: string(ScanStateComplete), PopulationEligible: true},
		{Hostname: "HOST-A", ScanID: "scan-new", ScanState: string(ScanStateComplete), PopulationEligible: true},
		{Hostname: "HOST-B", ScanID: "scan-old", ScanState: string(ScanStateComplete), PopulationEligible: true},
	}
	matches := []populationScanMatch{
		populationSemanticMatch("HOST-A", "scan-old"),
		populationSemanticMatch("HOST-B", "scan-old"),
	}

	completed := populationTestCohort(t, buildPopulationCohorts(scans, matches), populationCohortCompletedEligible)
	if completed.TotalScans != 3 || completed.TotalHosts != 2 ||
		completed.Matches.AffectedScans != 2 || completed.Matches.AffectedHosts != 2 {
		t.Fatalf("repeated-host cohort = %#v, want 2/3 scans and 2/2 hosts", completed)
	}
}

func TestAnalyzePopulationHostPagingHasStableTieBreaker(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 8, 23, 5, 0, 0, 0, time.UTC)
	for index, hostname := range []string{"host-c", "HOST-A", " Host-B "} {
		event := populationTestEvent(
			fmt.Sprintf("event-%d", index), fmt.Sprintf("object-%d", index), base.Add(time.Duration(index)*time.Minute),
			"MODIFIED", hostname, "same-scan-id", fmt.Sprintf("%d.jsonl", index), 1, 50, `[]`,
			fmt.Sprintf(`{"type":"file","path":"C:\\same-%d"}`, index),
		)
		if err := writer.Write(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	var got []string
	for offset := 0; offset < 3; offset++ {
		result, err := engine.AnalyzePopulationContext(context.Background(), PopulationQuery{
			Filter: EventsFilter{IncludeUntimed: true},
			Limits: PopulationLimits{
				HostSummaries: 1, HostOffset: offset, DistributionValues: 1, RepresentativeSamples: 1,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Hosts) != 1 {
			t.Fatalf("page %d hosts = %#v", offset, result.Hosts)
		}
		got = append(got, result.Hosts[0].Hostname)
	}
	if got[0] != "HOST-A" || got[1] != " Host-B " || got[2] != "host-c" {
		t.Fatalf("tied population pages = %#v, want normalized hostname order", got)
	}
}

// TestPopulationScanGroupsTreatAMissingScoreAsSQLNull pins the NULL semantics
// of the SQL that the scan groups replace: a group without any score adds
// nothing to the maximum, which falls back to 0, and its host sorts after
// every scored host, as DuckDB orders a NULL maximum last.
func TestPopulationScanGroupsTreatAMissingScoreAsSQLNull(t *testing.T) {
	unscored := populationSemanticMatch("HOST-A", "scan-a")
	negative := populationSemanticMatch("HOST-B", "scan-b")
	negative.counts.MaxScore, negative.scored = -5, true

	totals, _ := populationTotalsFromScanMatches([]populationScanMatch{unscored})
	if totals.MaxScore != 0 {
		t.Fatalf("unscored maximum = %v, want 0", totals.MaxScore)
	}
	totals, _ = populationTotalsFromScanMatches([]populationScanMatch{unscored, negative})
	if totals.MaxScore != -5 {
		t.Fatalf("maximum over an unscored and a negative group = %v, want -5", totals.MaxScore)
	}
	hosts, hasMore := populationHostsFromScanMatches([]populationScanMatch{unscored, negative}, 10, 0, nil)
	if hasMore || len(hosts) != 2 || hosts[0].Hostname != "HOST-B" || hosts[1].Hostname != "HOST-A" || hosts[1].MaxScore != 0 {
		t.Fatalf("hosts = %#v, want the scored host first and the unscored host last with maximum 0", hosts)
	}
}

func TestPopulationExactObjectPathsAreScalarAndInjectionSafe(t *testing.T) {
	valid, err := normalizePopulationExactPredicates([]PopulationExactPredicate{
		{Field: "object.FileInfo.Size", Value: "42"},
		{Field: "object.FileInfo.Signed", Value: "true"},
	})
	if err != nil || len(valid) != 2 {
		t.Fatalf("valid scalar paths = %#v, %v", valid, err)
	}
	for _, field := range []string{
		"object.paths[0]", "object.$.path", "object.path-name", "object.a.b.c.d.e", "objectx.path",
	} {
		if _, err := normalizePopulationExactPredicates([]PopulationExactPredicate{{Field: field, Value: "x"}}); err == nil {
			t.Errorf("unsafe or unsupported exact field %q was accepted", field)
		}
	}
}

// TestPopulationExactFieldsNormalizeToOneSpelling pins the exact-field
// grammar: a normalized column in any case becomes its lower-case name, and
// an object path keeps the spelling of its one to four keys.
func TestPopulationExactFieldsNormalizeToOneSpelling(t *testing.T) {
	key64 := "k" + strings.Repeat("0", 63)
	for raw, want := range map[string]string{
		"Object_Type": "object_type", " title ": "title", "ENTITY": "entity", "Module": "module",
		"level": "level", "Record_Kind": "record_kind", "OBJECT_ID": "object_id",
		"OBJECT.Path": "object.Path", " Object.FileInfo.SHA256 ": "object.FileInfo.SHA256",
		"object.a.b.c.d": "object.a.b.c.d", "object._x9": "object._x9", "object." + key64: "object." + key64,
	} {
		normalized, err := normalizePopulationExactPredicates([]PopulationExactPredicate{{Field: raw, Value: "x"}})
		if err != nil || len(normalized) != 1 || normalized[0].Field != want {
			t.Errorf("field %q = %#v, %v; want %q", raw, normalized, err, want)
		}
		if field, err := NormalizePopulationExactField(raw); err != nil || field != want {
			t.Errorf("NormalizePopulationExactField(%q) = %q, %v; want %q", raw, field, err, want)
		}
	}
	for _, raw := range []string{"", " "} {
		if _, err := normalizePopulationExactPredicates([]PopulationExactPredicate{{Field: raw, Value: "x"}}); err == nil || !strings.Contains(err.Error(), "require non-empty field and value") {
			t.Errorf("field %q error = %v", raw, err)
		}
		if _, err := NormalizePopulationExactField(raw); err == nil || err.Error() != "field is empty" {
			t.Errorf("NormalizePopulationExactField(%q) error = %v", raw, err)
		}
	}
	for _, raw := range []string{
		"hostname", "object", "objectx.path", "object.a.b.c.d.e", "object.", "object.1a", "object.a-b",
		"object.a..b", "object.päth", "object." + strings.Repeat("k", 65),
	} {
		if _, err := normalizePopulationExactPredicates([]PopulationExactPredicate{{Field: raw, Value: "x"}}); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("unsupported population exact field %q", raw)) {
			t.Errorf("field %q error = %v", raw, err)
		}
		if _, err := NormalizePopulationExactField(raw); err == nil {
			t.Errorf("NormalizePopulationExactField(%q) was accepted", raw)
		}
	}

	fields := PopulationExactFields()
	fields[0] = "hostname"
	if PopulationExactFields()[0] != "object_type" {
		t.Fatal("PopulationExactFields returned the shared list")
	}
}

func TestAnalyzePopulationExactObjectPathsMatchNumberAndBoolean(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	event := populationTestEvent(
		"scalar", "scalar-object", time.Date(2026, 8, 23, 5, 30, 0, 0, time.UTC),
		"MODIFIED", "HOST-A", "scan-a", "a.jsonl", 1, 50, `[]`,
		`{"type":"file","FileInfo":{"Size":42,"Signed":true}}`,
	)
	if err := writer.Write(event); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	result, err := engine.AnalyzePopulationContext(context.Background(), PopulationQuery{
		Filter: EventsFilter{IncludeUntimed: true},
		ExactPredicates: []PopulationExactPredicate{
			{Field: "object.FileInfo.Size", Value: "42"},
			{Field: "object.FileInfo.Signed", Value: "TRUE"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Matches.SourceRecords != 1 {
		t.Fatalf("numeric/boolean scalar match = %#v, want one source record", result.Matches)
	}
}

func populationSemanticMatch(hostname, scanID string) populationScanMatch {
	return populationScanMatch{
		hostnameKey: strings.ToLower(strings.TrimSpace(hostname)),
		hostname:    hostname,
		scanID:      scanID,
		counts: PopulationMatchCounts{
			TimelineRows: 1, SourceRecords: 1, AffectedHosts: 1, AffectedScans: 1,
		},
	}
}

func TestNormalizePopulationPredicates(t *testing.T) {
	got, err := normalizePopulationPredicates([]PopulationPredicate{
		{Field: "object.path", Operator: PopulationOperatorStartsWith, Values: []string{`C:\Windows\Temp\`}, Exclude: true},
		{Field: " Module ", Operator: PopulationOperatorEquals, Values: []string{" ProcessCheck ", "Filescan", "filescan"}},
		{Field: "ENTITY", Operator: PopulationOperatorContains, Values: []string{" temp "}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []PopulationPredicate{
		{Field: "entity", Operator: PopulationOperatorContains, Values: []string{" temp "}},
		{Field: "module", Operator: PopulationOperatorEquals, Values: []string{"Filescan", "ProcessCheck"}},
		{Field: "object.path", Operator: PopulationOperatorStartsWith, Values: []string{`C:\Windows\Temp\`}, Exclude: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalized predicates = %+v, want %+v", got, want)
	}

	tooMany := make([]string, MaxPopulationPredicateValues+1)
	for index := range tooMany {
		tooMany[index] = fmt.Sprintf("value-%d", index)
	}
	for name, predicate := range map[string]PopulationPredicate{
		"unknown field":    {Field: "hostname", Operator: PopulationOperatorEquals, Values: []string{"a"}},
		"unknown operator": {Field: "title", Operator: "matches", Values: []string{"a"}},
		"no values":        {Field: "title", Operator: PopulationOperatorContains},
		"empty value":      {Field: "title", Operator: PopulationOperatorContains, Values: []string{""}},
		"blank exact":      {Field: "title", Operator: PopulationOperatorEquals, Values: []string{"  "}},
		"too many values":  {Field: "title", Operator: PopulationOperatorEquals, Values: tooMany},
	} {
		if _, err := normalizePopulationPredicates([]PopulationPredicate{predicate}); err == nil {
			t.Errorf("%s: normalizePopulationPredicates accepted %+v", name, predicate)
		}
	}
}

func TestPopulationDimensionsForFields(t *testing.T) {
	defaults, err := populationDimensionsFor(nil)
	if err != nil || len(defaults) != len(populationDistributionDimensions) {
		t.Fatalf("default dimensions = %d (%v)", len(defaults), err)
	}
	dimensions, err := populationDimensionsFor([]string{" SHA256 ", "Level", "object.parent.image.path", "sha256", "object.Path"})
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(dimensions))
	for _, dimension := range dimensions {
		names = append(names, dimension.name)
	}
	if want := []string{"sha256", "level", "object.parent.image.path", "object.Path"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("dimensions = %v, want %v", names, want)
	}
	if custom := dimensions[2]; !custom.scalarOnly || custom.artifact || !reflect.DeepEqual(custom.paths, []string{"parent.image.path"}) {
		t.Errorf("an object path dimension = %+v, want one scalar path", custom)
	}
	for _, fields := range [][]string{
		{"hostname"}, {"object."}, {"object.a-b"}, {"object.a.b.c.d.e"}, {"object.a'] --"},
		{"module", "title", "entity", "level", "path", "sha256", "sha1", "md5", "object_id"},
	} {
		if _, err := populationDimensionsFor(fields); err == nil {
			t.Errorf("populationDimensionsFor accepted %v", fields)
		}
	}
}

func TestPopulationTimeUnit(t *testing.T) {
	day := 24 * time.Hour
	for _, test := range []struct {
		requested string
		span      time.Duration
		want      string
	}{
		{"", 0, "hour"},
		{"", 59 * time.Hour, "hour"},
		{"", 60 * time.Hour, "day"},
		{"", 100 * day, "week"},
		{"", 3 * 365 * day, "month"},
		{"", 56 * 365 * day, "year"},
		{"hour", 199 * time.Hour, "hour"},
		{"hour", 200 * time.Hour, "day"},
		{"day", 3 * 365 * day, "week"},
		{"year", 500 * 365 * day, "year"},
	} {
		got, err := populationTimeUnit(test.requested, test.span)
		if err != nil || got != test.want {
			t.Errorf("populationTimeUnit(%q, %v) = %q, %v; want %q", test.requested, test.span, got, err, test.want)
		}
	}
	if _, err := populationTimeUnit("minute", time.Hour); err == nil {
		t.Error("populationTimeUnit accepted minute")
	}
}
