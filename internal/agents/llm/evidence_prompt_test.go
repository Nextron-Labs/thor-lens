package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestEventPromptsTreatMissingEvidenceAsUncertainty(t *testing.T) {
	for name, prompt := range map[string]string{
		"analyze": AnalyzeEventSystemPrompt,
		"decide":  DecideActionsSystemPrompt,
	} {
		t.Run(name, func(t *testing.T) {
			lower := strings.Join(strings.Fields(strings.ToLower(prompt)), " ")
			for _, rule := range []string{
				"investigation_context.evidence_gaps",
				"failed or were cut short",
				"evidence_notes",
				"omitted_tag_count",
				"missing, not absent",
				"lower the confidence",
				"never conclude that related activity does not exist",
			} {
				if !strings.Contains(lower, rule) {
					t.Fatalf("%s prompt does not explain incomplete-evidence rule %q", name, rule)
				}
			}
		})
	}
}

// evidenceTestProviders builds each provider client with a transport that
// records the user message and answers with content.
func evidenceTestProviders(t *testing.T, content string, userMessage *string) map[string]Client {
	t.Helper()
	record := func(req *http.Request, payload interface{}) {
		if err := json.NewDecoder(req.Body).Decode(payload); err != nil {
			t.Fatalf("decode request: %v", err)
		}
	}
	encodedContent, _ := json.Marshal(content)

	openAI := newOpenAIClient(ProviderConfig{BaseURL: "http://llm.test/v1", RetryAttempts: 1}, ProviderOpenAI)
	openAI.httpClient.Transport = testRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		var payload chatRequest
		record(req, &payload)
		*userMessage = payload.Messages[len(payload.Messages)-1].Content
		return testHTTPResponse(http.StatusOK, `{"choices":[{"message":{"content":`+string(encodedContent)+`},"finish_reason":"stop"}]}`), nil
	})
	anthropic := NewAnthropicClient(ProviderConfig{BaseURL: "http://llm.test", RetryAttempts: 1})
	anthropic.httpClient.Transport = testRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		var payload anthropicRequest
		record(req, &payload)
		*userMessage = payload.Messages[len(payload.Messages)-1].Content
		return testHTTPResponse(http.StatusOK, `{"content":[{"type":"text","text":`+string(encodedContent)+`}],"stop_reason":"end_turn"}`), nil
	})
	ollama := NewOllamaClient(ProviderConfig{BaseURL: "http://ollama.test/api", RetryAttempts: 1})
	ollama.httpClient.Transport = testRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		var payload ollamaChatRequest
		record(req, &payload)
		*userMessage = payload.Messages[len(payload.Messages)-1].Content
		return testHTTPResponse(http.StatusOK, `{"message":{"role":"assistant","content":`+string(encodedContent)+`},"done":true,"done_reason":"stop"}`), nil
	})
	return map[string]Client{"openai-compatible": openAI, "anthropic": anthropic, "ollama": ollama}
}

func TestEventCallsSendEvidenceInTheEncodingTheBudgetMeasures(t *testing.T) {
	event := EventData{
		EventID: "finding", ObjectType: "file", Title: "Suspicious service binary",
		Details:       map[string]interface{}{"path": `C:\ProgramData\svc.exe`, "hashes": map[string]interface{}{"sha256": "31f81e"}},
		Investigation: &InvestigationContext{Mission: "Review persistence", SeedEventID: "finding"},
	}
	contextEvents := []EventData{{EventID: "linked", ObjectType: "file", Title: "Linked artifact"}}
	// The engine measures each event with json.Marshal (evidence.go encodedSize).
	// The investigation context travels apart from the evidence, without the
	// mission and goals, which go into the system prompt.
	evidenceEvent := event
	evidenceEvent.Investigation = nil
	engineContext := *event.Investigation
	engineContext.Mission, engineContext.Goals = "", nil
	compactEvent, _ := json.Marshal(evidenceEvent)
	compactEngineContext, _ := json.Marshal(engineContext)
	compactContext, _ := json.Marshal(contextEvents)

	for _, call := range []string{"analyze", "decide"} {
		content := `{"summary":"ok","severity":"low","verdict":"unknown","confidence":0.5}`
		if call == "decide" {
			content = `{"actions":[],"explanation":"none"}`
		}
		var userMessage string
		for name, client := range evidenceTestProviders(t, content, &userMessage) {
			t.Run(call+"/"+name, func(t *testing.T) {
				var err error
				want := []string{string(compactEvent), string(compactEngineContext)}
				if call == "analyze" {
					_, err = client.AnalyzeEvent(context.Background(), event, contextEvents)
					want = append(want, string(compactContext))
				} else {
					_, err = client.DecideActions(context.Background(), event, &Analysis{Summary: "ok"}, nil)
				}
				if err != nil {
					t.Fatalf("%s error = %v", call, err)
				}
				for _, evidence := range want {
					if !strings.Contains(userMessage, evidence) {
						t.Fatalf("user message does not contain the measured encoding %s:\n%s", evidence, userMessage)
					}
				}
			})
		}
	}
}
