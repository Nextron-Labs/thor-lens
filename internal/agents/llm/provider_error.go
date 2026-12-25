package llm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// providerMessageLimit bounds the provider message a ProviderError keeps.
const providerMessageLimit = 300

// ProviderError is a model request the provider did not answer usably: no
// answer after the transport retries, an answer with a status other than
// 200 OK, or one that is not the provider's JSON. Its text is the client's
// error as before; Status and Message say what the provider answered.
type ProviderError struct {
	// Status is the HTTP status of the provider's answer; 0 without one.
	Status int
	// Message is the provider's own message, trimmed, with anything that
	// looks like an API key replaced, or for a request without an answer the
	// reason in one sentence; empty without one.
	Message string
	err     error
}

func (e *ProviderError) Error() string { return e.err.Error() }
func (e *ProviderError) Unwrap() error { return e.err }

// unknownModelPattern matches a provider message that names an unknown
// model, as some providers answer with 400 instead of 404.
var unknownModelPattern = regexp.MustCompile(`(?i)model_not_found|not a valid model|unknown model|invalid model|model\b.*\b(not found|does not exist)`)

// Permanent reports a refusal that no retry changes: the API key is not
// accepted (401), it has no access (403), or the endpoint or the model does
// not exist (404, or 400 naming an unknown model).
func (e *ProviderError) Permanent() bool {
	switch e.Status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return true
	case http.StatusBadRequest:
		return unknownModelPattern.MatchString(e.Message)
	default:
		return false
	}
}

// Cause describes what the provider answered, for the error a run ends
// with: the status and the provider's message, or the transport error.
func (e *ProviderError) Cause() string {
	if e.Status == 0 {
		if e.Message != "" {
			return e.Message
		}
		return e.err.Error()
	}
	cause := strings.TrimSpace(fmt.Sprintf("HTTP %d %s", e.Status, http.StatusText(e.Status)))
	if e.Message != "" {
		cause += ": " + e.Message
	}
	return cause
}

// apiKeyPattern matches what looks like an API key or a provider's masked
// form of one, such as sk-proj-****abcd.
var apiKeyPattern = regexp.MustCompile(`(?i)\b(sk|rk|pk|key)-[A-Za-z0-9_*.\-]{4,}`)

// providerMessage extracts the provider's message from an error answer:
// error.message (OpenAI, OpenRouter, Anthropic), error (Ollama) or message,
// else the body as text. The configured API key and anything that looks like
// a key are replaced, and the message is cut to providerMessageLimit runes.
func providerMessage(body []byte, apiKey string) string {
	var answer struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	message := strings.TrimSpace(string(body))
	if json.Unmarshal(body, &answer) == nil {
		var nested struct {
			Message string `json:"message"`
		}
		var flat string
		switch {
		case json.Unmarshal(answer.Error, &nested) == nil && nested.Message != "":
			message = nested.Message
		case json.Unmarshal(answer.Error, &flat) == nil && flat != "":
			message = flat
		case answer.Message != "":
			message = answer.Message
		}
	}
	if apiKey = strings.TrimSpace(apiKey); apiKey != "" {
		message = strings.ReplaceAll(message, apiKey, "[redacted]")
	}
	message = apiKeyPattern.ReplaceAllString(message, "[redacted]")
	message = strings.Join(strings.Fields(message), " ")
	if runes := []rune(message); len(runes) > providerMessageLimit {
		message = string(runes[:providerMessageLimit]) + "…"
	}
	return message
}
