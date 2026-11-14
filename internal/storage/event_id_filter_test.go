package storage

import (
	"context"
	"fmt"
	"math/rand"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func fakeEventIDs(count int) []string {
	ids := make([]string, count)
	for i := range ids {
		ids[i] = fmt.Sprintf("%016x", uint64(0xa1b2c3d400000000)+uint64(i))
	}
	return ids
}

func placeholderRange(first, count int) string {
	placeholders := make([]string, count)
	for i := range placeholders {
		placeholders[i] = "$" + strconv.Itoa(first+i)
	}
	return strings.Join(placeholders, ", ")
}

func TestIsEventID(t *testing.T) {
	for id, want := range map[string]bool{
		"0123456789abcdef":    true,
		"ffffffffffffffff":    true,
		"0000000000000000":    true,
		"0123456789ABCDEF":    false, // upper case
		"0123456789abcde":     false, // one byte short
		"0123456789abcdef0":   false, // one byte long
		"0123456789abcdeg":    false, // not a hex digit
		"0123456789abcde'":    false,
		"0123456789abcde ":    false,
		"0123456789abcde\x00": false,
		"0123456789abcdé":     false, // 16 bytes, one of them part of a two-byte character
		"":                    false,
	} {
		if got := isEventID(id); got != want {
			t.Errorf("isEventID(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestEventIDConditionBindsShortLists(t *testing.T) {
	for _, count := range []int{1, 2, packedEventIDMin - 1} {
		ids := fakeEventIDs(count)
		condition, args, next := eventIDCondition([]interface{}{"earlier"}, 2, ids)
		if want := "event_id IN (" + placeholderRange(2, count) + ")"; condition != want {
			t.Fatalf("%d ids: condition = %q, want %q", count, condition, want)
		}
		if len(args) != count+1 || args[0] != "earlier" || next != count+2 {
			t.Fatalf("%d ids: %d args, next = %d, want %d args, next %d", count, len(args), next, count+1, count+2)
		}
		for i, id := range ids {
			if args[i+1] != id {
				t.Fatalf("%d ids: arg %d = %v, want %s", count, i+1, args[i+1], id)
			}
		}
	}
}

func TestEventIDConditionPacksLongLists(t *testing.T) {
	for _, count := range []int{packedEventIDMin, packedEventIDMin + 1, 5000} {
		ids := fakeEventIDs(count)
		condition, args, next := eventIDCondition([]interface{}{"earlier"}, 2, ids)
		if want := "event_id IN (SELECT UNNEST(string_split($2, ',')))"; condition != want {
			t.Fatalf("%d ids: condition = %q, want %q", count, condition, want)
		}
		if len(args) != 2 || args[0] != "earlier" || next != 3 {
			t.Fatalf("%d ids: %d args, next = %d, want one packed argument", count, len(args), next)
		}
		if args[1] != strings.Join(ids, ",") {
			t.Fatalf("%d ids: packed argument does not hold the IDs in order", count)
		}
	}
}

func TestEventIDConditionKeepsOtherValuesBound(t *testing.T) {
	ids := fakeEventIDs(packedEventIDMin + 3)
	mixed := append([]string{"not-an-id"}, ids[:100]...)
	mixed = append(mixed, "x' OR '1'='1")
	mixed = append(mixed, ids[100:]...)
	mixed = append(mixed, strings.ToUpper(ids[0]))

	condition, args, next := eventIDCondition(nil, 1, mixed)
	want := "(event_id IN (SELECT UNNEST(string_split($1, ','))) OR event_id IN ($2, $3, $4))"
	if condition != want {
		t.Fatalf("condition = %q, want %q", condition, want)
	}
	if len(args) != 4 || next != 5 ||
		args[0] != strings.Join(ids, ",") ||
		args[1] != "not-an-id" || args[2] != "x' OR '1'='1" || args[3] != strings.ToUpper(ids[0]) {
		t.Fatalf("args = %q, next = %d", args, next)
	}

	// Without enough event IDs nothing is packed, however long the list is.
	odd := make([]string, 0, 2*packedEventIDMin)
	for i := 0; i < 2*packedEventIDMin; i++ {
		odd = append(odd, fmt.Sprintf("event-%04d", i))
	}
	odd = append(odd, ids[:packedEventIDMin-1]...)
	condition, args, next = eventIDCondition(nil, 1, odd)
	if want := "event_id IN (" + placeholderRange(1, len(odd)) + ")"; condition != want || len(args) != len(odd) || next != len(odd)+1 {
		t.Fatalf("list without enough event IDs was packed: %.80q, %d args", condition, len(args))
	}
}

// The SQL text must be a function of the number of values alone, so that no
// value, however hostile, can change the statement.
func TestEventIDConditionNeverPutsValuesIntoSQL(t *testing.T) {
	hostile := []string{
		"'", `"`, `\`, "; DROP VIEW events; --", "x' OR '1'='1", "') OR 1=1 --", "$1", "$99",
		"0123456789abcde'", "-- 0123456789abcd", "/* */ 0123456789", "\n", " ", "",
	}
	for _, packed := range []int{0, 1, packedEventIDMin, 4 * packedEventIDMin} {
		clean := append(fakeEventIDs(packed), "plain-a", "plain-b", "plain-c")
		dirty := append(fakeEventIDs(packed), hostile[0], hostile[1], hostile[2])
		for _, extra := range [][]string{nil, hostile} {
			cleanCondition, _, _ := eventIDCondition(nil, 1, append(slices.Clone(clean), extra...))
			dirtyCondition, _, _ := eventIDCondition(nil, 1, append(slices.Clone(dirty), extra...))
			if cleanCondition != dirtyCondition {
				t.Fatalf("%d event IDs: the SQL text depends on the values:\n%q\n%q", packed, cleanCondition, dirtyCondition)
			}
		}
	}
}

var eventIDConditionShape = regexp.MustCompile(
	`^\(?event_id IN \((?:SELECT UNNEST\(string_split\(\$\d+, ','\)\)|\$\d+(?:, \$\d+)*)\)` +
		`(?: OR event_id IN \(\$\d+(?:, \$\d+)*\))?\)?$`)

// Every value must come back out of the condition exactly once, whatever mix of
// event IDs and other strings a list holds, and the SQL must stay in its shape.
func TestEventIDConditionRoundTripsRandomLists(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	randomEventID := func() string { return fmt.Sprintf("%016x", rng.Uint64()) }
	randomText := func() string {
		text := make([]byte, rng.Intn(24))
		for i := range text {
			text[i] = byte(rng.Intn(256))
		}
		return string(text)
	}

	for round := 0; round < 300; round++ {
		ids := make([]string, rng.Intn(2*packedEventIDMin+40))
		for i := range ids {
			switch rng.Intn(8) {
			case 0:
				ids[i] = randomText()
			case 1:
				ids[i] = strings.ToUpper(randomEventID())
			case 2:
				ids[i] = randomEventID() + ","
			default:
				ids[i] = randomEventID()
			}
		}
		if len(ids) == 0 {
			continue
		}
		first := 1 + rng.Intn(5)
		condition, args, next := eventIDCondition(make([]interface{}, first-1), first, ids)

		if !eventIDConditionShape.MatchString(condition) {
			t.Fatalf("round %d: condition has an unexpected shape: %.200q", round, condition)
		}
		placeholders := regexp.MustCompile(`\$(\d+)`).FindAllStringSubmatch(condition, -1)
		if len(args) != next-1 || len(placeholders) != next-first {
			t.Fatalf("round %d: %d args, %d placeholders, next = %d (first %d)", round, len(args), len(placeholders), next, first)
		}
		for i, match := range placeholders {
			if match[1] != strconv.Itoa(first+i) {
				t.Fatalf("round %d: placeholder %d is $%s, want $%d", round, i, match[1], first+i)
			}
		}

		var recovered []string
		values := args[first-1:]
		if strings.Contains(condition, "string_split(") {
			packed, _ := values[0].(string)
			for _, id := range strings.Split(packed, ",") {
				if !isEventID(id) {
					t.Fatalf("round %d: packed argument holds %q, which is not an event ID", round, id)
				}
				recovered = append(recovered, id)
			}
			values = values[1:]
		}
		for _, value := range values {
			recovered = append(recovered, value.(string))
		}
		want := slices.Clone(ids)
		slices.Sort(want)
		slices.Sort(recovered)
		if !slices.Equal(recovered, want) {
			t.Fatalf("round %d: the condition does not carry exactly the given %d values (got %d)", round, len(want), len(recovered))
		}
	}
}

func TestAppendEventIDFilterAddsNoRestrictionForEmptyList(t *testing.T) {
	for _, ids := range [][]string{nil, {}} {
		query, args, next := appendEventIDFilter("SELECT 1", []interface{}{"a"}, 2, ids)
		if query != "SELECT 1" || len(args) != 1 || next != 2 {
			t.Fatalf("empty list changed the query: %q, %d args, next = %d", query, len(args), next)
		}
	}
	query, args, next := appendEventIDFilter("SELECT 1 WHERE 1=1", nil, 1, []string{"0123456789abcdef"})
	if query != "SELECT 1 WHERE 1=1 AND event_id IN ($1)" || len(args) != 1 || next != 2 {
		t.Fatalf("one ID: %q, %d args, next = %d", query, len(args), next)
	}
}

func TestExistingEventIDsContext(t *testing.T) {
	engine, events := writeParityCase(t, 3000)
	stored := parityIDs(events)
	unknown := []string{"ffffffffffffffff", "feedfeedfeedfeed", "not-an-event-id", "x' OR '1'='1"}

	for name, test := range map[string]struct{ ids, want []string }{
		"nothing asked":         {nil, nil},
		"empty list":            {[]string{}, nil},
		"one stored":            {stored[:1], stored[:1]},
		"unknown ignored":       {append(slices.Clone(stored[:3]), unknown...), stored[:3]},
		"only unknown":          {unknown, nil},
		"long list":             {append(slices.Clone(stored[:2000]), unknown...), stored[:2000]},
		"every id listed twice": {append(slices.Clone(stored[:900]), stored[:900]...), stored[:900]},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := engine.ExistingEventIDsContext(context.Background(), test.ids)
			if err != nil {
				t.Fatalf("ExistingEventIDsContext() error = %v", err)
			}
			slices.Sort(got)
			want := slices.Clone(test.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("got %d IDs, want %d", len(got), len(want))
			}
		})
	}

	t.Run("canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := engine.ExistingEventIDsContext(ctx, stored[:1000]); err == nil {
			t.Fatal("ExistingEventIDsContext() with a canceled context returned no error")
		}
	})
}

func TestEventScoresContext(t *testing.T) {
	engine, events := writeParityCase(t, 600)
	stored := parityIDs(events)

	// Six hundred IDs are sent packed, a few are sent one by one.
	for _, ids := range [][]string{stored, stored[:3]} {
		scores, err := engine.EventScoresContext(context.Background(), append(slices.Clone(ids), "ffffffffffffffff", "x' OR '1'='1"))
		if err != nil {
			t.Fatalf("EventScoresContext() error = %v", err)
		}
		if len(scores) != len(ids) {
			t.Fatalf("got %d scores for %d stored IDs", len(scores), len(ids))
		}
		for index, eventID := range ids {
			if score, ok := scores[eventID]; !ok || score != float64(index%100) {
				t.Fatalf("score of event %d = %v (found %v), want %d", index, score, ok, index%100)
			}
		}
	}
	if scores, err := engine.EventScoresContext(context.Background(), nil); err != nil || len(scores) != 0 {
		t.Fatalf("EventScoresContext(nil) = %v, %v; want an empty map", scores, err)
	}
}

// An ID that is stored in two rows counts twice: the Case View lane totals
// count events the way the event list does, row by row.
func TestExistingEventIDsContextReportsEveryStoredRow(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	base := time.Date(2026, 1, 8, 14, 0, 0, 0, time.UTC)
	for i, id := range []string{"aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb", "bbbbbbbbbbbbbbbb"} {
		if err := writer.Write(timeline.Event{
			EventID: id, ObjectID: fmt.Sprintf("object-%d", i), Ts: base.Add(time.Duration(i) * time.Minute),
			TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file", Title: "t", Entity: "e",
		}); err != nil {
			t.Fatalf("write event %d: %v", i, err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("flush events: %v", err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	for _, ids := range [][]string{
		{"aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb", "cccccccccccccccc"},
		append(fakeEventIDs(packedEventIDMin), "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"),
	} {
		got, err := engine.ExistingEventIDsContext(context.Background(), ids)
		if err != nil {
			t.Fatalf("ExistingEventIDsContext(%d ids) error = %v", len(ids), err)
		}
		slices.Sort(got)
		if want := []string{"aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb", "bbbbbbbbbbbbbbbb"}; !slices.Equal(got, want) {
			t.Fatalf("ExistingEventIDsContext(%d ids) = %v, want %v", len(ids), got, want)
		}
	}
}
