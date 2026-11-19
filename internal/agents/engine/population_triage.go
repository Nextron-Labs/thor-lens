package engine

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// The defaults of a population_triage policy, and the bounds of its seed
// stage that a scenario does not set.
const (
	defaultPopulationFindings         = 40
	defaultPopulationRareMaxHosts     = 2
	defaultPopulationCommonMinShare   = 0.5
	defaultPopulationEventsPerFinding = 2
	defaultPopulationCommonFindings   = 10

	// The seed stage reads at most populationSeedPages pages of
	// populationSeedPageSize high-score rows.
	populationSeedPageSize = 250
	populationSeedPages    = 4
	// minPopulationHosts is the smallest number of hosts against which a
	// share says anything; with fewer, prevalence is unknown.
	minPopulationHosts = 3
	// The seed stage counts three times the findings it may assess, so the
	// rare ones among them can be found, and at most
	// maxPopulationCountedFindings: each host's highest-scoring ones.
	populationCountedFindingsFactor = 3
	maxPopulationCountedFindings    = 240
	// maxPopulationEntityBytes is the longest entity count_conditions takes
	// as an exact value.
	maxPopulationEntityBytes = 4096

	// The findings that are not common are assessed before anything they
	// lead to; the common ones after it.
	populationTriagePriorityBase       = -10000
	populationTriageCommonPriorityBase = 1000

	populationIdentity = "object_type and entity"
)

// populationClient is the part of the MCP client that counts conditions
// across hosts. It is separate from forensicClient because only a
// population_triage scenario needs it; *mcpclient.Client implements it.
type populationClient interface {
	CountConditions(context.Context, []mcpclient.PopulationCondition) (*mcpclient.ConditionCounts, error)
}

func (e *Engine) populationTriagePolicy() *scenario.PopulationTriageConfig {
	if e == nil || e.scenario == nil {
		return nil
	}
	return e.scenario.PopulationTriage
}

// populationTriageSettings are the policy's values with the defaults filled in.
type populationTriageSettings struct {
	findings, rareMaxHosts, eventsPerFinding, commonFindings int
	commonMinShare                                           float64
}

func populationSettings(policy *scenario.PopulationTriageConfig) populationTriageSettings {
	settings := populationTriageSettings{
		findings: defaultPopulationFindings, rareMaxHosts: defaultPopulationRareMaxHosts,
		eventsPerFinding: defaultPopulationEventsPerFinding, commonFindings: defaultPopulationCommonFindings,
		commonMinShare: defaultPopulationCommonMinShare,
	}
	if policy.MaxFindings > 0 {
		settings.findings = policy.MaxFindings
	}
	if policy.RareMaxHosts > 0 {
		settings.rareMaxHosts = policy.RareMaxHosts
	}
	if policy.MaxEventsPerFinding > 0 {
		settings.eventsPerFinding = policy.MaxEventsPerFinding
	}
	if policy.MaxCommonFindings > 0 {
		settings.commonFindings = policy.MaxCommonFindings
	}
	if policy.CommonMinShare > 0 {
		settings.commonMinShare = policy.CommonMinShare
	}
	return settings
}

// populationFingerprint is what makes two events on different hosts the same
// finding: their object type and entity, compared without case. The importer
// writes the entity as the artifact's identity: the path of a file, the rule
// of a log-line match, the key of a registry value.
type populationFingerprint struct {
	objectType, entity string
}

func (fingerprint populationFingerprint) key() string {
	return strings.ToLower(fingerprint.objectType) + "\x00" + strings.ToLower(fingerprint.entity)
}

func (fingerprint populationFingerprint) condition() mcpclient.PopulationCondition {
	return mcpclient.PopulationCondition{Exact: map[string]string{"object_type": fingerprint.objectType, "entity": fingerprint.entity}}
}

// populationFingerprintOf returns the fingerprint of an event, and false for
// an event without one: no entity, an entity too long to count, or an entity
// that only repeats the title, as events have that name no artifact
// ("Suspicious journal log entry found"). Counting those would report how
// many hosts have any event of the kind, not how many share a finding.
func populationFingerprintOf(event mcpclient.Event) (populationFingerprint, bool) {
	objectType, entity := strings.TrimSpace(event.ObjectType), strings.TrimSpace(event.Entity)
	if objectType == "" || entity == "" || len(entity) > maxPopulationEntityBytes || strings.EqualFold(entity, strings.TrimSpace(event.Title)) {
		return populationFingerprint{}, false
	}
	return populationFingerprint{objectType: objectType, entity: entity}, true
}

// populationFinding is one finding of the seed stage: the events that share
// a fingerprint, one per host and scan, the highest score first.
type populationFinding struct {
	key         string
	fingerprint populationFingerprint
	counted     bool // the fingerprint can be counted
	events      []mcpclient.Event
	maxScore    float64
	population  *llm.PopulationContext
}

func (finding populationFinding) class() string {
	if finding.population == nil {
		return llm.PopulationClassUnknown
	}
	return finding.population.Class
}

// classifyPopulation reads the count of one finding against the hosts it can
// be compared with. The hosts with a completed eligible scan are the
// denominator when the case has at least minPopulationHosts of them; else all
// observed hosts are, where a host without the finding may only not have
// reported it yet; with fewer hosts than that, prevalence is unknown. A
// finding is common from commonMinShare of the comparable hosts on, and rare
// when it is not common and on at most rareMaxHosts hosts of the whole case.
func classifyPopulation(settings populationTriageSettings, count mcpclient.ConditionCount, eligibleHosts, observedHosts int64) *llm.PopulationContext {
	population := &llm.PopulationContext{
		Identity: populationIdentity, SourceRecords: count.Matches.SourceRecords,
		MatchingHosts: count.Matches.AffectedHosts, ComparableHosts: max(observedHosts, count.Matches.AffectedHosts),
	}
	switch {
	case eligibleHosts >= minPopulationHosts:
		population.Basis = llm.PopulationBasisCompletedScans
		population.MatchingHosts, population.ComparableHosts = count.CompletedEligible.MatchingHosts, eligibleHosts
		population.MatchingHostsOutside = max(0, count.Matches.AffectedHosts-count.CompletedEligible.MatchingHosts)
	case observedHosts >= minPopulationHosts:
		population.Basis = llm.PopulationBasisObservedHosts
	default:
		population.Class = llm.PopulationClassUnknown
		return population
	}
	share := float64(population.MatchingHosts) / float64(population.ComparableHosts)
	switch {
	case share >= settings.commonMinShare:
		population.Class = llm.PopulationClassCommon
	case count.Matches.AffectedHosts <= int64(settings.rareMaxHosts):
		population.Class = llm.PopulationClassRare
	default:
		population.Class = llm.PopulationClassPartial
	}
	return population
}

// executePopulationTriage is the seed stage of a population_triage scenario,
// before any event is sent to the model: it reads the findings at or above
// the seed score, groups the ones that are the same finding on different
// hosts, counts on how many hosts each occurs, and queues the findings that
// few hosts show before the ones most hosts share.
func (e *Engine) executePopulationTriage(ctx context.Context, todo *TodoItem) error {
	policy := e.populationTriagePolicy()
	if policy == nil {
		return fmt.Errorf("population triage todo has no scenario policy")
	}
	counter, ok := e.mcpClient.(populationClient)
	if !ok {
		return fmt.Errorf("the MCP client cannot count conditions; population triage needs count_conditions")
	}
	settings := populationSettings(policy)

	// The discovery order of search_events lets the hosts take turns, each
	// with its best rows first. Read by score alone, the rows of one host
	// with many high scores would be all a bounded read sees of the case.
	walk := e.walkSearchPages(ctx, mcpclient.SearchParams{
		MinScore: policy.SeedMinScore, IncludeUntimed: true, SortBy: "discovery", SortDescending: true,
	}, populationSeedPageSize, populationSeedPages)
	e.incrementMCPCalls(walk.calls)
	if walk.err != nil {
		return fmt.Errorf("read findings with score >= %d: %w", policy.SeedMinScore, walk.err)
	}
	rows := make([]mcpclient.Event, len(walk.hits))
	for index, hit := range walk.hits {
		rows[index] = hit.event
	}
	representatives, duplicates := distinctSeedRepresentatives(rows)
	// The hosts take turns in what is counted too, so the findings of a host
	// with lower scores are not left uncounted behind another host's.
	findings := interleaveFindingsByHost(groupPopulationFindings(representatives))

	counted, eligibleHosts, observedHosts := 0, int64(0), int64(0)
	limit := min(max(settings.findings*populationCountedFindingsFactor, mcpclient.MaxCountedConditions), maxPopulationCountedFindings)
	var batch []*populationFinding
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		conditions := make([]mcpclient.PopulationCondition, len(batch))
		for index, finding := range batch {
			conditions[index] = finding.fingerprint.condition()
		}
		counts, err := counter.CountConditions(ctx, conditions)
		e.incrementMCPCalls(1)
		if err != nil {
			return fmt.Errorf("count findings across hosts: %w", err)
		}
		eligibleHosts, observedHosts = counts.Denominator.CompletedEligibleHosts, int64(counts.PopulationContext.ObservedHosts)
		for index, finding := range batch {
			finding.population = classifyPopulation(settings, counts.Conditions[index], eligibleHosts, observedHosts)
			e.populationContexts[finding.fingerprint.key()] = finding.population
		}
		counted += len(batch)
		batch = batch[:0]
		return nil
	}
	for index := range findings {
		if !findings[index].counted || counted+len(batch) >= limit {
			continue
		}
		batch = append(batch, &findings[index])
		if len(batch) == mcpclient.MaxCountedConditions {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := flush(); err != nil {
		return err
	}

	selected := selectPopulationFindings(findings, settings)
	classes := map[string]int{}
	queued := 0
	for index, finding := range selected {
		class := finding.class()
		classes[class]++
		priority, events := populationTriagePriorityBase+index, settings.eventsPerFinding
		if class == llm.PopulationClassCommon {
			priority, events = populationTriageCommonPriorityBase+index, 1
		}
		for _, event := range firstPerHost(finding.events, events) {
			if e.state.IsEventProcessed(event.EventID) {
				continue
			}
			if e.addTodo(TodoItem{
				Type:        "investigate",
				Description: fmt.Sprintf("Assess %s finding: %s (score: %g)", class, event.Title, event.Score),
				Priority:    priority,
				Source:      "population_triage:" + class,
				EventID:     event.EventID,
				Lineage:     Lineage{SeedEventID: event.EventID, Relationship: populationSeedRelationship(finding)},
			}) {
				queued++
			}
		}
	}

	details := fmt.Sprintf("%d findings with score >= %d in %d rows; %d counted across hosts; %d selected", len(findings), policy.SeedMinScore, len(rows), counted, len(selected))
	if eligibleHosts < minPopulationHosts && observedHosts < minPopulationHosts {
		details += fmt.Sprintf("; the case has %d hosts, too few to tell common from rare, so the findings are assessed without prevalence", observedHosts)
	}
	if walk.truncated {
		details += fmt.Sprintf("; more rows match, only the first %d of every host's best were read", len(rows))
	}
	e.thinkingLog.AddStructured(ThinkingEntry{
		Phase:   PhasePlanning,
		Kind:    "population_triage",
		Summary: fmt.Sprintf("Queued %d events of %d findings by their prevalence across hosts", queued, len(selected)),
		Details: details,
		TodoID:  todo.ID,
		Metadata: map[string]any{
			"seed_rows": len(rows), "seed_rows_truncated": walk.truncated, "duplicate_rows": duplicates,
			"findings": len(findings), "counted_findings": counted, "selected_findings": len(selected), "queued_events": queued,
			"rare_findings": classes[llm.PopulationClassRare], "partial_findings": classes[llm.PopulationClassPartial],
			"common_findings": classes[llm.PopulationClassCommon], "unknown_findings": classes[llm.PopulationClassUnknown],
			"completed_eligible_hosts": eligibleHosts, "observed_hosts": observedHosts,
		},
	})
	return nil
}

// groupPopulationFindings groups events by fingerprint, or by object type and
// title when an event has none, and orders the findings by their highest
// score, then by key. The events of a finding keep the highest score first.
func groupPopulationFindings(events []mcpclient.Event) []populationFinding {
	index := make(map[string]int)
	var findings []populationFinding
	for _, event := range events {
		fingerprint, counted := populationFingerprintOf(event)
		key := "f\x00" + fingerprint.key()
		if !counted {
			key = "t\x00" + strings.ToLower(strings.TrimSpace(event.ObjectType)) + "\x00" + strings.ToLower(strings.TrimSpace(event.Title))
		}
		position, exists := index[key]
		if !exists {
			position = len(findings)
			index[key] = position
			findings = append(findings, populationFinding{key: key, fingerprint: fingerprint, counted: counted})
		}
		findings[position].events = append(findings[position].events, event)
		findings[position].maxScore = max(findings[position].maxScore, event.Score)
	}
	for position := range findings {
		events := findings[position].events
		sort.SliceStable(events, func(i, j int) bool {
			if events[i].Score != events[j].Score {
				return events[i].Score > events[j].Score
			}
			return events[i].EventID < events[j].EventID
		})
	}
	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].maxScore != findings[j].maxScore {
			return findings[i].maxScore > findings[j].maxScore
		}
		return findings[i].key < findings[j].key
	})
	return findings
}

// selectPopulationFindings orders the findings for assessment: the rare ones
// first, then those neither rare nor common, then those without a known
// prevalence, and last the common ones, of which only commonFindings are
// kept. Within a class the hosts take turns, each with its highest-scoring
// finding next, so one host with hundreds of findings cannot take every
// place before another host is looked at. At most findings are kept.
func selectPopulationFindings(findings []populationFinding, settings populationTriageSettings) []populationFinding {
	order := []string{llm.PopulationClassRare, llm.PopulationClassPartial, llm.PopulationClassUnknown, llm.PopulationClassCommon}
	selected := make([]populationFinding, 0, min(len(findings), settings.findings))
	for _, class := range order {
		var ofClass []populationFinding
		for _, finding := range findings {
			if finding.class() == class {
				ofClass = append(ofClass, finding)
			}
		}
		ofClass = interleaveFindingsByHost(ofClass)
		if class == llm.PopulationClassCommon && len(ofClass) > settings.commonFindings {
			ofClass = ofClass[:settings.commonFindings]
		}
		selected = append(selected, ofClass[:min(len(ofClass), settings.findings-len(selected))]...)
	}
	return selected
}

// interleaveFindingsByHost reorders findings, which are in order of score, so
// that the hosts take turns: the host of each finding's highest-scoring event
// gives its findings in their order, and the hosts follow one another in the
// order of their first finding.
func interleaveFindingsByHost(findings []populationFinding) []populationFinding {
	var hosts []string
	byHost := make(map[string][]populationFinding)
	for _, finding := range findings {
		host := ""
		if len(finding.events) > 0 {
			host = strings.ToLower(strings.TrimSpace(finding.events[0].Hostname))
		}
		if _, known := byHost[host]; !known {
			hosts = append(hosts, host)
		}
		byHost[host] = append(byHost[host], finding)
	}
	interleaved := make([]populationFinding, 0, len(findings))
	for round := 0; len(interleaved) < len(findings); round++ {
		for _, host := range hosts {
			if round < len(byHost[host]) {
				interleaved = append(interleaved, byHost[host][round])
			}
		}
	}
	return interleaved
}

// firstPerHost returns at most limit events, each from another host, in the
// order given.
func firstPerHost(events []mcpclient.Event, limit int) []mcpclient.Event {
	seen := make(map[string]struct{}, limit)
	selected := make([]mcpclient.Event, 0, limit)
	for _, event := range events {
		host := strings.ToLower(strings.TrimSpace(event.Hostname))
		if _, repeated := seen[host]; repeated || len(selected) == limit {
			continue
		}
		seen[host] = struct{}{}
		selected = append(selected, event)
	}
	return selected
}

// populationSeedRelationship is the lineage text of a seed: why the engine
// queued it.
func populationSeedRelationship(finding populationFinding) string {
	population := finding.population
	if population == nil || population.Class == llm.PopulationClassUnknown {
		return "finding selected by score; its prevalence across hosts is unknown"
	}
	return fmt.Sprintf("%s finding: on %d of %d comparable hosts", population.Class, population.MatchingHosts, population.ComparableHosts)
}

// populationBenignEndsBranch reports whether an analysis ends its event's
// branch under a population_triage scenario. Only the normalised verdict
// decides, at any score: the run orders findings so that a reviewer reaches
// the outliers first, and the neighbours of a finding judged benign are mostly
// more of the same (the other files of a signature repository), which would
// run between the findings still waiting. A neighbour that is a finding in
// its own right is queued by the seed stage.
func (e *Engine) populationBenignEndsBranch(analysis *llm.Analysis) bool {
	return e.populationTriagePolicy() != nil && analysis != nil && analysis.Disposition == "benign"
}

// populationContextFor returns the prevalence of an event's finding under a
// population_triage scenario: the count of the seed stage, or a count made
// now for an event the investigation reached later. It returns a note for the
// evidence gaps when the count failed, so a missing count is not read as an
// unknown population.
func (e *Engine) populationContextFor(ctx context.Context, event *mcpclient.Event) (*llm.PopulationContext, string) {
	policy := e.populationTriagePolicy()
	if policy == nil || event == nil {
		return nil, ""
	}
	fingerprint, counted := populationFingerprintOf(*event)
	if !counted {
		return nil, ""
	}
	if population, cached := e.populationContexts[fingerprint.key()]; cached {
		return population, ""
	}
	counter, ok := e.mcpClient.(populationClient)
	if !ok {
		return nil, ""
	}
	counts, err := counter.CountConditions(ctx, []mcpclient.PopulationCondition{fingerprint.condition()})
	e.incrementMCPCalls(1)
	if err != nil {
		e.debugLog("Population count failed for event %s: %v", event.EventID, err)
		return nil, "count_conditions failed: on how many hosts this finding occurs is not known"
	}
	population := classifyPopulation(populationSettings(policy), counts.Conditions[0],
		counts.Denominator.CompletedEligibleHosts, int64(counts.PopulationContext.ObservedHosts))
	e.populationContexts[fingerprint.key()] = population
	return population, ""
}
