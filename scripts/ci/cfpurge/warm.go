package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// WarmUserAgent identifies warm-up traffic so it can be filtered in logs and metrics.
	WarmUserAgent = "go-mod-graph-warmup"
	// WarmDefaultRate is requests per second: inside the 20-50 req/s range of the spec,
	// low end so the origin never sees a burst.
	WarmDefaultRate = 20
	// WarmRequestTimeout bounds one GET; an origin render is far below it.
	WarmRequestTimeout = 30 * time.Second
)

// WarmResult counts outcomes by class.
type WarmResult struct {
	OK       int64 // 2xx
	NotFound int64 // 404, ignored: a page may legitimately not exist
	Failed   int64 // other statuses and network errors
}

// Warm GETs every URL at most rate times per second and drains the body so the edge
// caches the full response. Failures are counted, never fatal.
func Warm(ctx context.Context, client *http.Client, urls []string, rate int, log io.Writer) WarmResult {
	var res WarmResult
	if len(urls) == 0 || rate <= 0 {
		return res
	}
	tick := time.NewTicker(time.Second / time.Duration(rate))
	defer tick.Stop()

	var wg sync.WaitGroup
	// Bound in-flight requests to one second of traffic so a slow origin cannot pile up goroutines.
	sem := make(chan struct{}, rate)
loop:
	for _, u := range urls {
		select {
		case <-ctx.Done():
			break loop
		case <-tick.C:
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(u string) {
			defer wg.Done()
			defer func() { <-sem }()
			switch status := get(ctx, client, u); {
			case status >= 200 && status < 300:
				atomic.AddInt64(&res.OK, 1)
			case status == http.StatusNotFound:
				atomic.AddInt64(&res.NotFound, 1)
			default:
				atomic.AddInt64(&res.Failed, 1)
				_, _ = fmt.Fprintf(log, "warm %s: status %d\n", u, status)
			}
		}(u)
	}
	wg.Wait()
	return res
}

// get returns the status code, or 0 on a network error.
func get(ctx context.Context, client *http.Client, u string) int {
	ctx, cancel := context.WithTimeout(ctx, WarmRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0
	}
	req.Header.Set("User-Agent", WarmUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return 0
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}
