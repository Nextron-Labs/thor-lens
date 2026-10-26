package storage

import (
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestScanStateResolverKeepsCompletionAndPopulationEligibilitySeparate(t *testing.T) {
	firstReceived := time.Date(2026, 8, 23, 10, 0, 0, 0, time.UTC)
	lastReceived := firstReceived.Add(5 * time.Minute)
	meta := &timeline.IngestionMeta{
		Lifecycle: "open",
		Scans: []timeline.IngestionScanMeta{
			{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-A", ScanID: "scan-shared", FinishObserved: true}, Coverage: "count_mismatch", PopulationEligible: false},
			{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-B", ScanID: "scan-shared", FirstReceivedAt: &firstReceived, LastReceivedAt: &lastReceived}, Coverage: "unknown", PopulationEligible: false},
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
			ScanEvidence: timeline.ScanEvidence{
				Hostname: "HOST-A", ScanID: "scan-a", Records: 5,
				FinishObserved: true,
			},
			Coverage: "count_consistent", PopulationEligible: true,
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
			{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-A", ScanID: "same-scan", FinishObserved: true}},
			{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-B", ScanID: "same-scan"}},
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

// The scan-state filter compares the stored host and scan ID with the scans
// of meta.json byte for byte after case folding and trimming surrounding
// whitespace. Quotes, backslashes, HTML characters, control and line-separator
// characters inside an identity must not change what matches.
func TestScanStateFilterMatchesIdentitiesWithSpecialCharacters(t *testing.T) {
	scans := []ScanIdentity{
		{Hostname: `Host"Quote`, ScanID: `scan\back`},
		{Hostname: `<host>&amp`, ScanID: `scan'single`},
		{Hostname: "ho\tst\u2028line", ScanID: "scan-é\nnext"},
	}
	events := []ScanIdentity{
		{Hostname: `host"quote`, ScanID: `scan\back`},          // a: complete
		{Hostname: `<HOST>&amp`, ScanID: `scan'single`},        // b: complete
		{Hostname: "HO\tST\u2028LINE", ScanID: "scan-é\nnext"}, // c: complete
		{Hostname: `host"quote`, ScanID: `scan\\back`},         // d: unknown
		{Hostname: `<host>&amp;`, ScanID: `scan'single`},       // e: unknown
		{Hostname: "ho st\u2028line", ScanID: "scan-é\nnext"},  // f: unknown
		{Hostname: `host\"quote`, ScanID: `scan\back`},         // g: unknown
	}
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
	for index, identity := range events {
		id := string(rune('a' + index))
		if err := writer.Write(timeline.Event{
			EventID: id, ObjectID: id, Ts: at, TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file",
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
	meta := &timeline.IngestionMeta{Lifecycle: "open"}
	for _, scan := range scans {
		meta.Scans = append(meta.Scans, timeline.IngestionScanMeta{ScanEvidence: timeline.ScanEvidence{Hostname: scan.Hostname, ScanID: scan.ScanID, FinishObserved: true}})
	}
	resolver := NewScanStateResolver(meta)

	for _, test := range []struct {
		states  []string
		exclude bool
		want    string
	}{
		{[]string{string(ScanStateComplete)}, false, "abc"},
		{[]string{string(ScanStateUnknown)}, false, "defg"},
		{[]string{string(ScanStateComplete)}, true, "defg"},
		{[]string{string(ScanStateUnknown)}, true, "abc"},
	} {
		result, err := engine.GetEvents(EventsFilter{
			Scan: resolver.ResolveFilter(test.states, test.exclude), Limit: 10, IncludeUntimed: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(result.Events))
		for _, event := range result.Events {
			ids = append(ids, event.EventID)
		}
		slices.Sort(ids)
		if got := strings.Join(ids, ""); got != test.want {
			t.Errorf("states %v exclude=%v matched %q, want %q", test.states, test.exclude, got, test.want)
		}
	}
	counts, err := engine.GetFilteredCountsWithFilter(EventsFilter{Scan: resolver.ResolveFilter(nil, false), IncludeUntimed: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(counts.ScanStates) != 2 || counts.ScanStates[string(ScanStateComplete)] != 3 || counts.ScanStates[string(ScanStateUnknown)] != 4 {
		t.Errorf("scan state counts = %#v, want complete 3 and unknown 4", counts.ScanStates)
	}
}

// An event's row label, the scan-state filter and the facet count must put it
// in the same state. The receiver's scan key and the importer's scan evidence
// trim identities with strings.TrimSpace, so meta.json lists them without
// surrounding whitespace of any kind, while events keep the identity as THOR
// logged it.
func TestScanStateFilterAndCountsTrimWhitespaceLikeRowLabels(t *testing.T) {
	events := []struct {
		identity ScanIdentity
		want     ScanState
	}{
		{ScanIdentity{Hostname: "host-a\t", ScanID: "scan-a"}, ScanStateComplete},             // a
		{ScanIdentity{Hostname: "\nHOST-A", ScanID: "scan-a\r"}, ScanStateComplete},           // b
		{ScanIdentity{Hostname: "host-a\v", ScanID: "\fscan-a"}, ScanStateComplete},           // c
		{ScanIdentity{Hostname: "host-a\u0085", ScanID: "scan-a\u2028"}, ScanStateComplete},   // d
		{ScanIdentity{Hostname: "\u2029host-a", ScanID: "scan-a\u00a0"}, ScanStateComplete},   // e
		{ScanIdentity{Hostname: "\u3000host-a ", ScanID: " scan-a\u2003"}, ScanStateComplete}, // f
		{ScanIdentity{Hostname: "host-a", ScanID: "scan-a"}, ScanStateComplete},               // g
		{ScanIdentity{Hostname: "host\t-a", ScanID: "scan-a"}, ScanStateUnknown},              // h: inner whitespace stays
		{ScanIdentity{Hostname: "host-a\u200b", ScanID: "scan-a"}, ScanStateUnknown},          // i: a zero-width space is not whitespace
		{ScanIdentity{Hostname: "host-a", ScanID: "scan-a\ufeff"}, ScanStateUnknown},          // j: nor is a byte order mark
		{ScanIdentity{Hostname: "\t", ScanID: "scan-a"}, ScanStateUnknown},                    // k: no host is left
	}
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
	for index, event := range events {
		id := string(rune('a' + index))
		if err := writer.Write(timeline.Event{
			EventID: id, ObjectID: id, Ts: at, TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file",
			Title: id, Entity: id, RawObject: `{}`, Hostname: event.identity.Hostname, ScanID: event.identity.ScanID,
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
			{ScanEvidence: timeline.ScanEvidence{Hostname: "host-a", ScanID: "scan-a", FinishObserved: true}},
		},
	})

	wantIDs := map[ScanState]string{}
	wantCounts := map[string]int64{}
	for index, event := range events {
		wantIDs[event.want] += string(rune('a' + index))
		wantCounts[string(event.want)]++
	}
	page, err := engine.GetEvents(EventsFilter{Limit: 100, IncludeUntimed: true})
	if err != nil {
		t.Fatal(err)
	}
	resolver.EnrichEvents(page.Events)
	labeled := map[ScanState][]string{}
	for _, event := range page.Events {
		labeled[ScanState(event.ScanState)] = append(labeled[ScanState(event.ScanState)], event.EventID)
	}
	for _, state := range []ScanState{ScanStateComplete, ScanStateUnknown} {
		slices.Sort(labeled[state])
		if got := strings.Join(labeled[state], ""); got != wantIDs[state] {
			t.Errorf("rows labeled %s: %q, want %q", state, got, wantIDs[state])
		}
		result, err := engine.GetEvents(EventsFilter{
			Scan: resolver.ResolveFilter([]string{string(state)}, false), Limit: 100, IncludeUntimed: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(result.Events))
		for _, event := range result.Events {
			ids = append(ids, event.EventID)
		}
		slices.Sort(ids)
		if got := strings.Join(ids, ""); got != wantIDs[state] {
			t.Errorf("filter %s matched %q, want %q", state, got, wantIDs[state])
		}
	}
	counts, err := engine.GetFilteredCountsWithFilter(EventsFilter{Scan: resolver.ResolveFilter(nil, false), IncludeUntimed: true})
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(counts.ScanStates, wantCounts) {
		t.Errorf("scan state counts = %v, want %v", counts.ScanStates, wantCounts)
	}
}

// The SQL identity must trim exactly what strings.TrimSpace trims, or the
// filter, the facet count and the row label would disagree again.
func TestScanIdentityWhitespaceIsWhatTrimSpaceRemoves(t *testing.T) {
	var want []rune
	for character := rune(0); character <= unicode.MaxRune; character++ {
		if unicode.IsSpace(character) {
			want = append(want, character)
		}
	}
	if got := []rune(scanIdentityWhitespace); !slices.Equal(got, want) {
		t.Fatalf("scanIdentityWhitespace = %q, want %q", string(got), string(want))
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
