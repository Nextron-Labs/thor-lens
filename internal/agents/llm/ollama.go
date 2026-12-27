package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/rs/zerolog/log"
)

const (
	// defaultOllamaEvidenceTokens is the engine's evidence budget when
	// default_limits.max_context_tokens is not set.
	defaultOllamaEvidenceTokens = 8000
	// ollamaCharsPerToken is the engine's token estimate.
	ollamaCharsPerToken = 4
	// ollamaContextStep rounds num_ctx up to a whole number of K tokens.
	ollamaContextStep = 1024
	// ollamaNumKeepSlack is how far above half the window the count of a
	// prompt that current Ollama cut can lie (about num_keep/2 tokens).
	ollamaNumKeepSlack = 8
)

// ollamaPromptReserveChars is the part of the longest prompt the engine sends
// that is not evidence: the longest system prompt with the JSON instruction,
// and the correction a structured retry appends (two response excerpts and
// the text around them), which also covers the message framing.
var ollamaPromptReserveChars = max(len(ParseMissionSystemPrompt), len(AnalyzeEventSystemPrompt), len(DecideActionsSystemPrompt)) +
	len(jsonOnlyInstruction) + 2*structuredResponseExcerptLimit + 512

// OllamaClient implements the LLM Client interface using Ollama's native API.
type OllamaClient struct {
	providerClient
	// evidenceTokens is the evidence budget a local client sizes num_ctx
	// for. Zero leaves the context window to the server (Ollama Cloud runs
	// models at their maximum context).
	evidenceTokens int
	// answerSchema sends the schema of the answer as its format, which keeps
	// a small model to the right fields. It is cleared when the server
	// refuses the schema, as Ollama before 0.5 does; the run then goes on
	// with the plain JSON mode.
	answerSchema atomic.Bool
	// truncationWarned is set once the client has warned that Ollama cut
	// a prompt.
	truncationWarned atomic.Bool
}

// NewOllamaClient creates a new Ollama native API client.
func NewOllamaClient(config ProviderConfig) *OllamaClient {
	baseURL := strings.TrimRight(config.BaseURL, "/")
	if baseURL == "" {
		baseURL = agentconfig.DefaultOllamaCloudURL
	}

	model := config.Model
	if model == "" {
		model = agentconfig.DefaultOllamaCloudModel
	}

	client := &OllamaClient{
		providerClient: newProviderClient(config, ProviderOllama, baseURL, model),
	}
	client.send = client.complete
	return client
}

// newLocalOllama is a native client for a local Ollama server. Its
// requests set num_ctx, because Ollama's default context window (4096 tokens
// on machines with less than 24 GiB of VRAM) is smaller than the prompts the
// engine sends, and Ollama cuts a longer prompt without an error.
func newLocalOllama(config ProviderConfig) *OllamaClient {
	client := NewOllamaClient(config)
	client.evidenceTokens = config.MaxContextTokens
	if client.evidenceTokens <= 0 {
		client.evidenceTokens = defaultOllamaEvidenceTokens
	}
	client.answerSchema.Store(ollamaTakesSchema(config))
	return client
}

// ollamaTakesSchema reports whether an Ollama server runs the model itself.
// Ollama Cloud takes no schema as the answer format, also not through a local
// server that passes a model such as gpt-oss:120b-cloud on to it.
func ollamaTakesSchema(config ProviderConfig) bool {
	model := strings.ToLower(strings.TrimSpace(config.Model))
	return !strings.HasSuffix(model, ":cloud") && !strings.HasSuffix(model, "-cloud") &&
		!strings.HasPrefix(strings.ToLower(config.BaseURL), "https://ollama.com/")
}

// ollamaNumCtx is the context window a local request asks for: the longest
// prompt the engine sends (system prompt, retry correction and evidence
// budget) with a quarter more for tokenizers that need more tokens than the
// estimate, plus the output-token limit of the request. It changes only with
// the output limit, so calls of a run do not make Ollama reload the model.
func ollamaNumCtx(evidenceTokens, maxTokens int) int {
	prompt := (ollamaPromptReserveChars+ollamaCharsPerToken-1)/ollamaCharsPerToken + evidenceTokens
	numCtx := prompt + prompt/4 + maxTokens
	return (numCtx + ollamaContextStep - 1) / ollamaContextStep * ollamaContextStep
}

type ollamaChatRequest struct {
	Model    string          `json:"model"`
	Messages []ollamaMessage `json:"messages"`
	Stream   bool            `json:"stream"`
	Format   json.RawMessage `json:"format,omitempty"` // "json" or a JSON schema
	Options  *ollamaOptions  `json:"options,omitempty"`
}

type ollamaOptions struct {
	NumPredict int `json:"num_predict,omitempty"`
	NumCtx     int `json:"num_ctx,omitempty"`
}

type ollamaMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ollamaChatResponse struct {
	Model   string `json:"model,omitempty"`
	Message struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"message"`
	Error           string `json:"error,omitempty"`
	Done            bool   `json:"done"`
	DoneReason      string `json:"done_reason,omitempty"`
	PromptEvalCount int64  `json:"prompt_eval_count,omitempty"`
	EvalCount       int64  `json:"eval_count,omitempty"`
}

func (c *OllamaClient) complete(ctx context.Context, systemPrompt, userMessage string, answer interface{}, maxTokens int) (chatCompletion, error) {
	messages := []ollamaMessage{}
	if strings.TrimSpace(systemPrompt) != "" {
		messages = append(messages, ollamaMessage{Role: "system", Content: systemPrompt})
	}
	messages = append(messages, ollamaMessage{Role: "user", Content: userMessage})

	req := ollamaChatRequest{
		Model:    c.model,
		Messages: messages,
		Stream:   false,
		Options:  &ollamaOptions{NumPredict: maxTokens},
	}
	if c.evidenceTokens > 0 {
		req.Options.NumCtx = ollamaNumCtx(c.evidenceTokens, maxTokens)
	}

	var chatResp ollamaChatResponse
	for {
		withSchema := answer != nil && c.answerSchema.Load()
		if withSchema {
			req.Format = answerSchema(answer)
		} else if answer != nil {
			req.Format = json.RawMessage(`"json"`)
		}
		err := c.postJSON(ctx, "/chat", req, &chatResp, maxTokens, c.setBearerToken)
		if err == nil {
			break
		}
		if !withSchema || !refusesFormat(err, "request.format") { // "ChatRequest.format", not "information"
			return chatCompletion{}, err
		}
		c.answerSchema.Store(false)
	}
	c.recordUsage(chatResp.Model, chatResp.PromptEvalCount, chatResp.EvalCount, 0, len(systemPrompt)+len(userMessage), len(chatResp.Message.Content))
	if chatResp.Error != "" {
		return chatCompletion{}, fmt.Errorf("API error: %s", chatResp.Error)
	}
	c.warnIfPromptCut(chatResp.PromptEvalCount, req.Options.NumCtx, len(systemPrompt)+len(userMessage))
	truncated := chatResp.DoneReason == "length"
	if strings.TrimSpace(chatResp.Message.Content) == "" {
		if !chatResp.Done && chatResp.DoneReason == "" && chatResp.Message.Role == "" {
			return chatCompletion{}, notAChatAnswerError("no message content returned")
		}
		diagnostic := "no message content returned"
		if chatResp.DoneReason != "" {
			diagnostic += fmt.Sprintf(" (done_reason=%q)", chatResp.DoneReason)
		}
		return chatCompletion{Truncated: truncated}, emptyResponseError(diagnostic)
	}

	return chatCompletion{Text: chatResp.Message.Content, Truncated: truncated}, nil
}

// warnIfPromptCut logs once per client when the prompt token count Ollama
// reports shows that it cut the prompt of a request that set num_ctx.
func (c *OllamaClient) warnIfPromptCut(promptEvalCount int64, numCtx, promptChars int) {
	if numCtx <= 0 || promptEvalCount <= 0 {
		return
	}
	estimated := promptChars / ollamaCharsPerToken
	if !ollamaPromptCut(promptEvalCount, numCtx, estimated) || !c.truncationWarned.CompareAndSwap(false, true) {
		return
	}
	log.Warn().
		Str("model", c.model).
		Int("num_ctx", numCtx).
		Int64("prompt_eval_count", promptEvalCount).
		Int("estimated_prompt_tokens", estimated).
		Msg("Ollama probably cut the prompt to fit its context window, so the model answered on part of the instructions and evidence; " +
			"lower default_limits.max_context_tokens or use a model with a longer context")
}

// ollamaPromptCut reports whether Ollama cut the prompt of a request with a
// window of numCtx tokens, given the prompt tokens it reported and the
// estimate of the prompt sent. Ollama cuts an over-long prompt without an
// error: older versions to exactly the window, current ones to the first
// num_keep tokens (4 by default, plus the beginning-of-sequence token) and the
// end of the prompt, numCtx - (numCtx-num_keep)/2 tokens in all. That count is
// taken as a cut only for a prompt estimated above half the window. A count
// below half the estimate means the window was smaller than requested, such
// as the model's maximum context.
func ollamaPromptCut(promptTokens int64, numCtx, estimated int) bool {
	half := int64(numCtx / 2)
	switch {
	case promptTokens >= int64(numCtx):
		return true
	case promptTokens > half && promptTokens <= half+ollamaNumKeepSlack && int64(estimated) > half:
		return true
	default:
		return promptTokens < int64(estimated/2)
	}
}
