package data

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// AttemptTimeout bounds one upstream attempt, body included (spec §5: timeout 5 s).
	AttemptTimeout = 5 * time.Second
	// MaxAttempts is one try plus one retry (spec §5: 1 retry).
	MaxAttempts = 2
	// RetryDelay spaces the retry so a transient reset has time to clear without delaying the page.
	RetryDelay = 200 * time.Millisecond
	// MaxBodyBytes caps a decompressed JSON file. advisories.json is a few MB and the largest
	// module index stays far below; the cap only stops a runaway upstream from exhausting memory.
	MaxBodyBytes = 64 << 20
	// maxIdleConns is the idle connection pool size toward the data API host.
	maxIdleConns = 64
	// StreamHeaderTimeout bounds the wait for response headers of a streamed file (sitemaps).
	StreamHeaderTimeout = AttemptTimeout
	// StreamTotalTimeout bounds a whole streamed transfer: a 50,000-URL sitemap is ~10 MB.
	StreamTotalTimeout = 30 * time.Second
)

// Kind labels what is fetched, for metrics. The set is fixed so label cardinality stays bounded.
type Kind string

// Fetch kinds (spec §11).
const (
	KindVersion     Kind = "version"
	KindModuleIndex Kind = "module_index"
	KindGlobal      Kind = "global"
	KindSitemap     Kind = "sitemap"
)

var (
	// ErrNotFound means the data file does not exist: the page is a 404.
	ErrNotFound = errors.New("data: not found")
	// ErrUnavailable means the data could not be read (network, timeout, 5xx, corrupt file): the
	// page is a 503 and must never be cached.
	ErrUnavailable = errors.New("data: unavailable")
)

// FetchObserver receives data-read events for metrics.
type FetchObserver interface {
	// Fetched reports one finished fetch. status is the HTTP status, 0 for a transport error;
	// cfCache is the CF-Cache-Status response header ("" when absent).
	Fetched(kind Kind, status int, cfCache string, elapsed time.Duration)
	Retried(kind Kind)
	TimedOut(kind Kind)
}

type nopFetchObserver struct{}

func (nopFetchObserver) Fetched(Kind, int, string, time.Duration) {}
func (nopFetchObserver) Retried(Kind)                             {}
func (nopFetchObserver) TimedOut(Kind)                            {}

// Stream is an open data file, for responses too large to hold in memory.
type Stream struct {
	Body io.ReadCloser
	// ETag is the upstream validator, "" when the source has none.
	ETag string
}

// Source reads data files addressed by their path below /v1/ (for example "advisories.json").
type Source interface {
	// Fetch returns the whole decompressed file. ErrNotFound and ErrUnavailable are wrapped.
	Fetch(ctx context.Context, kind Kind, rel string) ([]byte, error)
	// Open streams a file as stored (decompressed). Same errors as Fetch.
	Open(ctx context.Context, kind Kind, rel string) (*Stream, error)
}

// HTTPSource reads from the public data API over HTTPS (Cloudflare first, object storage on a miss).
type HTTPSource struct {
	base   string
	client *http.Client
	stream *http.Client
	obs    FetchObserver
}

// NewHTTPSource returns a source rooted at base (e.g. https://api.go-mod-graph.samber.dev/v1/).
// client may be nil. The default transport sends Accept-Encoding: gzip and transparently
// decompresses Content-Encoding: gzip objects. obs may be nil.
func NewHTTPSource(base string, client *http.Client, obs FetchObserver) *HTTPSource {
	if client == nil {
		client = defaultClient()
	}
	if obs == nil {
		obs = nopFetchObserver{}
	}
	// The streaming client has no overall timeout: the caller's context bounds the transfer.
	streamClient := *client
	streamClient.Timeout = 0
	return &HTTPSource{base: strings.TrimRight(base, "/") + "/", client: client, stream: &streamClient, obs: obs}
}

// defaultClient keeps more idle connections than net/http's default of two: every page read goes
// to this single host, and crawler bursts would otherwise reconnect (TLS handshake) constantly.
func defaultClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConnsPerHost = maxIdleConns
	return &http.Client{Transport: tr}
}

// Fetch implements Source.
func (s *HTTPSource) Fetch(ctx context.Context, kind Kind, rel string) ([]byte, error) {
	var lastErr error
	for attempt := range MaxAttempts {
		if attempt > 0 {
			s.obs.Retried(kind)
			if err := sleep(ctx, RetryDelay); err != nil {
				return nil, fmt.Errorf("%w: %s: %w", ErrUnavailable, rel, err)
			}
		}
		body, retry, err := s.fetchOnce(ctx, kind, rel)
		if err == nil || !retry {
			return body, err
		}
		lastErr = err
	}
	return nil, lastErr
}

// fetchOnce makes one attempt. retry reports whether a second attempt may help.
func (s *HTTPSource) fetchOnce(ctx context.Context, kind Kind, rel string) (body []byte, retry bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, AttemptTimeout)
	defer cancel()
	start := time.Now()
	status, cfCache := 0, ""
	defer func() { s.obs.Fetched(kind, status, cfCache, time.Since(start)) }()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+rel, nil)
	if err != nil {
		return nil, false, fmt.Errorf("%w: %s: %w", ErrUnavailable, rel, err)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			s.obs.TimedOut(kind)
		}
		// A cancelled caller (client went away) gains nothing from a retry; a timeout or reset might.
		return nil, !errors.Is(ctx.Err(), context.Canceled), fmt.Errorf("%w: %s: %w", ErrUnavailable, rel, err)
	}
	defer func() { _ = resp.Body.Close() }()
	status, cfCache = resp.StatusCode, resp.Header.Get("CF-Cache-Status")

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, false, fmt.Errorf("%w: %s", ErrNotFound, rel)
	case resp.StatusCode != http.StatusOK:
		return nil, resp.StatusCode >= http.StatusInternalServerError || resp.StatusCode == http.StatusTooManyRequests,
			fmt.Errorf("%w: %s: status %d", ErrUnavailable, rel, resp.StatusCode)
	}

	data, err := readCapped(resp.Body)
	if err == nil {
		// Stored files are gzip objects the transport already inflates; a CDN that serves the
		// raw bytes without Content-Encoding is still handled.
		data, err = gunzipIfNeeded(data)
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			s.obs.TimedOut(kind)
		}
		return nil, true, fmt.Errorf("%w: %s: %w", ErrUnavailable, rel, err)
	}
	return data, false, nil
}

// Open implements Source. It does not retry once the headers arrive: a half-sent body cannot be resumed.
func (s *HTTPSource) Open(ctx context.Context, kind Kind, rel string) (*Stream, error) {
	var lastErr error
	for attempt := range MaxAttempts {
		if attempt > 0 {
			s.obs.Retried(kind)
			if err := sleep(ctx, RetryDelay); err != nil {
				return nil, fmt.Errorf("%w: %s: %w", ErrUnavailable, rel, err)
			}
		}
		st, retry, err := s.openOnce(ctx, kind, rel)
		if err == nil || !retry {
			return st, err
		}
		lastErr = err
	}
	return nil, lastErr
}

func (s *HTTPSource) openOnce(ctx context.Context, kind Kind, rel string) (st *Stream, retry bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, StreamTotalTimeout)
	start := time.Now()
	status, cfCache := 0, ""
	defer func() {
		s.obs.Fetched(kind, status, cfCache, time.Since(start))
		if err != nil {
			cancel()
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+rel, nil)
	if err != nil {
		return nil, false, fmt.Errorf("%w: %s: %w", ErrUnavailable, rel, err)
	}
	// Bound the wait for headers separately from the transfer.
	timer := time.AfterFunc(StreamHeaderTimeout, cancel)
	resp, err := s.stream.Do(req)
	headersArrived := timer.Stop()
	if err != nil {
		if !headersArrived {
			s.obs.TimedOut(kind)
		}
		return nil, true, fmt.Errorf("%w: %s: %w", ErrUnavailable, rel, err)
	}
	status, cfCache = resp.StatusCode, resp.Header.Get("CF-Cache-Status")
	switch {
	case resp.StatusCode == http.StatusNotFound:
		_ = resp.Body.Close()
		return nil, false, fmt.Errorf("%w: %s", ErrNotFound, rel)
	case resp.StatusCode != http.StatusOK:
		_ = resp.Body.Close()
		return nil, resp.StatusCode >= http.StatusInternalServerError || resp.StatusCode == http.StatusTooManyRequests,
			fmt.Errorf("%w: %s: status %d", ErrUnavailable, rel, resp.StatusCode)
	}
	return &Stream{Body: &cancelCloser{ReadCloser: resp.Body, cancel: cancel}, ETag: resp.Header.Get("ETag")}, false, nil
}

type cancelCloser struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelCloser) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

// DirSource reads a crawler output directory (`-out`, containing v1/). Development only: the
// layout matches the data API, files are plain or gzip-compressed.
type DirSource struct {
	root string
	obs  FetchObserver
}

// NewDirSource returns a source reading <dir>/v1/<rel>.
func NewDirSource(dir string, obs FetchObserver) *DirSource {
	if obs == nil {
		obs = nopFetchObserver{}
	}
	return &DirSource{root: filepath.Join(dir, "v1"), obs: obs}
}

func (s *DirSource) path(rel string) (string, error) {
	// rel is built from validated, escaped module paths, but a path source must never trust that.
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: invalid path %q", ErrNotFound, rel)
	}
	return filepath.Join(s.root, clean), nil
}

// Fetch implements Source.
func (s *DirSource) Fetch(_ context.Context, kind Kind, rel string) ([]byte, error) {
	start := time.Now()
	status := http.StatusOK
	defer func() { s.obs.Fetched(kind, status, "", time.Since(start)) }()

	p, err := s.path(rel)
	if err != nil {
		status = http.StatusNotFound
		return nil, err
	}
	raw, err := os.ReadFile(p)
	switch {
	case errors.Is(err, os.ErrNotExist):
		status = http.StatusNotFound
		return nil, fmt.Errorf("%w: %s", ErrNotFound, rel)
	case err != nil:
		status = http.StatusInternalServerError
		return nil, fmt.Errorf("%w: %s: %w", ErrUnavailable, rel, err)
	}
	out, err := gunzipIfNeeded(raw)
	if err != nil {
		status = http.StatusInternalServerError
		return nil, fmt.Errorf("%w: %s: %w", ErrUnavailable, rel, err)
	}
	return out, nil
}

// Open implements Source.
func (s *DirSource) Open(ctx context.Context, kind Kind, rel string) (*Stream, error) {
	body, err := s.Fetch(ctx, kind, rel)
	if err != nil {
		return nil, err
	}
	return &Stream{Body: io.NopCloser(bytes.NewReader(body))}, nil
}

var gzipMagic = []byte{0x1f, 0x8b}

func gunzipIfNeeded(raw []byte) ([]byte, error) {
	if !bytes.HasPrefix(raw, gzipMagic) {
		return raw, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer func() { _ = zr.Close() }()
	return readCapped(zr)
}

// readCapped reads everything up to MaxBodyBytes and fails beyond it.
func readCapped(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBodyBytes {
		return nil, fmt.Errorf("body exceeds %d bytes", MaxBodyBytes)
	}
	return data, nil
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
