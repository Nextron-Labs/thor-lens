package mcpclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A THOR Lens service that asks for its access token gets it as a bearer
// token with every call, the session handshake included.
func TestClientSendsTheAccessTokenWithEveryCall(t *testing.T) {
	var authorizations []string
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		authorizations = append(authorizations, req.Header.Get("Authorization"))
		return `{"tags":[]}`
	})
	defer server.Close()

	client := NewClient(server.URL)
	client.SetAuthToken("  correct-horse-battery-staple\n")
	for range 2 {
		if _, err := client.CallTool(context.Background(), "list_tags", nil); err != nil {
			t.Fatalf("CallTool() error = %v", err)
		}
	}
	if len(authorizations) != 2 || authorizations[0] != "Bearer correct-horse-battery-staple" || authorizations[1] != authorizations[0] {
		t.Fatalf("Authorization headers = %q, want the bearer token on both calls", authorizations)
	}

	withoutToken := NewClient(server.URL)
	authorizations = nil
	if _, err := withoutToken.CallTool(context.Background(), "list_tags", nil); err != nil {
		t.Fatalf("CallTool() error = %v", err)
	}
	if len(authorizations) != 1 || authorizations[0] != "" {
		t.Fatalf("Authorization header without a token = %q, want none", authorizations)
	}
}

func TestClientNamesTheTokenVariableWhenTheServiceRefusesIt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"this THOR Lens service needs its access token"}`))
	}))
	defer server.Close()

	_, err := NewClient(server.URL).CallTool(context.Background(), "list_tags", nil)
	if err == nil || !strings.Contains(err.Error(), "status 401") || !strings.Contains(err.Error(), AuthTokenEnv) {
		t.Fatalf("CallTool() error = %v, want status 401 and %s", err, AuthTokenEnv)
	}
}
