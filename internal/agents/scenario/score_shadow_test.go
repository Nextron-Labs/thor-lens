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

func validScoreShadowScenario() *Scenario {
	return &Scenario{
		ID:      "score-shadow",
		Name:    "Score shadow",
		Mission: "Correlate low-score evidence.",
		ScoreShadow: &ScoreShadowConfig{
			SeedMinScore:        60,
			ChildMaxScore:       20,
			MaxSeedFindings:     15,
			MaxChildrenPerSeed:  6,
			MaxFollowUpsPerSeed: 8,
			CandidateHarvest: &ScoreShadowCandidateHarvestConfig{
				PageSize:         100,
				MaxPagesPerQuery: 5,
				Families: []ScoreShadowCandidateFamily{{
					ID:                    "discovery",
					Quota:                 4,
					Queries:               []string{"whoami", "ipconfig"},
					MatchTerms:            []string{"whoami", "ipconfig"},
					SeedTerms:             []string{"wp2shell"},
					DeriveSeedQueries:     true,
					MaxDerivedSeedQueries: 8,
				}},
			},
		},
	}
}

func TestValidateScoreShadowAcceptsBoundaries(t *testing.T) {
	scenario := validScoreShadowScenario()
	if err := scenario.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	policy := scenario.ScoreShadow
	policy.SeedMinScore, policy.ChildMaxScore = 100, 99
	policy.MaxSeedFindings, policy.MaxChildrenPerSeed, policy.MaxFollowUpsPerSeed = 500, 50, 100
	policy.CandidateHarvest.PageSize, policy.CandidateHarvest.MaxPagesPerQuery = 500, 20
	if err := scenario.Validate(); err != nil {
		t.Fatalf("Validate() rejected the documented upper bounds: %v", err)
	}
	policy.SeedMinScore, policy.ChildMaxScore = 1, 0
	policy.MaxSeedFindings, policy.MaxChildrenPerSeed, policy.MaxFollowUpsPerSeed = 0, 0, 0
	policy.CandidateHarvest.PageSize, policy.CandidateHarvest.MaxPagesPerQuery = 0, 0
	if err := scenario.Validate(); err != nil {
		t.Fatalf("Validate() rejected the documented lower bounds: %v", err)
	}
	policy.CandidateHarvest = nil
	if err := scenario.Validate(); err != nil {
		t.Fatalf("Validate() rejected a policy without candidate_harvest: %v", err)
	}
}

func TestValidateScoreShadowMessages(t *testing.T) {
	family := func(s *Scenario) *ScoreShadowCandidateFamily {
		return &s.ScoreShadow.CandidateHarvest.Families[0]
	}
	tests := []struct {
		name    string
		mutate  func(*Scenario)
		wantErr string
	}{
		{
			name:    "seed score zero",
			mutate:  func(s *Scenario) { s.ScoreShadow.SeedMinScore = 0 },
			wantErr: "score_shadow.seed_min_score must be between 1 and 100",
		},
		{
			name:    "seed score above maximum",
			mutate:  func(s *Scenario) { s.ScoreShadow.SeedMinScore = 101 },
			wantErr: "score_shadow.seed_min_score must be between 1 and 100",
		},
		{
			name:    "negative child score",
			mutate:  func(s *Scenario) { s.ScoreShadow.ChildMaxScore = -1 },
			wantErr: "score_shadow.child_max_score must be between 0 and seed_min_score-1",
		},
		{
			name:    "child score at seed score",
			mutate:  func(s *Scenario) { s.ScoreShadow.ChildMaxScore = 60 },
			wantErr: "score_shadow.child_max_score must be between 0 and seed_min_score-1",
		},
		{
			name:    "negative seed findings",
			mutate:  func(s *Scenario) { s.ScoreShadow.MaxSeedFindings = -1 },
			wantErr: "score_shadow.max_seed_findings must be between 0 and 500",
		},
		{
			name:    "too many seed findings",
			mutate:  func(s *Scenario) { s.ScoreShadow.MaxSeedFindings = 501 },
			wantErr: "score_shadow.max_seed_findings must be between 0 and 500",
		},
		{
			name:    "negative children per seed",
			mutate:  func(s *Scenario) { s.ScoreShadow.MaxChildrenPerSeed = -1 },
			wantErr: "score_shadow.max_children_per_seed must be between 0 and 50",
		},
		{
			name:    "too many children per seed",
			mutate:  func(s *Scenario) { s.ScoreShadow.MaxChildrenPerSeed = 51 },
			wantErr: "score_shadow.max_children_per_seed must be between 0 and 50",
		},
		{
			name:    "negative follow-ups per seed",
			mutate:  func(s *Scenario) { s.ScoreShadow.MaxFollowUpsPerSeed = -1 },
			wantErr: "score_shadow.max_followups_per_seed must be between 0 and 100",
		},
		{
			name:    "too many follow-ups per seed",
			mutate:  func(s *Scenario) { s.ScoreShadow.MaxFollowUpsPerSeed = 101 },
			wantErr: "score_shadow.max_followups_per_seed must be between 0 and 100",
		},
		{
			name:    "negative harvest page size",
			mutate:  func(s *Scenario) { s.ScoreShadow.CandidateHarvest.PageSize = -1 },
			wantErr: "score_shadow.candidate_harvest.page_size must be between 0 and 500",
		},
		{
			name:    "oversized harvest page",
			mutate:  func(s *Scenario) { s.ScoreShadow.CandidateHarvest.PageSize = 501 },
			wantErr: "score_shadow.candidate_harvest.page_size must be between 0 and 500",
		},
		{
			name:    "negative harvest page count",
			mutate:  func(s *Scenario) { s.ScoreShadow.CandidateHarvest.MaxPagesPerQuery = -1 },
			wantErr: "score_shadow.candidate_harvest.max_pages_per_query must be between 0 and 20",
		},
		{
			name:    "too many harvest pages",
			mutate:  func(s *Scenario) { s.ScoreShadow.CandidateHarvest.MaxPagesPerQuery = 21 },
			wantErr: "score_shadow.candidate_harvest.max_pages_per_query must be between 0 and 20",
		},
		{
			name:    "no families",
			mutate:  func(s *Scenario) { s.ScoreShadow.CandidateHarvest.Families = nil },
			wantErr: "score_shadow.candidate_harvest.families must not be empty",
		},
		{
			name:    "too many families",
			mutate:  func(s *Scenario) { s.ScoreShadow.CandidateHarvest.Families = make([]ScoreShadowCandidateFamily, 33) },
			wantErr: "score_shadow.candidate_harvest.families must contain at most 32 entries",
		},
		{
			name:    "blank family id",
			mutate:  func(s *Scenario) { family(s).ID = " " },
			wantErr: "score_shadow.candidate_harvest.families[0].id is required",
		},
		{
			name: "duplicate family",
			mutate: func(s *Scenario) {
				duplicate := *family(s)
				duplicate.ID = "DISCOVERY"
				s.ScoreShadow.CandidateHarvest.Families = append(s.ScoreShadow.CandidateHarvest.Families, duplicate)
			},
			wantErr: `score_shadow.candidate_harvest family id "DISCOVERY" is duplicated`,
		},
		{
			name:    "zero quota",
			mutate:  func(s *Scenario) { family(s).Quota = 0 },
			wantErr: `score_shadow.candidate_harvest family "discovery" quota must be between 1 and 50`,
		},
		{
			name:    "quota above maximum",
			mutate:  func(s *Scenario) { family(s).Quota = 51 },
			wantErr: `score_shadow.candidate_harvest family "discovery" quota must be between 1 and 50`,
		},
		{
			name:    "no queries",
			mutate:  func(s *Scenario) { family(s).Queries = nil },
			wantErr: `score_shadow.candidate_harvest family "discovery" must have between 1 and 32 queries`,
		},
		{
			name:    "too many queries",
			mutate:  func(s *Scenario) { family(s).Queries = make([]string, 33) },
			wantErr: `score_shadow.candidate_harvest family "discovery" must have between 1 and 32 queries`,
		},
		{
			name:    "no match terms",
			mutate:  func(s *Scenario) { family(s).MatchTerms = nil },
			wantErr: `score_shadow.candidate_harvest family "discovery" must have between 1 and 64 match_terms`,
		},
		{
			name:    "too many match terms",
			mutate:  func(s *Scenario) { family(s).MatchTerms = make([]string, 65) },
			wantErr: `score_shadow.candidate_harvest family "discovery" must have between 1 and 64 match_terms`,
		},
		{
			name:    "too many seed terms",
			mutate:  func(s *Scenario) { family(s).SeedTerms = make([]string, 65) },
			wantErr: `score_shadow.candidate_harvest family "discovery" must contain at most 64 seed_terms`,
		},
		{
			name:    "negative derived seed queries",
			mutate:  func(s *Scenario) { family(s).MaxDerivedSeedQueries = -1 },
			wantErr: `score_shadow.candidate_harvest family "discovery" max_derived_seed_queries must be between 0 and 32`,
		},
		{
			name:    "too many derived seed queries",
			mutate:  func(s *Scenario) { family(s).MaxDerivedSeedQueries = 33 },
			wantErr: `score_shadow.candidate_harvest family "discovery" max_derived_seed_queries must be between 0 and 32`,
		},
		{
			name:    "derived seed queries without seed terms",
			mutate:  func(s *Scenario) { family(s).SeedTerms = nil },
			wantErr: `score_shadow.candidate_harvest family "discovery" requires seed_terms when derive_seed_queries is enabled`,
		},
		{
			name:    "blank query",
			mutate:  func(s *Scenario) { family(s).Queries[1] = " " },
			wantErr: `score_shadow.candidate_harvest family "discovery" contains an empty query, match term, or seed term`,
		},
		{
			name:    "blank match term",
			mutate:  func(s *Scenario) { family(s).MatchTerms[0] = "" },
			wantErr: `score_shadow.candidate_harvest family "discovery" contains an empty query, match term, or seed term`,
		},
		{
			name:    "blank seed term",
			mutate:  func(s *Scenario) { family(s).SeedTerms[0] = "\t" },
			wantErr: `score_shadow.candidate_harvest family "discovery" contains an empty query, match term, or seed term`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			scenario := validScoreShadowScenario()
			test.mutate(scenario)
			assertValidateError(t, scenario, test.wantErr)
		})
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
