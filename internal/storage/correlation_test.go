package storage

import (
	"context"
	"fmt"
	"math/rand"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// correlationFixture describes one stored event by its raw reference JSON.
type correlationFixture struct {
	id         string
	references string
	untimed    bool
	// offset positions the event on the timeline; equal offsets exercise the
	// event_id tie-break.
	offset time.Duration
}

func writeCorrelationEvents(t *testing.T, fixtures []correlationFixture) string {
	t.Helper()
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	for _, fixture := range fixtures {
		event := timeline.Event{
			EventID:       fixture.id,
			ObjectID:      "object-" + fixture.id,
			Ts:            base.Add(fixture.offset),
			TsPrecision:   "second",
			TimeKind:      "MODIFIED",
			ObjectType:    "file",
			Title:         "file",
			Entity:        "C:\\cases\\" + fixture.id,
			RawObject:     `{"type":"file"}`,
			RawReferences: fixture.references,
			Hostname:      "host-a",
			ScanID:        "scan-a",
		}
		if fixture.untimed {
			event.Ts = timeline.UntimedTimestamp()
			event.TsPrecision = timeline.UntimedTsPrecision
			event.TimeKind = timeline.UntimedTimeKind
		}
		if err := writer.Write(event); err != nil {
			t.Fatalf("write %q: %v", fixture.id, err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}
	return caseDir
}

func openCorrelationCase(t *testing.T, fixtures []correlationFixture) *DuckDBEngine {
	t.Helper()
	engine, err := NewDuckDBEngine(writeCorrelationEvents(t, fixtures))
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	return engine
}

func correlationEventIDs(events []EventRow) []string {
	ids := make([]string, len(events))
	for i, event := range events {
		ids[i] = event.EventID
	}
	return ids
}

// TestEventsReferencingIDsForCorrelationReferenceShapes pins which reference
// shapes, spellings and fields count as a reference to a target ID.
func TestEventsReferencingIDsForCorrelationReferenceShapes(t *testing.T) {
	engine := openCorrelationCase(t, []correlationFixture{
		{id: "array", offset: 1 * time.Minute, references: `[{"target_id":"target-array-1","relation_name":"origin","relation_type":"derived from"},{"target_id":"target-array-2","relation_name":"parent","relation_type":"relates to"}]`},
		{id: "object", offset: 2 * time.Minute, references: `{"target_id":"target-object","relation_name":"origin"}`},
		{id: "strings", offset: 3 * time.Minute, references: `["target-string-1","target-string-2"]`},
		{id: "mixed", offset: 4 * time.Minute, references: `["target-mixed-string",{"target_id":"target-mixed-object"}]`},
		{id: "invalid", offset: 5 * time.Minute, references: `[{"target_id":"target-invalid"`},
		{id: "upper-value", offset: 6 * time.Minute, references: `[{"target_id":"TARGET-Upper-Value"}]`},
		{id: "upper-key", offset: 7 * time.Minute, references: `[{"Target_ID":"target-upper-key"}]`},
		{id: "escaped", offset: 8 * time.Minute, references: `[{"target_id":"\u0054ARGET-\u00c4SCAPED"}]`},
		{id: "padded", offset: 9 * time.Minute, references: `  [ {"target_id" : "  target-padded  "} , "  target-padded-string " ]  `},
		{id: "relation-only", offset: 10 * time.Minute, references: `[{"relation_name":"target-relation","relation_type":"target-relation"}]`},
		{id: "empty", offset: 11 * time.Minute, references: ``},
		{id: "null", offset: 12 * time.Minute, references: `null`},
		{id: "empty-array", offset: 13 * time.Minute, references: `[]`},
		{id: "windows-path", offset: 14 * time.Minute, references: `[{"target_id":"File:C:\\Windows\\System32\\Cmd.exe","relation_name":"image"}]`},
	})
	ctx := context.Background()

	for _, tc := range []struct {
		name string
		ids  []string
		want []string
	}{
		{name: "array of reference objects", ids: []string{"target-array-2"}, want: []string{"array"}},
		{name: "single reference object", ids: []string{"target-object"}, want: []string{"object"}},
		{name: "string-only array", ids: []string{"target-string-2"}, want: []string{"strings"}},
		{name: "strings and objects in one array", ids: []string{"target-mixed-string"}, want: []string{"mixed"}},
		{name: "two IDs of one event return it once", ids: []string{"target-mixed-object", "target-mixed-string"}, want: []string{"mixed"}},
		{name: "invalid JSON never matches", ids: []string{"target-invalid"}, want: []string{}},
		{name: "stored value case is ignored", ids: []string{"target-upper-value"}, want: []string{"upper-value"}},
		{name: "requested ID case is ignored", ids: []string{"TARGET-ARRAY-1"}, want: []string{"array"}},
		{name: "key case is ignored", ids: []string{"target-upper-key"}, want: []string{"upper-key"}},
		{name: "escaped characters compare case-insensitively", ids: []string{"target-äscaped"}, want: []string{"escaped"}},
		{name: "stored whitespace is trimmed", ids: []string{"target-padded"}, want: []string{"padded"}},
		{name: "stored whitespace in string arrays is trimmed", ids: []string{"target-padded-string"}, want: []string{"padded"}},
		{name: "requested whitespace is trimmed", ids: []string{"  target-object\t"}, want: []string{"object"}},
		{name: "Windows path targets", ids: []string{`file:c:\windows\system32\cmd.exe`}, want: []string{"windows-path"}},
		{name: "relation fields are not targets", ids: []string{"target-relation", "origin", "derived from", "image"}, want: []string{}},
		{name: "several IDs keep timeline order", ids: []string{"target-object", "target-string-1", "target-array-1", "unknown"}, want: []string{"array", "object", "strings"}},
		{name: "unknown IDs", ids: []string{"unknown-1", "unknown-2"}, want: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events, err := engine.GetEventsReferencingIDsForCorrelationContext(ctx, tc.ids, 50)
			if err != nil {
				t.Fatalf("GetEventsReferencingIDsForCorrelationContext(%q) error = %v", tc.ids, err)
			}
			if got := correlationEventIDs(events); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("GetEventsReferencingIDsForCorrelationContext(%q) = %q, want %q", tc.ids, got, tc.want)
			}
		})
	}

	events, err := engine.GetEventsReferencingIDsForCorrelationContext(ctx, []string{"target-array-1"}, 50)
	if err != nil || len(events) != 1 {
		t.Fatalf("GetEventsReferencingIDsForCorrelationContext(target-array-1) = %#v, %v", events, err)
	}
	if got := events[0]; got.ObjectID != "object-array" || got.Hostname != "host-a" || got.ScanID != "scan-a" ||
		!strings.Contains(got.RawReferences, `"target_id":"target-array-1"`) {
		t.Fatalf("returned event = %#v, want the complete stored row with its original references", got)
	}
}

// TestEventsReferencingIDsForCorrelationOrderAndLimit pins the result order
// (timed events by time, then event ID, untimed events last) and the limit.
func TestEventsReferencingIDsForCorrelationOrderAndLimit(t *testing.T) {
	shared := `[{"target_id":"shared-target","relation_name":"origin"}]`
	engine := openCorrelationCase(t, []correlationFixture{
		{id: "untimed", untimed: true, references: shared},
		{id: "late", offset: 3 * time.Hour, references: shared},
		{id: "tie-b", offset: 2 * time.Hour, references: shared},
		{id: "tie-a", offset: 2 * time.Hour, references: shared},
		{id: "early", offset: 1 * time.Hour, references: shared},
		{id: "unrelated", offset: 30 * time.Minute, references: `[{"target_id":"other-target"}]`},
	})
	ctx := context.Background()

	for _, tc := range []struct {
		name  string
		ids   []string
		limit int
		want  []string
	}{
		{name: "all matches", ids: []string{"shared-target"}, limit: 50, want: []string{"early", "tie-a", "tie-b", "late", "untimed"}},
		{name: "limit keeps the first rows", ids: []string{"shared-target"}, limit: 2, want: []string{"early", "tie-a"}},
		{name: "duplicate and padded IDs", ids: []string{"shared-target", " SHARED-TARGET ", "", "  "}, limit: 50, want: []string{"early", "tie-a", "tie-b", "late", "untimed"}},
		{name: "zero limit", ids: []string{"shared-target"}, limit: 0, want: []string{}},
		{name: "negative limit", ids: []string{"shared-target"}, limit: -1, want: []string{}},
		{name: "only blank IDs", ids: []string{"", " \t "}, limit: 50, want: []string{}},
		{name: "no IDs", ids: nil, limit: 50, want: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events, err := engine.GetEventsReferencingIDsForCorrelationContext(ctx, tc.ids, tc.limit)
			if err != nil {
				t.Fatalf("GetEventsReferencingIDsForCorrelationContext() error = %v", err)
			}
			if got := correlationEventIDs(events); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("GetEventsReferencingIDsForCorrelationContext(%q, %d) = %q, want %q", tc.ids, tc.limit, got, tc.want)
			}
		})
	}
}

// TestEventsReferencingIDsForCorrelationLargeTargetList checks a request with
// hundreds of target IDs against a case where every event carries references.
func TestEventsReferencingIDsForCorrelationLargeTargetList(t *testing.T) {
	const targetCount = 256
	targets := make([]string, targetCount)
	for i := range targets {
		targets[i] = fmt.Sprintf("Large-Target-%03d", i)
	}
	fixtures := make([]correlationFixture, 0, 2000)
	for i := 0; i < 2000; i++ {
		fixtures = append(fixtures, correlationFixture{
			id:         fmt.Sprintf("noise-%04d", i),
			offset:     time.Duration(i) * time.Second,
			references: fmt.Sprintf(`[{"target_id":"noise-target-%04d","relation_name":"origin"},{"target_id":"File:C:\\noise\\%04d.bin","relation_name":"image"}]`, i, i),
		})
	}
	// The matching events sit at both ends and in the middle of the sorted
	// target list, in three different reference shapes.
	fixtures = append(fixtures,
		correlationFixture{id: "match-first", offset: time.Hour, references: `[{"target_id":"large-target-000"}]`},
		correlationFixture{id: "match-middle", offset: 2 * time.Hour, references: `{"target_id":"LARGE-TARGET-128"}`},
		correlationFixture{id: "match-last", offset: 3 * time.Hour, references: `["large-target-255"]`},
	)
	engine := openCorrelationCase(t, fixtures)

	start := time.Now()
	events, err := engine.GetEventsReferencingIDsForCorrelationContext(context.Background(), targets, 10)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("GetEventsReferencingIDsForCorrelationContext(%d IDs) error = %v", targetCount, err)
	}
	want := []string{"match-first", "match-middle", "match-last"}
	if got := correlationEventIDs(events); !reflect.DeepEqual(got, want) {
		t.Fatalf("GetEventsReferencingIDsForCorrelationContext(%d IDs) = %q, want %q", targetCount, got, want)
	}
	t.Logf("%d target IDs over %d events with references: %v", targetCount, len(fixtures), elapsed)
}

// legacyEventsReferencingIDsForCorrelation is the reference-matching query as
// it was before it parsed each row once: one set of JSON extractions per
// target ID. The parity test below compares the production query with it.
func legacyEventsReferencingIDsForCorrelation(ctx context.Context, e *DuckDBEngine, targetIDs []string, limit int) ([]EventRow, error) {
	ids := normalizeCorrelationIDs(targetIDs)
	if len(ids) == 0 || limit <= 0 {
		return []EventRow{}, nil
	}

	args := make([]interface{}, 0, len(ids)+1)
	for _, id := range ids {
		args = append(args, id)
	}
	args = append(args, limit)

	validReferences := `CASE
		WHEN json_valid(COALESCE(e.raw_references, '')) THEN LOWER(e.raw_references)
		ELSE '[]'
	END`
	conditions := make([]string, 0, len(ids))
	for i := range ids {
		conditions = append(conditions, fmt.Sprintf(`(
			LOWER(TRIM(json_extract_string(%s, '$.target_id'))) = $%d
			OR list_contains(
				list_transform(
					json_extract_string(%s, '$[*].target_id'),
					target -> LOWER(TRIM(target))
				),
				$%d
			)
			OR list_contains(
				list_transform(
					json_extract_string(%s, '$[*]'),
					target -> LOWER(TRIM(target))
				),
				$%d
			)
		)`, validReferences, i+1, validReferences, i+1, validReferences, i+1))
	}
	query := `
		SELECT e.event_id, e.object_id, e.ts, e.ts_precision, e.time_kind,
		       e.object_type, e.title, e.entity, e.score, e.hostname, e.level,
		       e.observed_at, e.time_basis, e.module, e.scan_id, e.record_kind,
		       e.source_file, e.source_line,
		       COALESCE(e.raw_object, ''), COALESCE(e.raw_reasons, ''), COALESCE(e.raw_references, '')
		FROM events AS e
		WHERE ` + strings.Join(conditions, " OR ") + `
		ORDER BY CASE WHEN ` + timedEventsPredicate + ` THEN 0 ELSE 1 END,
		         e.ts, e.event_id
		LIMIT $` + fmt.Sprintf("%d", len(ids)+1)

	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanCorrelationEvents(rows)
}

// referenceTarget is pool target n as an analyst or a source event names it:
// a plain name, a Windows path or a UUID.
func referenceTarget(n int) string {
	switch n % 5 {
	case 1:
		return fmt.Sprintf(`File:C:\Users\Ädmin\Tool-%02d.exe`, n)
	case 2:
		return fmt.Sprintf("%08x-0000-4000-8000-%012x", n, n*7919)
	}
	return fmt.Sprintf("target-%02d", n)
}

// randomTargetSpelling returns value in another letter case or padded with
// whitespace, or unchanged.
func randomTargetSpelling(rng *rand.Rand, value string) string {
	switch rng.Intn(5) {
	case 0:
		return strings.ToUpper(value)
	case 1:
		return "  " + value + " "
	case 2:
		return strings.ToUpper(value[:1]) + value[1:]
	}
	return value
}

// storedReferenceTarget spells pool target n as the inside of a JSON string,
// the way an importer might have stored it, including \u escapes.
func storedReferenceTarget(rng *rand.Rand, n int) string {
	value := strings.ReplaceAll(randomTargetSpelling(rng, referenceTarget(n)), `\`, `\\`)
	if rng.Intn(5) == 0 {
		value = fmt.Sprintf(`\u%04X`, value[0]) + value[1:]
	}
	return value
}

// randomReferenceJSON returns raw reference JSON in one of the shapes seen in
// THOR audit trails, legacy importers or broken input.
func randomReferenceJSON(rng *rand.Rand, pool int) string {
	target := func() string { return storedReferenceTarget(rng, rng.Intn(pool)) }
	object := func() string {
		key := []string{"target_id", "target_id", "target_id", "Target_ID", "TARGET_ID"}[rng.Intn(5)]
		return fmt.Sprintf(`{%q:"%s","relation_name":"origin","relation_type":"derived from"}`, key, target())
	}
	many := func(item func() string) string {
		items := make([]string, 1+rng.Intn(4))
		for i := range items {
			items[i] = item()
		}
		return "[" + strings.Join(items, ",") + "]"
	}
	switch rng.Intn(18) {
	case 0:
		return ""
	case 1:
		return "null"
	case 2:
		return "[]"
	case 3, 4, 5:
		return many(object)
	case 6:
		return object()
	case 7:
		return many(func() string { return `"` + target() + `"` })
	case 8:
		return many(func() string {
			if rng.Intn(2) == 0 {
				return `"` + target() + `"`
			}
			return object()
		})
	case 9:
		valid := many(object)
		return valid[:len(valid)-1-rng.Intn(3)]
	case 10:
		// Non-string target values.
		return fmt.Sprintf(`[{"target_id":%d},{"target_id":null},{"target_id":{"id":"%s"}},{"target_id":["%s"]}]`, rng.Intn(100), target(), target())
	case 11:
		// Nested reference lists.
		return fmt.Sprintf(`{"references":[{"target_id":"%s"}]}`, target())
	case 12:
		return `"` + target() + `"`
	case 13:
		return fmt.Sprintf(`[["%s"],[{"target_id":"%s"}]]`, target(), target())
	case 14:
		// Targets only in unrelated fields.
		return fmt.Sprintf(`[{"relation_name":"%s","relation_type":"%s"}]`, target(), target())
	case 15:
		return "  \n" + many(object) + "\t "
	case 16:
		return fmt.Sprintf(`{"target_id":"%s","TARGET_ID":"%s"}`, target(), target())
	default:
		return fmt.Sprintf("%d", rng.Intn(100))
	}
}

// TestEventsReferencingIDsForCorrelationMatchesLegacyQuery compares the
// production query with the per-ID legacy query on generated references of
// every shape, with ID lists of many lengths and spellings.
func TestEventsReferencingIDsForCorrelationMatchesLegacyQuery(t *testing.T) {
	const pool = 40
	rng := rand.New(rand.NewSource(20261022))
	fixtures := make([]correlationFixture, 0, 600)
	for i := 0; i < 600; i++ {
		fixtures = append(fixtures, correlationFixture{
			id:         fmt.Sprintf("event-%04d", i),
			offset:     time.Duration(rng.Intn(200)) * time.Minute,
			untimed:    rng.Intn(8) == 0,
			references: randomReferenceJSON(rng, pool),
		})
	}
	engine := openCorrelationCase(t, fixtures)
	ctx := context.Background()

	requested := func() string {
		switch rng.Intn(10) {
		case 0:
			return fmt.Sprintf("unknown-%d", rng.Intn(1000))
		case 1:
			return "  "
		case 2:
			// Numbers and object texts only match through the '$[*]' branch.
			return fmt.Sprintf("%d", rng.Intn(100))
		default:
			return randomTargetSpelling(rng, referenceTarget(rng.Intn(pool)))
		}
	}
	matched := 0
	for round := 0; round < 150; round++ {
		count := 1 + rng.Intn(12)
		if round%10 == 0 {
			count = 40 + rng.Intn(60)
		}
		ids := make([]string, count)
		for i := range ids {
			ids[i] = requested()
		}
		limit := []int{1, 3, 10, 1000}[rng.Intn(4)]

		want, err := legacyEventsReferencingIDsForCorrelation(ctx, engine, ids, limit)
		if err != nil {
			t.Fatalf("legacy query(%q, %d) error = %v", ids, limit, err)
		}
		got, err := engine.GetEventsReferencingIDsForCorrelationContext(ctx, ids, limit)
		if err != nil {
			t.Fatalf("GetEventsReferencingIDsForCorrelationContext(%q, %d) error = %v", ids, limit, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("round %d: GetEventsReferencingIDsForCorrelationContext(%q, %d) = %q, legacy query = %q",
				round, ids, limit, correlationEventIDs(got), correlationEventIDs(want))
		}
		matched += len(want)
	}
	// Guard the fixture itself: a generator that never matches would make the
	// comparison above meaningless.
	if matched < 1000 {
		t.Fatalf("only %d matched rows over all rounds; the generated fixture does not exercise the query", matched)
	}

	// Every pool target requested at once.
	all := make([]string, 0, pool)
	for n := 0; n < pool; n++ {
		all = append(all, referenceTarget(n))
	}
	want, err := legacyEventsReferencingIDsForCorrelation(ctx, engine, all, 1000)
	if err != nil {
		t.Fatalf("legacy query(all) error = %v", err)
	}
	got, err := engine.GetEventsReferencingIDsForCorrelationContext(ctx, all, 1000)
	if err != nil {
		t.Fatalf("GetEventsReferencingIDsForCorrelationContext(all) error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("all pool targets: got %d rows %q, legacy query %d rows %q", len(got), correlationEventIDs(got), len(want), correlationEventIDs(want))
	}
	t.Logf("%d rows matched over all rounds; all pool targets at once matched %d of %d events", matched, len(want), len(fixtures))
}

// One set of JSON extractions per requested ID made the statement, and with it
// DuckDB's time and memory, grow with the number of IDs: on a case of one
// million events with references, 20 IDs took seconds and 100 IDs ran out of
// memory. However many IDs are requested, the statement must parse references
// the same number of times and grow only by one placeholder per ID.
func TestEventsReferencingIDsForCorrelationStatementDoesNotGrowPerID(t *testing.T) {
	caseDir := writeCorrelationEvents(t, []correlationFixture{
		{id: "source", references: `[{"target_id":"target-001","relation_name":"origin"}]`},
	})
	engine, widest := openRecordingEngine(t, caseDir)
	statement := func(count int) string {
		t.Helper()
		ids := make([]string, count)
		for i := range ids {
			ids[i] = fmt.Sprintf("target-%03d", i+1)
		}
		widest.reset()
		events, err := engine.GetEventsReferencingIDsForCorrelationContext(context.Background(), ids, 10)
		if err != nil {
			t.Fatalf("GetEventsReferencingIDsForCorrelationContext(%d IDs) error = %v", count, err)
		}
		if got := correlationEventIDs(events); !reflect.DeepEqual(got, []string{"source"}) {
			t.Fatalf("GetEventsReferencingIDsForCorrelationContext(%d IDs) = %q, want [source]", count, got)
		}
		_, query := widest.widest()
		return query
	}

	single := statement(1)
	singleCalls := strings.Count(single, "json_")
	for _, count := range []int{2, 64, 256} {
		query := statement(count)
		if calls := strings.Count(query, "json_"); calls != singleCalls {
			t.Errorf("the statement for %d IDs calls JSON functions %d times, for one ID %d times; want the same number", count, calls, singleCalls)
		}
		// ", $256" plus the larger LIMIT parameter number.
		if growth, allowed := len(query)-len(single), 8*(count-1); growth > allowed {
			t.Errorf("the statement for %d IDs is %d bytes longer than for one ID (at most %d expected for the placeholders)", count, growth, allowed)
		}
	}
}
