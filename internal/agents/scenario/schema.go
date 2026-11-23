package scenario

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Scenario represents a complete investigation scenario
type Scenario struct {
	ID                string             `yaml:"id" json:"id"`
	Name              string             `yaml:"name" json:"name"`
	Description       string             `yaml:"description" json:"description"`
	Version           string             `yaml:"version" json:"version"`
	AnnotationContext string             `yaml:"annotation_context,omitempty" json:"annotation_context,omitempty"`
	Limits            *ScenarioLimits    `yaml:"limits,omitempty" json:"limits,omitempty"`
	Goals             []ScenarioGoal     `yaml:"goals,omitempty" json:"goals,omitempty"`
	Mission           string             `yaml:"mission,omitempty" json:"mission,omitempty"`
	Tagging           map[string]TagRule `yaml:"tagging,omitempty" json:"tagging,omitempty"`
	Steps             []Step             `yaml:"steps,omitempty" json:"steps,omitempty"`
	ScoreShadow       *ScoreShadowConfig `yaml:"score_shadow,omitempty" json:"score_shadow,omitempty"`
	// DeterministicDiscovery defines bounded, scenario-owned candidate
	// discovery. Unlike mission-planner searches, these literals and filters
	// are parsed from trusted scenario configuration rather than invented by an
	// LLM at run time.
	DeterministicDiscovery *DeterministicDiscoveryConfig `yaml:"deterministic_discovery,omitempty" json:"deterministic_discovery,omitempty"`
	// PopulationTriage orders the findings of a case with several hosts by how
	// many of the hosts show each one, and gives the model that prevalence
	// with every event it assesses.
	PopulationTriage *PopulationTriageConfig `yaml:"population_triage,omitempty" json:"population_triage,omitempty"`
	// EventInvestigation makes the scenario one that starts from an event the
	// analyst chose: the run is given that event, and the engine selects its
	// candidates from what the event names (WithEventSeed).
	EventInvestigation *EventInvestigationConfig `yaml:"event_investigation,omitempty" json:"event_investigation,omitempty"`
}

const (
	AnnotationContextAll       = "all"
	AnnotationContextHumanOnly = "human_only"
	AnnotationContextNone      = "none"
)

// EffectiveAnnotationContext returns the annotation visibility used by the
// worker. Existing scenarios default to all so analysts' prior work is not
// silently hidden when the field is omitted.
func (s *Scenario) EffectiveAnnotationContext() string {
	if s == nil || strings.TrimSpace(s.AnnotationContext) == "" {
		return AnnotationContextAll
	}
	return strings.TrimSpace(s.AnnotationContext)
}

// PopulationTriageConfig enables a prevalence-first workflow for a case that
// holds the scans of several hosts. The engine reads the findings at or above
// SeedMinScore, groups the ones that are the same finding on different hosts,
// asks the case on how many hosts each occurs, and queues the findings that
// few hosts show before the ones most hosts share. Every assessed event is
// sent to the model with that count. Zero selects the engine default of a
// field.
type PopulationTriageConfig struct {
	SeedMinScore int `yaml:"seed_min_score" json:"seed_min_score"`
	// MaxFindings bounds the distinct findings a run assesses.
	MaxFindings int `yaml:"max_findings,omitempty" json:"max_findings,omitempty"`
	// RareMaxHosts is the largest number of hosts a rare finding is on, and
	// CommonMinShare the smallest share of the comparable hosts a common
	// finding is on.
	RareMaxHosts   int     `yaml:"rare_max_hosts,omitempty" json:"rare_max_hosts,omitempty"`
	CommonMinShare float64 `yaml:"common_min_share,omitempty" json:"common_min_share,omitempty"`
	// MaxEventsPerFinding bounds the hosts on which one finding that is not
	// common is assessed, and MaxCommonFindings the common findings a run
	// assesses with one representative each.
	MaxEventsPerFinding int `yaml:"max_events_per_finding,omitempty" json:"max_events_per_finding,omitempty"`
	MaxCommonFindings   int `yaml:"max_common_findings,omitempty" json:"max_common_findings,omitempty"`
}

// ScoreShadowConfig enables a seed-first workflow that deliberately searches
// for low-scoring evidence related to each high-scoring finding.
type ScoreShadowConfig struct {
	SeedMinScore        int                                `yaml:"seed_min_score" json:"seed_min_score"`
	ChildMaxScore       int                                `yaml:"child_max_score" json:"child_max_score"`
	MaxSeedFindings     int                                `yaml:"max_seed_findings,omitempty" json:"max_seed_findings,omitempty"`
	MaxChildrenPerSeed  int                                `yaml:"max_children_per_seed,omitempty" json:"max_children_per_seed,omitempty"`
	MaxFollowUpsPerSeed int                                `yaml:"max_followups_per_seed,omitempty" json:"max_followups_per_seed,omitempty"`
	CandidateHarvest    *ScoreShadowCandidateHarvestConfig `yaml:"candidate_harvest,omitempty" json:"candidate_harvest,omitempty"`
}

// ScoreShadowCandidateHarvestConfig defines the deterministic first phase of
// a score-shadow investigation. Search results are collected and de-duplicated
// before any LLM call, then admitted fairly according to the configured family
// quotas. The second phase asks the LLM to assess only those concrete events.
type ScoreShadowCandidateHarvestConfig struct {
	PageSize         int                          `yaml:"page_size,omitempty" json:"page_size,omitempty"`
	MaxPagesPerQuery int                          `yaml:"max_pages_per_query,omitempty" json:"max_pages_per_query,omitempty"`
	Families         []ScoreShadowCandidateFamily `yaml:"families" json:"families"`
}

// ScoreShadowCandidateFamily describes one behavior/artifact family whose
// low-score candidates deserve an independent budget. Queries retrieve a
// bounded candidate pool, match_terms classify returned evidence, and
// seed_terms help select the most relevant high-score root without relying on
// temporal proximity alone.
type ScoreShadowCandidateFamily struct {
	ID                    string   `yaml:"id" json:"id"`
	Quota                 int      `yaml:"quota" json:"quota"`
	Queries               []string `yaml:"queries" json:"queries"`
	MatchTerms            []string `yaml:"match_terms" json:"match_terms"`
	SeedTerms             []string `yaml:"seed_terms,omitempty" json:"seed_terms,omitempty"`
	DeriveSeedQueries     bool     `yaml:"derive_seed_queries,omitempty" json:"derive_seed_queries,omitempty"`
	MaxDerivedSeedQueries int      `yaml:"max_derived_seed_queries,omitempty" json:"max_derived_seed_queries,omitempty"`
}

// DeterministicDiscoveryConfig defines a bounded, deterministic first phase
// for mission scenarios. The engine pages each literal query, classifies the
// returned candidates against the owning family, and only then lets the LLM
// assess the concrete events.
type DeterministicDiscoveryConfig struct {
	PageSize         int                            `yaml:"page_size,omitempty" json:"page_size,omitempty"`
	MaxPagesPerQuery int                            `yaml:"max_pages_per_query,omitempty" json:"max_pages_per_query,omitempty"`
	Families         []DeterministicDiscoveryFamily `yaml:"families" json:"families"`
	// RootsOnly keeps a run to the candidates its families select: no event
	// from the context of a candidate and no follow-up of the model becomes a
	// candidate, whatever the depth limit allows. A run that starts from an
	// event sets it (WithEventSeed); a scenario file cannot.
	RootsOnly bool `yaml:"-" json:"-"`
}

// DeterministicDiscoveryFamily is one independently budgeted artifact or
// behavior family. MatchTerms, ObjectTypes, and Modules are engine-owned scope
// evidence; they are not free-form instructions for the model.
type DeterministicDiscoveryFamily struct {
	ID          string                        `yaml:"id" json:"id"`
	Quota       int                           `yaml:"quota" json:"quota"`
	Queries     []DeterministicDiscoveryQuery `yaml:"queries" json:"queries"`
	MatchTerms  []string                      `yaml:"match_terms" json:"match_terms"`
	ObjectTypes []string                      `yaml:"object_types,omitempty" json:"object_types,omitempty"`
	Modules     []string                      `yaml:"modules,omitempty" json:"modules,omitempty"`
	// EventIDs, when set, are the only events the family admits. The engine
	// reads them by ID instead of searching for them, so the family finds
	// them however many other events its queries would match. A run that
	// starts from an event sets it for the seed (WithEventSeed); a scenario
	// file cannot.
	EventIDs []string `yaml:"-" json:"-"`
}

// DeterministicDiscoveryQuery is a literal search_events query with an
// optional exact object-type filter. Text is deliberately not interpreted as
// a regex, boolean expression, or query language.
type DeterministicDiscoveryQuery struct {
	Text       string `yaml:"text" json:"text"`
	ObjectType string `yaml:"object_type,omitempty" json:"object_type,omitempty"`
}

// ScenarioGoal represents a specific objective to achieve
type ScenarioGoal struct {
	ID              string `yaml:"id" json:"id"`
	Description     string `yaml:"description" json:"description"`
	SuccessCriteria string `yaml:"success_criteria" json:"success_criteria"`
}

// ScenarioLimits holds limits specific to this scenario
type ScenarioLimits struct {
	MaxTotalActions      int    `yaml:"max_total_actions" json:"max_total_actions"`
	MaxRuntime           string `yaml:"max_runtime,omitempty" json:"max_runtime,omitempty"` // e.g., "8m", "1h"
	MaxSteps             int    `yaml:"max_steps,omitempty" json:"max_steps,omitempty"`
	MaxTodos             int    `yaml:"max_todos,omitempty" json:"max_todos,omitempty"` // discovery cap: todos a run may queue
	MaxLLMCalls          int    `yaml:"max_llm_calls,omitempty" json:"max_llm_calls,omitempty"`
	MaxLLMTokens         int64  `yaml:"max_llm_tokens,omitempty" json:"max_llm_tokens,omitempty"`                 // input plus output tokens of all model requests
	MaxDepth             int    `yaml:"max_depth,omitempty" json:"max_depth,omitempty"`                           // how deep to follow links/references/entities
	SkipPatternThreshold int    `yaml:"skip_pattern_threshold,omitempty" json:"skip_pattern_threshold,omitempty"` // Skip after N similar findings
}

// ParseMaxRuntime parses the max_runtime string into a time.Duration
func (sl *ScenarioLimits) ParseMaxRuntime() (time.Duration, error) {
	if sl == nil || sl.MaxRuntime == "" {
		return 0, nil
	}
	return time.ParseDuration(sl.MaxRuntime)
}

// TagRule defines how to tag events based on verdict
type TagRule struct {
	Tags     []string `yaml:"tags"`
	Bookmark bool     `yaml:"bookmark,omitempty"`
	Comment  string   `yaml:"comment,omitempty"`
}

// Step represents a single step in the scenario pipeline
type Step struct {
	Type      string                 `yaml:"type"` // query, expand, decide, act, report
	Name      string                 `yaml:"name"`
	InputVar  string                 `yaml:"input_var,omitempty"`
	OutputVar string                 `yaml:"output_var,omitempty"`
	MCPTool   string                 `yaml:"mcp_tool,omitempty"`
	Params    map[string]interface{} `yaml:"params,omitempty"`
	PerEvent  bool                   `yaml:"per_event,omitempty"`
	Method    string                 `yaml:"method,omitempty"` // llm or deterministic

	// LLM-based decision
	LLM *LLMStepConfig `yaml:"llm,omitempty"`

	// Deterministic rules
	Deterministic *DeterministicStepConfig `yaml:"deterministic,omitempty"`

	// Action configuration
	Actions    []ActionRule `yaml:"actions,omitempty"`
	MaxActions int          `yaml:"max_actions,omitempty"`

	// Report configuration
	Format     string `yaml:"format,omitempty"` // markdown or json
	OutputFile string `yaml:"output_file,omitempty"`
	Template   string `yaml:"template,omitempty"`
}

// LLMStepConfig holds LLM-specific configuration
type LLMStepConfig struct {
	Provider  string                 `yaml:"provider"`
	Prompt    string                 `yaml:"prompt"`
	Schema    map[string]interface{} `yaml:"schema"`
	MaxEvents int                    `yaml:"max_events,omitempty"`
	Redaction *RedactionConfig       `yaml:"redaction,omitempty"`
}

// RedactionConfig holds redaction settings for LLM
type RedactionConfig struct {
	StripHostnames bool `yaml:"strip_hostnames"`
	StripUsernames bool `yaml:"strip_usernames"`
	StripPaths     bool `yaml:"strip_paths"`
	StripIPs       bool `yaml:"strip_ips"`
}

// DeterministicStepConfig holds deterministic rule configuration
type DeterministicStepConfig struct {
	Rules []DeterministicRule `yaml:"rules"`
}

// DeterministicRule defines a single deterministic rule
type DeterministicRule struct {
	Condition string `yaml:"condition"`
	Verdict   string `yaml:"verdict"`
}

// ActionRule defines when and how to apply actions
type ActionRule struct {
	When     string   `yaml:"when"`
	Tags     []string `yaml:"tags,omitempty"`
	Bookmark bool     `yaml:"bookmark,omitempty"`
	Comment  string   `yaml:"comment,omitempty"`
}

// ScenarioInfo represents metadata about a scenario (for API responses)
type ScenarioInfo struct {
	Path        string `json:"path"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Steps       int    `json:"steps"`
	GoalCount   int    `json:"goal_count"`
	// AnnotationContext is the effective value: "all" when the file omits it.
	AnnotationContext string `json:"annotation_context"`
	// Limits holds the limits the file declares, nil without a limits
	// section. Missing, zero, or negative values use the runtime default.
	Limits *ScenarioLimits `json:"limits,omitempty"`
	// StartsFromEvent marks a scenario that a run can only start with an
	// event: it is started from the details of that event.
	StartsFromEvent bool `json:"starts_from_event,omitempty"`
}

// Info returns the API metadata of a parsed scenario stored at path.
func (s *Scenario) Info(path string) ScenarioInfo {
	return ScenarioInfo{
		Path:              path,
		Name:              s.Name,
		Description:       s.Description,
		Version:           s.Version,
		Steps:             len(s.Steps),
		GoalCount:         len(s.Goals),
		AnnotationContext: s.EffectiveAnnotationContext(),
		Limits:            s.Limits,
		StartsFromEvent:   s.EventInvestigation != nil,
	}
}

// LoadScenario loads a scenario from a YAML file
func LoadScenario(path string) (*Scenario, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read scenario file: %w", err)
	}

	return ParseScenario(data)
}

// ParseScenario parses scenario YAML content.
func ParseScenario(data []byte) (*Scenario, error) {
	var scenario Scenario
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&scenario); err != nil {
		return nil, fmt.Errorf("failed to parse scenario YAML: %w", err)
	}

	return &scenario, nil
}

// Validate performs basic validation on the scenario
func (s *Scenario) Validate() error {
	if s.ID == "" {
		return fmt.Errorf("scenario id is required")
	}

	if s.Name == "" {
		return fmt.Errorf("scenario name is required")
	}

	switch s.EffectiveAnnotationContext() {
	case AnnotationContextAll, AnnotationContextHumanOnly, AnnotationContextNone:
	default:
		return fmt.Errorf(
			"annotation_context must be one of: %s, %s, %s",
			AnnotationContextAll,
			AnnotationContextHumanOnly,
			AnnotationContextNone,
		)
	}

	if s.ScoreShadow != nil && s.DeterministicDiscovery != nil {
		return fmt.Errorf("score_shadow and deterministic_discovery are mutually exclusive")
	}
	if s.PopulationTriage != nil && (s.ScoreShadow != nil || s.DeterministicDiscovery != nil) {
		return fmt.Errorf("population_triage excludes score_shadow and deterministic_discovery")
	}
	if s.EventInvestigation != nil && (s.ScoreShadow != nil || s.DeterministicDiscovery != nil || s.PopulationTriage != nil) {
		return fmt.Errorf("event_investigation excludes deterministic_discovery, score_shadow and population_triage: the event a run starts from defines its candidates")
	}

	for _, validate := range []func() error{
		s.validateEventInvestigation,
		s.validateDeterministicDiscovery,
		s.validateScoreShadow,
		s.validatePopulationTriage,
		s.validateGoals,
		s.validateLimits,
		s.validateMission,
		s.validateSteps,
	} {
		if err := validate(); err != nil {
			return err
		}
	}
	return nil
}

// validateDeterministicDiscovery checks the deterministic_discovery policy.
func (s *Scenario) validateDeterministicDiscovery() error {
	discovery := s.DeterministicDiscovery
	if discovery == nil {
		return nil
	}
	const section = "deterministic_discovery"
	if err := validateFamilyPolicy(section, discovery.PageSize, discovery.MaxPagesPerQuery, len(discovery.Families)); err != nil {
		return err
	}

	seenFamilies := make(map[string]struct{}, len(discovery.Families))
	totalQuota := 0
	totalQueries := 0
	for index, family := range discovery.Families {
		if err := validateFamily(section, index, family.ID, family.Quota, len(family.Queries), len(family.MatchTerms), seenFamilies); err != nil {
			return err
		}
		if err := validateDiscoveryFamilyScope(family); err != nil {
			return err
		}
		totalQuota += family.Quota
		totalQueries += len(family.Queries)
	}
	if totalQuota > 500 {
		return fmt.Errorf("deterministic_discovery family quotas total %d; maximum is 500", totalQuota)
	}
	if totalQueries > 128 {
		return fmt.Errorf("deterministic_discovery contains %d queries; maximum is 128", totalQueries)
	}
	return nil
}

// validateDiscoveryFamilyScope checks the queries of a deterministic_discovery
// family and its match_terms, object_types and modules classifiers.
func validateDiscoveryFamilyScope(family DeterministicDiscoveryFamily) error {
	for queryIndex, query := range family.Queries {
		if strings.TrimSpace(query.Text) == "" {
			return fmt.Errorf("deterministic_discovery family %q query %d text is required", family.ID, queryIndex)
		}
		if query.ObjectType != "" && strings.TrimSpace(query.ObjectType) == "" {
			return fmt.Errorf("deterministic_discovery family %q query %d object_type must not be whitespace", family.ID, queryIndex)
		}
		if query.ObjectType != "" && len(family.ObjectTypes) > 0 && !containsCaseInsensitive(family.ObjectTypes, query.ObjectType) {
			return fmt.Errorf("deterministic_discovery family %q query %d object_type %q is not included in object_types", family.ID, queryIndex, query.ObjectType)
		}
	}

	if len(family.ObjectTypes) > 32 {
		return fmt.Errorf("deterministic_discovery family %q must contain at most 32 object_types", family.ID)
	}
	if len(family.Modules) > 32 {
		return fmt.Errorf("deterministic_discovery family %q must contain at most 32 modules", family.ID)
	}
	fields := []struct {
		name   string
		values []string
	}{
		{name: "match_terms", values: family.MatchTerms},
		{name: "object_types", values: family.ObjectTypes},
		{name: "modules", values: family.Modules},
	}
	for _, field := range fields {
		seenValues := make(map[string]struct{}, len(field.values))
		for valueIndex, value := range field.values {
			trimmed := strings.TrimSpace(value)
			if trimmed == "" {
				return fmt.Errorf("deterministic_discovery family %q %s[%d] must not be empty", family.ID, field.name, valueIndex)
			}
			key := strings.ToLower(trimmed)
			if _, exists := seenValues[key]; exists {
				return fmt.Errorf("deterministic_discovery family %q %s value %q is duplicated", family.ID, field.name, value)
			}
			seenValues[key] = struct{}{}
		}
	}
	return nil
}

// validateScoreShadow checks the score_shadow policy.
func (s *Scenario) validateScoreShadow() error {
	if s.ScoreShadow == nil {
		return nil
	}
	if s.ScoreShadow.SeedMinScore < 1 || s.ScoreShadow.SeedMinScore > 100 {
		return fmt.Errorf("score_shadow.seed_min_score must be between 1 and 100")
	}
	if s.ScoreShadow.ChildMaxScore < 0 || s.ScoreShadow.ChildMaxScore >= s.ScoreShadow.SeedMinScore {
		return fmt.Errorf("score_shadow.child_max_score must be between 0 and seed_min_score-1")
	}
	if s.ScoreShadow.MaxSeedFindings < 0 || s.ScoreShadow.MaxSeedFindings > 500 {
		return fmt.Errorf("score_shadow.max_seed_findings must be between 0 and 500")
	}
	if s.ScoreShadow.MaxChildrenPerSeed < 0 || s.ScoreShadow.MaxChildrenPerSeed > 50 {
		return fmt.Errorf("score_shadow.max_children_per_seed must be between 0 and 50")
	}
	if s.ScoreShadow.MaxFollowUpsPerSeed < 0 || s.ScoreShadow.MaxFollowUpsPerSeed > 100 {
		return fmt.Errorf("score_shadow.max_followups_per_seed must be between 0 and 100")
	}
	harvest := s.ScoreShadow.CandidateHarvest
	if harvest == nil {
		return nil
	}
	const section = "score_shadow.candidate_harvest"
	if err := validateFamilyPolicy(section, harvest.PageSize, harvest.MaxPagesPerQuery, len(harvest.Families)); err != nil {
		return err
	}
	seenFamilies := make(map[string]struct{}, len(harvest.Families))
	for index, family := range harvest.Families {
		if err := validateFamily(section, index, family.ID, family.Quota, len(family.Queries), len(family.MatchTerms), seenFamilies); err != nil {
			return err
		}
		if err := validateHarvestFamilyTerms(family); err != nil {
			return err
		}
	}
	return nil
}

// validatePopulationTriage checks the population_triage policy.
func (s *Scenario) validatePopulationTriage() error {
	policy := s.PopulationTriage
	if policy == nil {
		return nil
	}
	if policy.SeedMinScore < 1 || policy.SeedMinScore > 100 {
		return fmt.Errorf("population_triage.seed_min_score must be between 1 and 100")
	}
	for _, field := range []struct {
		name       string
		value, max int
	}{
		{"max_findings", policy.MaxFindings, 500},
		{"rare_max_hosts", policy.RareMaxHosts, 50},
		{"max_events_per_finding", policy.MaxEventsPerFinding, 10},
		{"max_common_findings", policy.MaxCommonFindings, 100},
	} {
		if field.value < 0 || field.value > field.max {
			return fmt.Errorf("population_triage.%s must be between 0 and %d", field.name, field.max)
		}
	}
	// A NaN compares false with everything, so test for the accepted range.
	if !(policy.CommonMinShare >= 0 && policy.CommonMinShare <= 1) {
		return fmt.Errorf("population_triage.common_min_share must be between 0 and 1")
	}
	return nil
}

// validateHarvestFamilyTerms checks the seed terms of a
// score_shadow.candidate_harvest family and that none of its queries, match
// terms or seed terms is blank.
func validateHarvestFamilyTerms(family ScoreShadowCandidateFamily) error {
	if len(family.SeedTerms) > 64 {
		return fmt.Errorf("score_shadow.candidate_harvest family %q must contain at most 64 seed_terms", family.ID)
	}
	if family.MaxDerivedSeedQueries < 0 || family.MaxDerivedSeedQueries > 32 {
		return fmt.Errorf("score_shadow.candidate_harvest family %q max_derived_seed_queries must be between 0 and 32", family.ID)
	}
	if family.DeriveSeedQueries && len(family.SeedTerms) == 0 {
		return fmt.Errorf("score_shadow.candidate_harvest family %q requires seed_terms when derive_seed_queries is enabled", family.ID)
	}
	values := append(append(append([]string(nil), family.Queries...), family.MatchTerms...), family.SeedTerms...)
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("score_shadow.candidate_harvest family %q contains an empty query, match term, or seed term", family.ID)
		}
	}
	return nil
}

// validateFamilyPolicy checks the paging and the family count that
// deterministic_discovery and score_shadow.candidate_harvest share. section
// names the policy in the messages.
func validateFamilyPolicy(section string, pageSize, maxPagesPerQuery, families int) error {
	if pageSize < 0 || pageSize > 500 {
		return fmt.Errorf("%s.page_size must be between 0 and 500", section)
	}
	if maxPagesPerQuery < 0 || maxPagesPerQuery > 20 {
		return fmt.Errorf("%s.max_pages_per_query must be between 0 and 20", section)
	}
	if families == 0 {
		return fmt.Errorf("%s.families must not be empty", section)
	}
	if families > 32 {
		return fmt.Errorf("%s.families must contain at most 32 entries", section)
	}
	return nil
}

// validateFamily checks what every family of the two policies needs: an ID
// that no earlier family in seen has, a quota of 1..50, 1..32 queries and
// 1..64 match terms. section names the policy in the messages.
func validateFamily(section string, index int, id string, quota, queries, matchTerms int, seen map[string]struct{}) error {
	if err := validateUniqueID(section+".families", section+" family", index, id, seen); err != nil {
		return err
	}
	if quota < 1 || quota > 50 {
		return fmt.Errorf("%s family %q quota must be between 1 and 50", section, id)
	}
	if queries == 0 || queries > 32 {
		return fmt.Errorf("%s family %q must have between 1 and 32 queries", section, id)
	}
	if matchTerms == 0 || matchTerms > 64 {
		return fmt.Errorf("%s family %q must have between 1 and 64 match_terms", section, id)
	}
	return nil
}

// validateUniqueID requires entry index of a list to have a non-blank id that
// seen does not hold yet, ignoring case and surrounding whitespace, and adds
// it to seen. list names the list in the message for a blank id and item an
// entry in the message for a duplicate.
func validateUniqueID(list, item string, index int, id string, seen map[string]struct{}) error {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return fmt.Errorf("%s[%d].id is required", list, index)
	}
	key := strings.ToLower(trimmed)
	if _, exists := seen[key]; exists {
		return fmt.Errorf("%s id %q is duplicated", item, id)
	}
	seen[key] = struct{}{}
	return nil
}

// validateGoals requires every goal to have an ID that no other goal has,
// ignoring case and surrounding whitespace as for family IDs.
func (s *Scenario) validateGoals() error {
	seen := make(map[string]struct{}, len(s.Goals))
	for index, goal := range s.Goals {
		if err := validateUniqueID("goals", "goal", index, goal.ID, seen); err != nil {
			return err
		}
	}
	return nil
}

// validateLimits checks that max_runtime, when set, parses as a Go duration.
// A zero or negative duration selects the runtime default.
func (s *Scenario) validateLimits() error {
	if _, err := s.Limits.ParseMaxRuntime(); err != nil {
		return fmt.Errorf("invalid max_runtime format: %w", err)
	}
	return nil
}

// validateMission requires a mission. The mission engine is the only runner,
// so steps without a mission cannot run.
func (s *Scenario) validateMission() error {
	if s.Mission != "" {
		return nil
	}
	if len(s.Steps) > 0 {
		return fmt.Errorf("step-based scenarios are not implemented; use a mission-based scenario")
	}
	return fmt.Errorf("scenario must have a 'mission' field")
}

// stepField is a field that a legacy step of some type must set.
type stepField struct {
	name  string
	isSet func(Step) bool
}

var (
	stepInputVar   = stepField{"input_var", func(step Step) bool { return step.InputVar != "" }}
	stepOutputVar  = stepField{"output_var", func(step Step) bool { return step.OutputVar != "" }}
	stepMCPTool    = stepField{"mcp_tool", func(step Step) bool { return step.MCPTool != "" }}
	stepOutputFile = stepField{"output_file", func(step Step) bool { return step.OutputFile != "" }}
)

// requiredStepFields maps each legacy step type to the fields such a step
// must set, in the order they are checked. validateStep checks the method of
// a decide step and the actions of an act step after them.
var requiredStepFields = map[string][]stepField{
	"query":  {stepMCPTool, stepOutputVar},
	"expand": {stepInputVar, stepMCPTool, stepOutputVar},
	"decide": {stepInputVar, stepOutputVar},
	"act":    {stepInputVar},
	"report": {stepOutputFile},
}

// validateSteps checks the legacy steps.
func (s *Scenario) validateSteps() error {
	for i, step := range s.Steps {
		if err := validateStep(i+1, step); err != nil {
			return err
		}
	}
	return nil
}

// validateStep checks legacy step number n, counted from 1.
func validateStep(n int, step Step) error {
	if step.Type == "" {
		return fmt.Errorf("step %d: type is required", n)
	}
	required, known := requiredStepFields[step.Type]
	if !known {
		return fmt.Errorf("step %d: invalid type '%s' (must be one of: query, expand, decide, act, report)", n, step.Type)
	}
	if step.Name == "" {
		return fmt.Errorf("step %d: name is required", n)
	}
	for _, field := range required {
		if !field.isSet(step) {
			return fmt.Errorf("step %d (%s): %s is required for %s steps", n, step.Name, field.name, step.Type)
		}
	}

	switch step.Type {
	case "decide":
		switch {
		case step.Method == "":
			return fmt.Errorf("step %d (%s): method is required for decide steps (llm or deterministic)", n, step.Name)
		case step.Method == "llm" && step.LLM == nil:
			return fmt.Errorf("step %d (%s): llm config is required when method is 'llm'", n, step.Name)
		case step.Method == "deterministic" && step.Deterministic == nil:
			return fmt.Errorf("step %d (%s): deterministic config is required when method is 'deterministic'", n, step.Name)
		}
	case "act":
		if len(step.Actions) == 0 {
			return fmt.Errorf("step %d (%s): actions are required for act steps", n, step.Name)
		}
	}
	return nil
}

func containsCaseInsensitive(values []string, want string) bool {
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), strings.TrimSpace(want)) {
			return true
		}
	}
	return false
}
