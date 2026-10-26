package storage

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestAnalyzePopulationSeparatesTimelineRowsSourceRecordsAndLiveCohorts(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 8, 23, 1, 0, 0, 0, time.UTC)
	events := []timeline.Event{
		populationTestEvent("a-created", "object-a", base, "CREATED", "HOST-A", "shared-scan", "shared.jsonl", 1, 90, `[{"signature":{"score":90}}]`, `{"type":"file","path":"C:\\Program Files\\TeamViewer\\TeamViewer.exe","hashes":{"sha256":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}}`),
		populationTestEvent("a-modified", "object-a", base.Add(time.Minute), "MODIFIED", "HOST-A", "shared-scan", "shared.jsonl", 1, 90, `[{"signature":{"score":90}}]`, `{"type":"file","path":"C:\\Program Files\\TeamViewer\\TeamViewer.exe","hashes":{"sha256":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}}`),
		populationTestEvent("b-modified", "object-b", base.Add(2*time.Minute), "MODIFIED", "HOST-B", "shared-scan", "shared.jsonl", 1, 70, `[{"signature":{"score":70}}]`, `{"type":"file","path":"C:\\Users\\Public\\TeamViewer.exe","hashes":{"sha256":"BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"}}`),
		populationTestEvent("missing-identity", "object-missing", base.Add(3*time.Minute), "MODIFIED", "", "", "missing.jsonl", 1, 20, `[]`, `{"type":"file","path":"/tmp/TeamViewer"}`),
		populationTestEvent("host-no-scan", "object-no-scan", base.Add(4*time.Minute), "MODIFIED", "HOST-C", "", "c.jsonl", 1, 10, `[]`, `{"type":"file","path":"/opt/TeamViewer"}`),
	}
	for _, event := range events {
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

	meta := &timeline.IngestionMeta{
		Lifecycle: "open",
		Scans: []timeline.IngestionScanMeta{
			{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-A", ScanID: "shared-scan", FinishObserved: true, Records: 1}, Coverage: "count_consistent", PopulationEligible: true},
			{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-B", ScanID: "shared-scan", Records: 1}, Coverage: "in_progress"},
		},
	}
	result, err := engine.AnalyzePopulationContext(context.Background(), PopulationQuery{
		Filter: EventsFilter{Search: "TeamViewer", IncludeUntimed: true},
		Meta:   meta,
		Limits: PopulationLimits{HostSummaries: 10000, DistributionValues: 10000, RepresentativeSamples: 10000},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Matches.TimelineRows != 5 || result.Matches.SourceRecords != 4 {
		t.Fatalf("matches = %#v, want 5 rows from 4 source records", result.Matches)
	}
	if result.Matches.DetectionBearingSourceRecords != 2 {
		t.Fatalf("detection-bearing source records = %d, want 2", result.Matches.DetectionBearingSourceRecords)
	}
	if result.Matches.AffectedHosts != 3 || result.Matches.AffectedScans != 2 {
		t.Fatalf("host/scan numerators = %d/%d, want 3 distinct hosts and 2 composite scans", result.Matches.AffectedHosts, result.Matches.AffectedScans)
	}
	if result.Unattributed.SourceRecordsWithoutHostname != 1 || result.Unattributed.SourceRecordsWithoutScanIdentity != 2 {
		t.Fatalf("unattributed = %#v", result.Unattributed)
	}
	if result.Limits.HostSummaries != maxPopulationHostLimit || result.Limits.DistributionValues != maxPopulationDistributionLimit || result.Limits.RepresentativeSamples != maxPopulationSampleLimit {
		t.Fatalf("applied limits = %#v", result.Limits)
	}
	if result.Condition.Search != "TeamViewer" || !result.Condition.IncludeUntimed {
		t.Fatalf("normalized condition = %#v", result.Condition)
	}

	completed := populationTestCohort(t, result.Cohorts, populationCohortCompletedEligible)
	if completed.TotalScans != 1 || completed.TotalHosts != 1 || completed.Matches.SourceRecords != 1 || completed.Matches.TimelineRows != 2 || !completed.AbsenceIsNegativeEvidence {
		t.Fatalf("completed eligible cohort = %#v", completed)
	}
	receiving := populationTestCohort(t, result.Cohorts, populationCohortReceiving)
	if receiving.TotalScans != 1 || receiving.TotalHosts != 1 || receiving.Matches.SourceRecords != 1 || receiving.Matches.AffectedScans != 1 || receiving.AbsenceIsNegativeEvidence {
		t.Fatalf("receiving cohort = %#v", receiving)
	}
	unknown := populationTestCohort(t, result.Cohorts, populationCohortUnknown)
	if unknown.TotalScans != 0 || unknown.Matches.SourceRecords != 2 || unknown.Matches.AffectedHosts != 1 || unknown.Matches.AffectedScans != 0 {
		t.Fatalf("unknown evidence cohort = %#v", unknown)
	}

	hostA := populationTestHost(t, result.Hosts, "HOST-A")
	if hostA.TimelineRows != 2 || hostA.SourceRecords != 1 || hostA.MatchedScans != 1 || hostA.PopulationEligibleScans != 1 {
		t.Fatalf("HOST-A summary = %#v", hostA)
	}
	hostB := populationTestHost(t, result.Hosts, "HOST-B")
	if hostB.ScanStates[string(ScanStateReceiving)] != 1 || hostB.PopulationEligibleScans != 0 {
		t.Fatalf("HOST-B summary = %#v", hostB)
	}

	if got := populationTestDistribution(t, result.Distributions, "object_type").Values[0]; got.Value != "file" || got.SourceRecords != 4 {
		t.Fatalf("object type distribution = %#v", got)
	}
	sha := populationTestDistribution(t, result.Distributions, "sha256")
	if len(sha.Values) != 2 || sha.Values[0].SourceRecords != 1 || sha.Values[0].Value != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("sha256 distribution = %#v", sha.Values)
	}
	foundExpandedSample := false
	for _, sample := range result.RepresentativeSamples {
		if sample.Hostname == "HOST-A" {
			foundExpandedSample = sample.TimelineRowsForSource == 2 && sample.ScanState == string(ScanStateComplete)
		}
	}
	if !foundExpandedSample {
		t.Fatalf("representative samples did not preserve source expansion: %#v", result.RepresentativeSamples)
	}

	bounded, err := engine.AnalyzePopulationContext(context.Background(), PopulationQuery{
		Filter: EventsFilter{Search: "TeamViewer", IncludeUntimed: true}, Meta: meta,
		Limits: PopulationLimits{HostSummaries: 1, DistributionValues: 1, RepresentativeSamples: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bounded.Hosts) != 1 || !bounded.HostsTruncated || !bounded.HostsHasMore || bounded.HostsTotal != 3 || len(bounded.RepresentativeSamples) != 1 {
		t.Fatalf("bounded host/sample results = hosts:%d truncated:%t samples:%d", len(bounded.Hosts), bounded.HostsTruncated, len(bounded.RepresentativeSamples))
	}
	for _, distribution := range bounded.Distributions {
		if len(distribution.Values) > 1 || len(distribution.RareValues) > 1 {
			t.Fatalf("distribution %q exceeded applied limit: dominant=%#v rare=%#v", distribution.Dimension, distribution.Values, distribution.RareValues)
		}
	}
	paged, err := engine.AnalyzePopulationContext(context.Background(), PopulationQuery{
		Filter: EventsFilter{Search: "TeamViewer", IncludeUntimed: true}, Meta: meta,
		Limits: PopulationLimits{HostSummaries: 1, HostOffset: 1, DistributionValues: 1, RepresentativeSamples: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(paged.Hosts) != 1 || paged.HostsOffset != 1 || !paged.HostsHasMore || paged.Hosts[0].Hostname != "HOST-B" {
		t.Fatalf("second host page = %#v", paged)
	}
}

func TestListPopulationScansUnionsMetadataAndEventOnlyIdentities(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 8, 23, 1, 30, 0, 0, time.UTC)
	for _, event := range []timeline.Event{
		populationTestEvent("tracked-one", "tracked", base, "CREATED", "HOST-A", "scan-a", "a.jsonl", 1, 90, `[{"signature":{"score":90}}]`, `{"type":"file","path":"C:\\Temp\\tracked.exe"}`),
		populationTestEvent("tracked-two", "tracked", base.Add(time.Minute), "MODIFIED", "HOST-A", "scan-a", "a.jsonl", 1, 90, `[{"signature":{"score":90}}]`, `{"type":"file","path":"C:\\Temp\\tracked.exe"}`),
		populationTestEvent("event-only", "event-only", base.Add(2*time.Minute), "MODIFIED", "HOST-B", "scan-b", "b.jsonl", 1, 40, `[]`, `{"type":"file","path":"C:\\Temp\\event-only.exe"}`),
		populationTestEvent("unidentified", "unidentified", base.Add(3*time.Minute), "MODIFIED", "HOST-C", "", "c.jsonl", 1, 20, `[]`, `{"type":"file","path":"C:\\Temp\\unidentified.exe"}`),
	} {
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
	meta := &timeline.IngestionMeta{Lifecycle: "open", Scans: []timeline.IngestionScanMeta{{
		ScanEvidence: timeline.ScanEvidence{
			Hostname: "HOST-A", ScanID: "scan-a", FinishObserved: true, Records: 1,
		},
		PopulationEligible: true,
	}}}
	list, err := engine.ListPopulationScansContext(context.Background(), meta, 1)
	if err != nil {
		t.Fatal(err)
	}
	if list.DataVersion != 1 || len(list.Scans) != 2 {
		t.Fatalf("scan list = %#v", list)
	}
	tracked := list.Scans[0]
	if tracked.Hostname != "HOST-A" || !tracked.Tracked || tracked.ReceivedRecords != 1 || tracked.QueryableTimelineRows != 2 || tracked.QueryableSourceRecords != 1 || tracked.ScanState != string(ScanStateComplete) {
		t.Fatalf("tracked scan = %#v", tracked)
	}
	eventOnly := list.Scans[1]
	if eventOnly.Hostname != "HOST-B" || eventOnly.Tracked || eventOnly.QueryableSourceRecords != 1 || eventOnly.ScanState != string(ScanStateUnknown) || eventOnly.PopulationEligible {
		t.Fatalf("event-only scan = %#v", eventOnly)
	}
	if list.Unattributed.SourceRecordsWithoutScanIdentity != 1 {
		t.Fatalf("unattributed = %#v", list.Unattributed)
	}
}

func TestAnalyzePopulationSealedIncompleteScanIsPartialObservedSoFar(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	event := populationTestEvent("b", "object-b", time.Date(2026, 8, 23, 2, 0, 0, 0, time.UTC), "MODIFIED", "HOST-B", "scan-b", "b.jsonl", 1, 80, `[{"signature":{"score":80}}]`, `{"type":"file","path":"C:\\Temp\\rare.exe"}`)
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
	meta := &timeline.IngestionMeta{
		Lifecycle: "published",
		Scans:     []timeline.IngestionScanMeta{{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-B", ScanID: "scan-b"}, Coverage: "partial", PopulationEligible: false}},
	}
	result, err := engine.AnalyzePopulationContext(context.Background(), PopulationQuery{Filter: EventsFilter{IncludeUntimed: true}, Meta: meta})
	if err != nil {
		t.Fatal(err)
	}
	partial := populationTestCohort(t, result.Cohorts, populationCohortPartial)
	if partial.TotalScans != 1 || partial.Matches.SourceRecords != 1 || partial.AbsenceIsNegativeEvidence {
		t.Fatalf("partial cohort = %#v", partial)
	}
	completed := populationTestCohort(t, result.Cohorts, populationCohortCompletedEligible)
	if completed.TotalScans != 0 || completed.Matches.SourceRecords != 0 {
		t.Fatalf("completed denominator = %#v", completed)
	}
}

func TestAnalyzePopulationUsesExactCharacteristicPredicates(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 8, 23, 2, 30, 0, 0, time.UTC)
	first := populationTestEvent("program-files", "object-a", base, "MODIFIED", "HOST-A", "scan-a", "a.jsonl", 1, 80, `[]`, `{"type":"file","path":"C:\\Program Files\\TeamViewer\\TeamViewer.exe"}`)
	second := populationTestEvent("public", "object-b", base.Add(time.Minute), "MODIFIED", "HOST-B", "scan-b", "b.jsonl", 1, 70, `[]`, `{"type":"file","path":"C:\\Users\\Public\\TeamViewer.exe"}`)
	third := populationTestEvent("other", "object-c", base.Add(2*time.Minute), "MODIFIED", "HOST-C", "scan-c", "c.jsonl", 1, 60, `[]`, `{"type":"file","path":"C:\\Temp\\Other.exe"}`)
	third.Entity = `C:\Other.exe`
	malformed := populationTestEvent("malformed", "object-d", base.Add(3*time.Minute), "MODIFIED", "HOST-D", "scan-d", "d.jsonl", 1, 10, `[]`, `not-json`)
	malformed.Entity = `C:\Malformed.exe`
	for _, event := range []timeline.Event{first, second, third, malformed} {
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

	result, err := engine.AnalyzePopulationContext(context.Background(), PopulationQuery{
		Filter: EventsFilter{IncludeUntimed: true},
		ExactPredicates: []PopulationExactPredicate{
			{Field: "OBJECT_TYPE", Value: " File "},
			{Field: "entity", Value: `c:\teamviewer.exe`},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Matches.SourceRecords != 2 || result.Matches.AffectedHosts != 2 {
		t.Fatalf("exact entity matches = %#v, want two hosts/source records", result.Matches)
	}
	if len(result.Condition.ExactPredicates) != 2 || result.Condition.ExactPredicates[0].Field != "entity" {
		t.Fatalf("normalized exact predicates = %#v", result.Condition.ExactPredicates)
	}

	pathResult, err := engine.AnalyzePopulationContext(context.Background(), PopulationQuery{
		Filter: EventsFilter{IncludeUntimed: true},
		ExactPredicates: []PopulationExactPredicate{{
			Field: "object.path", Value: `c:\program files\teamviewer\teamviewer.exe`,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if pathResult.Matches.SourceRecords != 1 || pathResult.RepresentativeSamples[0].Hostname != "HOST-A" {
		t.Fatalf("exact object path result = %#v", pathResult)
	}

	_, err = engine.AnalyzePopulationContext(context.Background(), PopulationQuery{
		ExactPredicates: []PopulationExactPredicate{{Field: "object.paths[*]", Value: "unsafe"}},
	})
	if err == nil {
		t.Fatal("unsafe object path was accepted")
	}
}

func TestAnalyzePopulationPreservesMixedCaseObjectPathKeys(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	event := populationTestEvent(
		"mixed-case", "mixed-case-object", time.Date(2026, 8, 23, 2, 45, 0, 0, time.UTC),
		"MODIFIED", "HOST-A", "scan-a", "a.jsonl", 1, 75, `[]`,
		`{"type":"file","FileInfo":{"SHA256":"ABCDEF"}}`,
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
		ExactPredicates: []PopulationExactPredicate{{
			Field: "ObJeCt.FileInfo.SHA256", Value: "abcdef",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Matches.SourceRecords != 1 {
		t.Fatalf("mixed-case object path matches = %#v, want one source record", result.Matches)
	}
	if got := result.Condition.ExactPredicates; len(got) != 1 || got[0].Field != "object.FileInfo.SHA256" {
		t.Fatalf("normalized mixed-case object path = %#v", got)
	}

	wrongCase, err := engine.AnalyzePopulationContext(context.Background(), PopulationQuery{
		Filter: EventsFilter{IncludeUntimed: true},
		ExactPredicates: []PopulationExactPredicate{{
			Field: "object.fileinfo.sha256", Value: "abcdef",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if wrongCase.Matches.SourceRecords != 0 {
		t.Fatalf("wrong-case JSON keys unexpectedly matched: %#v", wrongCase.Matches)
	}
}

func TestPopulationScanScopeUsesHostAndScanCompositeIdentity(t *testing.T) {
	meta := &timeline.IngestionMeta{
		Lifecycle: "open",
		Scans: []timeline.IngestionScanMeta{
			{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-A", ScanID: "same", FinishObserved: true}, PopulationEligible: true},
			{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-B", ScanID: "same"}},
			{ScanEvidence: timeline.ScanEvidence{Hostname: "", ScanID: "missing-host"}},
			{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-C", ScanID: ""}},
		},
	}
	resolver := NewScanStateResolver(meta)
	filter := EventsFilter{Scan: resolver.ResolveFilter([]string{string(ScanStateComplete)}, false)}
	scans := filterPopulationScans(ListPopulationScans(meta), filter)
	if len(scans) != 1 || scans[0].Hostname != "HOST-A" || scans[0].ScanID != "same" {
		t.Fatalf("scoped scans = %#v", scans)
	}
	condition := normalizedPopulationCondition(filter)
	if condition.Scan == nil || !condition.Scan.Active || len(condition.Scan.Included) != 1 || condition.Scan.Included[0].Hostname != "host-a" {
		t.Fatalf("effective scan condition = %#v", condition.Scan)
	}
}

func TestAnalyzePopulationHostnameScopeIsCaseInsensitiveAndTrimmed(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 8, 23, 3, 0, 0, 0, time.UTC)
	for _, event := range []timeline.Event{
		populationTestEvent("upper", "upper", base, "MODIFIED", "HOST-A", "scan-a", "a.jsonl", 1, 80, `[]`, `{"type":"file","path":"C:\\one"}`),
		populationTestEvent("lower", "lower", base.Add(time.Minute), "MODIFIED", " host-a ", "scan-a", "a.jsonl", 2, 70, `[]`, `{"type":"file","path":"C:\\two"}`),
	} {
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

	result, err := engine.AnalyzePopulationContext(context.Background(), PopulationQuery{
		Filter: EventsFilter{Hostname: "HoSt-A", IncludeUntimed: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Matches.TimelineRows != 2 || result.Matches.SourceRecords != 2 || result.Matches.AffectedHosts != 1 {
		t.Fatalf("case-insensitive hostname population = %#v", result.Matches)
	}
}

// Population groups events by the scan identity that meta.json and the row
// labels use: strings.TrimSpace removes every kind of surrounding whitespace.
func TestPopulationScanGroupsTrimWhitespaceLikeScanMetadata(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 8, 23, 4, 0, 0, 0, time.UTC)
	for _, event := range []timeline.Event{
		populationTestEvent("plain", "plain", base, "MODIFIED", "host-a", "scan-a", "a.jsonl", 1, 80, `[]`, `{"type":"file","path":"C:\\one"}`),
		populationTestEvent("tab", "tab", base.Add(time.Minute), "MODIFIED", "HOST-A\t", "scan-a\u2028", "a.jsonl", 2, 70, `[]`, `{"type":"file","path":"C:\\two"}`),
	} {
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
	meta := &timeline.IngestionMeta{Lifecycle: "published", Scans: []timeline.IngestionScanMeta{{
		ScanEvidence:       timeline.ScanEvidence{Hostname: "host-a", ScanID: "scan-a", FinishObserved: true, Records: 2},
		PopulationEligible: true,
	}}}

	list, err := engine.ListPopulationScansContext(context.Background(), meta, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Scans) != 1 || list.Scans[0].QueryableTimelineRows != 2 || list.Scans[0].QueryableSourceRecords != 2 {
		t.Errorf("scan list = %#v, want one scan with two rows", list.Scans)
	}
	result, err := engine.AnalyzePopulationContext(context.Background(), PopulationQuery{
		Filter: EventsFilter{IncludeUntimed: true}, Meta: meta,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Matches.TimelineRows != 2 || result.Matches.AffectedHosts != 1 || result.Matches.AffectedScans != 1 {
		t.Errorf("population matches = %#v, want two rows of one host and scan", result.Matches)
	}
	completed := populationTestCohort(t, result.Cohorts, populationCohortCompletedEligible)
	if completed.Matches.TimelineRows != 2 || completed.Matches.AffectedHosts != 1 {
		t.Errorf("completed cohort = %#v, want two rows of one host", completed)
	}
	scoped, err := engine.AnalyzePopulationContext(context.Background(), PopulationQuery{
		Filter: EventsFilter{Hostname: "host-a", IncludeUntimed: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if scoped.Matches.TimelineRows != 2 {
		t.Errorf("hostname-scoped population = %#v, want two rows", scoped.Matches)
	}
}

// TestAnalyzePopulationRunsThreeStatements pins the statement count of one
// analysis. Every statement scans the whole events view, about a quarter of a
// second on two million rows even when the condition matches a few rows, and
// the analysis used to run fourteen.
func TestAnalyzePopulationRunsThreeStatements(t *testing.T) {
	engine, _ := newPopulationCacheEngine(t)
	statement := &statementCountingContext{Context: context.Background()}
	rows, err := engine.db.QueryContext(statement, "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	perStatement := statement.calls.Load()

	analysis := &statementCountingContext{Context: context.Background()}
	if _, err := engine.AnalyzePopulationContext(analysis, PopulationQuery{
		Filter: EventsFilter{IncludeUntimed: true}, Meta: receivingPopulationCacheMeta(),
	}); err != nil {
		t.Fatal(err)
	}
	if got := analysis.calls.Load(); perStatement == 0 || got != 3*perStatement {
		t.Fatalf("analysis made %d context checks, want %d: three statements of %d checks each", got, 3*perStatement, perStatement)
	}
}

// TestAnalyzePopulationWithoutDistributionsSkipsTheirStatement pins that an
// analysis without distributions, as get_host's of its important findings,
// runs two statements and answers everything else as the full analysis does.
func TestAnalyzePopulationWithoutDistributionsSkipsTheirStatement(t *testing.T) {
	engine, _ := newPopulationCacheEngine(t)
	statement := &statementCountingContext{Context: context.Background()}
	rows, err := engine.db.QueryContext(statement, "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	perStatement := statement.calls.Load()

	query := PopulationQuery{
		Filter: EventsFilter{IncludeUntimed: true, MinScore: 1}, Meta: receivingPopulationCacheMeta(),
		Limits: PopulationLimits{RepresentativeSamples: 3},
	}
	full, err := engine.AnalyzePopulationContext(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Distributions) == 0 || len(full.RepresentativeSamples) == 0 || full.Matches.SourceRecords == 0 {
		t.Fatalf("the fixture yields no distributions, samples or matches: %#v", full)
	}
	query.WithoutDistributions = true
	analysis := &statementCountingContext{Context: context.Background()}
	partial, err := engine.AnalyzePopulationContext(analysis, query)
	if err != nil {
		t.Fatal(err)
	}
	if got := analysis.calls.Load(); perStatement == 0 || got != 2*perStatement {
		t.Fatalf("analysis without distributions made %d context checks, want %d: two statements of %d checks each", got, 2*perStatement, perStatement)
	}
	if len(partial.Distributions) != 0 {
		t.Errorf("analysis without distributions has distributions: %#v", partial.Distributions)
	}
	full.Distributions = nil
	if !reflect.DeepEqual(partial, full) {
		t.Errorf("analysis without distributions =\n%#v\nwant the full analysis without them:\n%#v", partial, full)
	}
}

// TestAnalyzePopulationOfOneHostReusesCachedScanGroups pins that a condition
// selecting one host and nothing else, as get_host's, reads its scan groups
// from the cached scan evidence the host's scan list already loaded, and that
// they are the groups the events view returns for that host.
func TestAnalyzePopulationOfOneHostReusesCachedScanGroups(t *testing.T) {
	engine, _ := newPopulationCacheEngine(t)
	meta := receivingPopulationCacheMeta()
	statement := &statementCountingContext{Context: context.Background()}
	rows, err := engine.db.QueryContext(statement, "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	perStatement := statement.calls.Load()
	if _, err := engine.ListPopulationScansContext(context.Background(), meta, 0); err != nil {
		t.Fatal(err)
	}

	for _, hostname := range []string{" host-a ", "HOST-C", "(unknown)", "no-such-host"} {
		analysis := &statementCountingContext{Context: context.Background()}
		cached, err := engine.AnalyzePopulationContext(analysis, PopulationQuery{
			Filter: EventsFilter{IncludeUntimed: true, Hostname: hostname, ExclusionPatterns: []string{}}, Meta: meta,
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := analysis.calls.Load(); got != 2*perStatement {
			t.Fatalf("%q: analysis made %d context checks, want %d: the scan groups should come from the cache", hostname, got, 2*perStatement)
		}
		// A saved exclusion that excludes nothing makes the analysis read its
		// scan groups from the events view.
		queried, err := engine.AnalyzePopulationContext(context.Background(), PopulationQuery{
			Filter: EventsFilter{IncludeUntimed: true, Hostname: hostname, ExclusionPatterns: []string{"no-such-pattern"}}, Meta: meta,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(cached.Matches, queried.Matches) || !reflect.DeepEqual(cached.Unattributed, queried.Unattributed) ||
			!reflect.DeepEqual(cached.Cohorts, queried.Cohorts) || !reflect.DeepEqual(cached.Hosts, queried.Hosts) {
			t.Fatalf("%q: cached scan groups gave %#v %#v %#v %#v, the events view %#v %#v %#v %#v", hostname,
				cached.Matches, cached.Unattributed, cached.Cohorts, cached.Hosts,
				queried.Matches, queried.Unattributed, queried.Cohorts, queried.Hosts)
		}
	}
}

func TestAnalyzePopulationRequiresMatchingGenerationLease(t *testing.T) {
	left := &DuckDBEngine{}
	left.gate.generation = 1
	right := &DuckDBEngine{}
	right.gate.generation = 1
	lease, err := left.AcquireQueryGeneration(1)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	_, err = right.AnalyzePopulationWithLeaseContext(context.Background(), lease, PopulationQuery{})
	if !errors.Is(err, ErrPopulationLeaseRequired) {
		t.Fatalf("wrong-engine lease error = %v", err)
	}
}

func populationTestEvent(eventID, objectID string, ts time.Time, timeKind, hostname, scanID, sourceFile string, sourceLine int64, score int, reasons, rawObject string) timeline.Event {
	return timeline.Event{
		EventID: eventID, ObjectID: objectID, Ts: ts, TsPrecision: "second", TimeKind: timeKind,
		TimeBasis: timeline.TimeBasisArtifact, ObjectType: "file", Title: "TeamViewer finding",
		Entity: `C:\TeamViewer.exe`, RawObject: rawObject, RawReasons: reasons, RawRecord: rawObject,
		Score: score, Hostname: hostname, Module: "Files", ScanID: scanID, RecordKind: "assessment",
		SourceFile: sourceFile, SourceLine: sourceLine,
	}
}

func populationTestCohort(t *testing.T, cohorts []PopulationCohort, key string) PopulationCohort {
	t.Helper()
	for _, cohort := range cohorts {
		if cohort.Key == key {
			return cohort
		}
	}
	t.Fatalf("cohort %q not found in %#v", key, cohorts)
	return PopulationCohort{}
}

func populationTestHost(t *testing.T, hosts []PopulationHostSummary, hostname string) PopulationHostSummary {
	t.Helper()
	for _, host := range hosts {
		if host.Hostname == hostname {
			return host
		}
	}
	t.Fatalf("host %q not found in %#v", hostname, hosts)
	return PopulationHostSummary{}
}

func populationTestDistribution(t *testing.T, distributions []PopulationDistribution, dimension string) PopulationDistribution {
	t.Helper()
	for _, distribution := range distributions {
		if distribution.Dimension == dimension {
			return distribution
		}
	}
	t.Fatalf("distribution %q not found in %#v", dimension, distributions)
	return PopulationDistribution{}
}
