package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/samber/go-mod-graph/server/internal/bots"
	"github.com/samber/go-mod-graph/server/internal/config"
)

const (
	uaChrome  = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	uaGPTBot  = "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko); compatible; GPTBot/1.2; +https://openai.com/gptbot"
	metricsUA = "scraper-ua"
)

func testDist() fstest.MapFS {
	return fstest.MapFS{
		"index.html":           {Data: []byte(`<!doctype html><!--chrome:nav--><div id="root"></div><!--chrome:footer-->`)},
		"assets/app-abc123.js": {Data: []byte(`console.log(1)`)},
	}
}

func newTestHandler(t *testing.T, cfg config.Config, logs *strings.Builder) http.Handler {
	t.Helper()
	w := io.Discard
	if logs != nil {
		w = logs
	}
	h, err := NewHandler(cfg, Deps{
		Logger: slog.New(slog.NewJSONHandler(w, nil)),
		Dist:   testDist(),
		Sample: func(bots.Class, int) bool { return true },
	})
	require.NoError(t, err)
	return h
}

func get(h http.Handler, target string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, http.NoBody)
	req.Header.Set("User-Agent", uaChrome)
	if mutate != nil {
		mutate(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func metricsText(t *testing.T, h http.Handler) string {
	t.Helper()
	rec := get(h, "/metrics", func(r *http.Request) {
		r.SetBasicAuth("u", "p")
		r.Header.Set("User-Agent", metricsUA)
	})
	require.Equal(t, http.StatusOK, rec.Code)
	return rec.Body.String()
}

var withMetrics = config.Config{Port: "0", MetricsUser: "u", MetricsPassword: "p", TrustedOrigins: []string{"https://go-mod-graph.samber.dev"}}

func TestRoutes(t *testing.T) {
	h := newTestHandler(t, withMetrics, nil)

	t.Run("SPA at root", func(t *testing.T) {
		rec := get(h, "/", nil)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), `id="root"`)
		assert.Equal(t, "public, max-age=300", rec.Header().Get("Cache-Control"))
	})
	t.Run("hashed asset is immutable", func(t *testing.T) {
		rec := get(h, "/assets/app-abc123.js", nil)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "public, max-age=31536000, immutable", rec.Header().Get("Cache-Control"))
	})
	t.Run("unknown path is a real 404", func(t *testing.T) {
		assert.Equal(t, http.StatusNotFound, get(h, "/does/not/exist", nil).Code)
	})
	t.Run("health", func(t *testing.T) {
		rec := get(h, "/health", nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, "ok", body["status"])
		assert.Equal(t, "go-mod-graph-proxy", body["service"])
		assert.NotEmpty(t, body["version"])
		assert.NotEmpty(t, body["go_version"])
		assert.NotEmpty(t, body["started_at"])
		assert.Contains(t, body, "elapsed_ms")
		assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	})
	t.Run("proxy rejects non protocol paths", func(t *testing.T) {
		rec := get(h, "/proxy?path=/etc/passwd", nil)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})
	t.Run("proxy rejects POST", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/proxy?path=/github.com/a/b/@v/list", http.NoBody)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	})
	t.Run("POST on the SPA is refused", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/", http.NoBody)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	})
}

func TestProxyCORSUsesFirstTrustedOriginOnly(t *testing.T) {
	cfg := config.Config{Port: "0", TrustedOrigins: []string{"https://first.example", "http://localhost:5173"}}
	h := newTestHandler(t, cfg, nil)
	for _, origin := range []string{"", "http://localhost:5173", "https://evil.example"} {
		rec := get(h, "/proxy?path=/etc/passwd", func(r *http.Request) {
			if origin != "" {
				r.Header.Set("Origin", origin)
			}
		})
		assert.Equal(t, "https://first.example", rec.Header().Get("Access-Control-Allow-Origin"), "origin %q", origin)
		assert.Empty(t, rec.Header().Values("Vary"))
	}
}

func TestFirstOrigin(t *testing.T) {
	assert.Equal(t, "", firstOrigin(nil))
	assert.Equal(t, "a", firstOrigin([]string{"a", "b"}))
}

func TestMetricsRouteAuth(t *testing.T) {
	h := newTestHandler(t, withMetrics, nil)

	assert.Equal(t, http.StatusUnauthorized, get(h, "/metrics", nil).Code)
	assert.Equal(t, http.StatusUnauthorized, get(h, "/metrics", func(r *http.Request) { r.SetBasicAuth("u", "bad") }).Code)
	assert.Equal(t, http.StatusOK, get(h, "/metrics", func(r *http.Request) { r.SetBasicAuth("u", "p") }).Code)
}

func TestMetricsRouteNotServedWithoutCredentials(t *testing.T) {
	for name, cfg := range map[string]config.Config{
		"none":          {Port: "0"},
		"user only":     {Port: "0", MetricsUser: "u"},
		"password only": {Port: "0", MetricsPassword: "p"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHandler(t, cfg, nil)
			rec := get(h, "/metrics", func(r *http.Request) { r.SetBasicAuth("u", "p") })
			assert.Equal(t, http.StatusNotFound, rec.Code, "an unauthenticated /metrics must never exist")
			assert.NotContains(t, rec.Body.String(), "go_goroutines")
		})
	}
}

func TestRequestsAreClassifiedAndCounted(t *testing.T) {
	h := newTestHandler(t, withMetrics, nil)

	get(h, "/", func(r *http.Request) { r.Header.Set("User-Agent", uaGPTBot) })
	get(h, "/", func(r *http.Request) { r.Header.Set("Referer", "https://chatgpt.com/c/1") })
	get(h, "/", func(r *http.Request) { r.Header.Set("Referer", "https://www.google.fr/") })
	get(h, "/", nil)
	get(h, "/assets/app-abc123.js", nil)
	get(h, "/proxy?path=/etc/passwd", nil)
	get(h, "/wp-login.php", func(r *http.Request) { r.Header.Set("User-Agent", "Googlebot/2.1") })

	out := metricsText(t, h)
	for _, want := range []string{
		`http_requests_total{class="ai_training",handler="spa",method="GET",status_class="2xx"} 1`,
		`http_requests_total{class="human",handler="spa",method="GET",status_class="2xx"} 3`,
		`http_requests_total{class="human",handler="asset",method="GET",status_class="2xx"} 1`,
		`http_requests_total{class="human",handler="proxy",method="GET",status_class="4xx"} 1`,
		`http_requests_total{class="search_engine",handler="not_found",method="GET",status_class="4xx"} 1`,
		`crawler_requests_total{class="search_engine",crawler="googlebot",status_class="4xx",verified="unknown"} 1`,
		`crawler_requests_total{class="ai_training",crawler="gptbot",status_class="2xx",verified="unknown"} 1`,
		`human_pageviews_total{page_type="spa"} 3`,
		`referral_visits_total{page_type="spa",source="chatgpt"} 1`,
		`referral_visits_total{page_type="spa",source="google"} 1`,
		`referral_visits_total{page_type="spa",source="none"} 1`,
		`proxy_requests_total{status="400",upstream_host_class="none"} 1`,
		`proxy_rejections_total{reason="path"} 1`,
	} {
		assert.Contains(t, out, want)
	}
}

// Each handler, exercised through the real middleware chain, produces a duration sample carrying
// its own name, the request method and the status class of the response.
func TestEveryHandlerRecordsADurationSample(t *testing.T) {
	tests := []struct {
		handler string
		target  string
		mutate  func(*http.Request)
		status  string
	}{
		{"spa", "/", nil, "2xx"},
		{"asset", "/assets/app-abc123.js", nil, "2xx"},
		{"proxy", "/proxy?path=/etc/passwd", nil, "4xx"},
		{"health", "/health", nil, "2xx"},
		{"metrics", "/metrics", func(r *http.Request) { r.SetBasicAuth("u", "bad") }, "4xx"},
		{"not_found", "/no/such/page", nil, "4xx"},
		{"not_found", "/assets/missing.js", nil, "4xx"},
	}
	for _, tt := range tests {
		t.Run(tt.handler+tt.target, func(t *testing.T) {
			h := newTestHandler(t, withMetrics, nil)
			get(h, tt.target, tt.mutate)
			want := `http_request_duration_seconds_count{class="human",handler="` + tt.handler + `",method="GET",status_class="` + tt.status + `"} 1`
			assert.Contains(t, metricsText(t, h), want)
		})
	}

	t.Run("response carries Server-Timing", func(t *testing.T) {
		assert.Regexp(t, `^app;dur=\d+\.\d$`, get(newTestHandler(t, withMetrics, nil), "/health", nil).Header().Get("Server-Timing"))
	})
}

func TestInFlightGaugeIsExposedPerHandler(t *testing.T) {
	h := newTestHandler(t, withMetrics, nil)
	get(h, "/health", nil)
	// The scrape itself is in flight on the metrics handler while it is rendered.
	assert.Contains(t, metricsText(t, h), `http_requests_in_flight{handler="metrics"} 1`)
	assert.Contains(t, metricsText(t, h), `http_requests_in_flight{handler="health"} 0`)
}

// 1000 distinct paths, user agents and referrers must not mint series beyond the fixed label sets.
func TestSeriesStayBoundedForRandomTraffic(t *testing.T) {
	h := newTestHandler(t, withMetrics, nil)
	for i := range 1000 {
		get(h, fmt.Sprintf("/random-%d/%d?q=%d", i, i*7, i), func(r *http.Request) {
			r.Header.Set("User-Agent", fmt.Sprintf("Mozilla/5.0 (X11) agent-%d", i))
			r.Header.Set("Referer", fmt.Sprintf("https://referrer-%d.example/", i))
		})
	}
	out := metricsText(t, h)

	series := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "http_request_duration_seconds_count") || strings.HasPrefix(line, "http_requests_total") {
			series++
		}
	}
	assert.LessOrEqual(t, series, 4, "all 1000 requests land in not_found/GET/4xx/(human|other_bot)")
	for _, leaked := range []string{"random-", "agent-", "referrer-"} {
		assert.NotContains(t, out, leaked)
	}
}

func TestOneLogLinePerRequestWithoutPersonalData(t *testing.T) {
	var logs strings.Builder
	h := newTestHandler(t, withMetrics, &logs)
	logs.Reset() // drop the startup lines

	get(h, "/?mod=github.com/private/module", func(r *http.Request) {
		r.RemoteAddr = "203.0.113.5:1234"
		r.Header.Set("X-Forwarded-For", "198.51.100.4")
		r.Header.Set("Referer", "https://chatgpt.com/c/very-private-conversation")
	})

	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	require.Len(t, lines, 1)
	var line map[string]any
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &line))
	assert.Equal(t, "spa", line["handler"])
	assert.Equal(t, "human", line["class"])
	assert.Equal(t, "chatgpt", line["source"])
	for _, forbidden := range []string{"203.0.113.5", "198.51.100.4", "private", "Chrome", "Mozilla"} {
		assert.NotContains(t, lines[0], forbidden)
	}
}

func TestServeDrainsInFlightRequestsOnShutdown(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = w.Write([]byte("finished"))
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, ln, handler, slog.New(slog.NewJSONHandler(io.Discard, nil))) }()

	type result struct {
		body string
		err  error
	}
	got := make(chan result, 1)
	go func() {
		resp, reqErr := http.Get((&url.URL{Scheme: "http", Host: ln.Addr().String()}).String())
		if reqErr != nil {
			got <- result{err: reqErr}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		b, readErr := io.ReadAll(resp.Body)
		got <- result{body: string(b), err: readErr}
	}()

	<-started
	cancel() // SIGTERM equivalent while the request is in flight

	select {
	case err := <-done:
		t.Fatalf("server returned %v before the in-flight request finished", err)
	case <-time.After(100 * time.Millisecond):
	}

	close(release)
	res := <-got
	require.NoError(t, res.err)
	assert.Equal(t, "finished", res.body, "in-flight request must complete, not be cancelled")
	require.NoError(t, <-done)
}

func TestRunFailsOnBusyPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	err = Run(context.Background(), ln.Addr().String(), http.NotFoundHandler(), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	require.Error(t, err)
}

func TestEmptyBundleStillBuildsAndAnswers404(t *testing.T) {
	h, err := NewHandler(withMetrics, Deps{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Dist: fstest.MapFS{".gitkeep": {}}})
	require.NoError(t, err)
	assert.Equal(t, http.StatusNotFound, get(h, "/", nil).Code)
	assert.Equal(t, http.StatusOK, get(h, "/health", nil).Code)
}

func TestDefaultDeps(t *testing.T) {
	h, err := NewHandler(config.Config{Port: "0"}, Deps{})
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, get(h, "/health", nil).Code)
}
