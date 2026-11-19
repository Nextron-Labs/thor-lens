package mcp

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// parsePopulationSampleBy returns the normalized sample_by field, empty when
// the call gives none, and the samples per group.
func parsePopulationSampleBy(request mcp.CallToolRequest) (string, int, *mcp.CallToolResult) {
	raw := strings.TrimSpace(mcp.ParseString(request, "sample_by", ""))
	perGroup, resultErr := parsePositiveBoundedArgument(request, "samples_per_group", 1, storage.MaxPopulationSamplesPerGroup)
	if resultErr != nil {
		return "", 0, resultErr
	}
	if raw == "" {
		if mcp.ParseArgument(request, "samples_per_group", nil) != nil {
			return "", 0, toolError("samples_per_group is only valid with sample_by")
		}
		return "", 0, nil
	}
	field, err := storage.NormalizePopulationDistributionField(raw)
	if err == nil && field == "score_band" {
		err = fmt.Errorf("score bands are ranges, not values; sample a field such as module or object.<path>")
	}
	if err != nil {
		return "", 0, toolError("Invalid sample_by field", map[string]interface{}{"field": raw, "details": err.Error()})
	}
	return field, perGroup, nil
}

// boundPopulationSampleGroups cuts the long strings of sample groups as
// boundPopulationEvidence cuts those of the flat samples, and counts the cuts
// in bounds.
func boundPopulationSampleGroups(groups *storage.PopulationSampleGroups, bounds *populationOutputBounds) {
	if groups == nil {
		return
	}
	bounds.BoundedFields = append(bounds.BoundedFields,
		"sample_groups.groups[].value", "sample_groups.groups[].samples[].title",
		"sample_groups.groups[].samples[].entity", "sample_groups.groups[].samples[].source_file")
	for index := range groups.Groups {
		group := &groups.Groups[index]
		group.Value = boundPopulationDisplayString(group.Value, bounds)
		for sample := range group.Samples {
			group.Samples[sample].Title = boundPopulationDisplayString(group.Samples[sample].Title, bounds)
			group.Samples[sample].Entity = boundPopulationDisplayString(group.Samples[sample].Entity, bounds)
			group.Samples[sample].SourceFile = boundPopulationDisplayString(group.Samples[sample].SourceFile, bounds)
		}
	}
}

// The shortest forms a budget leaves of the parts of a statistics reply.
const (
	minBudgetHistogramBuckets = 12
)

// shrinkParts applies one step to the parts of a statistics reply beyond the
// distributions and flat samples, and reports whether it cut anything:
//
//   - the present fields are halved, down to minBudgetPresentFields;
//   - the sample groups first keep one sample each, then lose half of their
//     dominant and half of their rare groups, down to one of each, so the
//     reply keeps showing both the usual pattern and a deviation;
//   - the time histogram keeps the busier half of its buckets, in time order,
//     down to minBudgetHistogramBuckets.
func (budget *populationEvidenceBudget) shrinkParts() bool {
	cut := false
	if budget.present != nil && len(budget.present.Fields) > minBudgetPresentFields {
		budget.present.Fields = budget.present.Fields[:max(minBudgetPresentFields, len(budget.present.Fields)/2)]
		cut = true
	}
	if groups := budget.groups; groups != nil {
		switch {
		case budget.perGroupListed() > 1:
			for index := range groups.Groups {
				groups.Groups[index].Samples = firstEntries(groups.Groups[index].Samples, 1)
			}
			groups.SamplesPerGroup = 1
			cut = true
		default:
			var dominant, rare []storage.PopulationSampleGroup
			for _, group := range groups.Groups {
				if group.Rare {
					rare = append(rare, group)
				} else {
					dominant = append(dominant, group)
				}
			}
			keptDominant, keptRare := max(1, len(dominant)/2), max(1, len(rare)/2)
			if keptDominant < len(dominant) || keptRare < len(rare) {
				groups.Groups = append(firstEntries(dominant, keptDominant), firstEntries(rare, keptRare)...)
				cut = true
			}
		}
	}
	if histogram := budget.histogram; histogram != nil && len(histogram.Buckets) > minBudgetHistogramBuckets {
		kept := max(minBudgetHistogramBuckets, len(histogram.Buckets)/2)
		busiest := slices.Clone(histogram.Buckets)
		sort.SliceStable(busiest, func(i, j int) bool { return busiest[i].TimelineRows > busiest[j].TimelineRows })
		busiest = busiest[:kept]
		sort.Slice(busiest, func(i, j int) bool { return busiest[i].Start.Before(busiest[j].Start) })
		histogram.Buckets = busiest
		cut = true
	}
	return cut
}

func (budget *populationEvidenceBudget) groupsListed() int {
	if budget.groups == nil {
		return 0
	}
	return len(budget.groups.Groups)
}

func (budget *populationEvidenceBudget) perGroupListed() int {
	if budget.groups == nil {
		return 0
	}
	return budget.groups.SamplesPerGroup
}

func (budget *populationEvidenceBudget) bucketsListed() int {
	if budget.histogram == nil {
		return 0
	}
	return len(budget.histogram.Buckets)
}

// maxComparedHosts is the number of hosts get_hosts compares in one call, and
// maxComparedHostModules the modules it lists per host.
const (
	maxComparedHosts       = 10
	maxComparedHostModules = 5
)

// hostsComparisonResponse is the reply of get_hosts.
type hostsComparisonResponse struct {
	DataVersion uint64           `json:"data_version"`
	Hosts       []hostComparison `json:"hosts"`
	// NotFound names the requested hosts the case does not hold, and
	// NotReturned those a budget left out, for another call.
	NotFound          []string            `json:"not_found"`
	NotReturned       []string            `json:"not_returned,omitempty"`
	CountBasis        string              `json:"count_basis"`
	ExclusionsApplied bool                `json:"exclusions_applied"`
	PopulationContext populationContext   `json:"population_context"`
	Warnings          []string            `json:"warnings"`
	ResponseBudget    *responseBudgetNote `json:"response_budget,omitempty"`
}

// hostComparison is the compact picture of one host: what get_host reports
// without the scans' details and the findings themselves, so that a handful
// of hosts can be read side by side.
type hostComparison struct {
	Hostname                string                        `json:"hostname"`
	ScanCount               int                           `json:"scan_count"`
	ScanStates              map[string]int                `json:"scan_states"`
	PopulationEligibleScans int                           `json:"population_eligible_scans"`
	LastReceivedAt          *time.Time                    `json:"last_received_at,omitempty"`
	Counts                  storage.PopulationMatchCounts `json:"counts"`
	// ScoreBands counts the source records per score band, in band order.
	ScoreBands []hostComparisonCount `json:"score_bands"`
	// Modules lists the modules with the most source records; ModulesTotal
	// counts every module of the host.
	Modules      []hostComparisonCount `json:"modules"`
	ModulesTotal int64                 `json:"modules_total"`
}

type hostComparisonCount struct {
	Value         string  `json:"value"`
	SourceRecords int64   `json:"source_records"`
	MaxScore      float64 `json:"max_score"`
}

func (h *Handler) registerHostComparisonTool() {
	h.addTool(mcp.NewTool("get_hosts",
		mcp.WithDescription("Compare up to 10 named hosts side by side, such as the outliers of a finding and a typical host: per host the scans and their states, the record counts, the score bands and the most frequent modules. For the findings of one host use get_host; for the hosts that show a finding use find_hosts."),
		mcp.WithArray("hostnames", mcp.Required(), mcp.Description(fmt.Sprintf("1 to %d exact hostnames (case-insensitive)", maxComparedHosts)),
			mcp.WithStringItems(mcp.MinLength(1), mcp.MaxLength(255)), mcp.MinItems(1), mcp.MaxItems(maxComparedHosts), mcp.UniqueItems(true)),
		mcp.WithBoolean("respect_exclusions", mcp.Description("Apply saved case exclusion filters (default true)")),
		mcp.WithOutputSchema[hostsComparisonResponse](),
	), h.handleGetHosts)
}

func (h *Handler) handleGetHosts(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	requested, resultErr := parseStrictStringArray(request, "hostnames")
	if resultErr != nil {
		return resultErr, nil
	}
	var hostnames []string
	for _, hostname := range requested {
		hostname = strings.TrimSpace(hostname)
		if hostname != "" && !slices.ContainsFunc(hostnames, func(listed string) bool { return strings.EqualFold(listed, hostname) }) {
			hostnames = append(hostnames, hostname)
		}
	}
	if len(hostnames) == 0 {
		return toolError("hostnames is required", map[string]interface{}{"hint": fmt.Sprintf("Give one to %d hostnames, as find_hosts or list_scans report them.", maxComparedHosts)}), nil
	}
	if len(hostnames) > maxComparedHosts {
		return toolError(fmt.Sprintf("hostnames accepts at most %d hosts", maxComparedHosts)), nil
	}
	snapshot, err := h.querySnapshot(ctx)
	if err != nil {
		return toolError("case metadata is unavailable"), nil
	}
	scanList, err := h.query.ListPopulationScansWithLeaseContext(ctx, snapshot.lease, snapshot.meta.Ingestion)
	if err != nil {
		return toolError("Failed to list source scans", map[string]interface{}{"details": err.Error()}), nil
	}

	// One scan of the named hosts' events answers all of them.
	canonical := make([]string, len(hostnames))
	for index, hostname := range hostnames {
		canonical[index] = canonicalPopulationHostname(snapshot, scanList, hostname)
	}
	filter := storage.EventsFilter{Hostnames: canonical, IncludeUntimed: true}
	exclusionsSet, resultErr := h.applyPopulationExclusions(request, &filter)
	if resultErr != nil {
		return resultErr, nil
	}
	profiles, err := h.query.ComparePopulationHostsWithLeaseContext(ctx, snapshot.lease, filter)
	if err != nil {
		return toolError("Failed to summarize hosts", map[string]interface{}{"details": err.Error()}), nil
	}

	response := hostsComparisonResponse{
		DataVersion: scanList.DataVersion, Hosts: []hostComparison{}, NotFound: []string{}, CountBasis: "source_records",
		ExclusionsApplied: exclusionsSet, PopulationContext: populationContextFromScanList(snapshot, scanList), Warnings: scanList.Warnings,
	}
	for index, hostname := range hostnames {
		scans := filterPopulationScanResponses(scanList.Scans, canonical[index], "", nil, nil)
		profile := profiles[strings.ToLower(strings.TrimSpace(canonical[index]))]
		if profile == nil && len(scans) == 0 && !caseMetaHasHostname(snapshot.meta.Hostnames, hostname) {
			response.NotFound = append(response.NotFound, hostname)
			continue
		}
		host := hostComparison{
			Hostname: canonical[index], ScanCount: len(scans), ScanStates: map[string]int{},
			ScoreBands: []hostComparisonCount{}, Modules: []hostComparisonCount{},
		}
		if len(scans) > 0 {
			host.Hostname = scans[0].Hostname
		}
		for _, scan := range scans {
			host.ScanStates[scan.State]++
			if scan.PopulationEligible != nil && *scan.PopulationEligible {
				host.PopulationEligibleScans++
			}
			if scan.LastReceivedAt != nil && (host.LastReceivedAt == nil || scan.LastReceivedAt.After(*host.LastReceivedAt)) {
				host.LastReceivedAt = scan.LastReceivedAt
			}
		}
		if profile != nil {
			host.Counts, host.ModulesTotal = profile.Counts, int64(len(profile.Modules))
			for _, band := range profile.ScoreBands {
				host.ScoreBands = append(host.ScoreBands, hostComparisonCount(band))
			}
			for _, module := range firstEntries(profile.Modules, maxComparedHostModules) {
				host.Modules = append(host.Modules, hostComparisonCount(module))
			}
		}
		response.Hosts = append(response.Hosts, host)
	}
	if response.Warnings == nil {
		response.Warnings = []string{}
	}

	// Within a budget each host first keeps fewer modules, then the last
	// hosts are named under not_returned for another call.
	listed, modules := len(response.Hosts), maxComparedHostModules
	fitResponseBudget(ctx, &response, func(size, maxBytes int) bool {
		note := &responseBudgetNote{MaxBytes: maxBytes, Cut: []responseBudgetCut{}}
		switch {
		case modules > 0:
			modules = halvedBudgetLimit(modules)
			for index := range response.Hosts {
				response.Hosts[index].Modules = firstEntries(response.Hosts[index].Modules, modules)
			}
		default:
			kept := entriesWithinBudget(response.Hosts, size, maxBytes)
			if kept == 0 || kept == len(response.Hosts) {
				return false
			}
			for _, host := range response.Hosts[kept:] {
				response.NotReturned = append(response.NotReturned, host.Hostname)
			}
			response.Hosts = response.Hosts[:kept]
		}
		note.Cut = append(note.Cut, responseBudgetCut{Field: "hosts[].modules", Unit: budgetUnitEntries, Returned: modules, Available: maxComparedHostModules})
		if len(response.Hosts) < listed {
			note.Cut = append(note.Cut, responseBudgetCut{Field: "hosts", Unit: budgetUnitEntries, Returned: len(response.Hosts), Available: listed})
			note.Hint = "Ask for the hostnames under not_returned in another call."
		}
		response.ResponseBudget = note
		return true
	})
	return populationToolResult(response), nil
}
