package proxy

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultUpstream is the GOPROXY used when the "proxy" query parameter is absent.
	DefaultUpstream = "https://proxy.golang.org"

	// MaxTextBytes caps list/info/mod/latest bodies. Real ones are a few KB; 10 MB is the spec limit.
	MaxTextBytes int64 = 10 << 20
	// MaxZipBytes caps a module zip GET: Go's own limit for module zips (cmd/go: 500 MiB).
	MaxZipBytes int64 = 500 << 20
	// TotalTimeout bounds one proxied request from start to last byte (spec: 30 s total).
	TotalTimeout = 30 * time.Second
	// tlsHandshakeTimeout stops a peer that accepts TCP but never answers TLS.
	tlsHandshakeTimeout = 10 * time.Second
	// maxRedirects is the redirect budget; mirrors rarely redirect, a CDN hop for zips is the usual case.
	maxRedirects = 3
	// maxIdleConnsPerHost keeps a few warm connections to the default upstream.
	maxIdleConnsPerHost = 16
	// idleConnTimeout drops idle upstream connections before most servers do.
	idleConnTimeout = 60 * time.Second

	// preflightMaxAge lets browsers cache a CORS preflight for a day.
	preflightMaxAge = "86400"
	// immutableCache is for versioned GOPROXY files, immutable by protocol.
	immutableCache = "public, max-age=31536000, immutable"
	// mutableCache is for list/@latest, which change on every release (spec: 10 min).
	mutableCache = "public, max-age=600"
	// noStoreCache keeps errors out of every cache.
	noStoreCache = "no-store"
	// upstreamUserAgent identifies this relay to mirrors; the visitor's UA is never forwarded.
	upstreamUserAgent = "go-mod-graph-proxy (+https://go-mod-graph.samber.dev)"
	// sandboxCSP makes a browser treat anything rendered from this response as inert.
	sandboxCSP = "sandbox; default-src 'none'"

	// HostClassDefault, HostClassOther and HostClassNone are the bounded values of the upstream host class.
	HostClassDefault = "default"
	HostClassOther   = "other"
	HostClassNone    = "none" // request rejected before an upstream was chosen
)

// Rejection reasons reported to the Observer.
const (
	ReasonMethod = "method"
	ReasonPath   = "path"
	ReasonSSRF   = "ssrf"
	ReasonSize   = "size"
)

// Observer receives proxy metrics. All methods must be safe for concurrent use.
type Observer interface {
	Rejected(reason string)
	// Done is called once per request. bytes is the number of body bytes written to the client.
	Done(hostClass string, status int, elapsed time.Duration, bytes int64)
}

type nopObserver struct{}

func (nopObserver) Rejected(string)                        {}
func (nopObserver) Done(string, int, time.Duration, int64) {}

// Options configures a Handler. Zero values select the production defaults.
type Options struct {
	// AllowOrigin is the single browser origin named in Access-Control-Allow-Origin on every
	// response. Empty sends no CORS header.
	AllowOrigin string
	// Client performs upstream requests. Defaults to NewClient(SafeDialer{}, nil).
	Client   *http.Client
	Observer Observer
	// Overridable for tests.
	MaxTextBytes int64
	MaxZipBytes  int64
	TotalTimeout time.Duration
}

// Handler serves /proxy.
type Handler struct {
	allowOrigin  string
	client       *http.Client
	observer     Observer
	maxText      int64
	maxZip       int64
	totalTimeout time.Duration
}

// New builds a Handler.
func New(opts Options) *Handler {
	h := &Handler{
		allowOrigin:  opts.AllowOrigin,
		client:       opts.Client,
		observer:     opts.Observer,
		maxText:      opts.MaxTextBytes,
		maxZip:       opts.MaxZipBytes,
		totalTimeout: opts.TotalTimeout,
	}
	if h.client == nil {
		h.client = NewClient(SafeDialer{}, nil)
	}
	if h.observer == nil {
		h.observer = nopObserver{}
	}
	if h.maxText == 0 {
		h.maxText = MaxTextBytes
	}
	if h.maxZip == 0 {
		h.maxZip = MaxZipBytes
	}
	if h.totalTimeout == 0 {
		h.totalTimeout = TotalTimeout
	}
	return h
}

// NewClient builds the upstream client: no environment proxy, vetted dialer, bounded redirects
// that are re-validated with the same rules as the first hop. tlsCfg may be nil.
func NewClient(dialer SafeDialer, tlsCfg *tls.Config) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:               nil, // never honour HTTP(S)_PROXY: it would bypass the dialer checks
			DialContext:         dialer.DialContext,
			TLSClientConfig:     tlsCfg,
			TLSHandshakeTimeout: tlsHandshakeTimeout,
			MaxIdleConnsPerHost: maxIdleConnsPerHost,
			IdleConnTimeout:     idleConnTimeout,
			ForceAttemptHTTP2:   true,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return fmt.Errorf("stopped after %d redirects", maxRedirects)
			}
			return validateUpstreamURL(req.URL)
		},
	}
}

// errUpstreamNotAllowed marks an upstream URL that breaks the https/no-credentials/no-IP-literal rules.
var errUpstreamNotAllowed = errors.New("upstream URL is not allowed")

// validateUpstreamURL enforces item 4 of the hardening list on a URL: https only,
// no credentials, no IP-literal host. Resolution-time checks live in SafeDialer.
func validateUpstreamURL(u *url.URL) error {
	if u.Scheme != "https" {
		return fmt.Errorf("%w: scheme must be https", errUpstreamNotAllowed)
	}
	if u.User != nil {
		return fmt.Errorf("%w: credentials in URL", errUpstreamNotAllowed)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: missing host", errUpstreamNotAllowed)
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return fmt.Errorf("%w: IP literal host", errUpstreamNotAllowed)
	}
	return nil
}

// ServeHTTP implements http.Handler. Query interface: ?path=<GOPROXY path>&proxy=<upstream base URL>.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &countingWriter{ResponseWriter: w, status: http.StatusOK}
	hostClass := HostClassNone
	defer func() {
		h.observer.Done(hostClass, rec.status, time.Since(start), rec.bytes)
	}()

	h.setCORS(rec)

	switch r.Method {
	case http.MethodOptions:
		rec.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
		rec.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		rec.Header().Set("Access-Control-Max-Age", preflightMaxAge)
		rec.WriteHeader(http.StatusNoContent)
		return
	case http.MethodGet, http.MethodHead:
	default:
		h.observer.Rejected(ReasonMethod)
		rec.Header().Set("Allow", "GET, HEAD, OPTIONS")
		fail(rec, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	q := r.URL.Query()
	target, err := ParsePath(q.Get("path"))
	if err != nil {
		h.observer.Rejected(ReasonPath)
		fail(rec, http.StatusBadRequest, "path must be a GOPROXY protocol path")
		return
	}

	base, err := parseUpstreamBase(q.Get("proxy"))
	if err != nil {
		h.observer.Rejected(ReasonSSRF)
		fail(rec, http.StatusBadRequest, "invalid proxy URL")
		return
	}
	hostClass = HostClassOther
	if def, _ := url.Parse(DefaultUpstream); base.Host == def.Host {
		hostClass = HostClassDefault
	}

	upstreamURL := *base
	upstreamURL.Path = strings.TrimSuffix(base.Path, "/") + target.Path
	// Keep "!" literal on the wire: GOPROXY paths are written that way and mirrors may not decode %21.
	upstreamURL.RawPath = upstreamURL.Path
	upstreamURL.RawQuery = "" // the visitor's query string is never forwarded
	upstreamURL.Fragment = ""

	ctx, cancel := context.WithTimeout(r.Context(), h.totalTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, r.Method, upstreamURL.String(), http.NoBody)
	if err != nil {
		fail(rec, http.StatusBadRequest, "invalid proxy URL")
		return
	}
	req.Header.Set("User-Agent", upstreamUserAgent)
	if target.Kind == KindZip {
		// Zips are already compressed; "identity" also keeps Content-Length meaningful for HEAD.
		req.Header.Set("Accept-Encoding", "identity")
	}

	resp, err := h.client.Do(req)
	if err != nil {
		h.failUpstream(rec, err)
		return
	}
	defer func() { _ = resp.Body.Close() }() // read side only: a close error carries no information we can act on

	h.relay(rec, r, resp, target)
}

func (h *Handler) relay(w *countingWriter, r *http.Request, resp *http.Response, target Target) {
	if resp.StatusCode != http.StatusOK {
		status := http.StatusBadGateway
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
			// GOPROXY clients treat 404 and 410 as "no such module/version".
			status = resp.StatusCode
		}
		fail(w, status, "upstream answered "+strconv.Itoa(resp.StatusCode))
		return
	}

	setSafeHeaders(w.Header(), target.Kind)
	w.Header().Set("Cache-Control", cacheControl(target.Kind))

	if target.Kind == KindZip {
		h.relayZip(w, r, resp)
		return
	}

	// Text resources are buffered so an oversize body becomes a clean 502 before any byte is sent.
	body, err := io.ReadAll(io.LimitReader(resp.Body, h.maxText+1))
	if err != nil {
		h.failUpstream(w, err)
		return
	}
	if int64(len(body)) > h.maxText {
		h.observer.Rejected(ReasonSize)
		fail(w, http.StatusBadGateway, "upstream response too large")
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body) // a write error means the client left; nothing to recover
}

func (h *Handler) relayZip(w *countingWriter, r *http.Request, resp *http.Response) {
	if resp.ContentLength > h.maxZip {
		h.observer.Rejected(ReasonSize)
		fail(w, http.StatusBadGateway, "upstream response too large")
		return
	}
	if resp.ContentLength >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, h.maxZip+1))
	if n > h.maxZip || (err != nil && !isClientGone(err)) {
		// Headers are gone: the only honest signal is a truncated connection.
		if n > h.maxZip {
			h.observer.Rejected(ReasonSize)
		}
		panic(http.ErrAbortHandler)
	}
}

// isClientGone reports write errors caused by the visitor disconnecting.
func isClientGone(err error) bool {
	var opErr *net.OpError
	return errors.As(err, &opErr) && opErr.Op == "write"
}

func (h *Handler) failUpstream(w *countingWriter, err error) {
	switch {
	case errors.Is(err, ErrBlockedAddress), errors.Is(err, errUpstreamNotAllowed):
		h.observer.Rejected(ReasonSSRF)
		fail(w, http.StatusForbidden, "upstream destination is not allowed")
	case errors.Is(err, context.DeadlineExceeded):
		fail(w, http.StatusGatewayTimeout, "upstream timed out")
	default:
		fail(w, http.StatusBadGateway, "upstream request failed")
	}
}

func parseUpstreamBase(raw string) (*url.URL, error) {
	if raw == "" {
		raw = DefaultUpstream
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("parse proxy URL: %w", err)
	}
	if err := validateUpstreamURL(u); err != nil {
		return nil, err
	}
	return u, nil
}

// setCORS sends the same static Access-Control-Allow-Origin on every response, whatever Origin the
// request carries. A response that never depends on the request can sit in any shared cache
// (Cloudflare Free ignores Vary: Origin, so an echoed origin could be cached for the wrong caller).
// The browser enforces the policy: a page on another origin sees a mismatching header and is blocked.
func (h *Handler) setCORS(w http.ResponseWriter) {
	if h.allowOrigin != "" {
		w.Header().Set("Access-Control-Allow-Origin", h.allowOrigin)
	}
}

// setSafeHeaders sets the headers a successful response always carries: the content type is derived
// from the requested path, never copied from upstream, so a phishing page fetched through the
// relay cannot render under our domain.
func setSafeHeaders(h http.Header, kind Kind) {
	h.Set("Content-Type", contentType(kind))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", sandboxCSP)
	if kind == KindZip {
		h.Set("Content-Disposition", "attachment")
	}
}

func contentType(kind Kind) string {
	switch kind {
	case KindInfo, KindLatest:
		return "application/json"
	case KindZip:
		return "application/zip"
	default:
		return "text/plain; charset=utf-8"
	}
}

func cacheControl(kind Kind) string {
	switch kind {
	case KindInfo, KindMod, KindZip:
		return immutableCache
	default:
		return mutableCache
	}
}

// fail writes a short plain-text error with the same safe headers and no caching.
func fail(w *countingWriter, status int, msg string) {
	hd := w.Header()
	hd.Del("Content-Length")
	hd.Del("Content-Disposition")
	hd.Set("Content-Type", "text/plain; charset=utf-8")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", sandboxCSP)
	hd.Set("Cache-Control", noStoreCache)
	w.WriteHeader(status)
	_, _ = io.WriteString(w, msg+"\n")
}

// countingWriter records status and body size for metrics.
type countingWriter struct {
	http.ResponseWriter
	status      int
	bytes       int64
	wroteHeader bool
}

func (c *countingWriter) WriteHeader(status int) {
	if c.wroteHeader {
		return
	}
	c.wroteHeader = true
	c.status = status
	c.ResponseWriter.WriteHeader(status)
}

func (c *countingWriter) Write(p []byte) (int, error) {
	c.WriteHeader(http.StatusOK)
	n, err := c.ResponseWriter.Write(p)
	c.bytes += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (c *countingWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }
