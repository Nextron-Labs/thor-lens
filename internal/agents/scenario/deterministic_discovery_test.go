package scenario

import (
	"fmt"
	"path/filepath"
	"testing"
)

func validDeterministicDiscoveryScenario() *Scenario {
	return &Scenario{
		ID:      "deterministic-discovery",
		Name:    "Deterministic discovery",
		Mission: "Assess the bounded candidates.",
		DeterministicDiscovery: &DeterministicDiscoveryConfig{
			PageSize:         100,
			MaxPagesPerQuery: 5,
			Families: []DeterministicDiscoveryFamily{{
				ID:    "autoruns",
				Quota: 8,
				Queries: []DeterministicDiscoveryQuery{{
					Text:       `CurrentVersion\Run`,
					ObjectType: "registry value",
				}},
				MatchTerms:  []string{`CurrentVersion\Run`},
				ObjectTypes: []string{"registry value"},
				Modules:     []string{"Autoruns"},
			}},
		},
	}
}

func TestParseAndValidateDeterministicDiscovery(t *testing.T) {
	scenario, err := ParseScenario([]byte(`
version: 1
id: deterministic-discovery
name: Deterministic discovery
deterministic_discovery:
  page_size: 100
  max_pages_per_query: 5
  families:
    - id: autoruns
      quota: 8
      queries:
        - text: 'Run|Startup'
          object_type: 'autorun entry'
      match_terms: ['Run|Startup']
      object_types: ['autorun entry']
      modules: ['Autoruns']
mission: Assess the bounded candidates.
`))
	if err != nil {
		t.Fatalf("ParseScenario() error = %v", err)
	}
	if err := scenario.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}

	discovery := scenario.DeterministicDiscovery
	if discovery == nil || discovery.PageSize != 100 || discovery.MaxPagesPerQuery != 5 || len(discovery.Families) != 1 {
		t.Fatalf("deterministic discovery = %#v", discovery)
	}
	family := discovery.Families[0]
	if family.ID != "autoruns" || family.Quota != 8 || len(family.Queries) != 1 || family.Queries[0].Text != "Run|Startup" || family.Queries[0].ObjectType != "autorun entry" {
		t.Fatalf("deterministic discovery family = %#v", family)
	}
	// Scenario-owned query text is always a literal. A pipe may be useful in a
	// filename or registry value and must not be treated as a query operator.
	if family.MatchTerms[0] != "Run|Startup" {
		t.Fatalf("literal match term = %q", family.MatchTerms[0])
	}
}

func TestValidateDeterministicDiscoveryBoundsAndScope(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Scenario)
		wantErr string
	}{
		{
			name: "mutually exclusive with score shadow",
			mutate: func(s *Scenario) {
				s.ScoreShadow = &ScoreShadowConfig{}
			},
			wantErr: "score_shadow and deterministic_discovery are mutually exclusive",
		},
		{
			name: "negative page size",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.PageSize = -1
			},
			wantErr: "deterministic_discovery.page_size must be between 0 and 500",
		},
		{
			name: "oversized page",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.PageSize = 501
			},
			wantErr: "deterministic_discovery.page_size must be between 0 and 500",
		},
		{
			name: "negative page count",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.MaxPagesPerQuery = -1
			},
			wantErr: "deterministic_discovery.max_pages_per_query must be between 0 and 20",
		},
		{
			name: "too many pages",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.MaxPagesPerQuery = 21
			},
			wantErr: "deterministic_discovery.max_pages_per_query must be between 0 and 20",
		},
		{
			name: "no families",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.Families = nil
			},
			wantErr: "deterministic_discovery.families must not be empty",
		},
		{
			name: "too many families",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.Families = make([]DeterministicDiscoveryFamily, 33)
			},
			wantErr: "deterministic_discovery.families must contain at most 32 entries",
		},
		{
			name: "blank family id",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.Families[0].ID = " \t"
			},
			wantErr: "deterministic_discovery.families[0].id is required",
		},
		{
			name: "duplicate family",
			mutate: func(s *Scenario) {
				family := s.DeterministicDiscovery.Families[0]
				family.ID = "AUTORUNS"
				s.DeterministicDiscovery.Families = append(s.DeterministicDiscovery.Families, family)
			},
			wantErr: `deterministic_discovery family id "AUTORUNS" is duplicated`,
		},
		{
			name: "zero quota",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.Families[0].Quota = 0
			},
			wantErr: `deterministic_discovery family "autoruns" quota must be between 1 and 50`,
		},
		{
			name: "quota above maximum",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.Families[0].Quota = 51
			},
			wantErr: `deterministic_discovery family "autoruns" quota must be between 1 and 50`,
		},
		{
			name: "no queries",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.Families[0].Queries = nil
			},
			wantErr: `deterministic_discovery family "autoruns" must have between 1 and 32 queries`,
		},
		{
			name: "too many queries",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.Families[0].Queries = make([]DeterministicDiscoveryQuery, 33)
			},
			wantErr: `deterministic_discovery family "autoruns" must have between 1 and 32 queries`,
		},
		{
			name: "blank query",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.Families[0].Queries[0].Text = " \t "
			},
			wantErr: `deterministic_discovery family "autoruns" query 0 text is required`,
		},
		{
			name: "blank object type",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.Families[0].Queries[0].ObjectType = "  "
			},
			wantErr: `deterministic_discovery family "autoruns" query 0 object_type must not be whitespace`,
		},
		{
			name: "query object type outside family scope",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.Families[0].Queries[0].ObjectType = "file"
			},
			wantErr: `deterministic_discovery family "autoruns" query 0 object_type "file" is not included in object_types`,
		},
		{
			name: "no match terms",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.Families[0].MatchTerms = nil
			},
			wantErr: `deterministic_discovery family "autoruns" must have between 1 and 64 match_terms`,
		},
		{
			name: "too many match terms",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.Families[0].MatchTerms = make([]string, 65)
			},
			wantErr: `deterministic_discovery family "autoruns" must have between 1 and 64 match_terms`,
		},
		{
			// The query's own object type stays in the list, so the count is
			// what fails, not the query's scope.
			name: "too many object types",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.Families[0].ObjectTypes = append([]string{"registry value"}, make([]string, 32)...)
			},
			wantErr: `deterministic_discovery family "autoruns" must contain at most 32 object_types`,
		},
		{
			name: "too many modules",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.Families[0].Modules = make([]string, 33)
			},
			wantErr: `deterministic_discovery family "autoruns" must contain at most 32 modules`,
		},
		{
			name: "blank scope value",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.Families[0].Modules = []string{" "}
			},
			wantErr: `deterministic_discovery family "autoruns" modules[0] must not be empty`,
		},
		{
			name: "blank match term",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.Families[0].MatchTerms = []string{`CurrentVersion\Run`, ""}
			},
			wantErr: `deterministic_discovery family "autoruns" match_terms[1] must not be empty`,
		},
		{
			name: "duplicate scope value",
			mutate: func(s *Scenario) {
				s.DeterministicDiscovery.Families[0].ObjectTypes = []string{"registry value", "REGISTRY VALUE"}
			},
			wantErr: `deterministic_discovery family "autoruns" object_types value "REGISTRY VALUE" is duplicated`,
		},
		{
			name: "aggregate quota above maximum",
			mutate: func(s *Scenario) {
				base := s.DeterministicDiscovery.Families[0]
				base.Quota = 50
				s.DeterministicDiscovery.Families = nil
				for index := 0; index < 11; index++ {
					family := base
					family.ID = fmt.Sprintf("family-%d", index)
					s.DeterministicDiscovery.Families = append(s.DeterministicDiscovery.Families, family)
				}
			},
			wantErr: "deterministic_discovery family quotas total 550; maximum is 500",
		},
		{
			name: "aggregate query count above maximum",
			mutate: func(s *Scenario) {
				base := s.DeterministicDiscovery.Families[0]
				base.Queries = nil
				for index := 0; index < 32; index++ {
					base.Queries = append(base.Queries, DeterministicDiscoveryQuery{
						Text: fmt.Sprintf("query-%d", index), ObjectType: "registry value",
					})
				}
				s.DeterministicDiscovery.Families = nil
				for index := 0; index < 5; index++ {
					family := base
					family.ID = fmt.Sprintf("family-%d", index)
					s.DeterministicDiscovery.Families = append(s.DeterministicDiscovery.Families, family)
				}
			},
			wantErr: "deterministic_discovery contains 160 queries; maximum is 128",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			scenario := validDeterministicDiscoveryScenario()
			test.mutate(scenario)
			assertValidateError(t, scenario, test.wantErr)
		})
	}
}

func TestValidateDeterministicDiscoveryAcceptsBoundaryDefaults(t *testing.T) {
	scenario := validDeterministicDiscoveryScenario()
	scenario.DeterministicDiscovery.PageSize = 0
	scenario.DeterministicDiscovery.MaxPagesPerQuery = 0
	if err := scenario.Validate(); err != nil {
		t.Fatalf("Validate() rejected zero values that select safe engine defaults: %v", err)
	}

	scenario.DeterministicDiscovery.PageSize = 500
	scenario.DeterministicDiscovery.MaxPagesPerQuery = 20
	if err := scenario.Validate(); err != nil {
		t.Fatalf("Validate() rejected documented upper bounds: %v", err)
	}
}

func TestBuiltInPersistenceSweepUsesBoundedDeterministicDiscovery(t *testing.T) {
	path := filepath.Join("..", "..", "..", "scenarios", "built-in", "persistence-sweep.yaml")
	scenario, err := LoadScenario(path)
	if err != nil {
		t.Fatalf("LoadScenario() error = %v", err)
	}
	if err := scenario.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}

	discovery := scenario.DeterministicDiscovery
	if discovery == nil || discovery.PageSize != 100 || discovery.MaxPagesPerQuery != 5 || len(discovery.Families) != 10 {
		t.Fatalf("built-in deterministic discovery = %#v, want ten bounded families", discovery)
	}

	wantObjectTypes := map[string]bool{
		"autorun entry":           false,
		"scheduled task":          false,
		"registry scheduled task": false,
		"Windows service":         false,
		"WMI startup command":     false,
		"registry value":          false,
	}
	foundPreciseRunValue := false
	foundSystemd := false
	foundCron := false
	foundLaunchDaemon := false
	for _, family := range discovery.Families {
		if len(family.Modules) != 0 {
			t.Errorf("built-in family %q requires module metadata; Audit Trail records may not contain it", family.ID)
		}
		for _, objectType := range family.ObjectTypes {
			if _, exists := wantObjectTypes[objectType]; exists {
				wantObjectTypes[objectType] = true
			}
		}
		for _, query := range family.Queries {
			if query.Text == `CurrentVersion\Run` && query.ObjectType == "registry value" {
				foundPreciseRunValue = true
			}
			if query.Text == `/etc/systemd/system/` && query.ObjectType == "file" {
				foundSystemd = true
			}
			if query.Text == `/etc/crontab` && query.ObjectType == "file" {
				foundCron = true
			}
			if query.Text == `/Library/LaunchDaemons/` && query.ObjectType == "file" {
				foundLaunchDaemon = true
			}
		}
	}
	for objectType, found := range wantObjectTypes {
		if !found {
			t.Errorf("built-in persistence discovery does not cover THOR object type %q", objectType)
		}
	}
	if !foundPreciseRunValue {
		t.Fatal("built-in persistence discovery lacks a precise Run-key registry-value query")
	}
	if !foundSystemd || !foundCron || !foundLaunchDaemon {
		t.Fatalf("built-in persistence discovery lacks platform coverage: systemd=%v cron=%v launchd=%v", foundSystemd, foundCron, foundLaunchDaemon)
	}
}

func TestParseScenarioRejectsUnknownDeterministicDiscoveryFields(t *testing.T) {
	data := []byte(`
version: 1
id: typo-scope
name: Typo scope
mission: Find persistence
deterministic_discovery:
  families:
    - id: autoruns
      quota: 1
      queries:
        - text: autorun
          object_type: autorun entry
      match_terms: [autorun]
      object_typse: [autorun entry]
`)
	if _, err := ParseScenario(data); err == nil {
		t.Fatal("ParseScenario() accepted unknown object_typse scope field")
	}
}

func TestParseScenarioRejectsMisspelledDeterministicDiscoverySection(t *testing.T) {
	data := []byte(`
version: 1
id: typo-section
name: Typo section
mission: Find persistence
deterministic_discover:
  families: []
`)
	parsed, err := ParseScenario(data)
	if err == nil {
		t.Fatalf("ParseScenario() accepted deterministic_discover and would fall back to the free planner: %#v", parsed)
	}
}
