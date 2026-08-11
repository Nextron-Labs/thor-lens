package scenario

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseAndValidateScoreShadowPolicy(t *testing.T) {
	scenario, err := ParseScenario([]byte(`
version: 1
id: score-shadow
name: Score shadow
score_shadow:
  seed_min_score: 60
  child_max_score: 20
  max_seed_findings: 15
  max_children_per_seed: 6
  candidate_harvest:
    page_size: 100
    max_pages_per_query: 5
    families:
      - id: discovery
        quota: 4
        queries: [whoami, ipconfig]
        match_terms: [whoami, ipconfig]
        seed_terms: [wp2shell]
        derive_seed_queries: true
        max_derived_seed_queries: 8
mission: Correlate low-score evidence.
`))
	if err != nil {
		t.Fatalf("ParseScenario() error = %v", err)
	}
	if err := scenario.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if scenario.ScoreShadow == nil || scenario.ScoreShadow.SeedMinScore != 60 || scenario.ScoreShadow.ChildMaxScore != 20 || scenario.ScoreShadow.MaxSeedFindings != 15 {
		t.Fatalf("score shadow policy = %#v", scenario.ScoreShadow)
	}
	if harvest := scenario.ScoreShadow.CandidateHarvest; harvest == nil || harvest.PageSize != 100 || harvest.MaxPagesPerQuery != 5 || len(harvest.Families) != 1 || harvest.Families[0].Quota != 4 || !harvest.Families[0].DeriveSeedQueries || harvest.Families[0].MaxDerivedSeedQueries != 8 {
		t.Fatalf("candidate harvest policy = %#v", harvest)
	}

	scenario.ScoreShadow.ChildMaxScore = 60
	if err := scenario.Validate(); err == nil {
		t.Fatal("Validate() accepted child_max_score >= seed_min_score")
	}
	scenario.ScoreShadow.ChildMaxScore = 20
	for _, invalid := range []int{-1, 501} {
		scenario.ScoreShadow.MaxSeedFindings = invalid
		if err := scenario.Validate(); err == nil {
			t.Fatalf("Validate() accepted max_seed_findings=%d", invalid)
		}
	}
	scenario.ScoreShadow.MaxSeedFindings = 0
	if err := scenario.Validate(); err != nil {
		t.Fatalf("Validate() rejected max_seed_findings=0 existing behavior: %v", err)
	}
	scenario.ScoreShadow.CandidateHarvest.Families[0].Quota = 0
	if err := scenario.Validate(); err == nil {
		t.Fatal("Validate() accepted a zero candidate family quota")
	}
}

func TestBuiltInScoreShadowScenarioRequiresVerifiedMediumSeverityAnnotations(t *testing.T) {
	path := filepath.Join("..", "..", "..", "scenarios", "built-in", "score-shadow-correlation.yaml")
	scenario, err := LoadScenario(path)
	if err != nil {
		t.Fatalf("LoadScenario() error = %v", err)
	}
	mission := strings.ToLower(scenario.Mission)
	for _, rule := range []string{
		"at least medium severity",
		"proximity-only",
		"concrete verified relationship",
		"at most one narrow verification",
		"informational score-shadow child is terminal",
		"false positive",
		"raw thor lens event ids",
		"structured correlation claim and provenance",
	} {
		if !strings.Contains(mission, rule) {
			t.Fatalf("built-in mission does not include %q guard", rule)
		}
	}
	if scenario.ScoreShadow == nil || scenario.ScoreShadow.MaxSeedFindings != 15 {
		t.Fatalf("built-in max_seed_findings = %#v, want 15", scenario.ScoreShadow)
	}
	if harvest := scenario.ScoreShadow.CandidateHarvest; harvest == nil || len(harvest.Families) != 4 {
		t.Fatalf("built-in candidate family harvest = %#v, want four independent families", harvest)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	for _, caseSpecific := range []string{"wpadmin", "wp2shell_316380ef", "test.exe", "c:\\xampp"} {
		if strings.Contains(strings.ToLower(string(content)), caseSpecific) {
			t.Fatalf("generic built-in scenario contains case-specific pivot %q", caseSpecific)
		}
	}
	found := false
	for _, goal := range scenario.Goals {
		if goal.ID == "annotate-correlation" {
			found = strings.Contains(strings.ToLower(goal.SuccessCriteria), "non-temporal-only relationship")
		}
	}
	if !found {
		t.Fatal("annotation goal does not require a verified non-temporal-only relationship")
	}
}
