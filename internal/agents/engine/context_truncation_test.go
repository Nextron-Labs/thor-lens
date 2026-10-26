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
// events, of which get_events_around_time returns the limit nearest, and
// find_related_events answers with the related groups.
type neighborhoodCase struct {
	windowTotal int
	related     map[string]any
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
			limit := 50
			if value, ok := request.Params.Arguments["limit"].(float64); ok {
				limit = int(value)
			}
			events := neighborhoodEvents("temporal", pivot, min(limit, answers.windowTotal))
			result = map[string]any{
				"events": events, "count": len(events),
				"total": answers.windowTotal, "has_more": answers.windowTotal > len(events),
			}
		case "find_related_events":
			result = answers.related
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
			server := newNeighborhoodServer(t, pivot, test.answers)
			engine, model := newContextGapEngine(mcpclient.NewClient(server.URL), nil)

			if err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: pivot.EventID}); err != nil {
				t.Fatalf("investigateEvent() error = %v", err)
			}
			for _, request := range []struct {
				name string
				sent llm.EventData
			}{{"analyze", model.analyzed}, {"decide", model.decided}} {
				name, gaps := request.name, modelVisibleGaps(t, request.sent)
				if len(gaps) != len(test.want) {
					t.Fatalf("%s request evidence_gaps = %#v, want %d note(s) containing %q", name, gaps, len(test.want), test.want)
				}
				for index, texts := range test.want {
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
		})
	}
}
