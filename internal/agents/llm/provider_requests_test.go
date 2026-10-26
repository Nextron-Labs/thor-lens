package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

var updateProviderGolden = flag.Bool("update-provider-golden", false, "rewrite testdata/provider_requests_golden.json from the current requests")

const providerGoldenFile = "testdata/provider_requests_golden.json"

// providerGoldenExchange is one Client call through one transport: every
// HTTP request the client sent, in order, and what the call returned.
type providerGoldenExchange struct {
	Name      string                  `json:"name"`
	Requests  []providerGoldenRequest `json:"requests"`
	Result    json.RawMessage         `json:"result,omitempty"`
	Error     string                  `json:"error,omitempty"`
	Telemetry ClientTelemetry         `json:"telemetry"`
}

type providerGoldenRequest struct {
	Method string            `json:"method"`
	URL    string            `json:"url"`
	Header map[string]string `json:"header"`
	// Body is the request body with each system prompt replaced by its
	// name in braces, so a change to a prompt's text does not rewrite this
	// file. The bytes are compared exactly.
	Body json.RawMessage `json:"body"`
}

// providerGoldenCall is one Client call and the provider's answers to its
// requests, in order.
type providerGoldenCall struct {
	name    string
	call    func(context.Context, Client) (interface{}, error)
	answers []providerGoldenAnswer
}

// providerGoldenAnswer is the model's text in the provider's wire format,
// a raw body with a status, or a transport failure.
type providerGoldenAnswer struct {
	text string
	// cutOff marks an answer that stopped at the output-token limit.
	cutOff bool
	// raw, when set, is sent with status instead of a provider response.
	raw    string
	status int
	// transportError, when set, fails the request without a response.
	transportError string
}

// TestProviderRequestsMatchGolden pins, for every transport, the exact URL,
// headers and body of each request that Chat, ParseMission, AnalyzeEvent and
// DecideActions send, including the structured-output retries, and the
// result or error each call returns for fixed answers. Rewrite the file with
// -update-provider-golden only for an intended change of the requests.
func TestProviderRequestsMatchGolden(t *testing.T) {
	var got []providerGoldenExchange
	for _, provider := range responseTestProviders() {
		for _, call := range providerGoldenCalls() {
			exchange := runProviderGoldenCall(t, provider, call)
			exchange.Name = provider.name + "/" + call.name
			got = append(got, exchange)
		}
	}

	if *updateProviderGolden {
		var encoded bytes.Buffer
		encoder := json.NewEncoder(&encoded)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(got); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(providerGoldenFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(providerGoldenFile, encoded.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}

	data, err := os.ReadFile(providerGoldenFile)
	if err != nil {
		t.Fatalf("read %s (rewrite it with -update-provider-golden): %v", providerGoldenFile, err)
	}
	var want []providerGoldenExchange
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatalf("decode %s: %v", providerGoldenFile, err)
	}
	if len(want) != len(got) {
		t.Fatalf("%s records %d exchanges, the test makes %d", providerGoldenFile, len(want), len(got))
	}
	for i := range got {
		if difference := providerGoldenDifference(want[i], got[i]); difference != "" {
			t.Errorf("%s differs from %s: %s", got[i].Name, providerGoldenFile, difference)
		}
	}
}

func providerGoldenCalls() []providerGoldenCall {
	mission := "Find persistence on HOST-A.\nReport services that start from ProgramData."
	event := EventData{
		EventID:    "finding",
		Timestamp:  "2026-03-14T03:22:00Z",
		ObjectType: "file",
		TimeKind:   "modified",
		Title:      "Service <svc> & loader",
		Entity:     `C:\ProgramData\svc.exe`,
		Score:      85,
		Hostname:   "HOST-A",
		Module:     "Filescan",
		Details:    map[string]interface{}{"path": `C:\ProgramData\svc.exe`, "hashes": map[string]interface{}{"sha256": "31f81e"}},
		Reasons:    []interface{}{map[string]interface{}{"name": "Suspicious service path", "score": 85}},
		Investigation: &InvestigationContext{
			Mission:           "Review persistence",
			Goals:             []GoalData{{ID: "goal-1", Description: "Find persistence", Priority: 1}},
			AnnotationContext: "seed",
			SeedEventID:       "finding",
			EvidenceGaps:      []string{"get_events_around_time"},
		},
	}
	contextEvents := []EventData{
		{EventID: "linked", ObjectType: "service", TimeKind: "created", Title: "Service svc", Entity: "svc", Score: 40},
		{EventID: "process", ObjectType: "process", TimeKind: "started", Title: "svc.exe", Entity: "svc.exe"},
	}
	analysis := &Analysis{
		Summary:         "A service binary runs from ProgramData.",
		Severity:        "high",
		Disposition:     "suspicious",
		Confidence:      0.7,
		RelatedFindings: []string{"The service svc starts the binary."},
		Indicators:      []string{`C:\ProgramData\svc.exe`},
		Reasoning:       "Service binaries rarely live in ProgramData.",
		SuggestedTags:   []string{"persistence"},
	}
	goals := []GoalData{{ID: "goal-1", Description: "Find persistence", SuccessCriteria: "Every service is explained", Priority: 1}}

	missionAnswer := `{"goals":[{"id":"goal-1","description":"Find persistence","success_criteria":"Every service is explained","priority":1}],` +
		`"initial_todos":[{"type":"query","description":"List services","priority":2,"query":"service ProgramData"}],` +
		`"strategy":"Start from the service finding.","reasoning":"The mission names persistence."}`
	analysisAnswer := `{"summary":"A service binary runs from ProgramData.","severity":"high","verdict":"suspicious","confidence":0.7,` +
		`"related_findings":["The service svc starts the binary."],"indicators":["C:\\ProgramData\\svc.exe"],` +
		`"reasoning":"Service binaries rarely live in ProgramData.","suggested_tags":["persistence"]}`
	actionsAnswer := `{"actions":[{"type":"tag","event_id":"finding","value":"persistence"}],"explanation":"Tag the service binary.","next_steps":["Review the service account."]}`
	// A proxy's error page, longer than an error excerpt.
	errorPage := "<html><head><title>403 Forbidden</title></head><body>" +
		strings.Repeat("Request blocked by the proxy policy. ", 40) + "</body></html>"

	parseMission := func(ctx context.Context, client Client) (interface{}, error) {
		return client.ParseMission(ctx, mission)
	}
	analyzeEvent := func(ctx context.Context, client Client) (interface{}, error) {
		return client.AnalyzeEvent(ctx, event, contextEvents)
	}
	decideActions := func(ctx context.Context, client Client) (interface{}, error) {
		return client.DecideActions(ctx, event, analysis, goals)
	}
	return []providerGoldenCall{
		{
			name: "chat",
			call: func(ctx context.Context, client Client) (interface{}, error) {
				return client.Chat(ctx, "You are a test assistant.", "Say hello.")
			},
			answers: []providerGoldenAnswer{{text: "hello"}},
		},
		{name: "parse-mission", call: parseMission, answers: []providerGoldenAnswer{{text: missionAnswer}}},
		{name: "analyze-event", call: analyzeEvent, answers: []providerGoldenAnswer{{text: analysisAnswer}}},
		{name: "decide-actions", call: decideActions, answers: []providerGoldenAnswer{{text: actionsAnswer}}},
		{
			name:    "parse-mission/corrected",
			call:    parseMission,
			answers: []providerGoldenAnswer{{text: "The mission asks for persistence. I will list the goals."}, {text: missionAnswer}},
		},
		{
			name:    "parse-mission/cut-off",
			call:    parseMission,
			answers: []providerGoldenAnswer{{text: `{"goals":[{"id":"goal-1","description":"Find persist`, cutOff: true}, {text: missionAnswer}},
		},
		{
			name:    "parse-mission/invalid-twice",
			call:    parseMission,
			answers: []providerGoldenAnswer{{text: "I cannot answer in JSON."}, {text: "Still no JSON, sorry."}},
		},
		{
			name:    "analyze-event/error-status",
			call:    analyzeEvent,
			answers: []providerGoldenAnswer{{raw: errorPage, status: http.StatusForbidden}},
		},
		{
			name:    "decide-actions/unparsable",
			call:    decideActions,
			answers: []providerGoldenAnswer{{raw: "<html><body>Sign in to the corporate proxy to continue.</body></html>", status: http.StatusOK}},
		},
		{
			name:    "parse-mission/transport-error",
			call:    parseMission,
			answers: []providerGoldenAnswer{{transportError: "connection refused"}},
		},
	}
}

func runProviderGoldenCall(t *testing.T, provider responseTestProvider, call providerGoldenCall) providerGoldenExchange {
	t.Helper()
	var exchange providerGoldenExchange
	var client Client
	client = newResponseTestClient(t, provider, testRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read request: %v", err)
		}
		exchange.Requests = append(exchange.Requests, providerGoldenRequest{
			Method: req.Method,
			URL:    req.URL.String(),
			Header: providerGoldenHeader(req.Header),
			Body:   withPromptNames(body),
		})
		if len(exchange.Requests) > len(call.answers) {
			t.Fatalf("%s/%s: unexpected request %d", provider.name, call.name, len(exchange.Requests))
		}
		answer := call.answers[len(exchange.Requests)-1]
		if answer.transportError != "" {
			return nil, errors.New(answer.transportError)
		}
		return providerGoldenResponse(t, client, answer), nil
	}))

	result, err := call.call(context.Background(), client)
	if err != nil {
		exchange.Error = err.Error()
	} else {
		encoded, err := json.Marshal(result)
		if err != nil {
			t.Fatalf("encode result: %v", err)
		}
		exchange.Result = encoded
	}
	exchange.Telemetry = TelemetryFor(client)
	return exchange
}

func providerGoldenHeader(header http.Header) map[string]string {
	values := make(map[string]string, len(header))
	for name, value := range header {
		values[name] = strings.Join(value, ", ")
	}
	return values
}

// providerGoldenResponse wraps an answer in the wire format of the client's
// API, with a resolved model name and token usage.
func providerGoldenResponse(t *testing.T, client Client, answer providerGoldenAnswer) *http.Response {
	t.Helper()
	if answer.raw != "" {
		return testHTTPResponse(answer.status, answer.raw)
	}
	text, err := json.Marshal(answer.text)
	if err != nil {
		t.Fatal(err)
	}
	var body string
	switch client.(type) {
	case *OpenAIClient:
		reason := "stop"
		if answer.cutOff {
			reason = "length"
		}
		body = `{"model":"resolved-model","choices":[{"message":{"content":` + string(text) + `},"finish_reason":"` + reason + `"}],` +
			`"usage":{"prompt_tokens":4000,"completion_tokens":120,"total_tokens":4120}}`
	case *AnthropicClient:
		reason := "end_turn"
		if answer.cutOff {
			reason = "max_tokens"
		}
		body = `{"model":"resolved-model","content":[{"type":"text","text":` + string(text) + `}],"stop_reason":"` + reason + `",` +
			`"usage":{"input_tokens":4000,"output_tokens":120}}`
	case *OllamaClient:
		reason := "stop"
		if answer.cutOff {
			reason = "length"
		}
		body = `{"model":"resolved-model","message":{"role":"assistant","content":` + string(text) + `},"done":true,"done_reason":"` + reason + `",` +
			`"prompt_eval_count":4000,"eval_count":120}`
	default:
		t.Fatalf("client type = %T", client)
	}
	return testHTTPResponse(http.StatusOK, body)
}

// withPromptNames replaces each system prompt in a JSON request body with its
// name in braces. JSON escapes each character on its own, so the encoded
// prompt is a substring of the encoded message that contains it.
func withPromptNames(body []byte) []byte {
	prompts := []struct{ name, text string }{
		{"ParseMissionSystemPrompt", ParseMissionSystemPrompt},
		{"AnalyzeEventSystemPrompt", AnalyzeEventSystemPrompt},
		{"DecideActionsSystemPrompt", DecideActionsSystemPrompt},
	}
	sort.Slice(prompts, func(i, j int) bool { return len(prompts[i].text) > len(prompts[j].text) })
	for _, prompt := range prompts {
		encoded, err := json.Marshal(prompt.text)
		if err != nil {
			panic(err)
		}
		body = bytes.ReplaceAll(body, encoded[1:len(encoded)-1], []byte("{{"+prompt.name+"}}"))
	}
	return body
}

// providerGoldenDifference describes the first difference between a recorded
// and a current exchange, or returns "" when they match. Bodies and results
// are compared byte for byte; the file holds them indented.
func providerGoldenDifference(want, got providerGoldenExchange) string {
	if want.Name != got.Name {
		return fmt.Sprintf("name = %q, recorded %q", got.Name, want.Name)
	}
	if len(want.Requests) != len(got.Requests) {
		return fmt.Sprintf("sent %d requests, recorded %d", len(got.Requests), len(want.Requests))
	}
	for i := range got.Requests {
		wantRequest, gotRequest := want.Requests[i], got.Requests[i]
		if wantRequest.Method != gotRequest.Method || wantRequest.URL != gotRequest.URL {
			return fmt.Sprintf("request %d is %s %s, recorded %s %s", i+1, gotRequest.Method, gotRequest.URL, wantRequest.Method, wantRequest.URL)
		}
		if !reflect.DeepEqual(wantRequest.Header, gotRequest.Header) {
			return fmt.Sprintf("request %d header = %v, recorded %v", i+1, gotRequest.Header, wantRequest.Header)
		}
		if difference := compactDifference(wantRequest.Body, gotRequest.Body); difference != "" {
			return fmt.Sprintf("request %d body %s", i+1, difference)
		}
	}
	if difference := compactDifference(want.Result, got.Result); difference != "" {
		return "result " + difference
	}
	if want.Error != got.Error {
		return fmt.Sprintf("error = %q, recorded %q", got.Error, want.Error)
	}
	if want.Telemetry != got.Telemetry {
		return fmt.Sprintf("telemetry = %+v, recorded %+v", got.Telemetry, want.Telemetry)
	}
	return ""
}

// compactDifference compares the recorded JSON, compacted, with the exact
// current bytes.
func compactDifference(recorded, current []byte) string {
	var want bytes.Buffer
	if len(recorded) > 0 {
		if err := json.Compact(&want, recorded); err != nil {
			return fmt.Sprintf("is not valid JSON in the file: %v", err)
		}
	}
	if bytes.Equal(want.Bytes(), current) {
		return ""
	}
	offset := 0
	for offset < len(current) && offset < want.Len() && current[offset] == want.Bytes()[offset] {
		offset++
	}
	excerpt := func(data []byte) string {
		start := max(0, offset-60)
		end := min(len(data), offset+60)
		return string(data[start:end])
	}
	return fmt.Sprintf("differs at byte %d:\n  got:      %s\n  recorded: %s", offset, excerpt(current), excerpt(want.Bytes()))
}
