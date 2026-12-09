package client

import (
	"context"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/pbergman/provider"
)

type transport struct {
	http.RoundTripper
	config Config
	logger Logger
}

func (t *transport) Log(level provider.OutputLevel, message string, args ...any) {

	if t.logger != nil {
		t.logger.Log(level, message, args...)
	}
}

func (t *transport) clone(original *http.Request) (*http.Request, error) {
	var request = original.Clone(original.Context())

	if original.Body != nil && original.GetBody != nil {

		body, err := original.GetBody()

		if err != nil {
			return nil, err
		}

		request.Body = body
	}

	if uri := t.config.GetBaseUri(); uri != nil {
		request.URL = uri.ResolveReference(request.URL)
	}

	request.Header.Set("Authorization", "Bearer "+t.config.GetApiToken())
	request.Header.Set("Accept", "*/*")

	if request.Body != nil {
		request.Header.Set("Content-Type", "application/json")
	}

	if ua := t.config.GetUserAgent(); ua != "" {
		request.Header.Set("User-Agent", ua)
	}

	return request, nil
}

func (t *transport) RoundTrip(original *http.Request) (*http.Response, error) {

	if original.Body != nil && original.GetBody != nil {
		defer func() { _ = original.Body.Close() }()
	}

	var (
		resp        *http.Response
		request     *http.Request
		err         error
		maxAttempts = max(1, t.config.GetMaxAttempts())
		retryCodes  = t.config.GetRetryCodes()
	)

	for attempt := 1; attempt <= maxAttempts; attempt++ {

		if request, err = t.clone(original); err != nil {
			return nil, err
		}

		resp, err = t.RoundTripper.RoundTrip(request)

		if err != nil {
			return nil, err
		}

		if !slices.Contains(retryCodes, resp.StatusCode) || attempt == maxAttempts {
			return resp, nil
		}

		// Check before closing resp.Body if we can rety
		if original.Body != nil && original.GetBody == nil {
			t.Log(provider.OutputVerbose, "skipping retry after HTTP %d: request body cannot be rewound", resp.StatusCode)
			return resp, nil
		}

		var (
			delay  time.Duration
			reason string
		)

		if resp.StatusCode == http.StatusTooManyRequests {
			if retry, ok := t.getDelay(resp.Header.Get("retry-after")); ok {
				delay, reason = retry, "Retry-After"
			}
		}

		if "" == reason || delay == 0 {
			delay, reason = t.exponentialBackoff(attempt-1), "backoff"
		}

		t.Log(provider.OutputVerbose, "retrying request after HTTP %d (attempt %d/%d), waiting %s (%s)", resp.StatusCode, attempt, maxAttempts, delay, reason)

		if resp.Body != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}

		if err := t.wait(request.Context(), delay); err != nil {
			return nil, err
		}
	}

	return resp, nil
}

func (t *transport) exponentialBackoff(attempt int) time.Duration {
	const (
		initial = time.Second
		maxWait = 30 * time.Second
	)

	if attempt >= 5 {
		return maxWait
	}

	delay := initial * time.Duration(1<<attempt)

	// Full jitter: random delay between 0 and the calculated backoff.
	return time.Duration(rand.Int64N(int64(delay) + 1))
}

func (t *transport) getDelay(value string) (time.Duration, bool) {
	if value == "" {
		return 0, false
	}

	// Retry-After: <seconds>
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds < 0 || seconds > math.MaxInt64/int64(time.Second) {
			return 0, false
		}

		return time.Duration(seconds) * time.Second, true
	}

	// Retry-After: <HTTP-date>
	after, err := http.ParseTime(value)
	if err != nil {
		return 0, false
	}

	delay := time.Until(after)
	if delay < 0 {
		delay = 0
	}

	return delay, true
}

func (t *transport) wait(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
