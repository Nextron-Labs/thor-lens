package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// The web UI offers Undo for an added exclusion or tag by removing it again.
// Adding something that already exists changes nothing, so the response must
// say so: undoing it would remove the exclusion or tag that was there before.

func TestAddExclusionFilterReportsWhetherItCreatedTheFilter(t *testing.T) {
	handler := newAPIContractHandler(t)
	add := func(pattern, filterType string) (int64, *bool) {
		t.Helper()
		res := httptest.NewRecorder()
		handler.HandleAddExclusionFilter(res, httptest.NewRequest(
			http.MethodPost, "/api/exclusion-filters",
			bytes.NewBufferString(`{"pattern":"`+pattern+`","filter_type":"`+filterType+`"}`),
		))
		if res.Code != http.StatusOK {
			t.Fatalf("add %s: status = %d body=%s", pattern, res.Code, res.Body.String())
		}
		var body struct {
			ID      int64 `json:"id"`
			Created *bool `json:"created"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
			t.Fatalf("add %s: decode %s: %v", pattern, res.Body.String(), err)
		}
		return body.ID, body.Created
	}

	alpha, created := add("alpha", "entity")
	if created == nil || !*created {
		t.Fatalf("first add of alpha: created = %v, want true", created)
	}
	beta, created := add("beta", "path")
	if created == nil || !*created || beta == alpha {
		t.Fatalf("first add of beta: id = %d (alpha %d), created = %v; want a new filter", beta, alpha, created)
	}
	again, created := add("alpha", "path")
	if again != alpha || created == nil || *created {
		t.Fatalf("second add of alpha: id = %d, created = %v; want the existing id %d and created false", again, created, alpha)
	}

	filters, err := handler.annotations.GetExclusionFilters()
	if err != nil {
		t.Fatalf("GetExclusionFilters() error = %v", err)
	}
	if len(filters) != 2 {
		t.Fatalf("filters = %#v, want alpha and beta only", filters)
	}
	for _, filter := range filters {
		if filter.Pattern == "alpha" && filter.FilterType != "entity" {
			t.Fatalf("re-adding alpha changed its type: %#v", filter)
		}
	}
}

func TestAddTagReportsWhetherItCreatedTheTag(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 1})
	if err != nil || len(result.Events) != 1 {
		t.Fatalf("get fixture event: result=%#v err=%v", result, err)
	}
	eventID := result.Events[0].EventID
	add := func(body string) map[string]any {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/api/event/"+eventID+"/tags", bytes.NewBufferString(body))
		request.SetPathValue("id", eventID)
		res := httptest.NewRecorder()
		handler.HandleAddTag(res, request)
		if res.Code != http.StatusOK {
			t.Fatalf("add %s: status = %d body=%s", body, res.Code, res.Body.String())
		}
		var decoded map[string]any
		if err := json.Unmarshal(res.Body.Bytes(), &decoded); err != nil {
			t.Fatalf("add %s: decode %s: %v", body, res.Body.String(), err)
		}
		return decoded
	}

	for _, step := range []struct {
		body    string
		created bool
	}{
		{`{"tag":"suspicious"}`, true},
		{`{"tag":" suspicious "}`, false},
		// The same text owned by the agent is a separate tag.
		{`{"tag":"suspicious","category":"agent"}`, true},
		{`{"tag":"suspicious","category":"agent"}`, false},
	} {
		got := add(step.body)
		if got["status"] != "ok" || got["created"] != step.created {
			t.Fatalf("add %s = %v, want status ok and created %v", step.body, got, step.created)
		}
	}
	tags, err := handler.annotations.GetTags(eventID)
	if err != nil || len(tags) != 2 {
		t.Fatalf("tags = %#v, err = %v; want one human and one agent tag", tags, err)
	}
}
