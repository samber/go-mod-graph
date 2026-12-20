package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	// Public data API, the same default as the server's DATA_BASE_URL.
	defaultAPIURL = "https://go-mod-graph-api.samber.dev/v1/"
	// The catalog and the sitemaps are read whole; a few MB each, tens of MB for a very large catalog.
	maxReadBytes = 64 << 20
	// The CDN answers a cached object in milliseconds; 30s tolerates reading a large catalog from the origin.
	readTimeout = 30 * time.Second
	// One try plus two retries ride out a CDN or origin hiccup without stalling a weekly job.
	readAttempts = 3
)

// HTTPReader is a Reader on the public data API. Every read of a production crawl goes
// through it: the CDN pulls from the object storage for free, so the crawler never calls
// the storage API to read. A 404 means absent; other failures are retried, then reported.
type HTTPReader struct {
	base string // https://host/v1/, trailing slash
	http *httpClient
}

// NewHTTPReader validates base like the server's DATA_BASE_URL: https, or http on a loopback host.
func NewHTTPReader(base string, o HTTPOptions) (*HTTPReader, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid API URL %q: %v", errUsage, base, err)
	}
	loopback := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	secure := u.Scheme == "https" || (u.Scheme == "http" && loopback)
	if u.Host == "" || !secure {
		return nil, fmt.Errorf("%w: API URL %q must be an https URL (http only for localhost)", errUsage, base)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("%w: API URL %q must not contain credentials, query or fragment", errUsage, base)
	}
	if o.Timeout <= 0 {
		o.Timeout = readTimeout
	}
	if o.Attempts <= 0 {
		o.Attempts = readAttempts
	}
	if o.MaxBody <= 0 {
		o.MaxBody = maxReadBytes
	}
	return &HTTPReader{base: strings.TrimRight(u.String(), "/") + "/", http: newHTTPClient(o)}, nil
}

// url maps a store key ("v1/...") to its public URL: the base already ends with "/v1/".
func (r *HTTPReader) url(key string) (string, error) {
	rel, ok := strings.CutPrefix(key, dataPrefix)
	if !ok || rel == "" {
		return "", fmt.Errorf("key %q is not under %s", key, dataPrefix)
	}
	return r.base + rel, nil
}

// Get implements Reader. The transport sends Accept-Encoding: gzip and decodes the answer.
func (r *HTTPReader) Get(ctx context.Context, key string) ([]byte, error) {
	u, err := r.url(key)
	if err != nil {
		return nil, err
	}
	data, err := r.http.do(ctx, "GET", u, nil, "")
	if errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("%s: %w", key, ErrNotExist)
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", key, err)
	}
	return data, nil
}

// Exists implements Reader with a HEAD request.
func (r *HTTPReader) Exists(ctx context.Context, key string) (bool, error) {
	u, err := r.url(key)
	if err != nil {
		return false, err
	}
	_, err = r.http.do(ctx, "HEAD", u, nil, "")
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, ErrNotFound):
		return false, nil
	default:
		return false, fmt.Errorf("head %s: %w", key, err)
	}
}
