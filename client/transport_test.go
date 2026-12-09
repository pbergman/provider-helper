package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pbergman/provider"
)

type mockConfig struct {
	provider.DebugConfig

	baseURI     *url.URL
	apiToken    string
	userAgent   string
	maxAttempts int
	retryCodes  []int
}

func (m *mockConfig) GetBaseUri() *url.URL { return m.baseURI }
func (m *mockConfig) GetApiToken() string  { return m.apiToken }
func (m *mockConfig) GetUserAgent() string { return m.userAgent }
func (m *mockConfig) GetMaxAttempts() int  { return m.maxAttempts }
func (m *mockConfig) GetRetryCodes() []int { return m.retryCodes }

type logEntry struct {
	level   provider.OutputLevel
	message string
}

type mockLogger struct {
	mu      sync.Mutex
	entries []logEntry
	t       *testing.T
	level   provider.OutputLevel
}

func newTestLogger(t *testing.T) *mockLogger {
	t.Helper()

	var level provider.OutputLevel
	if val, ok := os.LookupEnv("DEBUG"); ok {
		if x, err := strconv.Atoi(val); err == nil {
			level = provider.OutputLevel(x)
		}
	}

	return &mockLogger{
		t:     t,
		level: level,
	}
}

func (l *mockLogger) Log(level provider.OutputLevel, message string, args ...any) {
	formatted := fmt.Sprintf(message, args...)

	if l.t != nil && l.level >= level {
		l.t.Logf("[level %d] %s", level, formatted)
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.entries = append(l.entries, logEntry{
		level:   level,
		message: formatted,
	})
}

func (l *mockLogger) Entries() []logEntry {
	l.mu.Lock()
	defer l.mu.Unlock()

	out := make([]logEntry, len(l.entries))
	copy(out, l.entries)
	return out
}

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type trackingBody struct {
	io.Reader
	closeCount atomic.Int32
}

func (b *trackingBody) Close() error {
	b.closeCount.Add(1)
	return nil
}

func TestTransport_HeadersAndBaseURI(t *testing.T) {
	baseURI, _ := url.Parse("https://example.com")

	cfg := &mockConfig{
		baseURI:     baseURI,
		apiToken:    "secret-token",
		userAgent:   "my-libdns-client/1.0",
		maxAttempts: 1,
	}

	var capturedReq *http.Request
	rt := &transport{
		config: cfg,
		logger: newTestLogger(t),
		RoundTripper: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			capturedReq = req
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("ok")),
			}, nil
		}),
	}

	reqGet, _ := http.NewRequest(http.MethodGet, "zones", nil)
	if _, err := rt.RoundTrip(reqGet); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if got := capturedReq.URL.String(); got != "https://example.com" {
		t.Errorf("expected resolved URL https://example.com, got %s", got)
	}
	if got := capturedReq.Header.Get("Authorization"); got != "Bearer secret-token" {
		t.Errorf("expected Authorization header, got %s", got)
	}
	if got := capturedReq.Header.Get("User-Agent"); got != "my-libdns-client/1.0" {
		t.Errorf("expected User-Agent header, got %s", got)
	}
	if got := capturedReq.Header.Get("Content-Type"); got != "" {
		t.Errorf("expected no Content-Type on GET without body, got %s", got)
	}

	reqPost, _ := http.NewRequest(http.MethodPost, "zones", strings.NewReader(`{"name":"example.com"}`))
	if _, err := rt.RoundTrip(reqPost); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := capturedReq.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("expected Content-Type application/json on POST with body, got %s", got)
	}
}

func TestTransport_RetryWithRewindableBodyAndLogging(t *testing.T) {
	cfg := &mockConfig{
		apiToken:    "token",
		maxAttempts: 3,
		retryCodes:  []int{http.StatusTooManyRequests, http.StatusServiceUnavailable},
	}
	logger := newTestLogger(t)

	var attempts atomic.Int32
	var receivedBodies []string

	rt := &transport{
		config: cfg,
		logger: logger,
		RoundTripper: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			attempt := attempts.Add(1)

			bodyBytes, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("failed reading request body on attempt %d: %v", attempt, err)
			}
			_ = req.Body.Close()
			receivedBodies = append(receivedBodies, string(bodyBytes))

			if attempt < 3 {
				hdr := make(http.Header)
				// Datum in het verleden -> delay=0 -> valt terug op backoff
				hdr.Set("Retry-After", time.Now().Add(-time.Second).UTC().Format(http.TimeFormat))
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     hdr,
					Body:       io.NopCloser(strings.NewReader("rate limited")),
				}, nil
			}

			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"success":true}`)),
			}, nil
		}),
	}

	payload := `{"type":"A","name":"www","content":"1.2.3.4"}`
	req, _ := http.NewRequest(http.MethodPost, "https://example.com", bytes.NewReader([]byte(payload)))

	origTracker := &trackingBody{Reader: bytes.NewReader([]byte(payload))}
	req.Body = origTracker

	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected status 200, got %d", resp.StatusCode)
	}
	if attempts.Load() != 3 {
		t.Errorf("expected 3 attempts, got %d", attempts.Load())
	}
	for i, b := range receivedBodies {
		if b != payload {
			t.Errorf("attempt %d received wrong body: got %q, want %q", i+1, b, payload)
		}
	}
	if closes := origTracker.closeCount.Load(); closes != 1 {
		t.Errorf("expected original.Body to be closed once, got %d", closes)
	}

	// Controleer logberichten voor poging 1 en poging 2
	entries := logger.Entries()
	if len(entries) != 2 {
		t.Fatalf("expected 2 log entries for 2 retries, got %d", len(entries))
	}
	for i, entry := range entries {
		if entry.level != provider.OutputVerbose {
			t.Errorf("log %d: expected level OutputVerbose, got %v", i, entry.level)
		}
		wantPrefix := fmt.Sprintf("retrying request after HTTP 429 (attempt %d/3)", i+1)
		if !strings.HasPrefix(entry.message, wantPrefix) {
			t.Errorf("log %d: expected prefix %q, got %q", i, wantPrefix, entry.message)
		}
		if !strings.HasSuffix(entry.message, "(backoff)") {
			t.Errorf("log %d: expected suffix '(backoff)', got %q", i, entry.message)
		}
	}
}

func TestTransport_SkipRetryWhenBodyNotRewindableAndLogging(t *testing.T) {
	cfg := &mockConfig{
		maxAttempts: 3,
		retryCodes:  []int{http.StatusServiceUnavailable},
	}
	logger := newTestLogger(t)

	var attempts atomic.Int32
	rt := &transport{
		config: cfg,
		logger: logger,
		RoundTripper: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			attempts.Add(1)
			_, _ = io.ReadAll(req.Body)
			_ = req.Body.Close()

			return &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Body:       io.NopCloser(strings.NewReader("server busy")),
			}, nil
		}),
	}

	rawBody := &trackingBody{Reader: strings.NewReader("one-time-stream")}
	req, _ := http.NewRequest(http.MethodPost, "https://example.com", rawBody)
	req.GetBody = nil

	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if attempts.Load() != 1 {
		t.Errorf("expected 1 attempt without GetBody, got %d", attempts.Load())
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("expected status 503, got %d", resp.StatusCode)
	}

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("expected response body to still be readable, got error: %v", err)
	}
	if string(respBytes) != "server busy" {
		t.Errorf("expected body 'server busy', got %q", string(respBytes))
	}
	if closes := rawBody.closeCount.Load(); closes != 1 {
		t.Errorf("expected rawBody to be closed once by wrapped RoundTripper, got %d", closes)
	}

	// Controleer logbericht voor overgeslagen retry
	entries := logger.Entries()
	if len(entries) != 1 {
		t.Fatalf("expected 1 log entry, got %d", len(entries))
	}
	wantMsg := "skipping retry after HTTP 503: request body cannot be rewound"
	if entries[0].level != provider.OutputVerbose || entries[0].message != wantMsg {
		t.Errorf("got log (%v, %q), want (%v, %q)", entries[0].level, entries[0].message, provider.OutputVerbose, wantMsg)
	}
}

func TestTransport_RetryAfterHeaderLogging(t *testing.T) {
	cfg := &mockConfig{
		maxAttempts: 2,
		retryCodes:  []int{http.StatusTooManyRequests},
	}
	logger := newTestLogger(t)

	var attempts atomic.Int32
	rt := &transport{
		config: cfg,
		logger: logger,
		RoundTripper: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if attempts.Add(1) == 1 {
				hdr := make(http.Header)
				hdr.Set("Retry-After", "0") // 0 seconden -> valt terug op backoff
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     hdr,
					Body:       io.NopCloser(strings.NewReader("")),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("ok")),
			}, nil
		}),
	}

	req, _ := http.NewRequest(http.MethodGet, "https://example.com", nil)
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	entries := logger.Entries()
	if len(entries) != 1 {
		t.Fatalf("expected 1 log entry, got %d", len(entries))
	}
	if !strings.Contains(entries[0].message, "attempt 1/2") {
		t.Errorf("expected 'attempt 1/2' in log message, got %q", entries[0].message)
	}
}

func TestTransport_ContextCancelDuringWait(t *testing.T) {
	cfg := &mockConfig{
		maxAttempts: 3,
		retryCodes:  []int{http.StatusTooManyRequests},
	}
	logger := newTestLogger(t)

	rt := &transport{
		config: cfg,
		logger: logger,
		RoundTripper: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			hdr := make(http.Header)
			hdr.Set("Retry-After", "60")
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     hdr,
				Body:       io.NopCloser(strings.NewReader("slow down")),
			}, nil
		}),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "example.com", nil)
	_, err := rt.RoundTrip(req)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expected context.DeadlineExceeded, got %v", err)
	}
	// Controleer dat de 60s Retry-After wel correct gelogd is vóór de context-timeout
	entries := logger.Entries()
	if len(entries) != 1 {
		t.Fatalf("expected 1 log entry before cancel, got %d", len(entries))
	}
	wantMsg := "retrying request after HTTP 429 (attempt 1/3), waiting 1m0s (Retry-After)"
	if entries[0].message != wantMsg {
		t.Errorf("got log %q, want %q", entries[0].message, wantMsg)
	}
}
func TestTransport_GetDelay(t *testing.T) {
	tr := &transport{}
	tests := []struct {
		name    string
		header  string
		wantOK  bool
		wantMin time.Duration
		wantMax time.Duration
	}{
		{
			name:   "empty header",
			header: "",
			wantOK: false,
		},
		{
			name:    "valid seconds",
			header:  "5",
			wantOK:  true,
			wantMin: 5 * time.Second,
			wantMax: 5 * time.Second,
		},
		{
			name:   "negative seconds",
			header: "-3",
			wantOK: false,
		},
		{
			name:   "invalid string",
			header: "not-a-number-or-date",
			wantOK: false,
		},
		{
			name:    "future HTTP date",
			header:  time.Now().Add(3 * time.Second).UTC().Format(http.TimeFormat),
			wantOK:  true,
			wantMin: 1 * time.Second,
			wantMax: 4 * time.Second,
		},
		{
			name:    "past HTTP date clamps to zero",
			header:  time.Now().Add(-10 * time.Second).UTC().Format(http.TimeFormat),
			wantOK:  true,
			wantMin: 0,
			wantMax: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tr.getDelay(tc.header)
			if ok != tc.wantOK {
				t.Fatalf("getDelay(%q) ok = %v, want %v", tc.header, ok, tc.wantOK)
			}
			if ok && (got < tc.wantMin || got > tc.wantMax) {
				t.Errorf("getDelay(%q) = %v, want between %v and %v", tc.header, got, tc.wantMin, tc.wantMax)
			}
		})
	}
}
func TestTransport_ZeroMaxAttemptsAndNilLogger(t *testing.T) {
	cfg := &mockConfig{
		maxAttempts: 0,
	}
	var attempts atomic.Int32
	rt := &transport{
		config: cfg,
		logger: nil,
		RoundTripper: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			attempts.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("ok")),
			}, nil
		}),
	}
	rt.Log(provider.OutputVerbose, "test nil logger safety")
	req, _ := http.NewRequest(http.MethodGet, "example.com", nil)
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()
	if attempts.Load() != 1 {
		t.Errorf("expected 1 attempt when maxAttempts is 0, got %d", attempts.Load())
	}
}
