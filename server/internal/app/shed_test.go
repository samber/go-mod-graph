package app

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/samber/go-mod-graph/server/internal/bots"
	"github.com/samber/go-mod-graph/server/internal/data"
	"github.com/samber/go-mod-graph/server/internal/datatest"
)

// gatedSource blocks every Fetch until release is closed: it pins SSR requests in flight.
type gatedSource struct {
	data.Source
	entered chan struct{}
	release chan struct{}
}

func (g *gatedSource) Fetch(ctx context.Context, kind data.Kind, rel string) ([]byte, error) {
	select {
	case g.entered <- struct{}{}:
	default:
	}
	select {
	case <-g.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return g.Source.Fetch(ctx, kind, rel)
}

func TestSSRRoutesAreShedAboveTheLimitAndOthersNever(t *testing.T) {
	srv := datatest.NewServer(datatest.Files())
	t.Cleanup(srv.Close)
	gate := &gatedSource{Source: data.NewHTTPSource(srv.BaseURL(), nil, nil), entered: make(chan struct{}, 1), release: make(chan struct{})}
	cfg := ssrConfig(srv)
	cfg.SSRMaxInflight = 1
	h, err := NewHandler(cfg, Deps{
		Logger:     slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Dist:       testDist(),
		DataSource: gate,
		Sample:     func(bots.Class, int) bool { return true },
	})
	require.NoError(t, err)

	// One /top/ request holds the only slot while it waits for the data API.
	held := make(chan *httptest.ResponseRecorder, 1)
	go func() { held <- get(h, "/top/", nil) }()
	<-gate.entered

	shedPaths := map[string]string{
		"/m/github.com/samber/lo/":         "module_hub",
		"/m/github.com/samber/lo/@v1.1.0/": "module_version",
		"/compare/lo-vs-example-sdk/":      "compare",
		"/top/":                            "top",
		"/feed/":                           "feed",
		"/feed/2026-W07/":                  "feed_week",
		"/feed.xml":                        "feed_xml",
		"/badge/github.com/samber/lo.svg":  "badge",
		"/sitemaps/index.xml":              "sitemap",
		"/robots.txt":                      "robots",
	}
	for path := range shedPaths {
		rec := get(h, path, nil)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, path)
		assert.Equal(t, "30", rec.Header().Get("Retry-After"), path)
		assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"), path)
		assert.Empty(t, rec.Header().Get("Cache-Tag"), path)
		assert.Contains(t, rec.Body.String(), "busy", path)
	}

	// Everything that is not an SSR page keeps answering while the slot is taken.
	assert.Equal(t, http.StatusOK, get(h, "/health", nil).Code)
	assert.Equal(t, http.StatusOK, get(h, "/", nil).Code)
	assert.Equal(t, http.StatusOK, get(h, "/assets/app-abc123.js", nil).Code)
	assert.Equal(t, http.StatusNotFound, get(h, "/no-such-file", nil).Code, "SPA catch-all 404 is not shed")
	assert.Equal(t, http.StatusBadRequest, get(h, "/proxy", nil).Code, "proxy is not shed: it fails on its own validation")
	assert.Equal(t, http.StatusOK, get(h, "/metrics", func(r *http.Request) { r.SetBasicAuth("u", "p") }).Code)
	reload := httptest.NewRequest(http.MethodPost, "/internal/reload", http.NoBody)
	reload.Header.Set("Authorization", "Bearer wrong")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reload)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "reload is not shed: it reaches its own auth check")

	scrape := get(h, "/metrics", func(r *http.Request) { r.SetBasicAuth("u", "p") }).Body.String()
	assert.Contains(t, scrape, "ssr_inflight 1")
	for _, handler := range shedPaths {
		assert.Contains(t, scrape, `ssr_shed_total{handler="`+handler+`"}`)
	}
	assert.NotContains(t, scrape, `ssr_shed_total{handler="proxy"}`)
	assert.NotContains(t, scrape, `ssr_shed_total{handler="spa"}`)

	close(gate.release)
	assert.Equal(t, http.StatusOK, (<-held).Code)
	assert.Contains(t, get(h, "/metrics", func(r *http.Request) { r.SetBasicAuth("u", "p") }).Body.String(), "ssr_inflight 0")
	assert.Equal(t, http.StatusOK, get(h, "/robots.txt", nil).Code, "the slot is free again")
}
