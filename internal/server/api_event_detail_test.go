package server

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// TestHandleEventDetailDistinguishesMissingEventFromFailedLookup pins that
// only a missing row is "404 Event not found". A lookup that fails says
// nothing about the event: the client must get a 500, with the cause when the
// analyst can fix it, so the detail pane does not tell the analyst that the
// evidence is gone.
func TestHandleEventDetailDistinguishesMissingEventFromFailedLookup(t *testing.T) {
	tests := []struct {
		name string
		fail func(t *testing.T, handler *APIHandler)
		want string
	}{
		{
			name: "closed engine",
			fail: func(t *testing.T, handler *APIHandler) {
				if err := handler.query.Close(); err != nil {
					t.Fatal(err)
				}
			},
			want: `{"error":"Failed to load event"}`,
		},
		{
			name: "unreadable evidence file",
			fail: func(t *testing.T, handler *APIHandler) {
				for _, path := range caseParquetFiles(t, handler.caseDir) {
					if err := os.WriteFile(path, []byte("not a parquet file"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			},
			want: `{"error":"Failed to load event: a case evidence file cannot be read"}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler := newAPIContractHandler(t)
			eventID := firstContractEventID(t, handler)

			if res := serveEventDetail(context.Background(), handler, eventID); res.Code != http.StatusOK {
				t.Fatalf("existing event: status = %d, want 200: %s", res.Code, res.Body.String())
			}
			missing := serveEventDetail(context.Background(), handler, "0000000000000000")
			if missing.Code != http.StatusNotFound || !strings.Contains(missing.Body.String(), "Event not found") {
				t.Fatalf("missing event: status = %d, want 404 Event not found: %s", missing.Code, missing.Body.String())
			}

			test.fail(t, handler)
			failed := serveEventDetail(context.Background(), handler, eventID)
			if failed.Code != http.StatusInternalServerError {
				t.Fatalf("failed lookup: status = %d, want 500: %s", failed.Code, failed.Body.String())
			}
			if body := strings.TrimSpace(failed.Body.String()); body != test.want {
				t.Fatalf("failed lookup: body = %s, want %s", body, test.want)
			}
		})
	}
}

// TestHandleEventDetailStopsWithItsRequest pins that the lookup runs under the
// request context. A request whose client went away, or whose case is being
// deactivated, stops the DuckDB query and gets no response body, and in
// particular no "404 Event not found".
func TestHandleEventDetailStopsWithItsRequest(t *testing.T) {
	handler := newAPIContractHandler(t)
	eventID := firstContractEventID(t, handler)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	res := serveEventDetail(cancelled, handler, eventID)
	if res.Body.Len() != 0 {
		t.Fatalf("cancelled request: status = %d with body %s, want no response body", res.Code, res.Body.String())
	}
}

func firstContractEventID(t *testing.T, handler *APIHandler) string {
	t.Helper()
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 1})
	if err != nil || len(result.Events) != 1 {
		t.Fatalf("get fixture event: result=%#v err=%v", result, err)
	}
	return result.Events[0].EventID
}

func serveEventDetail(ctx context.Context, handler *APIHandler, eventID string) *httptest.ResponseRecorder {
	request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/event/"+eventID, nil)
	request.SetPathValue("id", eventID)
	response := httptest.NewRecorder()
	handler.HandleEventDetail(response, request)
	return response
}

func caseParquetFiles(t *testing.T, caseDir string) []string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(caseDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && strings.HasSuffix(path, ".parquet") {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatalf("no parquet files under %s", caseDir)
	}
	return paths
}
