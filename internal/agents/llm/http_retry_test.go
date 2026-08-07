package llm

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type testRoundTripFunc func(*http.Request) (*http.Response, error)

func (f testRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func testHTTPResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(bytes.NewBufferString(body)),
		Header:     make(http.Header),
	}
}

type failingReadCloser struct {
	err error
}

func (r *failingReadCloser) Read([]byte) (int, error) { return 0, r.err }
func (r *failingReadCloser) Close() error             { return nil }

type cancelingReadCloser struct {
	cancel context.CancelFunc
}

func (r *cancelingReadCloser) Read([]byte) (int, error) {
	r.cancel()
	return 0, context.Canceled
}
func (r *cancelingReadCloser) Close() error { return nil }

func TestDoLLMJSONRequestRetriesTransientStatus(t *testing.T) {
	attempts := 0
	client := &http.Client{Transport: testRoundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			return testHTTPResponse(http.StatusInternalServerError, "try again"), nil
		}
		return testHTTPResponse(http.StatusOK, `{"ok":true}`), nil
	})}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var waited []time.Duration
	body, status, err := doLLMJSONRequestWithRetryPolicy(ctx, client, "http://llm.test", []byte(`{}`), 2, nil, httpRetryPolicy{
		now: time.Now,
		wait: func(_ context.Context, delay time.Duration) error {
			waited = append(waited, delay)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("doLLMJSONRequest() error = %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d", status, http.StatusOK)
	}
	if string(body) != `{"ok":true}` {
		t.Fatalf("body = %q", string(body))
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
	if len(waited) != 1 || waited[0] != 750*time.Millisecond {
		t.Fatalf("retry delays = %v, want [750ms]", waited)
	}
}

func TestDoLLMJSONRequestDoesNotRetryClientErrors(t *testing.T) {
	attempts := 0
	client := &http.Client{Transport: testRoundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		return testHTTPResponse(http.StatusUnauthorized, "bad key"), nil
	})}

	_, status, err := doLLMJSONRequest(context.Background(), client, "http://llm.test", []byte(`{}`), 2, nil)
	if err != nil {
		t.Fatalf("doLLMJSONRequest() error = %v", err)
	}
	if status != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", status, http.StatusUnauthorized)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}

func TestDoLLMJSONRequestRetriesResponseBodyReadFailure(t *testing.T) {
	attempts := 0
	client := &http.Client{Transport: testRoundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       &failingReadCloser{err: errors.New("truncated response")},
				Header:     make(http.Header),
			}, nil
		}
		return testHTTPResponse(http.StatusOK, `{"ok":true}`), nil
	})}

	body, status, err := doLLMJSONRequestWithRetryPolicy(context.Background(), client, "http://llm.test", []byte(`{}`), 2, nil, httpRetryPolicy{
		now: time.Now,
		wait: func(context.Context, time.Duration) error {
			return nil
		},
	})
	if err != nil {
		t.Fatalf("doLLMJSONRequest() error = %v", err)
	}
	if status != http.StatusOK || string(body) != `{"ok":true}` {
		t.Fatalf("status/body = %d/%q, want 200/valid JSON", status, string(body))
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
}

func TestDoLLMJSONRequestDoesNotRetryReadFailureAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	attempts := 0
	client := &http.Client{Transport: testRoundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       &cancelingReadCloser{cancel: cancel},
			Header:     make(http.Header),
		}, nil
	})}

	_, _, err := doLLMJSONRequest(ctx, client, "http://llm.test", []byte(`{}`), 2, nil)
	if err == nil || !strings.Contains(err.Error(), "failed to read response") {
		t.Fatalf("doLLMJSONRequest() error = %v, want response read error", err)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}

func TestDoLLMJSONRequestHonorsRetryAfterForRateLimits(t *testing.T) {
	now := time.Date(2026, time.August, 5, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		retryAfter string
		wantDelay  time.Duration
	}{
		{name: "delta seconds", retryAfter: "17", wantDelay: 17 * time.Second},
		{name: "HTTP date", retryAfter: now.Add(23 * time.Second).Format(http.TimeFormat), wantDelay: 23 * time.Second},
		{name: "large server delay is capped", retryAfter: "120", wantDelay: maxRateLimitRetryDelay},
		{name: "far future HTTP date is capped", retryAfter: now.Add(2 * time.Minute).Format(http.TimeFormat), wantDelay: maxRateLimitRetryDelay},
		{name: "invalid header uses fallback", retryAfter: "later", wantDelay: rateLimitRetryDelayBase},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			attempts := 0
			client := &http.Client{Transport: testRoundTripFunc(func(*http.Request) (*http.Response, error) {
				attempts++
				if attempts == 1 {
					response := testHTTPResponse(http.StatusTooManyRequests, "rate limited")
					response.Header.Set("Retry-After", tt.retryAfter)
					return response, nil
				}
				return testHTTPResponse(http.StatusOK, `{"ok":true}`), nil
			})}

			var waited []time.Duration
			body, status, err := doLLMJSONRequestWithRetryPolicy(context.Background(), client, "http://llm.test", []byte(`{}`), 2, nil, httpRetryPolicy{
				now: func() time.Time { return now },
				wait: func(_ context.Context, delay time.Duration) error {
					waited = append(waited, delay)
					return nil
				},
			})
			if err != nil {
				t.Fatalf("doLLMJSONRequest() error = %v", err)
			}
			if status != http.StatusOK || string(body) != `{"ok":true}` {
				t.Fatalf("status/body = %d/%q, want 200/valid JSON", status, string(body))
			}
			if attempts != 2 {
				t.Fatalf("attempts = %d, want 2", attempts)
			}
			if len(waited) != 1 || waited[0] != tt.wantDelay {
				t.Fatalf("retry delays = %v, want [%s]", waited, tt.wantDelay)
			}
		})
	}
}

func TestRateLimitFallbackDelayIncreasesAndCaps(t *testing.T) {
	tests := []struct {
		attempt int
		want    time.Duration
	}{
		{attempt: 1, want: 5 * time.Second},
		{attempt: 2, want: 10 * time.Second},
		{attempt: 3, want: 20 * time.Second},
		{attempt: 4, want: 30 * time.Second},
		{attempt: 10, want: 30 * time.Second},
	}

	for _, tt := range tests {
		if got := rateLimitFallbackDelay(tt.attempt); got != tt.want {
			t.Errorf("rateLimitFallbackDelay(%d) = %s, want %s", tt.attempt, got, tt.want)
		}
	}
}

func TestParseRetryAfterPastDateRequestsImmediateRetry(t *testing.T) {
	now := time.Date(2026, time.August, 5, 10, 0, 0, 0, time.UTC)
	delay, ok := parseRetryAfter(now.Add(-time.Minute).Format(http.TimeFormat), now)
	if !ok || delay != 0 {
		t.Fatalf("parseRetryAfter(past date) = %s, %v; want 0, true", delay, ok)
	}
}

func TestWaitForRetryDelayIsContextCancellable(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := waitForRetryDelay(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("waitForRetryDelay() error = %v, want context.Canceled", err)
	}
}
