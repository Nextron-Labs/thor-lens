package mcp

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

const (
	programFilesService = `C:\Program Files\TeamViewer\TeamViewer_Service.exe`
	tempService         = `C:\Windows\Temp\TeamViewer_Service.exe`
)

// sample_by returns samples per value of a field, for the dominant values and
// for the rare ones, so a few samples show the usual pattern and each
// deviation from it. The flat samples of the same condition, ordered by
// score, would show the deviation only.
func TestGetEventStatisticsSamplesTheDominantAndTheRareGroups(t *testing.T) {
	handler := newRemoteToolHandler(t)
	condition := map[string]any{"query": "TeamViewer_Service.exe"}

	var byParent eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{
		"condition": condition, "include": []any{"counts"}, "sample_by": " Object.parent.image.path ", "samples_per_group": 2, "distribution_limit": 1,
	}, &byParent)
	groups := byParent.SampleGroups
	if groups == nil || groups.Field != "object.parent.image.path" || groups.DistinctValues != 2 || groups.SamplesPerGroup != 2 || len(groups.Groups) != 2 {
		t.Fatalf("sample_groups = %+v", groups)
	}
	if len(byParent.RepresentativeSamples) != 0 || len(byParent.Distributions) != 0 {
		t.Errorf("include counts with sample_by returned %d flat samples and %d distributions", len(byParent.RepresentativeSamples), len(byParent.Distributions))
	}
	usual, deviation := groups.Groups[0], groups.Groups[1]
	if usual.Value != `C:\Windows\System32\services.exe` || usual.Rare || usual.SourceRecords != 10 || usual.AffectedHosts != 10 || usual.ObjectType != "process" || len(usual.Samples) != 2 {
		t.Errorf("dominant group = %+v", usual)
	}
	if len(usual.Samples) == 2 && usual.Samples[0].Hostname == usual.Samples[1].Hostname {
		t.Errorf("the samples of a group on ten hosts come from one host: %+v", usual.Samples)
	}
	if deviation.Value != `C:\Windows\System32\cmd.exe` || !deviation.Rare || deviation.SourceRecords != 1 || deviation.AffectedHosts != 1 || deviation.MaxScore != 75 ||
		len(deviation.Samples) != 1 || !strings.EqualFold(deviation.Samples[0].Hostname, outlierHost) || deviation.Samples[0].Entity != tempService {
		t.Errorf("rare group = %+v", deviation)
	}

	// A built-in dimension counts a value per object type, as its
	// distribution does: six groups, of which the two most frequent and the
	// two rarest are listed.
	var byPath eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{
		"condition": condition, "sample_by": "path", "samples_per_group": 3, "distribution_limit": 2,
	}, &byPath)
	groups = byPath.SampleGroups
	if groups == nil || groups.DistinctValues != 6 || len(groups.Groups) != 4 {
		t.Fatalf("sample_groups by path = %+v", groups)
	}
	type listed struct {
		value, objectType string
		rare              bool
		records           int64
		samples           int
	}
	var got []listed
	for _, group := range groups.Groups {
		got = append(got, listed{group.Value, group.ObjectType, group.Rare, group.SourceRecords, len(group.Samples)})
		hosts := map[string]bool{}
		for _, sample := range group.Samples {
			hosts[sample.Hostname] = true
		}
		if len(hosts) != len(group.Samples) {
			t.Errorf("group %s (%s): %d samples from %d hosts", group.Value, group.ObjectType, len(group.Samples), len(hosts))
		}
	}
	want := []listed{
		{programFilesService, "file", false, 9, 3},
		{programFilesService, "process", false, 9, 3},
		{tempService, "process", true, 1, 1},
		{tempService, "file", true, 1, 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("groups by path = %+v, want %+v", got, want)
	}
	if want := []string{"distributions", "samples"}; !reflect.DeepEqual(byPath.Include, want) || len(byPath.RepresentativeSamples) == 0 {
		t.Errorf("sample_by changed the default parts: include %v, %d flat samples", byPath.Include, len(byPath.RepresentativeSamples))
	}

	for name, test := range map[string]struct {
		arguments map[string]any
		message   string
	}{
		"score band":        {map[string]any{"sample_by": "score_band"}, "Invalid sample_by field"},
		"unknown field":     {map[string]any{"sample_by": "hostname"}, "Invalid sample_by field"},
		"bad path":          {map[string]any{"sample_by": "object.a-b"}, "Invalid sample_by field"},
		"per group without": {map[string]any{"samples_per_group": 2}, "samples_per_group is only valid with sample_by"},
	} {
		refusal := populationToolRefusal(t, callPopulationTool(t, handler, "get_event_statistics", withArguments(test.arguments, map[string]any{"condition": condition})))
		if refusal["error"] != test.message {
			t.Errorf("%s: refusal = %#v, want %q", name, refusal, test.message)
		}
	}
}

// include time says when the matches are dated: only the buckets that hold
// rows, each with its own source records and hosts.
func TestGetEventStatisticsTimeHistogram(t *testing.T) {
	handler := newRemoteToolHandler(t)
	condition := map[string]any{"query": "TeamViewer_Service.exe"}
	hour := time.Date(2026, 6, 12, 9, 0, 0, 0, time.UTC)

	var automatic eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{"condition": condition, "include": []any{"time"}}, &automatic)
	histogram := automatic.TimeHistogram
	if histogram == nil || histogram.Bucket != "hour" || histogram.RequestedBucket != "" || histogram.CountBasis != "timeline_rows" ||
		histogram.TimedRows != 22 || histogram.UntimedRows != 0 || len(histogram.Buckets) != 1 {
		t.Fatalf("time_histogram = %+v", histogram)
	}
	if want := (storage.PopulationTimeBucket{Start: hour, TimelineRows: 22, SourceRecords: 22, AffectedHosts: 10, MaxScore: 75}); histogram.Buckets[0] != want {
		t.Errorf("bucket = %+v, want %+v", histogram.Buckets[0], want)
	}
	if histogram.From == nil || histogram.To == nil || !histogram.From.Equal(hour) || !histogram.To.After(*histogram.From) || histogram.To.Sub(hour) > time.Hour {
		t.Errorf("from %v to %v, want the first and last match within the hour", histogram.From, histogram.To)
	}
	if want := []string{"time"}; !reflect.DeepEqual(automatic.Include, want) || len(automatic.Distributions) != 0 {
		t.Errorf("include = %v with %d distributions, want %v alone", automatic.Include, len(automatic.Distributions), want)
	}

	// time_bucket asks for the part and for its unit.
	var daily eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{"condition": condition, "include": []any{"counts"}, "time_bucket": "DAY"}, &daily)
	if histogram := daily.TimeHistogram; histogram == nil || histogram.Bucket != "day" || len(histogram.Buckets) != 1 ||
		!histogram.Buckets[0].Start.Equal(time.Date(2026, 6, 12, 0, 0, 0, 0, time.UTC)) || !reflect.DeepEqual(daily.Include, []string{"time"}) {
		t.Errorf("daily time_histogram = %+v, include %v", histogram, daily.Include)
	}

	var outlier eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{
		"condition": map[string]any{"starts_with": map[string]any{"entity": `C:\Windows\Temp\`}}, "include": []any{"time"},
	}, &outlier)
	if histogram := outlier.TimeHistogram; histogram == nil || histogram.TimedRows != 2 || len(histogram.Buckets) != 1 || histogram.Buckets[0].AffectedHosts != 1 {
		t.Errorf("outlier time_histogram = %+v", histogram)
	}

	var none eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{"condition": map[string]any{"query": "nothing-matches-this"}, "include": []any{"time"}}, &none)
	if histogram := none.TimeHistogram; histogram == nil || histogram.TimedRows != 0 || histogram.From != nil || histogram.Buckets == nil || len(histogram.Buckets) != 0 {
		t.Errorf("time_histogram without matches = %+v, want an empty list of buckets", histogram)
	}
}

// get_hosts puts a handful of hosts side by side: the outlier and a typical
// host differ in their counts, their score bands and their modules.
func TestGetHostsComparesNamedHosts(t *testing.T) {
	handler := newRemoteToolHandler(t)
	var response hostsComparisonResponse
	callRegisteredPopulationTool(t, handler, "get_hosts", map[string]any{"hostnames": []any{"ws-007", " WS-001 ", "no-such-host", "WS-001"}}, &response)
	if len(response.Hosts) != 2 || !reflect.DeepEqual(response.NotFound, []string{"no-such-host"}) || response.CountBasis != "source_records" || response.DataVersion == 0 {
		t.Fatalf("response = %+v", response)
	}
	outlier, typical := response.Hosts[0], response.Hosts[1]
	if outlier.Hostname != outlierHost || outlier.Counts.SourceRecords != 5 || outlier.Counts.MaxScore != 75 || outlier.ScanCount != 1 || outlier.ModulesTotal != 2 {
		t.Errorf("outlier = %+v", outlier)
	}
	if typical.Hostname != "WS-001" || typical.Counts.SourceRecords != 3 || typical.Counts.MaxScore != 40 || typical.ModulesTotal != 2 {
		t.Errorf("typical host = %+v", typical)
	}
	if want := []hostComparisonCount{{"Filescan", 3, 65}, {"ProcessCheck", 2, 75}}; !reflect.DeepEqual(outlier.Modules, want) {
		t.Errorf("outlier modules = %+v, want %+v", outlier.Modules, want)
	}
	if want := []hostComparisonCount{{"unscored", 1, 0}, {"40-59", 2, 40}, {"60-79", 2, 75}}; !reflect.DeepEqual(outlier.ScoreBands, want) {
		t.Errorf("outlier score bands = %+v, want %+v", outlier.ScoreBands, want)
	}
	if want := []hostComparisonCount{{"unscored", 1, 0}, {"40-59", 2, 40}}; !reflect.DeepEqual(typical.ScoreBands, want) {
		t.Errorf("typical score bands = %+v, want %+v", typical.ScoreBands, want)
	}

	// The counts of a host are those get_host reports for it.
	var single hostPopulationResponse
	callRegisteredPopulationTool(t, handler, "get_host", map[string]any{"hostname": outlierHost}, &single)
	if single.Counts != outlier.Counts || single.ScanCount != outlier.ScanCount {
		t.Errorf("get_hosts counts %+v (%d scans), get_host %+v (%d scans)", outlier.Counts, outlier.ScanCount, single.Counts, single.ScanCount)
	}

	for name, test := range map[string]struct {
		hostnames any
		message   string
	}{
		"missing": {nil, "hostnames is required"},
		"blank":   {[]any{"  "}, "hostnames is required"},
		"eleven":  {[]any{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"}, "hostnames accepts at most 10 hosts"},
	} {
		arguments := map[string]any{}
		if test.hostnames != nil {
			arguments["hostnames"] = test.hostnames
		}
		if refusal := populationToolRefusal(t, callPopulationTool(t, handler, "get_hosts", arguments)); refusal["error"] != test.message {
			t.Errorf("%s: refusal = %#v, want %q", name, refusal, test.message)
		}
	}
}

// The parts of this package answer within max_bytes: get_hosts lists fewer
// modules and then names the hosts it left out, and the statistics keep one
// sample per group and at least one dominant and one rare group.
func TestSampleGroupsAndHostComparisonFitMaxBytes(t *testing.T) {
	handler := newRemoteToolHandler(t)
	hostnames := make([]any, 0, 10)
	for index := 1; index <= 10; index++ {
		hostnames = append(hostnames, fmt.Sprintf("WS-%03d", index))
	}
	complete := dispatchTool(t, handler, "get_hosts", map[string]any{"hostnames": hostnames})
	if complete.IsError || len(complete.Text) <= minResponseBudgetBytes {
		t.Fatalf("fixture: get_hosts is %d bytes (%.200q); the test needs more than %d", len(complete.Text), complete.Text, minResponseBudgetBytes)
	}
	var seen []string
	remaining := hostnames
	for calls := 0; len(remaining) > 0; calls++ {
		if calls > len(hostnames) {
			t.Fatal("not_returned does not shrink")
		}
		result := dispatchTool(t, handler, "get_hosts", map[string]any{"hostnames": remaining, "max_bytes": minResponseBudgetBytes})
		if result.IsError || len(result.Text) > minResponseBudgetBytes {
			t.Fatalf("get_hosts with max_bytes %d: error %t, %d bytes: %.300q", minResponseBudgetBytes, result.IsError, len(result.Text), result.Text)
		}
		var page hostsComparisonResponse
		if err := json.Unmarshal([]byte(result.Text), &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Hosts) == 0 || len(page.Hosts)+len(page.NotReturned) != len(remaining) {
			t.Fatalf("%d hosts and %d not returned of %d: %.300q", len(page.Hosts), len(page.NotReturned), len(remaining), result.Text)
		}
		for _, host := range page.Hosts {
			seen = append(seen, host.Hostname)
			if host.Counts.SourceRecords == 0 || len(host.ScoreBands) == 0 {
				t.Errorf("host %s lost its counts under the budget: %+v", host.Hostname, host)
			}
		}
		if len(page.NotReturned) > 0 && page.ResponseBudget == nil {
			t.Fatalf("hosts were left out without response_budget: %.300q", result.Text)
		}
		remaining = make([]any, 0, len(page.NotReturned))
		for _, hostname := range page.NotReturned {
			remaining = append(remaining, hostname)
		}
	}
	want := make([]string, 0, len(hostnames))
	for _, hostname := range hostnames {
		want = append(want, hostname.(string))
	}
	if !slices.Equal(seen, want) {
		t.Errorf("hosts read = %v, want %v", seen, want)
	}

	arguments := map[string]any{
		"condition": map[string]any{"query": "TeamViewer_Service.exe"}, "include": []any{"time"},
		"sample_by": "path", "samples_per_group": 3, "distribution_limit": 3,
	}
	full := dispatchTool(t, handler, "get_event_statistics", arguments)
	maxBytes := max(minResponseBudgetBytes, len(full.Text)/2)
	if full.IsError || len(full.Text) <= maxBytes {
		t.Fatalf("fixture: get_event_statistics is %d bytes; the test needs more than %d", len(full.Text), maxBytes)
	}
	cut := dispatchTool(t, handler, "get_event_statistics", withArguments(arguments, map[string]any{"max_bytes": maxBytes}))
	if cut.IsError || len(cut.Text) > maxBytes {
		t.Fatalf("get_event_statistics with max_bytes %d: error %t, %d bytes: %.300q", maxBytes, cut.IsError, len(cut.Text), cut.Text)
	}
	var statistics eventStatisticsResponse
	if err := json.Unmarshal([]byte(cut.Text), &statistics); err != nil {
		t.Fatal(err)
	}
	groups := statistics.SampleGroups
	if groups == nil || groups.DistinctValues != 6 || groups.SamplesPerGroup != 1 || statistics.ResponseBudget == nil || statistics.TimeHistogram == nil || statistics.Matches.SourceRecords != 22 {
		t.Fatalf("statistics = %.400q", cut.Text)
	}
	dominant, rare := 0, 0
	for _, group := range groups.Groups {
		if len(group.Samples) != 1 {
			t.Errorf("group %s keeps %d samples, want 1", group.Value, len(group.Samples))
		}
		if group.Rare {
			rare++
		} else {
			dominant++
		}
	}
	if dominant == 0 || rare == 0 {
		t.Errorf("the cut reply keeps %d dominant and %d rare groups, want at least one of each", dominant, rare)
	}
	fields := map[string]responseBudgetCut{}
	for _, entry := range statistics.ResponseBudget.Cut {
		fields[entry.Field] = entry
	}
	if entry := fields["sample_groups.groups[].samples"]; entry.Returned != 1 || entry.Available != 3 {
		t.Errorf("response_budget = %+v, want the cut of the samples per group", statistics.ResponseBudget)
	}
}
