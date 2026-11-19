package mcp

import (
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// A Thunderstorm service is not a host that was examined, and its collections
// are not scans: the population context counts both apart, leaves the
// service's host out of the observed hosts and says what a collection covers.
func TestPopulationContextCountsThunderstormApart(t *testing.T) {
	scan := func(hostname, scanID, kind string, finished bool) timeline.IngestionScanMeta {
		return timeline.IngestionScanMeta{
			ScanEvidence: timeline.ScanEvidence{
				Hostname: hostname, ScanID: scanID, Kind: kind, Records: 1, FinishObserved: finished,
			},
			Coverage: "count_consistent", PopulationEligible: finished,
		}
	}
	ingestion := &timeline.IngestionMeta{Lifecycle: "open", Scans: []timeline.IngestionScanMeta{
		scan("storm.example", "S-service", timeline.ScanKindThunderstormService, false),
		scan("web-01", "S-service", timeline.ScanKindThunderstormCollection, false),
		// Metadata that calls a collection finished and eligible is not believed.
		scan("db-03", "S-service", timeline.ScanKindThunderstormCollection, true),
		scan("HOST-A", "scan-a", "", true),
	}}
	snapshot := &mcpQuerySnapshot{meta: &timeline.CaseMeta{
		Hostnames: []string{"storm.example", "web-01", "db-03", "HOST-A"}, Ingestion: ingestion,
	}}
	list := &storage.PopulationScanList{Scans: storage.ListPopulationScans(ingestion)}
	context := populationContextFromScanList(snapshot, list)

	if context.ThunderstormServices != 1 || context.ThunderstormCollections != 2 || context.ThunderstormServiceHosts != 1 {
		t.Errorf("services=%d collections=%d service hosts=%d, want 1, 2 and 1",
			context.ThunderstormServices, context.ThunderstormCollections, context.ThunderstormServiceHosts)
	}
	if context.ObservedHosts != 3 || context.TrackedScans != 4 || context.PopulationEligibleScans != 1 {
		t.Errorf("hosts=%d tracked=%d eligible=%d, want 3 hosts without the service's, 4 tracked scans, 1 eligible",
			context.ObservedHosts, context.TrackedScans, context.PopulationEligibleScans)
	}
	if !strings.Contains(context.Warning, "thunderstorm_collection") {
		t.Errorf("warning does not explain collections: %q", context.Warning)
	}
	for _, listed := range list.Scans {
		response := toPopulationScanResponse(listed)
		switch {
		case listed.Kind == "" && response.StateBasis != "finish_marker_observed":
			t.Errorf("%s: state basis %q", listed.Hostname, response.StateBasis)
		case listed.Hostname == "web-01" &&
			(response.StateBasis != "ingestion_open_completion_not_observable" || response.Kind != listed.Kind ||
				response.ServiceHostname != "" || response.PopulationEligible == nil || *response.PopulationEligible):
			t.Errorf("web-01: %+v", response)
		case listed.Hostname == "db-03" && (response.PopulationEligible == nil || *response.PopulationEligible):
			t.Errorf("db-03: a collection is listed as population eligible: %+v", response)
		}
	}

	plain := &timeline.IngestionMeta{Lifecycle: "open", Scans: []timeline.IngestionScanMeta{scan("HOST-A", "scan-a", "", true)}}
	context = populationContextFromScanList(
		&mcpQuerySnapshot{meta: &timeline.CaseMeta{Hostnames: []string{"HOST-A"}, Ingestion: plain}},
		&storage.PopulationScanList{Scans: storage.ListPopulationScans(plain)})
	if context.ThunderstormCollections != 0 || context.ObservedHosts != 1 || strings.Contains(context.Warning, "Thunderstorm") {
		t.Errorf("a case without Thunderstorm: %+v", context)
	}
}
