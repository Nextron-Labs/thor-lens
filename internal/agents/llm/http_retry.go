package llm

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"time"
)

const llmRequestAttempts = 3

func doLLMJSONRequest(ctx context.Context, client *http.Client, url string, body []byte, configure func(*http.Request)) ([]byte, int, error) {
	var lastErr error
	var lastBody []byte
	var lastStatus int

	for attempt := 1; attempt <= llmRequestAttempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return nil, 0, fmt.Errorf("failed to create request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		if configure != nil {
			configure(req)
		}

		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, 0, err
			}
			lastErr = err
		} else {
			respBody, readErr := io.ReadAll(resp.Body)
			closeErr := resp.Body.Close()
			if readErr != nil {
				return nil, resp.StatusCode, fmt.Errorf("failed to read response: %w", readErr)
			}
			if closeErr != nil {
				return nil, resp.StatusCode, fmt.Errorf("failed to close response body: %w", closeErr)
			}
			if !isRetryableStatus(resp.StatusCode) {
				return respBody, resp.StatusCode, nil
			}
			lastBody = respBody
			lastStatus = resp.StatusCode
			lastErr = fmt.Errorf("API error (status %d)", resp.StatusCode)
		}

		if attempt < llmRequestAttempts {
			if err := waitBeforeRetry(ctx, attempt); err != nil {
				return nil, 0, err
			}
		}
	}

	if lastStatus != 0 {
		return lastBody, lastStatus, nil
	}
	return nil, 0, fmt.Errorf("failed to send request after %d attempts: %w", llmRequestAttempts, lastErr)
}

func isRetryableStatus(status int) bool {
	return status == http.StatusRequestTimeout ||
		status == http.StatusTooManyRequests ||
		status >= http.StatusInternalServerError
}

func waitBeforeRetry(ctx context.Context, attempt int) error {
	delay := time.Duration(attempt) * 750 * time.Millisecond
	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
