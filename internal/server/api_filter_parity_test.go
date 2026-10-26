package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// The event list, the facet counts and the three histograms are views of one
// filter: for the same query they must describe the same set of events. These
// tests send each query to all of them.

type parityEvent struct {
	objectType string
	hostname   string
	score      int
	at         string
	timeKind   string
	timeBasis  string
	recordKind string
	title      string
}

// parityEvents is the fixture. IDs are %016x of position+1, so event 5 is
// 0000000000000006. Hosts map to scans: host-a -> scan-a (complete),
// host-b -> scan-b (receiving), host-c -> scan-c and the empty host have no
// scan in meta.json (unknown).
//
// Annotations (event numbers are positions in this slice):
//
//	tag alpha (human): 1 2 4      tag beta (human): 2 5 6      tag ai-seen (agent): 3 6
//	bookmark (human):  1 4        bookmark (agent): 5 7
//	comment (human):   2          comment (agent):  5 6
var parityEvents = []parityEvent{
	{"file", "host-a", 0, "2026-01-06T08:00:00Z", "CREATED", timeline.TimeBasisArtifact, "assessment", "plain-0"},
	{"file", "host-a", 40, "2026-01-06T09:00:00Z", "MODIFIED", timeline.TimeBasisArtifact, "assessment", "plain-1"},
	{"file", "host-b", 70, "2026-01-07T10:00:00Z", "MODIFIED", timeline.TimeBasisArtifact, "assessment", "dropper-2"},
	{"registry key", "host-a", 55, "2026-01-07T11:00:00Z", "MODIFIED", timeline.TimeBasisOccurrence, "assessment", "plain-3"},
	{"registry key", "host-b", 80, "2026-01-07T12:00:00Z", "CREATED", timeline.TimeBasisOccurrence, "assessment", "plain-4"},
	{"process", "host-b", 90, "2026-01-08T13:00:00Z", "CREATED", timeline.TimeBasisOccurrence, "assessment", "dropper-5"},
	{"process", "host-c", 100, "2026-01-08T14:00:00Z", "CREATED", timeline.TimeBasisArtifact, "assessment", "plain-6"},
	{"service", "host-c", 60, "2026-01-08T15:00:00Z", "MODIFIED", timeline.TimeBasisArtifact, "message", "plain-7"},
	{"service", "", 30, "2026-01-09T16:00:00Z", "MODIFIED", timeline.TimeBasisArtifact, "assessment", "dropper-8"},
	{"file", "host-c", 75, "2026-01-09T17:00:00Z", "CREATED", timeline.TimeBasisArtifact, "assessment", "plain-9"},
}

// newParityHandler imports parityEvents, annotates them as documented above and
// returns the handler with the event IDs in fixture order.
func newParityHandler(t *testing.T) (*APIHandler, []string) {
	t.Helper()
	caseDir := t.TempDir()
	writer, err := storage.NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	ids := make([]string, len(parityEvents))
	for index, event := range parityEvents {
		at, err := time.Parse(time.RFC3339, event.at)
		if err != nil {
			t.Fatalf("parse fixture time %q: %v", event.at, err)
		}
		reasons, scanID := "", ""
		if event.score > 0 {
			reasons = fmt.Sprintf(`[{"signature":{"score":%d}}]`, event.score)
		}
		if event.hostname != "" {
			scanID = "scan-" + strings.TrimPrefix(event.hostname, "host-")
		}
		ids[index] = fmt.Sprintf("%016x", index+1)
		if err := writer.Write(timeline.Event{
			EventID: ids[index], ObjectID: ids[index], Ts: at, TsPrecision: "second",
			TimeKind: event.timeKind, TimeBasis: event.timeBasis, ObjectType: event.objectType,
			Title: event.title, Entity: event.title, RawObject: `{}`, RawReasons: reasons,
			RecordKind: event.recordKind, Score: event.score, Hostname: event.hostname, ScanID: scanID,
		}); err != nil {
			t.Fatalf("Write(%s) error = %v", ids[index], err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	meta := &timeline.CaseMeta{CaseName: "parity", Ingestion: &timeline.IngestionMeta{
		Lifecycle: "open",
		Scans: []timeline.IngestionScanMeta{
			{ScanEvidence: timeline.ScanEvidence{Hostname: "host-a", ScanID: "scan-a", FinishObserved: true}},
			{ScanEvidence: timeline.ScanEvidence{Hostname: "host-b", ScanID: "scan-b"}},
		},
	}}
	if err := meta.Save(caseDir); err != nil {
		t.Fatalf("save meta: %v", err)
	}

	query, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	t.Cleanup(func() { _ = query.Close() })
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = annotations.Close() })

	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("annotate fixture: %v", err)
		}
	}
	human, agent := storage.AnnotationCategoryHuman, storage.AnnotationCategoryAgent
	for _, tag := range []struct {
		name   string
		events []int
	}{{"alpha", []int{1, 2, 4}}, {"beta", []int{2, 5, 6}}} {
		for _, event := range tag.events {
			check(annotations.AddTag(ids[event], tag.name, human))
		}
	}
	for _, event := range []int{3, 6} {
		check(annotations.AddTag(ids[event], "ai-seen", agent))
	}
	for _, event := range []int{1, 4} {
		check(annotations.SetBookmarkWithCategory(ids[event], "", human))
	}
	for _, event := range []int{5, 7} {
		check(annotations.SetBookmarkWithCategory(ids[event], "", agent))
	}
	check(annotations.AddCommentWithCategory(ids[2], "human note", human))
	for _, event := range []int{5, 6} {
		check(annotations.AddCommentWithCategory(ids[event], "agent note", agent))
	}
	return NewAPIHandler(query, annotations, caseDir, nil), ids
}

// eventViews is what the read endpoints report for one query.
type eventViews struct {
	listTotal int64
	listRows  int
	facets    map[string]int64 // /api/filtered-counts: events counted per facet
	timeline  int64            // /api/buckets
	byType    int64            // /api/buckets-by-type
	byScore   int64            // /api/buckets-by-score
}

var countFacets = []string{"object_types", "time_kinds", "time_bases", "record_kinds", "hostnames", "scan_states"}

// facetsFilteredBy returns the /api/filtered-counts facets that the query
// itself filters on. A facet keeps its own alternatives visible by design, so
// it does not add up to the filtered total.
func facetsFilteredBy(t *testing.T, query string) []string {
	t.Helper()
	values, err := url.ParseQuery(query)
	if err != nil {
		t.Fatalf("parse query %q: %v", query, err)
	}
	var facets []string
	for _, facet := range []struct {
		name   string
		params []string
	}{
		{"object_types", []string{"object_type", "object_types"}},
		{"time_kinds", []string{"time_kinds"}},
		{"time_bases", []string{"time_bases", "time_basis"}},
		{"record_kinds", []string{"record_kinds", "record_kind"}},
		{"hostnames", []string{"hostname", "hostnames"}},
		{"scan_states", []string{"scan_states", "scan_state"}},
	} {
		for _, param := range facet.params {
			if values.Has(param) {
				facets = append(facets, facet.name)
				break
			}
		}
	}
	return facets
}

func getJSON(t *testing.T, serve http.HandlerFunc, target string, into any) {
	t.Helper()
	recorder := httptest.NewRecorder()
	serve(recorder, httptest.NewRequest(http.MethodGet, target, nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET %s: status = %d, want 200: %s", target, recorder.Code, recorder.Body.String())
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), into); err != nil {
		t.Fatalf("GET %s: decode: %v: %s", target, err, recorder.Body.String())
	}
}

func queryEventViews(t *testing.T, handler *APIHandler, query string) eventViews {
	t.Helper()
	var views eventViews

	var list struct {
		Total  int64             `json:"total"`
		Events []json.RawMessage `json:"events"`
	}
	getJSON(t, handler.HandleEvents, "/api/events?limit=2000&"+query, &list)
	views.listTotal, views.listRows = list.Total, len(list.Events)

	var counts storage.FilteredCountsResult
	getJSON(t, handler.HandleFilteredCounts, "/api/filtered-counts?"+query, &counts)
	views.facets = map[string]int64{}
	for facet, counted := range map[string]map[string]int64{
		"object_types": counts.ObjectTypes, "time_kinds": counts.TimeKinds, "time_bases": counts.TimeBases,
		"record_kinds": counts.RecordKinds, "hostnames": counts.Hostnames, "scan_states": counts.ScanStates,
	} {
		for _, count := range counted {
			views.facets[facet] += count
		}
	}

	var perDay []storage.Bucket
	getJSON(t, handler.HandleBuckets, "/api/buckets?bucket=day&"+query, &perDay)
	for _, bucket := range perDay {
		views.timeline += bucket.Count
	}
	var byType []storage.BucketByType
	getJSON(t, handler.HandleBucketsByType, "/api/buckets-by-type?bucket=day&"+query, &byType)
	for _, bucket := range byType {
		views.byType += bucket.Total
	}
	var byScore []storage.ScoreBucket
	getJSON(t, handler.HandleBucketsByScore, "/api/buckets-by-score?bucket=day&"+query, &byScore)
	for _, bucket := range byScore {
		views.byScore += bucket.Count
	}
	return views
}

// requireEventViews expects every view to describe want events, apart from the
// facets the query itself filters on.
func requireEventViews(t *testing.T, handler *APIHandler, query string, want int64) {
	t.Helper()
	requireEventViewsExcept(t, handler, query, want, facetsFilteredBy(t, query)...)
}

// requireEventViewsExcept fails once per disagreeing view, so a single run
// shows exactly which endpoints diverge from the expected event count.
func requireEventViewsExcept(t *testing.T, handler *APIHandler, query string, want int64, exemptFacets ...string) {
	t.Helper()
	views := queryEventViews(t, handler, query)
	if views.listTotal != want {
		t.Errorf("/api/events total = %d, want %d", views.listTotal, want)
	}
	if int64(views.listRows) != want {
		t.Errorf("/api/events returned %d rows, want %d", views.listRows, want)
	}
	for _, facet := range countFacets {
		if !slices.Contains(exemptFacets, facet) && views.facets[facet] != want {
			t.Errorf("/api/filtered-counts %s add up to %d, want %d", facet, views.facets[facet], want)
		}
	}
	for _, histogram := range []struct {
		name  string
		total int64
	}{
		{"/api/buckets", views.timeline}, {"/api/buckets-by-type", views.byType}, {"/api/buckets-by-score", views.byScore},
	} {
		if histogram.total != want {
			t.Errorf("%s add up to %d, want %d", histogram.name, histogram.total, want)
		}
	}
}

var parityCases = []struct {
	name  string
	query string
	want  int64
}{
	{"no filter", "", 10},
	{"search", "q=dropper", 3},
	{"search matching most events", "q=plain", 7},

	{"min_score", "min_score=60", 6},
	{"min_score at the top of the range", "min_score=100", 1},
	{"max_score", "max_score=75", 7},
	{"max_score of zero keeps unscored events", "max_score=0", 1},
	{"score range", "min_score=40&max_score=80", 6},
	{"inverted score range", "min_score=80&max_score=60", 0},
	{"detection_bearing", "detection_bearing=true", 9},
	{"has_reasons alias", "has_reasons=false", 1},

	{"one tag", "tags=alpha", 3},
	{"tags with or", "tags=alpha,beta", 5},
	{"tags with and", "tags=alpha,beta&tag_logic=and", 1},
	{"tag nobody has", "tags=does-not-exist", 0},
	{"any tag", "tagged=true", 6},
	{"tagged by humans", "tagged_by=human", 5},
	{"tagged by agents", "tagged_by=agent", 2},
	{"tagged by either", "tagged_by=human,agent", 6},
	{"any bookmark", "bookmarked=true", 4},
	{"bookmarked by humans", "bookmarked_by=human", 2},
	{"bookmarked by agents", "bookmarked_by=agent", 2},
	{"any comment", "commented=true", 3},
	{"commented by humans", "commented_by=human", 1},
	{"commented by agents", "commented_by=agent", 2},
	{"annotation filters intersect", "bookmarked_by=agent&commented_by=agent", 1},
	{"tag and bookmark origin", "tags=alpha&bookmarked_by=human", 2},
	{"agent tag and agent comment", "tagged_by=agent&commented_by=agent", 1},
	{"annotation filters without overlap", "bookmarked_by=agent&tagged_by=human&commented_by=human", 0},

	{"one host", "hostname=host-b", 3},
	{"hosts", "hostnames=host-a,host-c", 6},
	{"unknown host", "hostnames=%28unknown%29", 1},
	{"object type", "object_type=registry+key", 2},
	{"object types", "object_types=file,process", 6},
	{"excluded object types", "object_types=file,process&object_type_mode=exclude", 4},
	{"time kinds", "time_kinds=CREATED", 5},
	{"excluded time kinds", "time_kinds=CREATED&time_kind_mode=exclude", 5},
	{"time bases", "time_bases=occurrence", 3},
	{"excluded time basis alias", "time_basis=occurrence&time_basis_mode=exclude", 7},
	{"record kinds", "record_kinds=message", 1},
	{"excluded record kind alias", "record_kind=assessment&record_kind_mode=exclude", 1},

	{"scan state", "scan_states=complete", 3},
	{"scan state alias", "scan_state=receiving", 3},
	{"unknown scan state", "scan_states=unknown", 4},
	{"scan states", "scan_states=complete,receiving", 6},
	{"excluded scan state", "scan_states=complete&scan_state_mode=exclude", 7},

	{"time range", "from=2026-01-07T00:00:00Z&to=2026-01-07T23:59:59Z", 3},
	{"time range without end", "from=2026-01-08T00:00:00Z", 5},
	{"time range without start", "to=2026-01-06T23:59:59Z", 2},
	{"configured date range", "min_date=2026-01-07T00:00:00Z&max_date=2026-01-08T23:59:59Z", 6},

	{"score, host, type and tag", "min_score=40&hostnames=host-a,host-b&object_types=file,registry+key&tags=alpha,beta", 3},
	{"time range and bookmark", "from=2026-01-07T00:00:00Z&to=2026-01-08T23:59:59Z&bookmarked=true", 3},
	{"reasons and host", "has_reasons=true&hostnames=host-a", 2},
}

func TestEventFilterParityAcrossListCountsAndHistograms(t *testing.T) {
	handler, _ := newParityHandler(t)
	for _, test := range parityCases {
		t.Run(test.name, func(t *testing.T) {
			requireEventViews(t, handler, test.query, test.want)
		})
	}
}

// The reported case: with scores 70, 80 and 90, max_score=75 listed all three
// events while the counts and histograms described one.
func TestEventListAppliesMaxScoreLikeTheOtherEndpoints(t *testing.T) {
	handler := newAPIContractHandler(t)
	for _, test := range []struct {
		query string
		want  int64
	}{
		{"max_score=75", 1},
		{"max_score=90", 3},
		{"max_score=69", 0},
		{"max_score=0", 0},
		{"min_score=75&max_score=85", 1},
	} {
		t.Run(test.query, func(t *testing.T) {
			requireEventViews(t, handler, test.query, test.want)
		})
	}
}

func TestEventFilterParityHonorsExclusionFilters(t *testing.T) {
	handler, _ := newParityHandler(t)
	// "dropper" removes events 2, 5 and 8 from every view.
	if _, _, err := handler.annotations.AddExclusionFilter("dropper", "entity"); err != nil {
		t.Fatalf("AddExclusionFilter() error = %v", err)
	}
	for _, test := range []struct {
		query string
		want  int64
	}{
		{"", 7},
		{"min_score=60", 4},
		{"tags=alpha,beta", 3},
		{"hostnames=host-b", 1},
	} {
		t.Run(test.query, func(t *testing.T) {
			requireEventViews(t, handler, test.query, test.want)
		})
	}
}

// A tag name may contain a comma. The UI sends one tag parameter per selected
// tag, so "C2, beacon" stays one tag under both tag logics. The
// comma-separated tags parameter keeps its meaning for existing callers, so it
// still reads that name as the two tags "C2" and "beacon".
func TestTagFilterWithComma(t *testing.T) {
	handler, ids := newParityHandler(t)
	for _, tag := range []struct {
		name   string
		events []int
	}{{"C2, beacon", []int{0, 1, 7}}, {"C2", []int{3}}, {"beacon", []int{8}}} {
		for _, event := range tag.events {
			if err := handler.annotations.AddTag(ids[event], tag.name, storage.AnnotationCategoryHuman); err != nil {
				t.Fatalf("AddTag(%s, %q) error = %v", ids[event], tag.name, err)
			}
		}
	}
	// alpha is on events 1, 2 and 4 (see parityEvents).
	for _, test := range []struct {
		name  string
		query string
		want  int64
	}{
		{"one tag with a comma", "tag=C2%2C+beacon", 3},
		{"with or", "tag=C2%2C+beacon&tag=alpha&tag_logic=or", 5},
		{"with and", "tag=C2%2C+beacon&tag=alpha&tag_logic=and", 1},
		{"and with a part of the name", "tag=C2%2C+beacon&tag=C2&tag_logic=and", 0},
		{"blank values are ignored", "tag=C2%2C+beacon&tag=+&tag_logic=and", 3},
		{"tags stays comma-separated", "tags=C2%2C+beacon", 2},
		{"tags stays comma-separated with and", "tags=C2%2C+beacon&tag_logic=and", 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			requireEventViews(t, handler, test.query, test.want)
		})
	}
}
