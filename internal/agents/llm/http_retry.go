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

	// maxResponseBytes bounds the provider response body that is read into
	// memory: about twice the text of an answer at the largest
	// llm.max_output_tokens (1,000,000 tokens at about four bytes each).
	maxResponseBytes = 8 << 20
)

type httpRetryPolicy struct {
	now  func() time.Time
	wait func(context.Context, time.Duration) error
}

// doLLMJSONRequest posts body to url, retrying a failed transport and a
// retryable status up to attempts times. configure prepares each attempt's
// request; an error from it ends the call before that request is sent.
func doLLMJSONRequest(ctx context.Context, client *http.Client, url string, body []byte, attempts int, configure func(*http.Request) error) ([]byte, int, error) {
	return doLLMJSONRequestWithRetryPolicy(ctx, client, url, body, attempts, configure, httpRetryPolicy{
		now:  time.Now,
		wait: waitForRetryDelay,
	})
}

func doLLMJSONRequestWithRetryPolicy(ctx context.Context, client *http.Client, url string, body []byte, attempts int, configure func(*http.Request) error, retryPolicy httpRetryPolicy) ([]byte, int, error) {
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
			if err := configure(req); err != nil {
				return nil, 0, err
			}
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

			respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
			// The body was read to its end, to an error or past the limit,
			// so an error closing it does not change the outcome.
			_ = resp.Body.Close()
			if readErr != nil {
				if ctx.Err() != nil {
					return nil, resp.StatusCode, fmt.Errorf("failed to read response: %w", readErr)
				}
				lastErr = fmt.Errorf("failed to read response: %w", readErr)
				lastBody = nil
				lastStatus = 0
			} else if len(respBody) > maxResponseBytes {
				return nil, resp.StatusCode, fmt.Errorf("response body (status %d) is larger than %d MiB", resp.StatusCode, maxResponseBytes>>20)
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

// responseStatusError reports a provider response with a status other than
// 200 OK. The body is cut to an excerpt: it can be a proxy's error page far
// longer than any provider error, and the error is logged and kept with the
// run.
func responseStatusError(status int, body []byte) error {
	return fmt.Errorf("API error (status %d): %s", status, responseExcerpt(string(body)))
}

// responseParseError reports a 200 OK response that is not the provider's
// JSON, such as a proxy's sign-in page, with an excerpt of the body.
func responseParseError(status int, body []byte, err error) error {
	excerpt := responseExcerpt(string(body))
	if excerpt == "" {
		return fmt.Errorf("failed to parse response (status %d): %w", status, err)
	}
	return fmt.Errorf("failed to parse response (status %d): %w; response excerpt: %q", status, err, excerpt)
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
