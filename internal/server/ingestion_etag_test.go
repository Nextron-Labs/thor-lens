package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// GET /api/ingest names its answer with an ETag. A poll that sends the ETag
// back in If-None-Match gets 304 Not Modified without a body while the
// receiver status is unchanged, and the new status once it changed.
func TestIngestionStateAnswersNotModifiedWhileUnchanged(t *testing.T) {
	host, handler := newSetupTestHost(t)
	receiver := &stubNetworkIngestionReceiver{snapshot: goldenIngestionSnapshot()}
	host.ingestion = &ingestionService{
		receiver: receiver, host: host, caseName: "incoming",
		listenAddress: "127.0.0.1:9443", transport: "tls",
	}
	get := func(ifNoneMatch ...string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/api/ingest", nil)
		for _, value := range ifNoneMatch {
			request.Header.Add("If-None-Match", value)
		}
		return serveSetupRequest(handler, request)
	}

	first := get()
	etag := first.Header().Get("ETag")
	if first.Code != http.StatusOK || len(etag) < 3 || !strings.HasPrefix(etag, `"`) || !strings.HasSuffix(etag, `"`) {
		t.Fatalf("GET /api/ingest = %d with ETag %q, want 200 with a strong ETag", first.Code, etag)
	}
	for _, ifNoneMatch := range [][]string{
		{etag},
		{"W/" + etag},
		{`"other", ` + etag},
		{`"other"`, etag},
		{"*"},
	} {
		response := get(ifNoneMatch...)
		if response.Code != http.StatusNotModified || response.Body.Len() != 0 || response.Header().Get("ETag") != etag {
			t.Errorf("If-None-Match %q: %d with ETag %q and %d body bytes, want 304 with ETag %q and no body",
				ifNoneMatch, response.Code, response.Header().Get("ETag"), response.Body.Len(), etag)
		}
	}
	for _, ifNoneMatch := range []string{`"other"`, strings.Trim(etag, `"`), ""} {
		response := get(ifNoneMatch)
		if response.Code != http.StatusOK || response.Header().Get("ETag") != etag || response.Body.String() != first.Body.String() {
			t.Errorf("If-None-Match %q: %d with ETag %q, want 200 with ETag %q and the same body",
				ifNoneMatch, response.Code, response.Header().Get("ETag"), etag)
		}
	}

	receiver.snapshot.Scans[0].Records++
	changed := get(etag)
	changedETag := changed.Header().Get("ETag")
	if changed.Code != http.StatusOK || changedETag == "" || changedETag == etag || changed.Body.String() == first.Body.String() {
		t.Fatalf("after a change, If-None-Match %s: %d with ETag %q, want 200 with a new ETag and body", etag, changed.Code, changedETag)
	}
	if again := get(changedETag); again.Code != http.StatusNotModified {
		t.Errorf("If-None-Match of the changed status: %d, want 304", again.Code)
	}
}
