package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// neighborhoodCase is how the MCP endpoint of
// newNeighborhoodServer answers: every temporal window holds windowTotal
// events, of which get_events_around_time returns the limit nearest,
// find_related_events answers with the related groups, or with relatedFor
// its arguments when it is set, and get_log_line_neighborhood with logLines.
type neighborhoodCase struct {
	windowTotal int
	related     map[string]any
	relatedFor  func(arguments map[string]any) map[string]any
	logLines    map[string]any
}

// intArgument is the integer argument name of a tool request, or fallback.
func intArgument(arguments map[string]any, name string, fallback int) int {
	if value, ok := arguments[name].(float64); ok {
		return int(value)
	}
	return fallback
}

// newNeighborhoodServer is an MCP endpoint that serves the analyzed event
// and its neighborhoods, so the engine reads them through the real client.
func newNeighborhoodServer(t *testing.T, pivot mcpclient.Event, answers neighborhoodCase) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     int64 `json:"id"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var result any
		isError := false
		switch request.Params.Name {
		case "get_event":
			result = pivot
		case "get_events_around_time":
			limit := intArgument(request.Params.Arguments, "limit", 50)
			events := neighborhoodEvents("temporal", pivot, min(limit, answers.windowTotal))
			result = map[string]any{
				"events": events, "count": len(events),
				"total": answers.windowTotal, "has_more": answers.windowTotal > len(events),
			}
		case "find_related_events":
			result = answers.related
			if answers.relatedFor != nil {
				result = answers.relatedFor(request.Params.Arguments)
			}
		case "get_log_line_neighborhood":
			result = answers.logLines
		default:
			isError = true
			result = map[string]any{"error": "unexpected tool " + request.Params.Name}
		}
		text, err := json.Marshal(result)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      request.ID,
			"result": map[string]any{
				"isError": isError,
				"content": []map[string]any{{"type": "text", "text": string(text)}},
			},
		})
	}))
	t.Cleanup(server.Close)
	return server
}

// neighborhoodEvents returns count events of the pivot's scan, one second
// apart around the pivot.
func neighborhoodEvents(prefix string, pivot mcpclient.Event, count int) []mcpclient.Event {
	events := make([]mcpclient.Event, 0, count)
	for index := range count {
		offset := time.Duration(index/2+1) * time.Second
		if index%2 == 1 {
			offset = -offset
		}
		events = append(events, mcpclient.Event{
			EventID: fmt.Sprintf("%s-%04d", prefix, index), ObjectType: "file", Title: "Neighbor file",
			Entity: fmt.Sprintf(`C:\Data\%s-%04d.txt`, prefix, index), Hostname: pivot.Hostname, ScanID: pivot.ScanID,
			Timestamp: pivot.Timestamp.Add(offset), TimeKind: "MODIFIED", TsPrecision: "second",
		})
	}
	return events
}

// relatedGroup is one group of a find_related_events answer.
func relatedGroup(events []mcpclient.Event, hasMore bool, reason, warning string) map[string]any {
	group := map[string]any{"events": events, "count": len(events), "has_more": hasMore}
	if reason != "" {
		group["reason"] = reason
	}
	if warning != "" {
		group["warning"] = warning
	}
	return group
}

func relatedAnswer(reference, entity, temporal map[string]any) map[string]any {
	return map[string]any{
		"scope": map[string]any{
			"mode": "source_scan", "hostname": "HOST-A", "scan_id": "scan-1",
			"reference_matches": "case_for_explicit_references; source_scan_for_shared_characteristics",
			"entity_matches":    "source_scan", "temporal_matches": "source_scan",
			"note": "Entity, temporal, shared-object, and shared-target matches are restricted to the pivot source scan.",
		},
		"reference_matches": reference,
		"entity_matches":    entity,
		"temporal_matches":  temporal,
	}
}

// modelVisibleGaps decodes investigation_context.evidence_gaps from the JSON
// the model receives.
func modelVisibleGaps(t *testing.T, data llm.EventData) []string {
	t.Helper()
	payload, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	var visible struct {
		Investigation struct {
			EvidenceGaps []string `json:"evidence_gaps"`
		} `json:"investigation_context"`
	}
	if err := json.Unmarshal(payload, &visible); err != nil {
		t.Fatal(err)
	}
	return visible.Investigation.EvidenceGaps
}

// A neighborhood cut at its limit must not read as complete: the model is
// told which list was cut, how many events it holds in total when the server
// says so, and why a related group left matches out. The trace records what
// the model was told.
func TestCutContextNeighborhoodIsShownToTheModel(t *testing.T) {
	pivot := timedContextGapFinding()
	pivot.ScanID = "scan-1"
	reference := neighborhoodEvents("reference", pivot, 2)
	entity := neighborhoodEvents("entity", pivot, 24)
	temporal := neighborhoodEvents("related-temporal", pivot, 24)
	const (
		limitReason   = "result limit reached by reference matches"
		targetWarning = "The source event references 80 distinct target IDs; only the first 64 in sorted order were searched for source_reference_target and shared_reference_target matches."
	)
	complete := relatedAnswer(
		relatedGroup(reference, false, "", ""),
		relatedGroup(entity, false, "", ""),
		relatedGroup(temporal, false, "", ""))

	tests := []struct {
		name    string
		answers neighborhoodCase
		// want lists the texts each note must contain, one entry per note.
		want [][]string
	}{
		{
			name:    "complete neighborhood",
			answers: neighborhoodCase{windowTotal: 120, related: complete},
		},
		{
			name:    "temporal window cut",
			answers: neighborhoodCase{windowTotal: 1200, related: complete},
			want:    [][]string{{"temporal context within ±1 minutes", "the window holds 1200 events", "only the nearest 500"}},
		},
		{
			name: "related temporal matches cut",
			answers: neighborhoodCase{windowTotal: 120, related: relatedAnswer(
				relatedGroup(reference, false, "", ""),
				relatedGroup(entity, false, "", ""),
				relatedGroup(temporal, true, "", ""))},
			want: [][]string{{"linked and reference-related events", "50 were retrieved", "temporal matches"}},
		},
		{
			name: "reference matches fill the limit",
			answers: neighborhoodCase{windowTotal: 120, related: relatedAnswer(
				relatedGroup(neighborhoodEvents("reference", pivot, 50), true, "", targetWarning),
				relatedGroup(nil, true, limitReason, ""),
				relatedGroup(nil, true, limitReason, ""))},
			want: [][]string{{
				"linked and reference-related events", "50 were retrieved",
				"reference matches (" + targetWarning + ")",
				"entity matches (" + limitReason + ")",
				"temporal matches (" + limitReason + ")",
			}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			investigateNeighborhood(t, pivot, test.answers, test.want)
		})
	}
}

// investigateNeighborhood analyzes pivot with the neighborhoods of answers
// and checks that the model read one evidence gap per entry of want, each
// containing that entry's texts, that the trace records what the model was
// told, and that the model input stayed within the evidence budget. It
// returns the model, which recorded what it read.
func investigateNeighborhood(t *testing.T, pivot mcpclient.Event, answers neighborhoodCase, want [][]string) *redactionRecordingModel {
	t.Helper()
	server := newNeighborhoodServer(t, pivot, answers)
	engine, model := newContextGapEngine(mcpclient.NewClient(server.URL), nil)

	if err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: pivot.EventID}); err != nil {
		t.Fatalf("investigateEvent() error = %v", err)
	}
	for _, request := range []struct {
		name string
		sent llm.EventData
	}{{"analyze", model.analyzed}, {"decide", model.decided}} {
		name, gaps := request.name, modelVisibleGaps(t, request.sent)
		if len(gaps) != len(want) {
			t.Fatalf("%s request evidence_gaps = %#v, want %d note(s) containing %q", name, gaps, len(want), want)
		}
		for index, texts := range want {
			for _, text := range texts {
				if !strings.Contains(gaps[index], text) {
					t.Fatalf("%s request evidence_gaps[%d] = %q, want it to contain %q", name, index, gaps[index], text)
				}
			}
		}
	}
	var traced []string
	for _, entry := range engine.thinkingLog.GetAll() {
		if entry.Kind == "context_query_cut" && entry.EventID == pivot.EventID && entry.TodoID == "todo" {
			traced = append(traced, entry.Details)
		}
	}
	if gaps := modelVisibleGaps(t, model.analyzed); !slices.Equal(traced, gaps) {
		t.Fatalf("context_query_cut trace details = %q, want the notes the model read, %q", traced, gaps)
	}

	_, maxBytes := engine.evidenceLimits()
	sent := encodedSize(model.analyzed)
	for _, contextEvent := range model.context {
		sent += encodedSize(contextEvent)
	}
	if sent > maxBytes {
		t.Fatalf("model input = %d bytes, budget %d bytes", sent, maxBytes)
	}
	return model
}

// An untimed log line gets its neighboring source lines instead of a temporal
// window, and a neighborhood that the limit cut must not read as complete
// either.
func TestCutLogLineNeighborhoodIsShownToTheModel(t *testing.T) {
	pivot := mcpclient.Event{
		EventID: "finding", Hostname: "HOST-A", ScanID: "scan-1", ObjectType: "log line",
		Title: "Suspicious request", Entity: "/var/log/apache2/access.log", Score: 80,
		TimeKind: "UNTIMED", TsPrecision: "none", LineIndex: 500,
	}
	// Untimed evidence has no temporal matches.
	untimed := relatedAnswer(
		relatedGroup(neighborhoodEvents("reference", pivot, 2), false, "", ""),
		relatedGroup(nil, false, "", ""),
		relatedGroup(nil, false, "source event is untimed", ""))

	for _, test := range []struct {
		name  string
		total int
		want  [][]string
	}{
		{name: "complete neighborhood", total: 30},
		{
			name: "neighborhood cut", total: 120,
			want: [][]string{{"neighboring source log lines within ±20 lines", "120", "only the nearest 50"}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			lines := logLineNeighbors(pivot, min(test.total, 50))
			investigateNeighborhood(t, pivot, neighborhoodCase{related: untimed, logLines: map[string]any{
				"pivot": pivot, "events": lines, "count": len(lines),
				"total": test.total, "has_more": test.total > len(lines), "radius": 20,
				"include_pivot": false, "ordering": "line_distance,line_index,event_id",
			}}, test.want)
		})
	}
}

// logLineNeighbors returns count untimed lines of the pivot's log file,
// nearest first.
func logLineNeighbors(pivot mcpclient.Event, count int) []mcpclient.Event {
	lines := make([]mcpclient.Event, 0, count)
	for index := range count {
		offset := int64(index/2 + 1)
		if index%2 == 1 {
			offset = -offset
		}
		lines = append(lines, mcpclient.Event{
			EventID: fmt.Sprintf("line-%04d", index), ObjectType: "log line", Title: "Access log line",
			Entity: pivot.Entity, Hostname: pivot.Hostname, ScanID: pivot.ScanID, TimeKind: "UNTIMED", TsPrecision: "none",
			LineIndex: pivot.LineIndex + offset, LineOffset: offset, LineDistance: max(offset, -offset),
		})
	}
	return lines
}

// A pivot whose reference target many events share, such as an event log
// file, or a process with many children, has more reference matches than the
// related limit. They must not take all of it: the entity and temporal
// matches are searched too, and the other events of the pivot's entity reach
// the model ahead of the matches that only share a reference target.
func TestManyReferenceMatchesLeaveRoomForEntityAndTemporalMatches(t *testing.T) {
	pivot := timedContextGapFinding()
	pivot.ScanID = "scan-1"
	// Other objects with the pivot's entity, such as processes started from
	// the file.
	sameEntity := neighborhoodEvents("entity", pivot, 4)
	for index := range sameEntity {
		sameEntity[index].ObjectID = "object-" + sameEntity[index].EventID
		sameEntity[index].Entity = pivot.Entity
	}
	const limitReason = "result limit reached by reference matches"
	var requested map[string]any
	answers := neighborhoodCase{windowTotal: 120, relatedFor: func(arguments map[string]any) map[string]any {
		requested = arguments
		// find_related_events as the server answers it for an event with
		// hundreds of reference matches: they come first, up to
		// reference_limit (default and at most: limit), and the entity and
		// temporal matches share the rest of the limit.
		limit := intArgument(arguments, "limit", 50)
		reference := neighborhoodEvents("reference", pivot, min(intArgument(arguments, "reference_limit", limit), limit))
		for index := range reference {
			reference[index].MatchTypes = []string{"shared_reference_target"}
		}
		remaining := limit - len(reference)
		if remaining == 0 {
			return relatedAnswer(relatedGroup(reference, true, "", ""),
				relatedGroup(nil, true, limitReason, ""), relatedGroup(nil, true, limitReason, ""))
		}
		entity := sameEntity[:min(len(sameEntity), remaining)]
		return relatedAnswer(relatedGroup(reference, true, "", ""),
			relatedGroup(entity, false, "", ""),
			relatedGroup(neighborhoodEvents("related-temporal", pivot, remaining-len(entity)), true, "", ""))
	}}

	model := investigateNeighborhood(t, pivot, answers, [][]string{
		{"linked and reference-related events are incomplete", "more may exist among the reference matches and temporal matches"},
	})
	read := make(map[string]bool, len(model.context))
	for _, contextEvent := range model.context {
		read[contextEvent.EventID] = true
	}
	for _, event := range sameEntity {
		if !read[event.EventID] {
			t.Errorf("the model did not read entity match %s; find_related_events arguments %v", event.EventID, requested)
		}
	}
}
