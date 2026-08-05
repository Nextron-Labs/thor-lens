package llm

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	standardRetryDelayBase  = 750 * time.Millisecond
	rateLimitRetryDelayBase = 5 * time.Second
	maxRateLimitRetryDelay  = 30 * time.Second
)

type httpRetryPolicy struct {
	now  func() time.Time
	wait func(context.Context, time.Duration) error
}

func doLLMJSONRequest(ctx context.Context, client *http.Client, url string, body []byte, attempts int, configure func(*http.Request)) ([]byte, int, error) {
	return doLLMJSONRequestWithRetryPolicy(ctx, client, url, body, attempts, configure, httpRetryPolicy{
		now:  time.Now,
		wait: waitForRetryDelay,
	})
}

func doLLMJSONRequestWithRetryPolicy(ctx context.Context, client *http.Client, url string, body []byte, attempts int, configure func(*http.Request), retryPolicy httpRetryPolicy) ([]byte, int, error) {
	attempts = configuredRequestAttempts(attempts)

	var lastErr error
	var lastBody []byte
	var lastStatus int

	for attempt := 1; attempt <= attempts; attempt++ {
		retryStatus := 0
		retryAfter := ""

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
			if isRetryableStatus(resp.StatusCode) {
				retryStatus = resp.StatusCode
				if retryStatus == http.StatusTooManyRequests {
					retryAfter = resp.Header.Get("Retry-After")
				}
			}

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
			delay := retryDelay(retryStatus, retryAfter, attempt, retryPolicy.now())
			if err := retryPolicy.wait(ctx, delay); err != nil {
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

func retryDelay(status int, retryAfter string, attempt int, now time.Time) time.Duration {
	if status != http.StatusTooManyRequests {
		return time.Duration(attempt) * standardRetryDelayBase
	}
	if delay, ok := parseRetryAfter(retryAfter, now); ok {
		return delay
	}
	return rateLimitFallbackDelay(attempt)
}

func parseRetryAfter(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}

	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
		maxSeconds := uint64(maxRateLimitRetryDelay / time.Second)
		if seconds >= maxSeconds {
			return maxRateLimitRetryDelay, true
		}
		return time.Duration(seconds) * time.Second, true
	}

	retryAt, err := http.ParseTime(value)
	if err != nil {
		return 0, false
	}
	delay := retryAt.Sub(now)
	if delay <= 0 {
		return 0, true
	}
	if delay > maxRateLimitRetryDelay {
		return maxRateLimitRetryDelay, true
	}
	return delay, true
}

func rateLimitFallbackDelay(attempt int) time.Duration {
	delay := rateLimitRetryDelayBase
	for currentAttempt := 1; currentAttempt < attempt; currentAttempt++ {
		if delay >= maxRateLimitRetryDelay/2 {
			return maxRateLimitRetryDelay
		}
		delay *= 2
	}
	if delay > maxRateLimitRetryDelay {
		return maxRateLimitRetryDelay
	}
	return delay
}

func waitForRetryDelay(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
