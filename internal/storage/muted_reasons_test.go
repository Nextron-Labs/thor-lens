package storage

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// reasonJSON is one reason as THOR writes it: a rule with a kind and a name,
// or a heuristic that has only a summary.
func reasonJSON(kind, ruleName, summary string, score int) string {
	rule := ""
	if ruleName != "" {
		rule = fmt.Sprintf(`"rule_name":%q,`, ruleName)
	}
	return fmt.Sprintf(`{"type":"reason","summary":%q,"signature":{%s"kind":%q,"score":%d}}`, summary, rule, kind, score)
}

var (
	noisySigma = reasonJSON("Sigma Rule", "WinSxS Executable File Creation", "Sigma rule matched", 50)
	otherSigma = reasonJSON("Sigma Rule", "Atbroker Registry Change", "Sigma rule matched", 50)
	shellYARA  = reasonJSON("YARA Rule", "SUSP_Shell", "YARA rule matched", 70)
	peSieve    = reasonJSON("Internal Heuristic", "", "PE-Sieve found process with implanted section", 70)
)

// mutedReasonsFixture writes events of two hosts whose scores THOR
// accumulated from their reasons, and returns an engine on them.
func mutedReasonsFixture(t *testing.T) *DuckDBEngine {
	t.Helper()
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	write := func(id, host, objectType string, score int, reasons ...string) {
		t.Helper()
		raw := ""
		if len(reasons) > 0 {
			raw = "[" + strings.Join(reasons, ",") + "]"
		}
		if err := writer.Write(timeline.Event{
			EventID: id, ObjectID: "object-" + id, Ts: time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC), TsPrecision: "second",
			TimeKind: "MODIFIED", ObjectType: objectType, Title: id, Entity: id, RawObject: `{}`, RawReasons: raw,
			Score: score, Hostname: host, ScanID: "scan-" + host, SourceFile: host + ".jsonl",
		}); err != nil {
			t.Fatalf("write %s: %v", id, err)
		}
	}
	write("heuristic", "host-a", "process", 70, peSieve)
	// 100 * (1 - 0.3 * 0.75) = 77.5, which THOR wrote as 77.
	write("two-kinds", "host-a", "process", 77, shellYARA, noisySigma)
	write("noisy-only", "host-a", "file", 50, noisySigma)
	write("noisy-other-host", "host-b", "file", 50, noisySigma)
	// 100 * (1 - 0.5 * 0.75) = 62.5, written as 63.
	write("two-sigma", "host-a", "file", 63, noisySigma, otherSigma)
	// A standard log lists not every reason: these two do not explain 80.
	write("unexplained", "host-a", "file", 80, noisySigma, otherSigma)
	// A filter with a negative score does not count, as in the importer.
	write("with-filter", "host-b", "file", 70, shellYARA, reasonJSON("Filter", "Known Good Tool", "Filter matched", -40))
	write("unscored", "host-a", "file", 0)
	write("score-without-reasons", "host-a", "file", 60)
	if err := writer.Flush(); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	t.Cleanup(func() { engine.Close() })
	return engine
}

// viewScores lists every event with a score as "id score", and "id score
// (THOR n)" where a muted reason changed it.
func viewScores(t *testing.T, engine *DuckDBEngine) []string {
	t.Helper()
	rows, err := engine.db.Query(`SELECT event_id, score, thor_score FROM events WHERE thor_score > 0 ORDER BY event_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var listed []string
	for rows.Next() {
		var id string
		var score, thorScore float64
		if err := rows.Scan(&id, &score, &thorScore); err != nil {
			t.Fatal(err)
		}
		line := fmt.Sprintf("%s %g", id, score)
		if score != thorScore {
			line += fmt.Sprintf(" (THOR %g)", thorScore)
		}
		listed = append(listed, line)
	}
	return listed
}

func muteReasons(t *testing.T, engine *DuckDBEngine, reasons ...MutedReason) {
	t.Helper()
	before := engine.CurrentQueryGeneration()
	generation, err := engine.SetMutedReasons(t.Context(), reasons)
	if err != nil {
		t.Fatalf("SetMutedReasons() error = %v", err)
	}
	// A change of the scores is a publication: the caches of them are read
	// again.
	if generation != before+1 || engine.CurrentQueryGeneration() != generation {
		t.Fatalf("query generation = %d after %d, want the next one", generation, before)
	}
}

func TestMutedReasonsLowerTheScoreAndKeepTheEvent(t *testing.T) {
	engine := mutedReasonsFixture(t)
	thorScores := []string{
		"heuristic 70", "noisy-only 50", "noisy-other-host 50", "score-without-reasons 60",
		"two-kinds 77", "two-sigma 63", "unexplained 80", "with-filter 70",
	}
	if got := viewScores(t, engine); !reflect.DeepEqual(got, thorScores) {
		t.Fatalf("scores without a muted reason = %q", got)
	}

	noisy := MutedReason{Kind: "Sigma Rule", Name: "WinSxS Executable File Creation"}
	muteReasons(t, engine, noisy)
	want := []string{
		"heuristic 70",
		// Its only reason is muted: no score, and the event stays.
		"noisy-only 0 (THOR 50)", "noisy-other-host 0 (THOR 50)",
		"score-without-reasons 60",
		// The reasons that are left give the score.
		"two-kinds 70 (THOR 77)", "two-sigma 50 (THOR 63)",
		// Its reasons do not explain its score, so one that is left keeps it.
		"unexplained 80", "with-filter 70",
	}
	if got := viewScores(t, engine); !reflect.DeepEqual(got, want) {
		t.Fatalf("scores with the Sigma rule muted =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	var events, scored int
	if err := engine.db.QueryRow(`SELECT COUNT(*), COUNT(*) FILTER (WHERE score > 0) FROM events`).Scan(&events, &scored); err != nil || events != 9 || scored != 6 {
		t.Fatalf("events = %d, with a score = %d, err = %v; want 9 and 6", events, scored, err)
	}

	// A heuristic has no rule name: its summary names it. With every reason
	// of an event muted it has no score, whatever THOR's was.
	muteReasons(t, engine, noisy,
		MutedReason{Kind: "Internal Heuristic", Name: "PE-Sieve found process with implanted section"},
		MutedReason{Kind: "Sigma Rule", Name: "Atbroker Registry Change"})
	want = []string{
		"heuristic 0 (THOR 70)", "noisy-only 0 (THOR 50)", "noisy-other-host 0 (THOR 50)", "score-without-reasons 60",
		"two-kinds 70 (THOR 77)", "two-sigma 0 (THOR 63)", "unexplained 0 (THOR 80)", "with-filter 70",
	}
	if got := viewScores(t, engine); !reflect.DeepEqual(got, want) {
		t.Fatalf("scores with three reasons muted =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}

	// What is left of an event may be a filter alone, which gives no score.
	muteReasons(t, engine, MutedReason{Kind: "YARA Rule", Name: "SUSP_Shell"})
	want = []string{
		"heuristic 70", "noisy-only 50", "noisy-other-host 50", "score-without-reasons 60",
		"two-kinds 50 (THOR 77)", "two-sigma 63", "unexplained 80", "with-filter 0 (THOR 70)",
	}
	if got := viewScores(t, engine); !reflect.DeepEqual(got, want) {
		t.Fatalf("scores with the YARA rule muted =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	var withoutScore int
	if err := engine.db.QueryRow(`SELECT COUNT(*) FROM events WHERE score IS NULL`).Scan(&withoutScore); err != nil || withoutScore != 0 {
		t.Fatalf("events with a NULL score = %d, err = %v", withoutScore, err)
	}

	// The same name of another kind is another reason.
	muteReasons(t, engine, MutedReason{Kind: "YARA Rule", Name: "WinSxS Executable File Creation"})
	if got := viewScores(t, engine); !reflect.DeepEqual(got, thorScores) {
		t.Fatalf("scores with a reason of another kind muted = %q", got)
	}
	muteReasons(t, engine)
	if got := viewScores(t, engine); !reflect.DeepEqual(got, thorScores) {
		t.Fatalf("scores after the list was emptied = %q", got)
	}
}

func TestEventDetailNamesTheScoreTHORGave(t *testing.T) {
	engine := mutedReasonsFixture(t)
	detail := func(id string) *EventRow {
		t.Helper()
		event, err := engine.GetEventDetailContext(t.Context(), id)
		if err != nil {
			t.Fatalf("GetEventDetailContext(%s) error = %v", id, err)
		}
		return event
	}
	if event := detail("two-kinds"); event.Score != 77 || event.ThorScore != nil {
		t.Fatalf("detail without a muted reason: score %g, THOR %v", event.Score, event.ThorScore)
	}
	muteReasons(t, engine, MutedReason{Kind: "Sigma Rule", Name: "WinSxS Executable File Creation"})
	if event := detail("two-kinds"); event.Score != 70 || event.ThorScore == nil || *event.ThorScore != 77 {
		t.Fatalf("detail with a muted reason: score %g, THOR %v", event.Score, event.ThorScore)
	}
	// The reasons stay as THOR wrote them.
	if event := detail("noisy-only"); event.Score != 0 || event.ThorScore == nil || *event.ThorScore != 50 || !strings.Contains(event.RawReasons, "WinSxS Executable File Creation") {
		t.Fatalf("detail of an event without a score now = %+v", event)
	}
	if event := detail("heuristic"); event.Score != 70 || event.ThorScore != nil {
		t.Fatalf("detail of an event the list does not touch: score %g, THOR %v", event.Score, event.ThorScore)
	}
}

func TestListReasonRulesCountsWhatEachRuleReaches(t *testing.T) {
	engine := mutedReasonsFixture(t)
	outline := func(listed *ReasonRules) []string {
		var lines []string
		for _, rule := range listed.Rules {
			lines = append(lines, fmt.Sprintf("%s | %s | %d events, %d objects, %d hosts, max %g",
				rule.Kind, rule.Name, rule.Events, rule.Objects, rule.Hosts, rule.MaxScore))
		}
		return lines
	}
	want := []string{
		"Sigma Rule | WinSxS Executable File Creation | 5 events, 5 objects, 2 hosts, max 50",
		"Sigma Rule | Atbroker Registry Change | 2 events, 2 objects, 1 hosts, max 50",
		"YARA Rule | SUSP_Shell | 2 events, 2 objects, 2 hosts, max 70",
		"Internal Heuristic | PE-Sieve found process with implanted section | 1 events, 1 objects, 1 hosts, max 70",
	}
	listed, err := engine.ListReasonRulesContext(t.Context())
	if err != nil {
		t.Fatalf("ListReasonRulesContext() error = %v", err)
	}
	if got := outline(listed); !reflect.DeepEqual(got, want) {
		t.Fatalf("rules =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	if listed.ThorScoredObjects != 8 || listed.ScoredObjects != 8 || listed.MutedMaxScore != 0 {
		t.Fatalf("without a muted reason: %+v", listed)
	}

	// The rules are counted on THOR's scores, so a muted rule keeps its
	// place; the list says what muting took away.
	muteReasons(t, engine, MutedReason{Kind: "Sigma Rule", Name: "WinSxS Executable File Creation"})
	listed, err = engine.ListReasonRulesContext(t.Context())
	if err != nil {
		t.Fatalf("ListReasonRulesContext() error = %v", err)
	}
	if got := outline(listed); !reflect.DeepEqual(got, want) {
		t.Fatalf("rules with one muted =\n  %s", strings.Join(got, "\n  "))
	}
	if listed.ThorScoredObjects != 8 || listed.ScoredObjects != 6 || listed.MutedMaxScore != 50 {
		t.Fatalf("with one muted reason: %+v", listed)
	}
}

func TestAnnotationsStoreKeepsTheMutedReasons(t *testing.T) {
	store := openTagMergeStore(t, t.TempDir())
	if reasons, err := store.GetMutedReasons(); err != nil || len(reasons) != 0 {
		t.Fatalf("a new case: %v, %v", reasons, err)
	}
	first, created, err := store.AddMutedReason(" Sigma Rule ", " WinSxS Executable File Creation ", "")
	if err != nil || !created {
		t.Fatalf("AddMutedReason() = %d, %v, %v", first, created, err)
	}
	second, created, err := store.AddMutedReason("Internal Heuristic", "PE-Sieve found process with implanted section", "")
	if err != nil || !created || second == first {
		t.Fatalf("AddMutedReason() = %d, %v, %v", second, created, err)
	}
	// Muting it again changes nothing.
	if again, created, err := store.AddMutedReason("Sigma Rule", "WinSxS Executable File Creation", ""); err != nil || created || again != first {
		t.Fatalf("muting a muted reason = %d, %v, %v; want %d, false", again, created, err, first)
	}
	reasons, err := store.GetMutedReasons()
	if err != nil || len(reasons) != 2 || reasons[0].ID != second || reasons[1].Kind != "Sigma Rule" ||
		reasons[1].Name != "WinSxS Executable File Creation" || reasons[1].CreatedAt.IsZero() {
		t.Fatalf("GetMutedReasons() = %+v, %v", reasons, err)
	}

	for name, reason := range map[string][2]string{
		"no name":             {"Sigma Rule", "  "},
		"a control character": {"Sigma Rule", "a\x1fb"},
		"a long name":         {"Sigma Rule", strings.Repeat("n", 1001)},
		"a long kind":         {strings.Repeat("k", 201), "name"},
	} {
		if _, _, err := store.AddMutedReason(reason[0], reason[1], ""); err == nil {
			t.Errorf("%s was muted", name)
		}
	}

	if removed, err := store.RemoveMutedReason(first); err != nil || !removed {
		t.Fatalf("RemoveMutedReason() = %v, %v", removed, err)
	}
	if removed, err := store.RemoveMutedReason(first); err != nil || removed {
		t.Fatalf("removing it again = %v, %v", removed, err)
	}

	if paused, err := store.MutedReasonsPaused(); err != nil || paused {
		t.Fatalf("a new case is paused: %v, %v", paused, err)
	}
	for _, want := range []bool{true, false, true} {
		if err := store.SetMutedReasonsPaused(want); err != nil {
			t.Fatal(err)
		}
		if paused, err := store.MutedReasonsPaused(); err != nil || paused != want {
			t.Fatalf("paused = %v, %v; want %v", paused, err, want)
		}
	}
}

// Migration 5 gives a case from an earlier version the list of muted reasons.
func TestAnnotationsMigration5AddsTheMutedReasons(t *testing.T) {
	dir := t.TempDir()
	createAnnotationDatabaseAtVersion(t, dir, 4, `INSERT INTO tags (event_id, tag, category) VALUES ('e1', 'Persistence', 'human')`)
	store := openTagMergeStore(t, dir)
	var version int
	if err := store.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != len(annotationMigrations) {
		t.Fatalf("schema version = %d, err = %v", version, err)
	}
	requireTagRows(t, store, "after the upgrade", "e1 human:Persistence")
	if _, created, err := store.AddMutedReason("Sigma Rule", "Noisy", ""); err != nil || !created {
		t.Fatalf("AddMutedReason() after the upgrade = %v, %v", created, err)
	}
}

// A reason muted on one host leaves its score on the other hosts.
func TestMutedReasonsOnOneHost(t *testing.T) {
	engine := mutedReasonsFixture(t)
	noisyOnB := MutedReason{Kind: "Sigma Rule", Name: "WinSxS Executable File Creation", Host: " HOST-B "}
	muteReasons(t, engine, noisyOnB)
	want := []string{
		"heuristic 70", "noisy-only 50", "noisy-other-host 0 (THOR 50)", "score-without-reasons 60",
		"two-kinds 77", "two-sigma 63", "unexplained 80", "with-filter 70",
	}
	if got := viewScores(t, engine); !reflect.DeepEqual(got, want) {
		t.Fatalf("scores with the Sigma rule muted on host-b =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}

	// Muted in the whole case too, it is muted on every host.
	muteReasons(t, engine, noisyOnB, MutedReason{Kind: "Sigma Rule", Name: "WinSxS Executable File Creation"})
	want = []string{
		"heuristic 70", "noisy-only 0 (THOR 50)", "noisy-other-host 0 (THOR 50)", "score-without-reasons 60",
		"two-kinds 70 (THOR 77)", "two-sigma 50 (THOR 63)", "unexplained 80", "with-filter 70",
	}
	if got := viewScores(t, engine); !reflect.DeepEqual(got, want) {
		t.Fatalf("scores with the Sigma rule muted in the case =\n  %s", strings.Join(got, "\n  "))
	}

	// A host the case does not hold changes nothing.
	muteReasons(t, engine, MutedReason{Kind: "YARA Rule", Name: "SUSP_Shell", Host: "host-c"})
	if got := viewScores(t, engine); got[4] != "two-kinds 77" || got[7] != "with-filter 70" {
		t.Fatalf("scores with a rule muted on another host = %q", got)
	}
}

func TestAnnotationsStoreMutesAReasonOnAHost(t *testing.T) {
	store := openTagMergeStore(t, t.TempDir())
	inCase, created, err := store.AddMutedReason("Sigma Rule", "Noisy", "")
	if err != nil || !created {
		t.Fatalf("muting in the case = %v, %v", created, err)
	}
	onHost, created, err := store.AddMutedReason("Sigma Rule", "Noisy", " WKS-07 ")
	if err != nil || !created || onHost == inCase {
		t.Fatalf("muting on a host = %d, %v, %v", onHost, created, err)
	}
	// The host is compared without regard to case.
	if again, created, err := store.AddMutedReason("Sigma Rule", "Noisy", "wks-07"); err != nil || created || again != onHost {
		t.Fatalf("muting on the same host again = %d, %v, %v; want %d", again, created, err, onHost)
	}
	reasons, err := store.GetMutedReasons()
	if err != nil || len(reasons) != 2 || reasons[0].Host != "WKS-07" || reasons[1].Host != "" {
		t.Fatalf("GetMutedReasons() = %+v, %v", reasons, err)
	}
	if _, _, err := store.AddMutedReason("Sigma Rule", "Noisy", "a\nb"); err == nil {
		t.Fatal("a host with a line break was taken")
	}
	if _, _, err := store.AddMutedReason("Sigma Rule", "Noisy", strings.Repeat("h", 256)); err == nil {
		t.Fatal("a long host was taken")
	}
}

// Migration 6 keeps the muted reasons of a case, each muted in the whole case.
func TestAnnotationsMigration6KeepsTheMutedReasons(t *testing.T) {
	dir := t.TempDir()
	// Entry 9 was deleted: its ID is not given again.
	createAnnotationDatabaseAtVersion(t, dir, 5,
		`INSERT INTO muted_reasons (id, kind, name, created_at) VALUES (7, 'Sigma Rule', 'Noisy', '2026-11-22 10:00:00')`,
		`INSERT INTO muted_reasons (id, kind, name) VALUES (9, 'YARA Rule', 'Gone')`,
		`DELETE FROM muted_reasons WHERE id = 9`)
	store := openTagMergeStore(t, dir)
	reasons, err := store.GetMutedReasons()
	if err != nil || len(reasons) != 1 || reasons[0].ID != 7 || reasons[0].Host != "" || reasons[0].Name != "Noisy" ||
		reasons[0].CreatedAt.IsZero() {
		t.Fatalf("muted reasons after the upgrade = %+v, %v", reasons, err)
	}
	if id, created, err := store.AddMutedReason("Sigma Rule", "Noisy", "host-a"); err != nil || !created || id != 10 {
		t.Fatalf("muting on a host after the upgrade = %d, %v, %v", id, created, err)
	}
}
