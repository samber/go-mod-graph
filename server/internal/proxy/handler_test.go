package proxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	trustedOrigin   = "https://go-mod-graph.samber.dev"
	untrustedOrigin = "https://evil.example"
	listPath        = "/github.com/samber/lo/@v/list"
)

type observed struct {
	hostClass string
	status    int
	bytes     int64
}

type recObserver struct {
	mu       sync.Mutex
	rejected []string
	done     []observed
}

func (o *recObserver) Rejected(reason string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.rejected = append(o.rejected, reason)
}

func (o *recObserver) Done(hostClass string, status int, _ time.Duration, bytes int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.done = append(o.done, observed{hostClass, status, bytes})
}

type testEnv struct {
	handler  *Handler
	obs      *recObserver
	upstream *httptest.Server
	hits     *atomic.Int64
	lastReq  *atomic.Pointer[http.Request]
}

// newEnv starts a TLS upstream. Every upstream host name resolves through a fake resolver to a
// public-looking IP, and the dial hook redirects the vetted connection to the test server, so no
// real network is used. The test certificate is valid for example.com, hence the pinned ServerName.
func newEnv(t *testing.T, upstream http.HandlerFunc, tweak func(*Options)) *testEnv {
	t.Helper()
	env := &testEnv{obs: &recObserver{}, hits: &atomic.Int64{}, lastReq: &atomic.Pointer[http.Request]{}}
	env.upstream = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.hits.Add(1)
		env.lastReq.Store(r.Clone(context.Background()))
		upstream(w, r)
	}))
	t.Cleanup(env.upstream.Close)

	pool := x509.NewCertPool()
	pool.AddCert(env.upstream.Certificate())
	public := []netip.Addr{netip.MustParseAddr("93.184.216.34")}
	client := NewClient(SafeDialer{
		Resolver: fakeResolver{
			"proxy.golang.org":     public,
			"mirror.test":          public,
			"internal.example.com": {netip.MustParseAddr("10.0.0.5")},
			"evil.test":            {netip.MustParseAddr("127.0.0.1")},
			"metadata.test":        {netip.MustParseAddr("169.254.169.254")},
			"mapped.test":          {netip.MustParseAddr("::ffff:127.0.0.1")},
		},
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, env.upstream.Listener.Addr().String())
		},
	}, &tls.Config{RootCAs: pool, ServerName: "example.com", MinVersion: tls.VersionTLS12})

	opts := Options{AllowOrigin: trustedOrigin, Client: client, Observer: env.obs}
	if tweak != nil {
		tweak(&opts)
	}
	env.handler = New(opts)
	return env
}

func (e *testEnv) do(method, path, proxyURL, origin string) *httptest.ResponseRecorder {
	q := url.Values{"path": {path}}
	if proxyURL != "" {
		q.Set("proxy", proxyURL)
	}
	return e.doRaw(method, "/proxy?"+q.Encode(), origin)
}

func (e *testEnv) doRaw(method, target, origin string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, http.NoBody)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func respondText(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}
}

func TestForcedSafeHeaders(t *testing.T) {
	// A hostile mirror answers with HTML and claims whatever it wants.
	hostile := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Encoding", "identity")
		w.Header().Set("Set-Cookie", "session=stolen")
		w.Header().Set("Content-Security-Policy", "default-src *")
		w.Header().Set("Content-Disposition", "inline")
		_, _ = w.Write([]byte("<script>alert(1)</script>"))
	}
	env := newEnv(t, hostile, nil)

	tests := []struct {
		name        string
		path        string
		contentType string
		cache       string
		disposition string
	}{
		{"list", "/github.com/samber/lo/@v/list", "text/plain; charset=utf-8", mutableCache, ""},
		{"latest", "/github.com/samber/lo/@latest", "application/json", mutableCache, ""},
		{"info", "/github.com/samber/lo/@v/v1.0.0.info", "application/json", immutableCache, ""},
		{"mod", "/github.com/samber/lo/@v/v1.0.0.mod", "text/plain; charset=utf-8", immutableCache, ""},
		{"zip", "/github.com/samber/lo/@v/v1.0.0.zip", "application/zip", immutableCache, "attachment"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := env.do(http.MethodGet, tt.path, "https://mirror.test", "")
			require.Equal(t, http.StatusOK, rec.Code)
			h := rec.Header()
			assert.Equal(t, tt.contentType, h.Get("Content-Type"))
			assert.Equal(t, "nosniff", h.Get("X-Content-Type-Options"))
			assert.Equal(t, "sandbox; default-src 'none'", h.Get("Content-Security-Policy"))
			assert.Equal(t, tt.cache, h.Get("Cache-Control"))
			assert.Equal(t, tt.disposition, h.Get("Content-Disposition"))
			assert.Empty(t, h.Get("Set-Cookie"), "upstream headers must not leak through")
			assert.Empty(t, h.Get("Content-Encoding"))
		})
	}
}

func TestRelaysBodyAndSendsFixedRequestHeaders(t *testing.T) {
	env := newEnv(t, respondText("v1.0.0\nv1.1.0\n"), nil)
	req := httptest.NewRequest(http.MethodGet, "/proxy?"+url.Values{
		"path": {listPath}, "proxy": {"https://mirror.test"}, "extra": {"1"},
	}.Encode(), http.NoBody)
	req.Header.Set("Cookie", "sid=1")
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("User-Agent", "Visitor/1.0")
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "v1.0.0\nv1.1.0\n", rec.Body.String())
	assert.Equal(t, strconv.Itoa(rec.Body.Len()), rec.Header().Get("Content-Length"))

	got := env.lastReq.Load()
	require.NotNil(t, got)
	assert.Equal(t, listPath, got.URL.Path)
	assert.Empty(t, got.URL.RawQuery, "visitor query string must not be forwarded")
	assert.Empty(t, got.Header.Get("Cookie"))
	assert.Empty(t, got.Header.Get("Authorization"))
	assert.Equal(t, upstreamUserAgent, got.Header.Get("User-Agent"))
}

func TestHeadForwardsContentLengthOfZipWithoutBody(t *testing.T) {
	env := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "12345")
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(make([]byte, 12345))
	}, nil)

	rec := env.do(http.MethodHead, "/github.com/a/b/@v/v1.0.0.zip", "https://mirror.test", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "12345", rec.Header().Get("Content-Length"))
	assert.Empty(t, rec.Body.String())
	assert.Equal(t, http.MethodHead, env.lastReq.Load().Method)

	rec = env.do(http.MethodGet, "/github.com/a/b/@v/v1.0.0.zip", "https://mirror.test", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 12345, rec.Body.Len())
}

func TestMethods(t *testing.T) {
	tests := []struct {
		method string
		want   int
		hits   int64
	}{
		{http.MethodGet, http.StatusOK, 1},
		{http.MethodHead, http.StatusOK, 1},
		{http.MethodOptions, http.StatusNoContent, 0},
		{http.MethodPost, http.StatusMethodNotAllowed, 0},
		{http.MethodPut, http.StatusMethodNotAllowed, 0},
		{http.MethodDelete, http.StatusMethodNotAllowed, 0},
		{http.MethodPatch, http.StatusMethodNotAllowed, 0},
		{"PROPFIND", http.StatusMethodNotAllowed, 0},
		{http.MethodConnect, http.StatusMethodNotAllowed, 0},
		{http.MethodTrace, http.StatusMethodNotAllowed, 0},
	}
	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			env := newEnv(t, respondText("ok"), nil)
			rec := env.do(tt.method, listPath, "https://mirror.test", "")
			assert.Equal(t, tt.want, rec.Code)
			assert.Equal(t, tt.hits, env.hits.Load())
			if tt.want == http.StatusMethodNotAllowed {
				assert.Equal(t, "GET, HEAD, OPTIONS", rec.Header().Get("Allow"))
				assert.Equal(t, []string{ReasonMethod}, env.obs.rejected)
			}
		})
	}
}

// The CORS headers must not depend on the request: shared caches (Cloudflare Free ignores
// Vary: Origin) would otherwise serve a response made for one caller to another.
func TestCORSHeadersAreIdenticalForEveryOrigin(t *testing.T) {
	origins := []string{
		"", trustedOrigin, "http://localhost:5173", untrustedOrigin,
		"http://go-mod-graph.samber.dev", "null", "https://" + strings.Repeat("a", 300) + ".example",
	}
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodOptions} {
		t.Run(method, func(t *testing.T) {
			env := newEnv(t, respondText("ok"), nil)
			var want http.Header
			for _, origin := range origins {
				rec := env.do(method, listPath, "https://mirror.test", origin)
				got := rec.Header().Clone()
				got.Del("Date")
				if want == nil {
					want = got
					assert.Equal(t, trustedOrigin, got.Get("Access-Control-Allow-Origin"))
					continue
				}
				assert.Equal(t, want, got, "origin %q", origin)
			}
		})
	}
}

func TestCORSNeverEchoesOriginNorVaries(t *testing.T) {
	env := newEnv(t, respondText("ok"), nil)
	for _, origin := range []string{"", trustedOrigin, untrustedOrigin} {
		rec := env.do(http.MethodGet, listPath, "https://mirror.test", origin)
		assert.Equal(t, trustedOrigin, rec.Header().Get("Access-Control-Allow-Origin"), "origin %q", origin)
		assert.NotEqual(t, "*", rec.Header().Get("Access-Control-Allow-Origin"))
		assert.Empty(t, rec.Header().Values("Vary"), "the response does not depend on Origin")
	}
}

func TestPreflightAnswersTheSameForAnyOrigin(t *testing.T) {
	env := newEnv(t, respondText("ok"), nil)
	for _, origin := range []string{"", trustedOrigin, untrustedOrigin} {
		rec := env.do(http.MethodOptions, listPath, "https://mirror.test", origin)
		assert.Equal(t, http.StatusNoContent, rec.Code, origin)
		assert.Equal(t, trustedOrigin, rec.Header().Get("Access-Control-Allow-Origin"), origin)
		assert.Equal(t, "GET, HEAD, OPTIONS", rec.Header().Get("Access-Control-Allow-Methods"), origin)
		assert.Equal(t, "Content-Type", rec.Header().Get("Access-Control-Allow-Headers"), origin)
		assert.NotEmpty(t, rec.Header().Get("Access-Control-Max-Age"), origin)
	}
	assert.Zero(t, env.hits.Load())
}

func TestForeignOriginIsStillServedForNonBrowserClients(t *testing.T) {
	env := newEnv(t, respondText("ok"), nil)
	rec := env.do(http.MethodGet, listPath, "https://mirror.test", untrustedOrigin)
	assert.Equal(t, http.StatusOK, rec.Code, "CORS is enforced by browsers; curl is limited by shape and rate limits")
}

func TestNoAllowOriginMeansNoCORSHeader(t *testing.T) {
	env := newEnv(t, respondText("ok"), func(o *Options) { o.AllowOrigin = "" })
	rec := env.do(http.MethodGet, listPath, "https://mirror.test", trustedOrigin)
	assert.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))
}

func TestCORSHeaderOnErrorResponses(t *testing.T) {
	env := newEnv(t, respondText("ok"), nil)
	for _, origin := range []string{"", untrustedOrigin} {
		rec := env.do(http.MethodGet, "/etc/passwd", "", origin)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Equal(t, trustedOrigin, rec.Header().Get("Access-Control-Allow-Origin"),
			"browsers must be able to read the error status")
	}
}

func TestRejectsNonProtocolPaths(t *testing.T) {
	paths := []string{
		"", "/", "/health", "/etc/passwd", "/github.com/a/b/@v/v1.0.0.txt",
		"/github.com/Azure/x/@v/list", "/github.com/../../@v/list", "/sumdb/sum.golang.org/latest",
	}
	for _, p := range paths {
		t.Run(p, func(t *testing.T) {
			env := newEnv(t, respondText("ok"), nil)
			rec := env.do(http.MethodGet, p, "https://mirror.test", "")
			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Zero(t, env.hits.Load())
			assert.Equal(t, []string{ReasonPath}, env.obs.rejected)
		})
	}
}

func TestMissingPathParameter(t *testing.T) {
	env := newEnv(t, respondText("ok"), nil)
	rec := env.doRaw(http.MethodGet, "/proxy", "")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Zero(t, env.hits.Load())
}

func TestAcceptsEscapedUppercasePaths(t *testing.T) {
	env := newEnv(t, respondText("ok"), nil)
	for _, p := range []string{
		"/github.com/!azure/azure-sdk-for-go/@v/list",
		"/github.com/!azure/azure-sdk-for-go/@v/v1.0.0-!r!c1.mod",
	} {
		rec := env.do(http.MethodGet, p, "https://mirror.test", "")
		assert.Equal(t, http.StatusOK, rec.Code, p)
		assert.Equal(t, p, env.lastReq.Load().URL.EscapedPath(), "escaped path reaches upstream unchanged")
	}
}

func TestUpstreamURLRules(t *testing.T) {
	tests := []struct {
		name  string
		proxy string
		want  int
	}{
		{"http scheme", "http://mirror.test", http.StatusBadRequest},
		{"ftp scheme", "ftp://mirror.test", http.StatusBadRequest},
		{"file scheme", "file:///etc/passwd", http.StatusBadRequest},
		{"no scheme", "mirror.test", http.StatusBadRequest},
		{"credentials in URL", "https://user:pass@mirror.test", http.StatusBadRequest},
		{"username only", "https://user@mirror.test", http.StatusBadRequest},
		{"IPv4 literal loopback", "https://127.0.0.1", http.StatusBadRequest},
		{"IPv4 literal public", "https://8.8.8.8", http.StatusBadRequest},
		{"IPv4 literal metadata", "https://169.254.169.254", http.StatusBadRequest},
		{"IPv4 literal private", "https://10.0.0.1:8443", http.StatusBadRequest},
		{"IPv6 literal loopback", "https://[::1]", http.StatusBadRequest},
		{"IPv4-mapped IPv6 literal", "https://[::ffff:127.0.0.1]", http.StatusBadRequest},
		{"missing host", "https://", http.StatusBadRequest},
		{"unparsable", "https://%zz", http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newEnv(t, respondText("ok"), nil)
			rec := env.do(http.MethodGet, listPath, tt.proxy, "")
			assert.Equal(t, tt.want, rec.Code)
			assert.Zero(t, env.hits.Load())
			assert.Equal(t, []string{ReasonSSRF}, env.obs.rejected)
		})
	}
}

func TestHostnameResolvingToBlockedAddressIsRefused(t *testing.T) {
	for _, host := range []string{"internal.example.com", "evil.test", "metadata.test", "mapped.test"} {
		t.Run(host, func(t *testing.T) {
			env := newEnv(t, respondText("ok"), nil)
			rec := env.do(http.MethodGet, listPath, "https://"+host, "")
			assert.Equal(t, http.StatusForbidden, rec.Code)
			assert.Zero(t, env.hits.Load(), "the connection must never be opened")
			assert.Equal(t, []string{ReasonSSRF}, env.obs.rejected)
		})
	}
}

func TestUnresolvableHostIsBadGateway(t *testing.T) {
	env := newEnv(t, respondText("ok"), nil)
	rec := env.do(http.MethodGet, listPath, "https://nxdomain.test", "")
	assert.Equal(t, http.StatusBadGateway, rec.Code)
	assert.Empty(t, env.obs.rejected)
}

func TestRedirects(t *testing.T) {
	tests := []struct {
		name     string
		location string
		want     int
		ssrf     bool
	}{
		{"redirect to loopback literal", "https://127.0.0.1/x", http.StatusForbidden, true},
		{"redirect to metadata literal", "https://169.254.169.254/latest/meta-data", http.StatusForbidden, true},
		{"redirect to IPv6 loopback literal", "https://[::1]/x", http.StatusForbidden, true},
		{"redirect to host resolving to private IP", "https://internal.example.com/x", http.StatusForbidden, true},
		{"redirect to host resolving to loopback", "https://evil.test/x", http.StatusForbidden, true},
		{"redirect to http", "http://mirror.test/x", http.StatusForbidden, true},
		{"redirect with credentials", "https://u:p@mirror.test/x", http.StatusForbidden, true},
		{"redirect to a public https host", "https://mirror.test/ok", http.StatusOK, false},
		{"relative redirect", "/ok", http.StatusOK, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/@v/list") {
					http.Redirect(w, r, tt.location, http.StatusFound)
					return
				}
				_, _ = w.Write([]byte("final"))
			}, nil)
			rec := env.do(http.MethodGet, listPath, "https://mirror.test", "")
			assert.Equal(t, tt.want, rec.Code)
			if tt.ssrf {
				assert.Equal(t, []string{ReasonSSRF}, env.obs.rejected)
				assert.EqualValues(t, 1, env.hits.Load(), "only the first hop reaches a server")
			}
		})
	}
}

func TestTooManyRedirects(t *testing.T) {
	env := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://mirror.test"+listPath, http.StatusFound)
	}, nil)
	rec := env.do(http.MethodGet, listPath, "https://mirror.test", "")
	assert.Equal(t, http.StatusBadGateway, rec.Code)
	assert.EqualValues(t, maxRedirects+1, env.hits.Load())
}

func TestSizeCaps(t *testing.T) {
	t.Run("text body over the cap", func(t *testing.T) {
		env := newEnv(t, respondText(strings.Repeat("x", 101)), func(o *Options) { o.MaxTextBytes = 100 })
		rec := env.do(http.MethodGet, listPath, "https://mirror.test", "")
		assert.Equal(t, http.StatusBadGateway, rec.Code)
		assert.Equal(t, []string{ReasonSize}, env.obs.rejected)
	})
	t.Run("text body at the cap", func(t *testing.T) {
		env := newEnv(t, respondText(strings.Repeat("x", 100)), func(o *Options) { o.MaxTextBytes = 100 })
		rec := env.do(http.MethodGet, listPath, "https://mirror.test", "")
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, 100, rec.Body.Len())
	})
	t.Run("zip with declared length over the cap", func(t *testing.T) {
		env := newEnv(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "101")
			_, _ = w.Write(make([]byte, 101))
		}, func(o *Options) { o.MaxZipBytes = 100 })
		for _, method := range []string{http.MethodHead, http.MethodGet} {
			env.obs.rejected = nil
			rec := env.do(method, "/github.com/a/b/@v/v1.0.0.zip", "https://mirror.test", "")
			assert.Equal(t, http.StatusBadGateway, rec.Code, method)
			assert.Equal(t, []string{ReasonSize}, env.obs.rejected, method)
		}
	})
	t.Run("zip streamed past the cap without a declared length is aborted", func(t *testing.T) {
		env := newEnv(t, func(w http.ResponseWriter, _ *http.Request) {
			f := w.(http.Flusher)
			for range 3 {
				_, _ = w.Write(make([]byte, 60))
				f.Flush()
			}
		}, func(o *Options) { o.MaxZipBytes = 100 })
		assert.PanicsWithValue(t, http.ErrAbortHandler, func() {
			env.do(http.MethodGet, "/github.com/a/b/@v/v1.0.0.zip", "https://mirror.test", "")
		})
		assert.Equal(t, []string{ReasonSize}, env.obs.rejected)
	})
	t.Run("zip at the cap", func(t *testing.T) {
		env := newEnv(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(make([]byte, 100))
		}, func(o *Options) { o.MaxZipBytes = 100 })
		rec := env.do(http.MethodGet, "/github.com/a/b/@v/v1.0.0.zip", "https://mirror.test", "")
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, 100, rec.Body.Len())
	})
}

func TestUpstreamFailures(t *testing.T) {
	tests := []struct {
		name     string
		upstream http.HandlerFunc
		want     int
	}{
		{"404 is relayed", func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) }, http.StatusNotFound},
		{"410 is relayed", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusGone) }, http.StatusGone},
		{"500 becomes 502", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }, http.StatusBadGateway},
		{"503 becomes 502", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }, http.StatusBadGateway},
		{"429 becomes 502", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) }, http.StatusBadGateway},
		{"403 becomes 502", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }, http.StatusBadGateway},
		{"204 becomes 502", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }, http.StatusBadGateway},
		{"connection closed without response", func(w http.ResponseWriter, _ *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}, http.StatusBadGateway},
		{"malformed HTTP response", func(w http.ResponseWriter, _ *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_, _ = conn.Write([]byte("this is not http\r\n\r\n"))
				_ = conn.Close()
			}
		}, http.StatusBadGateway},
		{"body cut mid-stream", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "1000")
			_, _ = w.Write([]byte("short"))
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}, http.StatusBadGateway},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newEnv(t, tt.upstream, nil)
			rec := env.do(http.MethodGet, listPath, "https://mirror.test", "")
			assert.Equal(t, tt.want, rec.Code)
			assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"), "errors are never cached")
			assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
			assert.NotContains(t, rec.Body.String(), "not http", "upstream bytes must not leak into errors")
		})
	}
}

func TestUpstreamTimeout(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	env := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}, func(o *Options) { o.TotalTimeout = 50 * time.Millisecond })

	rec := env.do(http.MethodGet, listPath, "https://mirror.test", "")
	assert.Equal(t, http.StatusGatewayTimeout, rec.Code)
}

func TestUpstreamHostClassAndObserver(t *testing.T) {
	env := newEnv(t, respondText("v1\n"), nil)

	env.do(http.MethodGet, listPath, "", "")
	env.do(http.MethodGet, listPath, "https://mirror.test", "")
	env.do(http.MethodPost, listPath, "", "")

	require.Len(t, env.obs.done, 3)
	assert.Equal(t, observed{HostClassDefault, http.StatusOK, 3}, env.obs.done[0])
	assert.Equal(t, observed{HostClassOther, http.StatusOK, 3}, env.obs.done[1])
	assert.Equal(t, HostClassNone, env.obs.done[2].hostClass)
	assert.Equal(t, http.StatusMethodNotAllowed, env.obs.done[2].status)
}

func TestUpstreamBasePathIsKept(t *testing.T) {
	env := newEnv(t, respondText("ok"), nil)
	rec := env.do(http.MethodGet, listPath, "https://mirror.test/goproxy/", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "/goproxy"+listPath, env.lastReq.Load().URL.Path)
}

func TestDefaultUpstreamIsProxyGolangOrg(t *testing.T) {
	var host atomic.Value
	env := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
		host.Store(r.Host)
		_, _ = w.Write([]byte("ok"))
	}, nil)
	rec := env.do(http.MethodGet, listPath, "", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "proxy.golang.org", host.Load())
}

func TestNewAppliesDefaults(t *testing.T) {
	h := New(Options{})
	assert.Equal(t, MaxTextBytes, h.maxText)
	assert.Equal(t, MaxZipBytes, h.maxZip)
	assert.Equal(t, TotalTimeout, h.totalTimeout)
	assert.NotNil(t, h.client)
	assert.NotNil(t, h.observer)
}
