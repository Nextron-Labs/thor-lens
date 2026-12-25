package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
)

func testAgentConnection(t *testing.T, handler http.Handler, provider string, settings agentconfig.ProviderConfig) (int, agentConnectionCheckResponse, string) {
	t.Helper()
	body, err := json.Marshal(agentConnectionCheckRequest{Provider: provider, Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/agents/config/test", strings.NewReader(string(body))))
	var answer agentConnectionCheckResponse
	if response.Code == http.StatusOK {
		if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
			t.Fatalf("answer %s: %v", response.Body.String(), err)
		}
	}
	return response.Code, answer, response.Body.String()
}

func modelServer(t *testing.T, key string) (*httptest.Server, *[]string) {
	t.Helper()
	var keys []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		keys = append(keys, got)
		if got != key {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"message":"Invalid API key"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"OK"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(server.Close)
	return server, &keys
}

func TestAgentConnectionTestAnswersWithoutSaving(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()
	handler := http.HandlerFunc((&APIHandler{agentService: &AgentService{}}).HandleTestAgentConnection)
	model, _ := modelServer(t, "right-key")
	settings := agentconfig.ProviderConfig{BaseURL: model.URL, Model: "m", APIKey: "right-key"}

	code, answer, body := testAgentConnection(t, handler, "openai_compatible", settings)
	if code != http.StatusOK || !answer.OK || answer.Error != "" {
		t.Errorf("status %d, body %s; want ok", code, body)
	}
	settings.APIKey = "wrong-key"
	code, answer, body = testAgentConnection(t, handler, "openai_compatible", settings)
	if code != http.StatusOK || answer.OK || !strings.Contains(answer.Error, "HTTP 401 Unauthorized: Invalid API key") {
		t.Errorf("status %d, body %s; want the provider's refusal", code, body)
	}
	if strings.Contains(body, "wrong-key") {
		t.Errorf("answer %s repeats the key", body)
	}
	settings.Model = ""
	if code, answer, body = testAgentConnection(t, handler, "openai_compatible", settings); code != http.StatusOK || answer.OK || !strings.Contains(answer.Error, "no model") {
		t.Errorf("status %d, body %s; want one that names the missing model", code, body)
	}
	if _, err := os.Stat(getConfigPath()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a connection test wrote the configuration file (stat error %v)", err)
	}
}

func TestAgentConnectionTestRefusesWhatASaveRefuses(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()
	handler := http.HandlerFunc((&APIHandler{agentService: &AgentService{}}).HandleTestAgentConnection)
	for _, test := range []struct{ name, provider, baseURL, want string }{
		{"unknown provider", "gemini", "", "not supported"},
		{"http to a public host", "openai_compatible", "http://gateway.example/v1", "base_url"},
		{"cloud credentials", "openai_compatible", "http://169.254.169.254/v1", "base_url"},
		{"environment reference", "openai_compatible", "https://${HOME}/v1", "base_url"},
	} {
		t.Run(test.name, func(t *testing.T) {
			code, _, body := testAgentConnection(t, handler, test.provider, agentconfig.ProviderConfig{BaseURL: test.baseURL, Model: "m"})
			if code != http.StatusBadRequest || !strings.Contains(body, test.want) {
				t.Errorf("status %d, body %s; want 400 with %q", code, body, test.want)
			}
		})
	}
}

// A blank key stands for the stored one only for the endpoint it was stored
// for, as in a save, and a stored ${NAME} reference is expanded.
func TestAgentConnectionTestUsesTheStoredKeyOnlyForItsEndpoint(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()
	t.Setenv("THORLENS_TEST_LOCAL_KEY", "stored-key")
	stored, storedKeys := modelServer(t, "stored-key")
	other, otherKeys := modelServer(t, "")
	writeAgentConfigFile(t, "default_provider: openai_compatible\nproviders:\n  openai_compatible:\n    enabled: true\n"+
		"    api_key: ${THORLENS_TEST_LOCAL_KEY}\n    model: m\n    base_url: "+stored.URL+"\n")
	handler := http.HandlerFunc((&APIHandler{agentService: &AgentService{}}).HandleTestAgentConnection)

	if _, answer, body := testAgentConnection(t, handler, "openai_compatible", agentconfig.ProviderConfig{BaseURL: stored.URL + "/v1", Model: "m"}); !answer.OK {
		t.Errorf("stored endpoint: %s, want ok with the stored key", body)
	}
	if _, answer, body := testAgentConnection(t, handler, "openai_compatible", agentconfig.ProviderConfig{BaseURL: other.URL, Model: "m"}); !answer.OK {
		t.Errorf("other endpoint: %s, want ok without a key", body)
	}
	if got := *storedKeys; len(got) != 1 || got[0] != "stored-key" {
		t.Errorf("stored endpoint got keys %q, want the stored one", got)
	}
	if got := *otherKeys; len(got) != 1 || got[0] != "" {
		t.Errorf("other endpoint got keys %q, want none", got)
	}
}

// A model may take minutes to load. A change of the case waits for every
// request that holds the case's evidence, so a connection test must not.
func TestAgentConnectionTestDoesNotHoldTheCase(t *testing.T) {
	c := newMutedCase(t)
	restoreCWD := chdirTemp(t)
	defer restoreCWD()
	c.api.agentService = &AgentService{}
	c.handler = newCaseAPIHandler(c.api, true)

	asked, release := make(chan struct{}), make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(asked)
		<-release
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"OK"},"finish_reason":"stop"}]}`)
	}))
	defer model.Close()

	tested := make(chan string, 1)
	go func() {
		request := httptest.NewRequest(http.MethodPost, "/api/agents/config/test",
			strings.NewReader(`{"provider":"openai_compatible","settings":{"enabled":true,"model":"m","base_url":"`+model.URL+`"}}`))
		response := httptest.NewRecorder()
		c.handler.ServeHTTP(response, request)
		tested <- response.Body.String()
	}()
	select {
	case <-asked:
	case body := <-tested:
		close(release)
		t.Fatalf("the test ended before it asked the model: %s", body)
	}

	changed := make(chan int, 1)
	go func() {
		changed <- c.request(http.MethodPost, "/api/muted-reasons", `{"kind":"Sigma Rule","name":"WinSxS Executable File Creation"}`).Code
	}()
	select {
	case code := <-changed:
		if code >= http.StatusBadRequest {
			t.Errorf("change of the case: status %d", code)
		}
	case <-time.After(20 * time.Second):
		t.Error("a change of the case waited for the connection test")
	}
	close(release)
	if body := <-tested; !strings.Contains(body, `"ok":true`) {
		t.Errorf("connection test: %s, want ok", body)
	}
}

// Closing the case ends the test's context while the dialog still waits.
func TestAgentConnectionTestSaysThatTheCaseWasClosed(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()
	ctx, cancel := context.WithCancelCause(t.Context())
	release := make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		cancel(errCaseClosed)
		<-release
	}))
	defer model.Close()
	defer close(release)
	request := httptest.NewRequest(http.MethodPost, "/api/agents/config/test",
		strings.NewReader(`{"provider":"openai_compatible","settings":{"enabled":true,"model":"m","base_url":"`+model.URL+`"}}`)).WithContext(ctx)
	response := httptest.NewRecorder()
	(&APIHandler{agentService: &AgentService{}}).HandleTestAgentConnection(response, request)
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), errCaseClosed.Error()) {
		t.Errorf("status %d, body %s; want 503 with the reason", response.Code, response.Body.String())
	}
}
