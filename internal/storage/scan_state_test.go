package storage

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestScanStateResolverKeepsCompletionAndPopulationEligibilitySeparate(t *testing.T) {
	firstReceived := time.Date(2026, 8, 23, 10, 0, 0, 0, time.UTC)
	lastReceived := firstReceived.Add(5 * time.Minute)
	meta := &timeline.IngestionMeta{
		Lifecycle: "open",
		Scans: []timeline.IngestionScanMeta{
			{Hostname: "HOST-A", ScanID: "scan-shared", FinishObserved: true, Coverage: "count_mismatch", PopulationEligible: false},
			{Hostname: "HOST-B", ScanID: "scan-shared", Coverage: "unknown", PopulationEligible: false, FirstReceivedAt: &firstReceived, LastReceivedAt: &lastReceived},
		},
	}
	resolver := NewScanStateResolver(meta)

	complete := EventRow{Hostname: "host-a", ScanID: "scan-shared"}
	resolver.EnrichEvent(&complete)
	if complete.ScanState != string(ScanStateComplete) || complete.ScanCompletionEvidence != ScanCompletionReported ||
		complete.ScanCoverage != "count_mismatch" || complete.ScanPopulationEligible == nil || *complete.ScanPopulationEligible {
		t.Fatalf("complete scan context = %#v", complete)
	}

	receiving := EventRow{Hostname: " HOST-B ", ScanID: "scan-shared"}
	resolver.EnrichEvent(&receiving)
	if receiving.ScanState != string(ScanStateReceiving) || receiving.ScanCompletionEvidence != ScanCompletionNotObserved {
		t.Fatalf("receiving scan context = %#v", receiving)
	}
	if receiving.ScanFirstReceivedAt == nil || !receiving.ScanFirstReceivedAt.Equal(firstReceived) ||
		receiving.ScanLastReceivedAt == nil || !receiving.ScanLastReceivedAt.Equal(lastReceived) {
		t.Fatalf("receiver-local times = %#v / %#v", receiving.ScanFirstReceivedAt, receiving.ScanLastReceivedAt)
	}

	unknown := EventRow{Hostname: "HOST-C", ScanID: "scan-shared"}
	resolver.EnrichEvent(&unknown)
	if unknown.ScanState != string(ScanStateUnknown) || unknown.ScanPopulationEligible != nil {
		t.Fatalf("unknown scan context = %#v", unknown)
	}

	meta.Lifecycle = "published"
	resolver = NewScanStateResolver(meta)
	resolver.EnrichEvent(&receiving)
	if receiving.ScanState != string(ScanStatePartial) {
		t.Fatalf("sealed incomplete scan state = %q, want partial", receiving.ScanState)
	}
}

func TestScanStateResolverFailsClosedWhileLiveProjectionIsBehind(t *testing.T) {
	meta := &timeline.IngestionMeta{
		NetworkReceived: true, Lifecycle: "open", Records: 5, MaterializedRecords: 2,
		Scans: []timeline.IngestionScanMeta{{
			Hostname: "HOST-A", ScanID: "scan-a", Records: 5,
			FinishObserved: true, Coverage: "count_consistent", PopulationEligible: true,
		}},
	}
	event := EventRow{Hostname: "HOST-A", ScanID: "scan-a"}
	NewScanStateResolver(meta).EnrichEvent(&event)
	if event.ScanState != string(ScanStateComplete) || event.ScanCompletionEvidence != ScanCompletionReported {
		t.Fatalf("completion state changed while projection lagged: %#v", event)
	}
	if event.ScanPopulationEligible == nil || *event.ScanPopulationEligible {
		t.Fatalf("lagging live projection remained population eligible: %#v", event)
	}
	scans := ListPopulationScans(meta)
	if len(scans) != 1 || scans[0].PopulationEligible {
		t.Fatalf("lagging scan list eligibility = %#v", scans)
	}

	meta.MaterializedRecords = meta.Records
	NewScanStateResolver(meta).EnrichEvent(&event)
	if event.ScanPopulationEligible == nil || !*event.ScanPopulationEligible {
		t.Fatalf("caught-up live projection did not restore eligibility: %#v", event)
	}

	// Finite file imports are already fully materialized and do not use live
	// materialization counters, so a zero MaterializedRecords value is not a gap.
	meta.NetworkReceived = false
	meta.Lifecycle = "published"
	meta.MaterializedRecords = 0
	NewScanStateResolver(meta).EnrichEvent(&event)
	if event.ScanPopulationEligible == nil || !*event.ScanPopulationEligible {
		t.Fatalf("static published import lost eligibility: %#v", event)
	}
}

func TestResolvedScanStateFilterUsesHostAndScanCompositeIdentity(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
	for index, identity := range []ScanIdentity{
		{Hostname: "HOST-A", ScanID: "same-scan"},
		{Hostname: "HOST-B", ScanID: "same-scan"},
		{Hostname: "HOST-C", ScanID: "untracked"},
		{Hostname: "", ScanID: ""},
	} {
		id := string(rune('a' + index))
		if err := writer.Write(timeline.Event{
			EventID: id, ObjectID: id, Ts: base.Add(time.Duration(index) * time.Second),
			TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file",
			Title: id, Entity: id, RawObject: `{}`, Hostname: identity.Hostname, ScanID: identity.ScanID,
		}); err != nil {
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

	resolver := NewScanStateResolver(&timeline.IngestionMeta{
		Lifecycle: "open",
		Scans: []timeline.IngestionScanMeta{
			{Hostname: "HOST-A", ScanID: "same-scan", FinishObserved: true},
			{Hostname: "HOST-B", ScanID: "same-scan"},
		},
	})

	complete, err := engine.GetEvents(EventsFilter{
		Scan: resolver.ResolveFilter([]string{string(ScanStateComplete)}, false), Limit: 10, IncludeUntimed: true,
	})
	if err != nil || len(complete.Events) != 1 || complete.Events[0].Hostname != "HOST-A" {
		t.Fatalf("complete filter = %#v, error = %v", complete, err)
	}
	unknown, err := engine.GetEvents(EventsFilter{
		Scan: resolver.ResolveFilter([]string{string(ScanStateUnknown)}, false), Limit: 10, IncludeUntimed: true,
	})
	if err != nil || len(unknown.Events) != 2 {
		t.Fatalf("unknown filter = %#v, error = %v", unknown, err)
	}
	unselectedCounts, err := engine.GetFilteredCountsWithFilter(EventsFilter{
		Scan: resolver.ResolveFilter(nil, false), IncludeUntimed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if unselectedCounts.ScanStates[string(ScanStateComplete)] != 1 ||
		unselectedCounts.ScanStates[string(ScanStateReceiving)] != 1 ||
		unselectedCounts.ScanStates[string(ScanStateUnknown)] != 2 {
		t.Fatalf("unselected scan state counts = %#v", unselectedCounts.ScanStates)
	}

	counts, err := engine.GetFilteredCountsWithFilter(EventsFilter{
		Scan: resolver.ResolveFilter([]string{string(ScanStateComplete)}, false), IncludeUntimed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if counts.ScanStates[string(ScanStateComplete)] != 1 ||
		counts.ScanStates[string(ScanStateReceiving)] != 1 ||
		counts.ScanStates[string(ScanStateUnknown)] != 2 {
		t.Fatalf("self-excluding scan state counts = %#v", counts.ScanStates)
	}
	if len(counts.Hostnames) != 1 || counts.Hostnames["HOST-A"] != 1 {
		t.Fatalf("other facet did not honor scan selection: %#v", counts.Hostnames)
	}
}

func TestQueryGenerationGatePinsWholeOperation(t *testing.T) {
	engine := &DuckDBEngine{}
	engine.gate.generation = 1
	lease, err := engine.AcquireQueryGeneration(1)
	if err != nil {
		t.Fatal(err)
	}
	committed := make(chan struct{})
	go func() {
		_, _ = engine.CommitQueryGeneration(nil)
		close(committed)
	}()
	select {
	case <-committed:
		t.Fatal("generation commit passed an active read lease")
	case <-time.After(20 * time.Millisecond):
	}
	lease.Release()
	select {
	case <-committed:
	case <-time.After(time.Second):
		t.Fatal("generation commit did not resume after lease release")
	}
	if engine.CurrentQueryGeneration() != 2 {
		t.Fatalf("generation = %d, want 2", engine.CurrentQueryGeneration())
	}
	if _, err := engine.AcquireQueryGeneration(1); !errors.Is(err, ErrQueryGenerationChanged) {
		t.Fatalf("stale generation error = %v", err)
	}
}
