package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// eventFilterEndpoints are the read endpoints that share the event filter.
func eventFilterEndpoints(handler *APIHandler) []struct {
	name  string
	path  string
	serve http.HandlerFunc
} {
	return []struct {
		name  string
		path  string
		serve http.HandlerFunc
	}{
		{"events", "/api/events", handler.HandleEvents},
		{"filtered-counts", "/api/filtered-counts", handler.HandleFilteredCounts},
		{"buckets", "/api/buckets", handler.HandleBuckets},
		{"buckets-by-type", "/api/buckets-by-type", handler.HandleBucketsByType},
		{"buckets-by-score", "/api/buckets-by-score", handler.HandleBucketsByScore},
	}
}

func requireAPIError(t *testing.T, serve http.HandlerFunc, target string, status int, message string) {
	t.Helper()
	recorder := httptest.NewRecorder()
	serve(recorder, httptest.NewRequest(http.MethodGet, target, nil))
	if recorder.Code != status {
		t.Fatalf("GET %s: status = %d, want %d: %s", target, recorder.Code, status, recorder.Body.String())
	}
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("GET %s: decode error body: %v: %s", target, err, recorder.Body.String())
	}
	if body.Error != message {
		t.Fatalf("GET %s: error = %q, want %q", target, body.Error, message)
	}
}

func TestEventFilterEndpointsRejectInvalidParametersWithTheSameMessage(t *testing.T) {
	handler := newAPIContractHandler(t)
	for _, test := range []struct{ query, message string }{
		{"object_type=file&object_types=file", "object_type and object_types cannot be combined"},
		{"hostname=a&hostnames=b", "hostname and hostnames cannot be combined"},
		{"from=nonsense", "from must be an ISO 8601 timestamp"},
		{"to=nonsense", "to must be an ISO 8601 timestamp"},
		{"from=2026-01-09T00:00:00Z&to=2026-01-08T00:00:00Z", "from must be before or equal to to"},
		{"min_date=nonsense", "min_date must be an ISO 8601 timestamp"},
		{"max_date=nonsense", "max_date must be an ISO 8601 timestamp"},
		{"min_date=2026-01-09T00:00:00Z&max_date=2026-01-08T00:00:00Z", "min_date must be before or equal to max_date"},
		// The stored event times are nanoseconds since 1970 in 64 bits; DuckDB
		// failed the whole query for a bound outside them.
		{"from=1601-01-01", "from must be between 1677-09-22T00:00:00Z and 2262-04-11T23:47:16Z"},
		{"from=1677-09-21T23:59:59Z", "from must be between 1677-09-22T00:00:00Z and 2262-04-11T23:47:16Z"},
		{"to=2262-04-12", "to must be between 1677-09-22T00:00:00Z and 2262-04-11T23:47:16Z"},
		{"to=2262-04-11T23:00:00-05:00", "to must be between 1677-09-22T00:00:00Z and 2262-04-11T23:47:16Z"},
		{"min_date=1601-01-01T00:00:00Z", "min_date must be between 1677-09-22T00:00:00Z and 2262-04-11T23:47:16Z"},
		{"max_date=9999-12-31", "max_date must be between 1677-09-22T00:00:00Z and 2262-04-11T23:47:16Z"},
		{"object_type_mode=bad", "object_type_mode must be one of: include, exclude"},
		{"time_kind_mode=bad", "time_kind_mode must be one of: include, exclude"},
		{"time_basis_mode=bad", "time_basis_mode must be one of: include, exclude"},
		{"record_kind_mode=bad", "record_kind_mode must be one of: include, exclude"},
		{"min_score=NaN", "min_score must be a number between 0 and 100"},
		{"min_score=101", "min_score must be a number between 0 and 100"},
		{"min_score=-1", "min_score must be a number between 0 and 100"},
		{"max_score=NaN", "max_score must be a number between 0 and 100"},
		{"max_score=101", "max_score must be a number between 0 and 100"},
		{"max_score=-1", "max_score must be a number between 0 and 100"},
		{"detection_bearing=yes", "detection_bearing must be true or false"},
		{"has_reasons=maybe", "has_reasons must be true or false"},
		{"detection_bearing=true&has_reasons=true", "detection_bearing and has_reasons cannot be combined"},
		{"tag_logic=xor", "tag_logic must be one of: and, or"},
		{"tag=alpha&tags=beta", "tag and tags cannot be combined"},
		{"bookmarked=yes", "bookmarked must be true or false"},
		{"tagged=yes", "tagged must be true or false"},
		{"commented=yes", "commented must be true or false"},
		{"bookmarked_by=robot", "bookmarked_by must contain only human or agent"},
		{"tagged_by=human,robot", "tagged_by must contain only human or agent"},
		{"commented_by=robot", "commented_by must contain only human or agent"},
		{"scan_state=complete&scan_states=complete", "scan_state and scan_states cannot be combined"},
		{"scan_states=bogus", "scan_states must contain only receiving, complete, partial, or unknown"},
		{"scan_state_mode=bad", "scan_state_mode must be one of: include, exclude"},
	} {
		for _, endpoint := range eventFilterEndpoints(handler) {
			t.Run(endpoint.name+"/"+test.query, func(t *testing.T) {
				requireAPIError(t, endpoint.serve, endpoint.path+"?"+test.query, http.StatusBadRequest, test.message)
			})
		}
	}
}

// The ends of the storable range are valid bounds.
func TestEventFilterEndpointsAcceptTheEndsOfTheStorableRange(t *testing.T) {
	handler := newAPIContractHandler(t)
	for _, query := range []string{
		"from=1677-09-22T00:00:00Z&to=2262-04-11T23:47:16Z",
		"min_date=1677-09-22&max_date=2262-04-11",
		"from=1677-09-22T05:00:00%2B05:00",
	} {
		for _, endpoint := range eventFilterEndpoints(handler) {
			t.Run(endpoint.name+"/"+query, func(t *testing.T) {
				requireStatus(t, endpoint.serve, endpoint.path+"?"+query, http.StatusOK)
			})
		}
	}
}

func TestHandleEventsRejectsInvalidPagingAndSelectionWithMessages(t *testing.T) {
	handler := newAPIContractHandler(t)
	for _, test := range []struct{ query, message string }{
		{"limit=0", "limit must be an integer between 1 and 2000"},
		{"limit=2001", "limit must be an integer between 1 and 2000"},
		{"limit=many", "limit must be an integer between 1 and 2000"},
		{"offset=-1", "offset must be an integer between 0 and 10000000"},
		{"offset=10000001", "offset must be an integer between 0 and 10000000"},
		{"sort_by=bogus", "sort_by must be one of: timestamp, score, observation"},
		{"sort_direction=up", "sort_direction must be one of: asc, desc"},
		{"selected_event_id=nope", "invalid selected event ID"},
		{"selected_event_ts=2026-01-08T00:00:00Z", "selected_event_ts requires selected_event_id"},
		{"selected_event_id=0000000000000001&selected_event_ts=nonsense", "selected_event_ts must be an ISO 8601 timestamp"},
		{"include_untimed=yes", "include_untimed must be true or false"},
	} {
		t.Run(test.query, func(t *testing.T) {
			requireAPIError(t, handler.HandleEvents, "/api/events?"+test.query, http.StatusBadRequest, test.message)
		})
	}
}

// Paging and selection belong to the list alone: the other endpoints refuse
// them as unknown parameters. The histograms accept include_untimed, which
// the web UI sends with every filter, and never read it because untimed
// evidence has no histogram position.
func TestEventFilterEndpointsOnlyReadTheirOwnParameters(t *testing.T) {
	handler := newAPIContractHandler(t)
	for _, endpoint := range eventFilterEndpoints(handler) {
		if endpoint.name != "events" {
			for _, param := range []string{"limit", "offset", "sort_by", "sort_direction", "selected_event_id", "selected_event_ts"} {
				t.Run(endpoint.name+"/"+param, func(t *testing.T) {
					requireStatus(t, endpoint.serve, endpoint.path+"?"+param+"=1", http.StatusBadRequest)
				})
			}
		}
		want := http.StatusOK
		if endpoint.name == "events" || endpoint.name == "filtered-counts" {
			want = http.StatusBadRequest
		}
		t.Run(endpoint.name+"/include_untimed", func(t *testing.T) {
			requireStatus(t, endpoint.serve, endpoint.path+"?include_untimed=yes", want)
		})
	}
}

// sharedFilterParameters are the parameters of the event filter that the list,
// the counts and the histograms share, and data_version, which every case
// route reads.
var sharedFilterParameters = []string{
	"bookmarked", "bookmarked_by", "commented", "commented_by", "data_version", "detection_bearing",
	"from", "has_reasons", "hostname", "hostnames", "max_date", "max_score", "min_date", "min_score",
	"object_type", "object_type_mode", "object_types", "q", "record_kind", "record_kind_mode", "record_kinds",
	"scan_state", "scan_state_mode", "scan_states", "tag", "tag_logic", "tagged", "tagged_by", "tags",
	"time_basis", "time_basis_mode", "time_bases", "time_kind_mode", "time_kinds", "to",
}

// A parameter that an endpoint does not read is refused with the parameters
// it accepts. A misspelled filter, such as sort for sort_by, used to answer
// 200 with the unfiltered evidence.
func TestEventFilterEndpointsRejectUnknownParameters(t *testing.T) {
	handler := newAPIContractHandler(t)
	own := map[string][]string{
		"events":           {"include_untimed", "limit", "offset", "selected_event_id", "selected_event_ts", "sort_by", "sort_direction"},
		"filtered-counts":  {"include_untimed"},
		"buckets":          {"bucket", "include_untimed"},
		"buckets-by-type":  {"bucket", "include_untimed"},
		"buckets-by-score": {"bucket", "include_untimed"},
	}
	for _, endpoint := range eventFilterEndpoints(handler) {
		accepted := append(append([]string{}, sharedFilterParameters...), own[endpoint.name]...)
		sort.Strings(accepted)
		suffix := "; " + endpoint.path + " accepts " + strings.Join(accepted, ", ")
		for _, test := range []struct{ query, message string }{
			{"bogus=1", `unknown query parameter "bogus"`},
			{"min_score=0&sort=desc&bogus=1", `unknown query parameters "bogus", "sort"`},
			{"Q=evil", `unknown query parameter "Q"`},
		} {
			t.Run(endpoint.name+"/"+test.query, func(t *testing.T) {
				requireAPIError(t, endpoint.serve, endpoint.path+"?"+test.query, http.StatusBadRequest, test.message+suffix)
			})
		}
	}
}

// Every parameter that web/src/api/client.ts sends to an endpoint stays
// accepted.
func TestEventFilterEndpointsAcceptWhatTheWebClientSends(t *testing.T) {
	handler, ids := newParityHandler(t)
	for _, endpoint := range eventFilterEndpoints(handler) {
		query := webClientEventsQuery()
		query.Set("data_version", "1")
		switch endpoint.name {
		case "events":
			query.Set("selected_event_id", ids[5])
			query.Set("selected_event_ts", "2026-01-08T13:00:00.000Z")
			query.Set("sort_by", "score")
			query.Set("sort_direction", "desc")
			query.Set("limit", "100")
			query.Set("offset", "100")
		case "filtered-counts":
		default:
			query.Set("bucket", "day")
		}
		t.Run(endpoint.name, func(t *testing.T) {
			requireStatus(t, endpoint.serve, endpoint.path+"?"+query.Encode(), http.StatusOK)
		})
	}
}

func requireStatus(t *testing.T, serve http.HandlerFunc, target string, want int) {
	t.Helper()
	recorder := httptest.NewRecorder()
	serve(recorder, httptest.NewRequest(http.MethodGet, target, nil))
	if recorder.Code != want {
		t.Fatalf("GET %s: status = %d, want %d: %s", target, recorder.Code, want, recorder.Body.String())
	}
}

// The histograms accept the bucket sizes the web UI offers. Anything else used
// to reach DuckDB's date_trunc, which answered 500 with the driver's text for
// an unknown unit and built one bucket per event for units like microseconds.
func TestHistogramEndpointsValidateBucketSize(t *testing.T) {
	handler := newAPIContractHandler(t)
	for _, endpoint := range eventFilterEndpoints(handler) {
		if !strings.HasPrefix(endpoint.name, "buckets") {
			continue
		}
		for _, bucket := range []string{"", "minute", "hour", "day", "week", "month", "year"} {
			t.Run(endpoint.name+"/accepts "+bucket, func(t *testing.T) {
				requireStatus(t, endpoint.serve, endpoint.path+"?bucket="+bucket, http.StatusOK)
			})
		}
		t.Run(endpoint.name+"/defaults to hour", func(t *testing.T) {
			requireStatus(t, endpoint.serve, endpoint.path, http.StatusOK)
		})
		for _, bucket := range []string{"bogus", "microseconds", "century", "HOUR", "%20hour", "hours"} {
			t.Run(endpoint.name+"/rejects "+bucket, func(t *testing.T) {
				requireAPIError(t, endpoint.serve, endpoint.path+"?bucket="+bucket, http.StatusBadRequest,
					"bucket must be one of: minute, hour, day, week, month, year")
			})
		}
	}
}

// An annotation filter that matches no event short-circuits every endpoint
// before the event query runs, so these bodies are fixed here, not by storage.
func TestEventFilterEndpointsAnswerAnEmptyAnnotationScopeWithoutQuerying(t *testing.T) {
	handler, ids := newParityHandler(t)
	for _, test := range []struct {
		name, path, query, want string
		serve                   http.HandlerFunc
	}{
		{"events", "/api/events", "tags=does-not-exist",
			`{"events":[],"total":0,"hidden_by_time_range":0,"has_more":false,"offset":0}`, handler.HandleEvents},
		{"events with a selected event", "/api/events", "tags=does-not-exist&selected_event_id=" + ids[2],
			`{"events":[],"total":0,"hidden_by_time_range":0,"has_more":false,"offset":0,"selected_event_matches":false}`, handler.HandleEvents},
		{"filtered-counts", "/api/filtered-counts", "tags=does-not-exist",
			`{"object_types":{},"time_kinds":{},"time_bases":{},"record_kinds":{},"hostnames":{},"scan_states":{}}`, handler.HandleFilteredCounts},
		{"buckets", "/api/buckets", "tags=does-not-exist", `[]`, handler.HandleBuckets},
		{"buckets-by-type", "/api/buckets-by-type", "tags=does-not-exist", `[]`, handler.HandleBucketsByType},
		{"buckets-by-score", "/api/buckets-by-score", "tags=does-not-exist", `[]`, handler.HandleBucketsByScore},
		{"events, filters that intersect to nothing", "/api/events", "bookmarked_by=agent&tagged_by=human&commented_by=human",
			`{"events":[],"total":0,"hidden_by_time_range":0,"has_more":false,"offset":0}`, handler.HandleEvents},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			test.serve(recorder, httptest.NewRequest(http.MethodGet, test.path+"?"+test.query, nil))
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
			}
			if got := recorder.Body.String(); got != test.want+"\n" {
				t.Fatalf("body = %s, want %s", got, test.want)
			}
		})
	}
}

func TestHandleEventsSelectedEventHonorsAnnotationScope(t *testing.T) {
	handler, ids := newParityHandler(t)
	// Events 1, 2 and 4 carry the alpha tag; 1 is the first of them by time.
	for _, test := range []struct {
		name, query string
		selected    int
		wantMatch   bool
		wantFirst   int
	}{
		{"selected event has the tag", "tags=alpha", 2, true, 2},
		{"selected event lacks the tag", "tags=alpha", 5, false, 1},
		{"selected event is bookmarked", "bookmarked=true", 7, true, 7},
		{"selected event is not commented", "commented_by=human", 5, false, 2},
		{"annotation scope is empty", "tags=does-not-exist", 2, false, -1},
	} {
		t.Run(test.name, func(t *testing.T) {
			var response struct {
				Events []struct {
					EventID string `json:"event_id"`
				} `json:"events"`
				SelectedEventMatches *bool `json:"selected_event_matches"`
			}
			getJSON(t, handler.HandleEvents,
				"/api/events?limit=1&selected_event_id="+ids[test.selected]+"&"+test.query, &response)
			if response.SelectedEventMatches == nil || *response.SelectedEventMatches != test.wantMatch {
				t.Fatalf("selected_event_matches = %v, want %t", response.SelectedEventMatches, test.wantMatch)
			}
			if test.wantFirst < 0 {
				if len(response.Events) != 0 {
					t.Fatalf("events = %#v, want none", response.Events)
				}
				return
			}
			if len(response.Events) != 1 || response.Events[0].EventID != ids[test.wantFirst] {
				t.Fatalf("events = %#v, want page starting at event %d (%s)", response.Events, test.wantFirst, ids[test.wantFirst])
			}
		})
	}
}

type eventDecoration struct {
	EventID                string   `json:"event_id"`
	Tags                   []string `json:"tags"`
	Bookmarked             bool     `json:"bookmarked"`
	BookmarkCategories     []string `json:"bookmark_categories"`
	CommentCount           int      `json:"comment_count"`
	ScanState              string   `json:"scan_state"`
	ScanCompletionEvidence string   `json:"scan_completion_evidence"`
}

func (d eventDecoration) sorted() eventDecoration {
	sort.Strings(d.Tags)
	sort.Strings(d.BookmarkCategories)
	return d
}

// Every event row carries its annotation summary and the state of the scan it
// came from, whichever endpoint returned it.
func TestEventRowsCarryAnnotationSummaryAndScanState(t *testing.T) {
	handler, ids := newParityHandler(t)
	var list struct {
		Events []eventDecoration `json:"events"`
	}
	getJSON(t, handler.HandleEvents, "/api/events?limit=2000", &list)
	if len(list.Events) != len(ids) {
		t.Fatalf("list returned %d events, want %d", len(list.Events), len(ids))
	}
	byID := map[string]eventDecoration{}
	for _, event := range list.Events {
		byID[event.EventID] = event.sorted()
	}

	for index, want := range map[int]eventDecoration{
		0: {ScanState: "complete", ScanCompletionEvidence: "reported_complete"},
		2: {Tags: []string{"alpha", "beta"}, CommentCount: 1, ScanState: "receiving", ScanCompletionEvidence: "completion_not_observed"},
		5: {Tags: []string{"beta"}, Bookmarked: true, BookmarkCategories: []string{"agent"}, CommentCount: 1,
			ScanState: "receiving", ScanCompletionEvidence: "completion_not_observed"},
		6: {Tags: []string{"ai-seen", "beta"}, CommentCount: 1, ScanState: "unknown"},
		8: {ScanState: "unknown"},
	} {
		want.EventID = ids[index]
		if got := byID[ids[index]]; !reflect.DeepEqual(got, want) {
			t.Errorf("event %d decoration = %#v, want %#v", index, got, want)
		}
	}

	// The reference-target lookup decorates the events it returns the same way.
	for index, id := range ids {
		var targets struct {
			Events []eventDecoration `json:"events"`
		}
		getJSON(t, handler.HandleReferenceTargets, "/api/reference-targets?target_id="+id, &targets)
		if len(targets.Events) != 1 {
			t.Fatalf("event %d: reference target returned %d events, want 1", index, len(targets.Events))
		}
		if got, want := targets.Events[0].sorted(), byID[id]; !reflect.DeepEqual(got, want) {
			t.Errorf("event %d: reference target decoration = %#v, want %#v (as in the list)", index, got, want)
		}
	}
}

// Closing the annotation store makes every annotation lookup fail, which is how
// the failure messages of the filter pipeline are reached. All endpoints share
// one pipeline, so they share the messages.
func TestEventFilterEndpointsReportAnnotationStoreFailures(t *testing.T) {
	handler, _ := newParityHandler(t)
	if err := handler.annotations.Close(); err != nil {
		t.Fatalf("close annotations: %v", err)
	}
	for _, test := range []struct{ name, query, message string }{
		{"tags", "tags=alpha", "Failed to apply tag filter"},
		{"bookmarks", "bookmarked=true", "Failed to apply bookmark filter"},
		{"any tag", "tagged=true", "Failed to apply tagged filter"},
		{"comments", "commented_by=agent", "Failed to apply commented filter"},
		{"exclusion filters", "min_score=1", "Failed to apply exclusion filters"},
	} {
		for _, endpoint := range eventFilterEndpoints(handler) {
			t.Run(endpoint.name+"/"+test.name, func(t *testing.T) {
				requireAPIError(t, endpoint.serve, endpoint.path+"?"+test.query, http.StatusInternalServerError, test.message)
			})
		}
	}
}

// webClientEventsQuery is what appendEventsFilterParams in
// web/src/api/client.ts produces for a filter with every field set. The values
// select exactly event 5 of the parity fixture.
func webClientEventsQuery() url.Values {
	return url.Values{
		"from":              {"2026-01-08T00:00:00.000Z"},
		"to":                {"2026-01-08T23:59:59.999Z"},
		"min_date":          {"2026-01-01T00:00:00.000Z"},
		"include_untimed":   {"true"},
		"object_types":      {"process,service"},
		"object_type_mode":  {"include"},
		"time_kinds":        {"CREATED"},
		"time_kind_mode":    {"include"},
		"time_bases":        {"occurrence"},
		"time_basis_mode":   {"include"},
		"record_kinds":      {"assessment"},
		"detection_bearing": {"true"},
		"q":                 {"dropper"},
		"tags":              {"beta,alpha"},
		"tag_logic":         {"or"},
		"bookmarked_by":     {"agent"},
		"tagged_by":         {"human"},
		"commented_by":      {"agent"},
		"min_score":         {"90"},
		"hostnames":         {"host-b,host-c"},
		"scan_states":       {"receiving"},
	}
}

// The parsers see the web client's query exactly as the handlers do: every
// parameter lands in its filter field, and include_untimed is left to the two
// handlers that read it.
func TestParseEventFilterMapsTheWebClientQuery(t *testing.T) {
	handler, ids := newParityHandler(t)
	request := httptest.NewRequest(http.MethodGet, "/api/events?"+webClientEventsQuery().Encode(), nil)
	got, empty, apiErr := handler.parseEventFilter(request)
	if apiErr != nil || empty {
		t.Fatalf("parseEventFilter() empty = %t, error = %v", empty, apiErr)
	}
	scan := got.Scan
	got.Scan = nil
	detectionBearing := true
	want := storage.EventsFilter{
		From:             "2026-01-08T00:00:00.000Z",
		To:               "2026-01-08T23:59:59.999Z",
		MinDate:          "2026-01-01T00:00:00.000Z",
		ObjectTypes:      []string{"process", "service"},
		ObjectTypeMode:   "include",
		TimeKinds:        []string{"CREATED"},
		TimeKindMode:     "include",
		TimeBases:        []string{"occurrence"},
		TimeBasisMode:    "include",
		RecordKinds:      []string{"assessment"},
		RecordKindMode:   "include",
		Search:           "dropper",
		Hostnames:        []string{"host-b", "host-c"},
		MinScore:         90,
		DetectionBearing: &detectionBearing,
		EventIDs:         []string{ids[5]},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("filter = %#v\nwant     %#v", got, want)
	}
	if scan == nil || !scan.Active || scan.Exclude || scan.IncludeUnknown ||
		!reflect.DeepEqual(scan.Included, []storage.ScanIdentity{{Hostname: "host-b", ScanID: "scan-b"}}) {
		t.Errorf("scan filter = %#v, want an include of host-b/scan-b", scan)
	}
}

func TestParseEventPageMapsTheWebClientQuery(t *testing.T) {
	for _, test := range []struct {
		name  string
		query url.Values
		want  eventPage
	}{
		{"defaults", url.Values{}, eventPage{limit: 100, sortBy: "timestamp"}},
		{"every field", url.Values{
			"selected_event_id": {"0000000000000006"},
			"selected_event_ts": {"2026-01-08T13:00:00.000Z"},
			"sort_by":           {"score"},
			"sort_direction":    {"desc"},
			"limit":             {"50"},
			"offset":            {"100"},
		}, eventPage{
			limit: 50, offset: 100, sortBy: "score", sortDescending: true,
			selectedEventID: "0000000000000006", selectedEventTS: "2026-01-08T13:00:00.000Z",
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, apiErr := parseEventPage(httptest.NewRequest(http.MethodGet, "/api/events?"+test.query.Encode(), nil))
			if apiErr != nil {
				t.Fatalf("parseEventPage() error = %v", apiErr)
			}
			if got != test.want {
				t.Errorf("page = %#v, want %#v", got, test.want)
			}
		})
	}
}

// perturbation replaces one parameter of the web client query with a value that
// excludes event 5. facet names the filtered-counts facet that parameter
// belongs to: a facet shows its own alternatives, so only the others must empty.
type perturbation struct{ param, value, facet string }

// For every parameter the web client can send, replacing its value with one
// that excludes event 5 must empty every view: none of them may be dropped.
func TestEveryWebClientFilterParameterIsApplied(t *testing.T) {
	handler, ids := newParityHandler(t)

	singular := webClientEventsQuery()
	for _, param := range []string{"object_types", "object_type_mode", "hostnames"} {
		singular.Del(param)
	}
	singular.Set("object_type", "process")
	singular.Set("hostname", "host-b")

	for _, shape := range []struct {
		name          string
		query         url.Values
		perturbations []perturbation
	}{
		{"plural", webClientEventsQuery(), []perturbation{
			{"from", "2026-01-08T14:00:00.000Z", ""},
			{"to", "2026-01-08T12:00:00.000Z", ""},
			{"min_date", "2026-02-01T00:00:00.000Z", ""},
			{"object_types", "file,service", "object_types"},
			{"object_type_mode", "exclude", "object_types"},
			{"time_kinds", "MODIFIED", "time_kinds"},
			{"time_kind_mode", "exclude", "time_kinds"},
			{"time_bases", "artifact", "time_bases"},
			{"time_basis_mode", "exclude", "time_bases"},
			{"record_kinds", "message", "record_kinds"},
			{"detection_bearing", "false", ""},
			{"q", "plain", ""},
			{"tags", "alpha", ""},
			{"tag_logic", "and", ""},
			{"bookmarked_by", "human", ""},
			{"tagged_by", "agent", ""},
			{"commented_by", "human", ""},
			{"min_score", "95", ""},
			{"hostnames", "host-a,host-c", "hostnames"},
			{"scan_states", "complete", "scan_states"},
		}},
		{"singular", singular, []perturbation{
			{"object_type", "file", "object_types"},
			{"hostname", "host-a", "hostnames"},
		}},
	} {
		t.Run(shape.name, func(t *testing.T) {
			// The annotation filters alone select event 5, so every facet counts it.
			requireEventViewsExcept(t, handler, shape.query.Encode(), 1)
			var list struct {
				Events []struct {
					EventID string `json:"event_id"`
				} `json:"events"`
			}
			getJSON(t, handler.HandleEvents, "/api/events?"+shape.query.Encode(), &list)
			if len(list.Events) != 1 || list.Events[0].EventID != ids[5] {
				t.Fatalf("events = %#v, want only event 5 (%s)", list.Events, ids[5])
			}
			for _, change := range shape.perturbations {
				t.Run(change.param, func(t *testing.T) {
					query := url.Values{}
					for param, values := range shape.query {
						query[param] = values
					}
					query.Set(change.param, change.value)
					requireEventViewsExcept(t, handler, query.Encode(), 0, change.facet)
				})
			}
		})
	}
}
