package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

var filterReason = reasonJSON("Filter", "Known Good Tool", "Filter matched", -40)

// rulesFixture writes the objects of two hosts that a noisy Sigma rule
// matched, with paths, and returns an engine on them.
func rulesFixture(t *testing.T) *DuckDBEngine {
	t.Helper()
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	day := time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC)
	write := func(id, object, host, objectType, entity string, at time.Time, score int, reasons ...string) {
		t.Helper()
		kind, precision := "MODIFIED", "second"
		if at.IsZero() {
			kind, precision, at = "UNTIMED", "none", time.Unix(0, 0).UTC()
		}
		if err := writer.Write(timeline.Event{
			EventID: id, ObjectID: object, Ts: at, TsPrecision: precision, TimeKind: kind, ObjectType: objectType,
			Title: entity, Entity: entity, RawObject: `{}`, RawReasons: "[" + strings.Join(reasons, ",") + "]",
			Score: score, Hostname: host, ScanID: "scan-" + host, SourceFile: host + ".jsonl",
		}); err != nil {
			t.Fatalf("write %s: %v", id, err)
		}
	}
	write("winsxs-1", "o-1", "host-a", "file", `C:\Windows\WinSxS\amd64_a\one.exe`, day, 50, noisySigma)
	write("winsxs-2", "o-2", "host-a", "file", `C:\Windows\WinSxS\amd64_b\two.exe`, day.Add(time.Hour), 50, noisySigma)
	write("winsxs-3", "o-3", "HOST-B", "file", `C:\Windows\WinSxS\amd64_c\three.exe`, day.Add(2*time.Hour), 50, noisySigma)
	// One object with two rows; the other rule keeps a score on it.
	write("werfault-created", "o-4", "host-a", "file", `C:\Windows\WinSxS\amd64_d\WerFault.exe`, day.Add(-time.Hour), 77, shellYARA, noisySigma)
	write("werfault-modified", "o-4", "host-a", "file", `C:\Windows\WinSxS\amd64_d\WerFault.exe`, day.Add(3*time.Hour), 77, shellYARA, noisySigma)
	// A standard log's score its reasons do not explain; a filter is no rule.
	write("unexplained", "o-5", "host-b", "file", "/usr/bin/tool", day, 60, noisySigma, filterReason)
	write("registry", "o-6", "host-a", "registry", `HKLM\Software\Run`, time.Time{}, 50, noisySigma)
	write("heuristic", "o-7", "host-a", "process", "x.exe", day, 70, peSieve)
	write("unscored", "o-8", "host-a", "file", "/tmp/a", day, 0)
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

var noisyRule = RuleRef{Kind: "Sigma Rule", Name: "WinSxS Executable File Creation"}

func ruleLines(listed *RulesList) []string {
	var lines []string
	for _, rule := range listed.Rules {
		lines = append(lines, fmt.Sprintf("%s | %s | %d objects, %d rows, %d hosts, score %g-%g, bands %+v, only %d, scored %d",
			rule.Kind, rule.Name, rule.Objects, rule.Rows, rule.Hosts, rule.ScoreMin, rule.Score, rule.Bands, rule.OnlyRule, rule.Scored))
	}
	return lines
}

func TestListRulesCountsObjectsPerHost(t *testing.T) {
	engine := rulesFixture(t)
	listed, err := engine.ListRulesContext(t.Context(), "")
	if err != nil {
		t.Fatalf("ListRulesContext() error = %v", err)
	}
	want := []string{
		"Sigma Rule | WinSxS Executable File Creation | 6 objects, 7 rows, 2 hosts, score 50-50, bands {Alert:0 Warning:2 Notice:4 Info:0 Low:0}, only 5, scored 6",
		"Internal Heuristic | PE-Sieve found process with implanted section | 1 objects, 1 rows, 1 hosts, score 70-70, bands {Alert:0 Warning:1 Notice:0 Info:0 Low:0}, only 1, scored 1",
		"YARA Rule | SUSP_Shell | 1 objects, 2 rows, 1 hosts, score 70-70, bands {Alert:0 Warning:1 Notice:0 Info:0 Low:0}, only 0, scored 1",
	}
	if got := ruleLines(listed); !reflect.DeepEqual(got, want) {
		t.Fatalf("rules =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	if listed.Objects != 7 || listed.Scored != 7 || listed.Truncated {
		t.Fatalf("totals: %+v", listed)
	}
	// Hosts are compared in lower case: HOST-B and host-b are one host.
	if fmt.Sprint(listed.Hosts) != "[{host-a host-a 5} {host-b HOST-B 2}]" {
		t.Fatalf("hosts = %v", listed.Hosts)
	}
	noisy := listed.Rules[0]
	if noisy.FirstSeen == nil || !noisy.FirstSeen.Equal(time.Date(2026, 8, 3, 17, 0, 0, 0, time.UTC)) ||
		noisy.LastSeen == nil || !noisy.LastSeen.Equal(time.Date(2026, 8, 3, 21, 0, 0, 0, time.UTC)) {
		t.Fatalf("first and last seen = %v, %v; the untimed row must not count", noisy.FirstSeen, noisy.LastSeen)
	}

	// One host's objects alone.
	listed, err = engine.ListRulesContext(t.Context(), " Host-B ")
	if err != nil {
		t.Fatalf("ListRulesContext(host-b) error = %v", err)
	}
	if got := ruleLines(listed); len(got) != 1 || !strings.HasPrefix(got[0], "Sigma Rule | WinSxS Executable File Creation | 2 objects, 2 rows, 1 hosts") {
		t.Fatalf("rules of host-b = %q", got)
	}

	// Counted on THOR's scores: muting keeps the rule's place and lowers
	// what has a score. A mute changes no evidence, so the rule tables are
	// not built again; a publication of evidence builds them again.
	built := engine.dataGeneration()
	muteReasons(t, engine, MutedReason{Kind: noisyRule.Kind, Name: noisyRule.Name})
	if engine.dataGeneration() != built || engine.ruleTables.generation != built {
		t.Fatalf("data generation %d after a mute, tables of %d; want %d", engine.dataGeneration(), engine.ruleTables.generation, built)
	}
	defer func() {
		if _, err := engine.CommitQueryGeneration(nil); err != nil || engine.dataGeneration() != built+1 {
			t.Fatalf("data generation after a publication = %d, %v; want %d", engine.dataGeneration(), err, built+1)
		}
	}()
	listed, err = engine.ListRulesContext(t.Context(), "")
	if err != nil {
		t.Fatalf("ListRulesContext() after muting error = %v", err)
	}
	if listed.Rules[0].Name != noisyRule.Name || listed.Rules[0].Scored != 2 || listed.Objects != 7 || listed.Scored != 3 {
		t.Fatalf("after muting: %+v", listed)
	}
}

func TestListRuleObjectsListsOneRowPerObject(t *testing.T) {
	engine := rulesFixture(t)
	page, err := engine.ListRuleObjectsContext(t.Context(), noisyRule, "", "", 0, 100)
	if err != nil {
		t.Fatalf("ListRuleObjectsContext() error = %v", err)
	}
	var got []string
	for _, object := range page.Objects {
		got = append(got, fmt.Sprintf("%s %s %s %g/%g rows %d others %v", object.EventID, object.Host, object.ObjectType,
			object.Score, object.ThorScore, object.Rows, object.OtherRules))
	}
	want := []string{
		"werfault-created host-a file 77/77 rows 2 others [{YARA Rule SUSP_Shell}]",
		"unexplained host-b file 60/60 rows 1 others []",
		"winsxs-1 host-a file 50/50 rows 1 others []",
		"winsxs-2 host-a file 50/50 rows 1 others []",
		"winsxs-3 HOST-B file 50/50 rows 1 others []",
		"registry host-a registry 50/50 rows 1 others []",
	}
	if !reflect.DeepEqual(got, want) || page.Total != 6 || page.HasMore {
		t.Fatalf("objects (total %d, more %v) =\n  %s\nwant\n  %s", page.Total, page.HasMore, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}

	// Pages do not overlap ("/usr" sorts before "C:"), and one host has its
	// own.
	page, err = engine.ListRuleObjectsContext(t.Context(), noisyRule, "", "entity", 2, 2)
	if err != nil || len(page.Objects) != 2 || page.Total != 6 || !page.HasMore || page.Objects[0].EventID != "winsxs-2" ||
		page.Objects[1].EventID != "winsxs-3" {
		t.Fatalf("second page by entity = %+v, %v", page, err)
	}
	page, err = engine.ListRuleObjectsContext(t.Context(), noisyRule, "host-b", "", 0, 100)
	if err != nil || page.Total != 2 || page.Objects[0].EventID != "unexplained" || page.Objects[1].EventID != "winsxs-3" {
		t.Fatalf("objects of host-b = %+v, %v", page, err)
	}

	// The score now leaves out the muted rules.
	muteReasons(t, engine, MutedReason{Kind: noisyRule.Kind, Name: noisyRule.Name})
	page, err = engine.ListRuleObjectsContext(t.Context(), noisyRule, "", "", 0, 1)
	if err != nil || page.Objects[0].Score != 70 || page.Objects[0].ThorScore != 77 {
		t.Fatalf("objects after muting = %+v, %v", page, err)
	}
	if _, err := engine.ListRuleObjectsContext(t.Context(), noisyRule, "", "nonsense", 0, 1); err == nil {
		t.Fatal("an unknown order was taken")
	}
}

func TestRuleDetailSaysWhatMutingWouldDo(t *testing.T) {
	engine := rulesFixture(t)
	detail, err := engine.GetRuleDetailContext(t.Context(), noisyRule, "", "")
	if err != nil {
		t.Fatalf("GetRuleDetailContext() error = %v", err)
	}
	want := RuleImpact{
		Objects: 6, Loses: RuleBands{Notice: 4},
		// WerFault.exe keeps the score of the YARA rule, lower; the standard
		// log's object keeps THOR's score its reasons do not explain.
		KeepOther: 1, KeepUnexplained: 1, Lowered: 1,
	}
	if detail.Impact != want {
		t.Fatalf("impact in the case = %+v, want %+v", detail.Impact, want)
	}
	if fmt.Sprint(detail.AlsoMatched) != "[{{YARA Rule SUSP_Shell} 1}]" {
		t.Fatalf("also matched = %v", detail.AlsoMatched)
	}
	if fmt.Sprint(detail.Hosts) != "[{host-a host-a 4} {host-b HOST-B 2}]" {
		t.Fatalf("hosts = %v", detail.Hosts)
	}
	if fmt.Sprint(detail.Types) != "[{file 5} {registry 1}]" || fmt.Sprint(detail.WithoutPath) != "[{registry 1}]" || detail.WithPath != 5 {
		t.Fatalf("types %v, without a path %v, with a path %d", detail.Types, detail.WithoutPath, detail.WithPath)
	}
	if len(detail.Folders) != 5 || detail.Folders[0].Folder != "/usr/bin" {
		t.Fatalf("folders = %v", detail.Folders)
	}

	// Muted on one host, it reaches that host's objects alone.
	detail, err = engine.GetRuleDetailContext(t.Context(), noisyRule, "", "HOST-B")
	if err != nil {
		t.Fatalf("GetRuleDetailContext(mute on host-b) error = %v", err)
	}
	if want := (RuleImpact{Host: "host-b", Objects: 2, Loses: RuleBands{Notice: 1}, KeepUnexplained: 1}); detail.Impact != want {
		t.Fatalf("impact on host-b = %+v, want %+v", detail.Impact, want)
	}

	// With the rule muted already, its objects without a score are said so.
	muteReasons(t, engine, MutedReason{Kind: noisyRule.Kind, Name: noisyRule.Name})
	detail, err = engine.GetRuleDetailContext(t.Context(), noisyRule, "", "")
	if err != nil || detail.Impact.Unscored != 4 || detail.Impact.KeepOther != 1 || detail.Impact.KeepUnexplained != 1 {
		t.Fatalf("impact of a muted rule = %+v, %v", detail.Impact, err)
	}

	if _, err := engine.GetRuleDetailContext(t.Context(), RuleRef{Kind: "Sigma Rule", Name: "Nothing"}, "", ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("a rule that matched nothing: %v", err)
	}
}

func TestRuleDetailReadsWhatTheRuleSaysAboutItself(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	sigma := `{"type":"reason","summary":"Sigma rule matched","signature":{"kind":"Sigma Rule","rule_name":"Run Once","score":50,` +
		`"origin":"internal","description":"Detects a run once key","author":"Nextron","date":"2022-01-13","id":"abc",` +
		`"reference":["https://example.org/a"],"false_positives":["Installers"]}}`
	bare := reasonJSON("Sigma Rule", "Run Once", "Sigma rule matched", 50)
	for index, reason := range []string{bare, sigma} {
		if err := writer.Write(timeline.Event{
			EventID: fmt.Sprint("e", index), ObjectID: fmt.Sprint("o", index), Ts: time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC),
			TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "registry", Entity: "HKLM", RawObject: `{}`,
			RawReasons: "[" + reason + "]", Score: 50,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatal(err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	detail, err := engine.GetRuleDetailContext(t.Context(), RuleRef{Kind: "Sigma Rule", Name: "Run Once"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	want := RuleAbout{
		Origin: "internal", Description: "Detects a run once key", Author: "Nextron", Date: "2022-01-13", ID: "abc",
		Tags: []string{}, References: []string{"https://example.org/a"}, FalsePositives: []string{"Installers"},
	}
	if !reflect.DeepEqual(detail.About, want) {
		t.Fatalf("about = %+v, want %+v", detail.About, want)
	}
	// Without a hostname in the log the case has no named host.
	if len(detail.Hosts) != 0 {
		t.Fatalf("hosts = %v", detail.Hosts)
	}
}

func TestGroupFoldersKeepsWhatStaysTogether(t *testing.T) {
	var folders []string
	for index := range 40 {
		folders = append(folders, fmt.Sprintf(`C:\Windows\WinSxS\amd64_component_%d`, index))
	}
	folders = append(folders, `C:\Users\alice\AppData`, `\\server\share\tools`)
	// One depth for every path: the deepest at which most stay together.
	got := groupFolders(folders, 8)
	if fmt.Sprint(got) != `[{C:\Windows\WinSxS 40} {C:\Users\alice 1} {\\server\share\tools 1}]` {
		t.Fatalf("groups = %v", got)
	}
	// Windows paths are one folder whatever their case; Unix paths are not.
	got = groupFolders([]string{`C:\WINDOWS\system32`, `C:\Windows\System32`, `C:\Windows\System32`, "/usr/Bin", "/usr/bin"}, 8)
	if fmt.Sprint(got) != `[{C:\Windows\System32 3} {/usr/Bin 1} {/usr/bin 1}]` {
		t.Fatalf("groups that differ in case = %v", got)
	}
	got = groupFolders([]string{"/usr/bin", "/usr/bin", "/", `C:\`}, 8)
	if fmt.Sprint(got) != `[{/usr/bin 2} {/ 1} {C:\ 1}]` {
		t.Fatalf("groups of short paths = %v", got)
	}
	for entity, want := range map[string]string{
		`C:\Windows\x.exe`: `C:\Windows`, `C:\x.exe`: `C:\`, "/usr/bin/x": "/usr/bin", "/x": "/",
		`\\server\share\x`: `\\server\share`, `HKLM\Run`: "", "x.exe": "",
	} {
		folder, ok := entityFolder(entity)
		if (want == "") == ok || folder != want {
			t.Errorf("entityFolder(%q) = %q, %v; want %q", entity, folder, ok, want)
		}
	}
}
