package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

const (
	// DefaultAPIBase is the Cloudflare API root.
	DefaultAPIBase = "https://api.cloudflare.com/client/v4"
	// PurgeBatchSize is the maximum number of files per purge_cache call (Cloudflare limit).
	PurgeBatchSize = 100
	// PurgeMaxAttempts bounds attempts per call on 429, 5xx and network errors.
	PurgeMaxAttempts = 5
	// PurgeBaseBackoff is the first retry delay; it doubles on every attempt.
	PurgeBaseBackoff = 2 * time.Second
	// PurgeMaxBackoff caps one wait, including a server-provided Retry-After.
	PurgeMaxBackoff = 60 * time.Second
	// PurgeRequestTimeout bounds one API call.
	PurgeRequestTimeout = 30 * time.Second
	// maxErrBody limits how much of an error response is echoed to the logs.
	maxErrBody = 512
	// ComparePrefixPath is the path purged by prefix when the compare marker is set.
	ComparePrefixPath = "/compare/"
	// permanent marks an error that retrying cannot fix.
	permanent time.Duration = -1
)

// Purger calls the Cloudflare purge_cache endpoint. The token is only ever put in the
// Authorization header, never in errors or logs.
type Purger struct {
	Client      *http.Client
	APIBase     string
	ZoneID      string
	Token       string
	Sleep       func(time.Duration) // injected in tests
	MaxAttempts int
	BaseBackoff time.Duration
	Log         io.Writer
}

// PurgeResult reports what was sent.
type PurgeResult struct {
	Files    int
	Batches  int
	Prefixes int
}

// Purge purges the URLs in batches, then the prefix when non-empty (host+path, no scheme).
// An empty request makes no API call.
func (p *Purger) Purge(ctx context.Context, urls []string, prefix string) (PurgeResult, error) {
	var res PurgeResult
	for start := 0; start < len(urls); start += PurgeBatchSize {
		end := min(start+PurgeBatchSize, len(urls))
		if err := p.post(ctx, map[string]any{"files": urls[start:end]}); err != nil {
			return res, fmt.Errorf("purge files %d-%d: %w", start, end, err)
		}
		res.Files += end - start
		res.Batches++
	}
	if prefix != "" {
		if err := p.post(ctx, map[string]any{"prefixes": []string{prefix}}); err != nil {
			return res, fmt.Errorf("purge prefix %s: %w", prefix, err)
		}
		res.Prefixes++
	}
	return res, nil
}

func (p *Purger) post(ctx context.Context, body any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	endpoint := p.APIBase + "/zones/" + p.ZoneID + "/purge_cache"
	backoff := p.BaseBackoff
	var lastErr error
	for attempt := 1; attempt <= p.MaxAttempts; attempt++ {
		wait, err := p.once(ctx, endpoint, payload)
		if err == nil {
			return nil
		}
		lastErr = err
		if wait == permanent || attempt == p.MaxAttempts {
			break
		}
		if wait == 0 {
			wait = backoff
		}
		wait = min(wait, PurgeMaxBackoff)
		_, _ = fmt.Fprintf(p.Log, "purge attempt %d/%d failed (%v), retrying in %s\n", attempt, p.MaxAttempts, err, wait)
		p.Sleep(wait)
		backoff *= 2
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return lastErr
}

// once makes one call. On error the duration is `permanent`, 0 (retryable, no server hint)
// or the Retry-After delay.
func (p *Purger) once(ctx context.Context, endpoint string, payload []byte) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, PurgeRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return permanent, err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.Client.Do(req)
	if err != nil {
		// The url.Error carries the endpoint (no secret in it) and the cause.
		return 0, fmt.Errorf("request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrBody))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return 0, nil
	}
	err = fmt.Errorf("status %d: %s", resp.StatusCode, bytes.TrimSpace(body))
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		if secs, convErr := strconv.Atoi(resp.Header.Get("Retry-After")); convErr == nil && secs > 0 {
			return time.Duration(secs) * time.Second, err
		}
		return 0, err
	case resp.StatusCode >= 500:
		return 0, err
	default:
		return permanent, err // other 4xx (bad token, zone, payload): retrying cannot help
	}
}
