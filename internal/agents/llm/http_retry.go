package llm

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"time"
)

func doLLMJSONRequest(ctx context.Context, client *http.Client, url string, body []byte, attempts int, configure func(*http.Request)) ([]byte, int, error) {
	attempts = configuredRequestAttempts(attempts)

	var lastErr error
	var lastBody []byte
	var lastStatus int

	for attempt := 1; attempt <= attempts; attempt++ {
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
			lastBody = nil
			lastStatus = 0
		} else {
			respBody, readErr := io.ReadAll(resp.Body)
			closeErr := resp.Body.Close()
			if readErr != nil {
				if ctx.Err() != nil {
					return nil, resp.StatusCode, fmt.Errorf("failed to read response: %w", readErr)
				}
				lastErr = fmt.Errorf("failed to read response: %w", readErr)
				lastBody = nil
				lastStatus = 0
			} else if closeErr != nil {
				return nil, resp.StatusCode, fmt.Errorf("failed to close response body: %w", closeErr)
			} else if !isRetryableStatus(resp.StatusCode) {
				return respBody, resp.StatusCode, nil
			} else {
				lastBody = respBody
				lastStatus = resp.StatusCode
				lastErr = fmt.Errorf("API error (status %d)", resp.StatusCode)
			}
		}

		if attempt < attempts {
			if err := waitBeforeRetry(ctx, attempt); err != nil {
				return nil, 0, err
			}
		}
	}

	if lastStatus != 0 {
		return lastBody, lastStatus, nil
	}
	return nil, 0, fmt.Errorf("failed to send request after %d attempts: %w", attempts, lastErr)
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
