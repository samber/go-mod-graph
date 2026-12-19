package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

const (
	// proxy.golang.org answers in well under a second; 30s tolerates cold fetches of uncached modules.
	defaultRequestTimeout = 30 * time.Second
	// 1 try + 4 retries: enough to ride out a short 429 burst without stalling a weekly job.
	defaultMaxAttempts = 5
	// First retry waits 500ms, then doubles.
	defaultBackoffBase = 500 * time.Millisecond
	// Caps exponential growth so the last retries stay bounded.
	maxBackoff = 15 * time.Second
	// Caps a server-provided Retry-After so a bad header cannot stall the crawl.
	maxRetryAfter = 30 * time.Second
	// go.mod/.info files are KBs and OSV batches well below this; larger means a broken or hostile server.
	maxBodyBytes = 16 << 20
	userAgent    = "go-mod-graph-crawler (+https://github.com/samber/go-mod-graph)"
)

// ErrNotFound marks a permanent absence (HTTP 404 or 410).
var ErrNotFound = errors.New("not found")

// ErrMalformed marks a response that arrived intact but cannot be parsed.
var ErrMalformed = errors.New("malformed response")

// StatusError is a non-success HTTP status.
type StatusError struct {
	Code int
	URL  string
}

func (e *StatusError) Error() string { return fmt.Sprintf("%s: HTTP %d", e.URL, e.Code) }

// Is makes errors.Is(err, ErrNotFound) true for 404 and 410. The Go proxy
// answers 410 for versions removed after a retraction or takedown.
func (e *StatusError) Is(target error) bool {
	return target == ErrNotFound && (e.Code == http.StatusNotFound || e.Code == http.StatusGone)
}

// isPermanent reports errors that will not change on retry: recorded, not fatal.
func isPermanent(err error) bool {
	return errors.Is(err, ErrNotFound) || errors.Is(err, ErrMalformed)
}

// HTTPOptions tunes the retrying client. Zero values select the defaults.
type HTTPOptions struct {
	Timeout   time.Duration
	Attempts  int
	Backoff   time.Duration
	Transport http.RoundTripper
	// MaxBody caps a response body; 0 selects maxBodyBytes.
	MaxBody int
}

type httpClient struct {
	hc       *http.Client
	attempts int
	backoff  time.Duration
	maxBody  int
}

func newHTTPClient(o HTTPOptions) *httpClient {
	if o.Timeout <= 0 {
		o.Timeout = defaultRequestTimeout
	}
	if o.Attempts <= 0 {
		o.Attempts = defaultMaxAttempts
	}
	if o.Backoff <= 0 {
		o.Backoff = defaultBackoffBase
	}
	return &httpClient{
		hc:       &http.Client{Timeout: o.Timeout, Transport: o.Transport},
		attempts: o.Attempts,
		backoff:  o.Backoff,
		maxBody:  cmp.Or(o.MaxBody, maxBodyBytes),
	}
}

// do performs the request, retrying network errors, 429 and 5xx with
// exponential backoff. Other statuses fail immediately with *StatusError.
func (c *httpClient) do(ctx context.Context, method, url string, body []byte, contentType string) ([]byte, error) {
	var lastErr error
	for attempt := 1; attempt <= c.attempts; attempt++ {
		data, retryAfter, err := c.once(ctx, method, url, body, contentType)
		if err == nil {
			return data, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, ErrMalformed) {
			return nil, err
		}
		var se *StatusError
		if errors.As(err, &se) && se.Code != http.StatusTooManyRequests && se.Code < 500 {
			return nil, err
		}
		lastErr = err
		if attempt == c.attempts {
			break
		}
		wait := c.waitFor(attempt, retryAfter)
		slog.Warn("request failed, retrying", "url", url, "attempt", attempt, "wait", wait, "err", err)
		if err := sleepCtx(ctx, wait); err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("after %d attempts: %w", c.attempts, lastErr)
}

func (c *httpClient) waitFor(attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		return min(retryAfter, maxRetryAfter)
	}
	return min(c.backoff<<(attempt-1), maxBackoff)
}

func (c *httpClient) once(ctx context.Context, method, url string, body []byte, contentType string) ([]byte, time.Duration, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", userAgent)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() {
		if cerr := resp.Body.Close(); cerr != nil {
			slog.Debug("close response body", "url", url, "err", cerr)
		}
	}()
	if resp.StatusCode != http.StatusOK {
		return nil, parseRetryAfter(resp.Header.Get("Retry-After")), &StatusError{Code: resp.StatusCode, URL: url}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(c.maxBody)+1))
	if err != nil {
		return nil, 0, err
	}
	if len(data) > c.maxBody {
		return nil, 0, fmt.Errorf("%s: %w: body exceeds %d bytes", url, ErrMalformed, c.maxBody)
	}
	return data, 0, nil
}

// parseRetryAfter reads the delta-seconds form only; the HTTP-date form is rare for these hosts.
func parseRetryAfter(v string) time.Duration {
	secs, err := strconv.Atoi(v)
	if err != nil || secs <= 0 {
		return 0
	}
	return time.Duration(secs) * time.Second
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
