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
	structuredResponseExcerptLimit = 1024

	jsonOnlyInstruction = "You MUST respond with valid JSON only. No markdown, no explanation, just the JSON object."
)

var errEmptyResponseContent = errors.New("empty LLM response content")

type structuredChatFunc func(ctx context.Context, systemPrompt, userMessage string) (string, error)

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
	chat structuredChatFunc,
) (interface{}, error) {
	jsonSystemPrompt := systemPrompt + "\n\n" + jsonOnlyInstruction
	requestMessage := userMessage
	totalAttempts := correctiveRetries + 1

	var lastErr error
	var lastResponse string
	for attempt := 1; attempt <= totalAttempts; attempt++ {
		response, err := chat(ctx, jsonSystemPrompt, requestMessage)
		lastResponse = response
		if err != nil {
			if !errors.Is(err, errEmptyResponseContent) {
				return nil, err
			}
			lastErr = err
		} else {
			cleaned := cleanJSONResponse(response)
			if strings.TrimSpace(cleaned) == "" {
				lastErr = emptyResponseError("structured call returned no JSON")
			} else if err := unmarshalFresh([]byte(cleaned), schema); err != nil {
				lastErr = fmt.Errorf("invalid JSON: %w", err)
			} else {
				return schema, nil
			}
		}

		if attempt < totalAttempts {
			requestMessage = correctiveJSONMessage(userMessage, lastResponse, lastErr)
		}
	}

	excerpt := responseExcerpt(lastResponse)
	if excerpt == "" {
		return nil, fmt.Errorf("failed to obtain structured response after %d attempts: %w", totalAttempts, lastErr)
	}
	return nil, fmt.Errorf(
		"failed to obtain structured response after %d attempts: %w; last response excerpt: %q",
		totalAttempts,
		lastErr,
		excerpt,
	)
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
