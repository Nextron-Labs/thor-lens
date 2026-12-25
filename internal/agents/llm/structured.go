package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
)

const (
	defaultHTTPTimeout             = 120 * time.Second
	defaultRequestAttempts         = 2
	defaultStructuredOutputRetries = 1
	maxStructuredOutputRetries     = agentconfig.MaxStructuredOutputRetries
	maxLLMOutputTokens             = agentconfig.MaxLLMOutputTokens
	structuredResponseExcerptLimit = 1024

	jsonOnlyInstruction = "You MUST respond with valid JSON only. No markdown, no explanation, just the JSON object."

	// A reasoning model whose server does not separate reasoning from the
	// answer writes it first, between these tags. Some chat templates put
	// the opening tag in the prompt, so only the closing tag is certain.
	reasoningStartTag = "<think>"
	reasoningEndTag   = "</think>"
)

var (
	errEmptyResponseContent = errors.New("empty LLM response content")
	// errNotAChatAnswer is an empty answer that does not even say why the
	// model stopped, as from a server that answers any path with some JSON.
	errNotAChatAnswer  = errors.New("the answer is not one of this API; check the base URL")
	errOutputTruncated = errors.New("model output was cut off at the output-token limit")
)

// chatCompletion is one provider answer. Truncated reports that the provider
// stopped the answer at the output-token limit (OpenAI finish_reason
// "length", Anthropic stop_reason "max_tokens", Ollama done_reason "length").
// Reasoning models count hidden reasoning against the same limit, so a
// truncated answer can be empty.
type chatCompletion struct {
	Text      string
	Truncated bool
}

// structuredChatFunc sends one request with the given output-token limit. An
// answer without text comes back with errEmptyResponseContent and with
// Truncated set when the limit stopped it.
type structuredChatFunc func(ctx context.Context, systemPrompt, userMessage string, maxTokens int) (chatCompletion, error)

func configuredHTTPTimeout(seconds int) time.Duration {
	if seconds <= 0 {
		return defaultHTTPTimeout
	}
	return time.Duration(seconds) * time.Second
}

func configuredRequestAttempts(attempts int) int {
	if attempts <= 0 {
		return defaultRequestAttempts
	}
	return attempts
}

func configuredStructuredOutputRetries(retries int) int {
	if retries <= 0 {
		return defaultStructuredOutputRetries
	}
	if retries > maxStructuredOutputRetries {
		return maxStructuredOutputRetries
	}
	return retries
}

// notAChatAnswerError is an empty response that is errNotAChatAnswer as well.
func notAChatAnswerError(diagnostic string) error {
	return fmt.Errorf("%w: %s; %w", errEmptyResponseContent, diagnostic, errNotAChatAnswer)
}

func emptyResponseError(diagnostic string) error {
	if strings.TrimSpace(diagnostic) == "" {
		return errEmptyResponseContent
	}
	return fmt.Errorf("%w: %s", errEmptyResponseContent, diagnostic)
}

func chatStructuredWithRetries(
	ctx context.Context,
	systemPrompt string,
	userMessage string,
	schema interface{},
	correctiveRetries int,
	maxTokens int,
	chat structuredChatFunc,
) (interface{}, error) {
	jsonSystemPrompt := systemPrompt + "\n\n" + jsonOnlyInstruction
	requestMessage := userMessage
	totalAttempts := correctiveRetries + 1
	limit := maxTokens

	var lastErr error
	var lastResponse string
	for attempt := 1; attempt <= totalAttempts; attempt++ {
		completion, err := chat(ctx, jsonSystemPrompt, requestMessage, limit)
		lastResponse = completion.Text
		if err != nil {
			if !errors.Is(err, errEmptyResponseContent) {
				if limit > maxTokens {
					return nil, fmt.Errorf("%w (llm.max_output_tokens=%d), and the retry with a limit of %d tokens failed: %w",
						errOutputTruncated, maxTokens, limit, err)
				}
				return nil, err
			}
			lastErr = err
		} else if err := decodeStructuredResponse(completion.Text, schema); err != nil {
			lastErr = err
		} else {
			return schema, nil
		}

		if completion.Truncated {
			// The same request would be cut off again. Retry once with a
			// larger limit and a request for a brief answer, then give up.
			lastErr = truncatedOutputError(maxTokens, limit, lastResponse)
			larger := min(2*limit, maxLLMOutputTokens)
			if limit > maxTokens || larger <= limit {
				return nil, structuredResponseError(attempt, lastErr, lastResponse)
			}
			if attempt < totalAttempts {
				limit = larger
				requestMessage = truncatedOutputRetryMessage(userMessage)
			}
			continue
		}

		if attempt < totalAttempts {
			requestMessage = correctiveJSONMessage(userMessage, lastResponse, lastErr)
		}
	}

	return nil, structuredResponseError(totalAttempts, lastErr, lastResponse)
}

func structuredResponseError(attempts int, lastErr error, lastResponse string) error {
	noun := "attempts"
	if attempts == 1 {
		noun = "attempt"
	}
	excerpt := responseExcerpt(lastResponse)
	if excerpt == "" {
		return fmt.Errorf("failed to obtain structured response after %d %s: %w", attempts, noun, lastErr)
	}
	return fmt.Errorf(
		"failed to obtain structured response after %d %s: %w; last response excerpt: %q",
		attempts,
		noun,
		lastErr,
		excerpt,
	)
}

// truncatedOutputError names the setting that bounds the answer. limit is the
// output-token limit of the request that was cut off; it is larger than
// configured only for the retry.
func truncatedOutputError(configured, limit int, response string) error {
	detail := fmt.Sprintf("llm.max_output_tokens=%d", configured)
	advice := "; raise llm.max_output_tokens"
	if configured >= maxLLMOutputTokens {
		detail += ", the largest allowed value"
		advice = ""
	}
	if limit > configured {
		detail += fmt.Sprintf(", and the retry with a limit of %d tokens was cut off too", limit)
	}
	if strings.TrimSpace(response) == "" {
		detail += "; the answer was empty, so reasoning may have used the whole limit"
	}
	return fmt.Errorf("%w (%s)%s", errOutputTruncated, detail, advice)
}

func truncatedOutputRetryMessage(originalMessage string) string {
	return originalMessage + "\n\nOUTPUT LIMIT REACHED: Your previous response was cut off at the output-token limit. " +
		"Return the complete answer again as one valid JSON object and nothing else. " +
		"Keep it brief: think concisely, write short text fields, and include only the list entries that matter."
}

func unmarshalFresh(data []byte, schema interface{}) error {
	target := reflect.ValueOf(schema)
	if !target.IsValid() || target.Kind() != reflect.Ptr || target.IsNil() {
		return json.Unmarshal(data, schema)
	}

	fresh := reflect.New(target.Elem().Type())
	if err := json.Unmarshal(data, fresh.Interface()); err != nil {
		return err
	}
	target.Elem().Set(fresh.Elem())
	return nil
}

// decodeStructuredResponse decodes a model answer into schema. The answer is
// the last JSON object or array in text that decodes into schema: a model
// that writes an example or a draft first ends with its answer, and prose, a
// placeholder such as {json}, or a value of another shape around it does not
// hide it, and code fences need no special case. Each bracket group is tried
// as a whole and passed over as a whole, and the search ends at one that is
// not closed, so no part of a broken or cut-off answer is taken for the
// answer. Reasoning is not the answer: a group that ends before the first
// </think>, or starts after an unclosed <think>, is passed over, such as a
// draft of the answer.
func decodeStructuredResponse(text string, schema interface{}) error {
	reasoningEnd := strings.Index(text, reasoningEndTag)
	limit := len(text)
	if reasoningEnd < 0 {
		if start := strings.Index(text, reasoningStartTag); start >= 0 {
			limit = start
		}
	}

	// The error reported is that of the longest candidate, the most likely
	// attempt at the answer. schema keeps the last candidate that decoded:
	// unmarshalFresh changes it only when a candidate decodes.
	var bestErr error
	bestLength := 0
	decoded := false
	for start := 0; start < limit; {
		offset := strings.IndexAny(text[start:limit], "{[")
		if offset < 0 {
			break
		}
		start += offset

		candidate := text[start:]
		closed := false
		if length := bracketGroupEnd(candidate); length >= 0 {
			candidate, closed = candidate[:length], true
		}
		end := start + len(candidate)
		if end <= reasoningEnd {
			// A group inside the reasoning, such as a draft of the answer.
			start = end
			continue
		}

		err := unmarshalFresh([]byte(candidate), schema)
		if err == nil {
			decoded = true
			start = end
			continue
		}
		if start < reasoningEnd {
			// A bracket in the reasoning that the reasoning does not close.
			start = reasoningEnd + len(reasoningEndTag)
			continue
		}
		if bestErr == nil || len(candidate) > bestLength {
			bestErr, bestLength = err, len(candidate)
		}
		if !closed {
			// The rest of the text is inside this group.
			break
		}
		start = end
	}

	if decoded {
		return nil
	}
	if bestErr == nil {
		if reasoningEnd >= 0 || limit < len(text) {
			return errors.New("invalid JSON: no JSON object or array after the reasoning")
		}
		return errors.New("invalid JSON: no JSON object or array")
	}
	return fmt.Errorf("invalid JSON: %w", bestErr)
}

// bracketGroupEnd returns the length of the bracket group that s starts
// with, not counting brackets in JSON strings, or -1 when the group is not
// closed or a bracket closes it that does not match.
func bracketGroupEnd(s string) int {
	var closers []byte
	inString := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}

		switch c {
		case '"':
			inString = true
		case '{':
			closers = append(closers, '}')
		case '[':
			closers = append(closers, ']')
		case '}', ']':
			if len(closers) == 0 || closers[len(closers)-1] != c {
				return -1
			}
			closers = closers[:len(closers)-1]
			if len(closers) == 0 {
				return i + 1
			}
		}
	}
	return -1
}

func correctiveJSONMessage(originalMessage, previousResponse string, previousErr error) string {
	problem := "invalid structured output"
	if previousErr != nil {
		problem = responseExcerpt(previousErr.Error())
	}
	previous := responseExcerpt(previousResponse)
	if previous == "" {
		previous = "<empty>"
	}

	return fmt.Sprintf(
		"%s\n\nCORRECTION REQUIRED: Your previous response could not be accepted (%s). "+
			"Return the complete answer again as one valid JSON object and nothing else.\n"+
			"Previous response excerpt:\n<invalid_response>\n%s\n</invalid_response>",
		originalMessage,
		problem,
		previous,
	)
}

func responseExcerpt(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= structuredResponseExcerptLimit {
		return value
	}
	return string(runes[:structuredResponseExcerptLimit]) + "…"
}
