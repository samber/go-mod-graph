package app

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/samber/go-mod-graph/server/internal/bots"
	"github.com/samber/go-mod-graph/server/internal/config"
	"github.com/samber/go-mod-graph/server/internal/datatest"
)

const ssrReloadToken = "ssr-test-token"

func ssrConfig(srv *datatest.Server) config.Config {
	cfg := withMetrics
	cfg.DataBaseURL = srv.BaseURL()
	cfg.ReloadToken = ssrReloadToken
	return cfg
}

func newSSRHandler(t *testing.T, cfg config.Config) http.Handler {
	t.Helper()
	h, err := NewHandler(cfg, Deps{
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Dist:   testDist(),
		Sample: func(bots.Class, int) bool { return true },
	})
	require.NoError(t, err)
	return h
}

func TestSSRRoutesAreInstrumentedByHandlerName(t *testing.T) {
	srv := datatest.NewServer(datatest.Files())
	t.Cleanup(srv.Close)
	h := newSSRHandler(t, ssrConfig(srv))

	requests := []struct {
		handler, method, path string
		status                int
		mutate                func(*http.Request)
	}{
		{"module_hub", http.MethodGet, "/m/github.com/samber/lo/", 200, nil},
		{"module_version", http.MethodGet, "/m/github.com/samber/lo/@v1.1.0/", 200, nil},
		{"compare", http.MethodGet, "/compare/lo-vs-example-sdk/", 200, nil},
		{"top", http.MethodGet, "/top/", 200, nil},
		{"feed", http.MethodGet, "/feed/", 200, nil},
		{"feed_week", http.MethodGet, "/feed/2026-W07/", 200, nil},
		{"feed_xml", http.MethodGet, "/feed.xml", 200, nil},
		{"badge", http.MethodGet, "/badge/github.com/samber/lo.svg", 200, nil},
		{"sitemap", http.MethodGet, "/sitemaps/index.xml", 200, nil},
		{"robots", http.MethodGet, "/robots.txt", 200, nil},
		{"reload", http.MethodPost, "/internal/reload", 200, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+ssrReloadToken) }},
		{"module_hub", http.MethodGet, "/m/example.com/unknown/", 404, nil},
		{"module_version", http.MethodGet, "/m/github.com/samber/lo/@v1.1.0", 301, nil},
	}
	for _, rq := range requests {
		req, err := http.NewRequest(rq.method, rq.path, http.NoBody)
		require.NoError(t, err)
		req.Header.Set("User-Agent", uaChrome)
		if rq.mutate != nil {
			rq.mutate(req)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, rq.status, rec.Code, "%s %s", rq.method, rq.path)
	}

	scrape := get(h, "/metrics", func(r *http.Request) { r.SetBasicAuth("u", "p") }).Body.String()
	for _, rq := range requests {
		want := `http_requests_total{class="human",handler="` + rq.handler + `",method="` + rq.method + `",status_class="` + string(rune('0'+rq.status/100)) + `xx"}`
		assert.Contains(t, scrape, want, "%s %s", rq.method, rq.path)
	}
	for _, series := range []string{
		`data_fetch_total{cf_cache="HIT",kind="version",status="200"}`,
		`data_fetch_total{cf_cache="HIT",kind="module_index",status="200"}`,
		`data_fetch_total{cf_cache="HIT",kind="global",status="200"}`,
		`data_fetch_total{cf_cache="HIT",kind="sitemap",status="200"}`,
		`data_fetch_duration_seconds_count{kind="version"}`,
		`render_duration_seconds_count{page_type="module_hub"}`,
		`render_duration_seconds_count{page_type="module_version"}`,
		`lru_hits_total{cache="module_index"}`,
		`lru_misses_total{cache="version"}`,
		`lru_bytes{cache="version"}`,
		"advisories_loaded 2",
		"retractions_loaded 2",
		"modules_indexed 8",
		"data_age_seconds",
		"data_reload_timestamp_seconds",
	} {
		assert.Contains(t, scrape, series)
	}
	assert.NotContains(t, scrape, "data_reload_errors_total 1")
}

func TestUnknownPathsServeTheHTMLNotFoundPage(t *testing.T) {
	srv := datatest.NewServer(datatest.Files())
	t.Cleanup(srv.Close)
	h := newSSRHandler(t, ssrConfig(srv))
	rec := get(h, "/does/not/exist", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "<h1>Page not found</h1>")
	assert.Contains(t, rec.Header().Get("Content-Type"), "text/html")
	scrape := get(h, "/metrics", func(r *http.Request) { r.SetBasicAuth("u", "p") }).Body.String()
	assert.Contains(t, scrape, `handler="not_found"`)
}

func TestRobotsAndSSRBeatTheSPACatchAll(t *testing.T) {
	srv := datatest.NewServer(datatest.Files())
	t.Cleanup(srv.Close)
	cfg := ssrConfig(srv)
	dist := testDist()
	dist["robots.txt"] = &fstest.MapFile{Data: []byte("User-agent: *\nDisallow: /\n")}
	h, err := NewHandler(cfg, Deps{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Dist: dist})
	require.NoError(t, err)
	rec := get(h, "/robots.txt", nil)
	assert.Contains(t, rec.Body.String(), "Sitemap: https://go-mod-graph.samber.dev/sitemaps/index.xml")
}

func TestReloadRouteIsAbsentWithoutToken(t *testing.T) {
	srv := datatest.NewServer(datatest.Files())
	t.Cleanup(srv.Close)
	cfg := ssrConfig(srv)
	cfg.ReloadToken = ""
	h := newSSRHandler(t, cfg)
	req, err := http.NewRequest(http.MethodPost, "/internal/reload", http.NoBody)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+ssrReloadToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	// The catch-all refuses POST like every other unknown path: the route does not exist.
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	assert.Equal(t, http.StatusNotFound, get(h, "/internal/reload", nil).Code)
}

func TestDataDirServesALocalCrawlerOutput(t *testing.T) {
	dir := t.TempDir()
	for rel, body := range datatest.Files() {
		path := filepath.Join(dir, "v1", filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, body, 0o600))
	}
	cfg := withMetrics
	cfg.DataDir = dir
	// A DATA_DIR run must not touch the network: point the API URL at a closed port.
	cfg.DataBaseURL = "http://127.0.0.1:1/v1/"
	h := newSSRHandler(t, cfg)

	for _, p := range []string{"/m/github.com/Azure/example-sdk/", "/m/github.com/samber/lo/@v1.1.0/", "/compare/lo-vs-example-sdk/", "/top/", "/sitemaps/index.xml"} {
		assert.Equal(t, http.StatusOK, get(h, p, nil).Code, p)
	}
}

func TestDataAPIDownAnswers503WithoutBreakingTheSPA(t *testing.T) {
	srv := datatest.NewServer(datatest.Files())
	cfg := ssrConfig(srv)
	srv.Close() // connection refused from now on
	h := newSSRHandler(t, cfg)

	rec := get(h, "/m/github.com/samber/lo/", nil)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, "30", rec.Header().Get("Retry-After"))
	assert.Equal(t, http.StatusOK, get(h, "/health", nil).Code)
	assert.Equal(t, http.StatusOK, get(h, "/", nil).Code)
	assert.True(t, strings.Contains(get(h, "/metrics", func(r *http.Request) { r.SetBasicAuth("u", "p") }).Body.String(), "data_reload_errors_total 1"))
}
