// Package app wires configuration, middleware and routes into the HTTP server.
package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/samber/go-mod-graph/server/internal/bots"
	"github.com/samber/go-mod-graph/server/internal/config"
	"github.com/samber/go-mod-graph/server/internal/data"
	"github.com/samber/go-mod-graph/server/internal/httpx"
	"github.com/samber/go-mod-graph/server/internal/metrics"
	"github.com/samber/go-mod-graph/server/internal/pages"
	"github.com/samber/go-mod-graph/server/internal/proxy"
	"github.com/samber/go-mod-graph/server/internal/spa"
)

const (
	// readHeaderTimeout stops slowloris-style clients holding a connection before sending headers.
	readHeaderTimeout = 5 * time.Second
	// readTimeout bounds the whole request read; every route takes GET/HEAD/OPTIONS with no body.
	readTimeout = 10 * time.Second
	// writeTimeout covers the longest response: a proxied module zip, capped at proxy.TotalTimeout, plus slack.
	writeTimeout = proxy.TotalTimeout + 30*time.Second
	// idleTimeout recycles keep-alive connections; Cloudflare opens few long-lived ones.
	idleTimeout = 120 * time.Second
	// maxHeaderBytes allows Cloudflare's added headers and large cookies without accepting megabytes.
	maxHeaderBytes = 64 << 10
	// shutdownTimeout lets in-flight requests finish after SIGTERM; it must exceed writeTimeout
	// so a request that started just before the signal is never cancelled by shutdown itself.
	shutdownTimeout = writeTimeout + 5*time.Second
)

// Deps are the injectable parts of the server; zero values select production behavior.
type Deps struct {
	Logger *slog.Logger
	// Dist is the built SPA. Nil selects the embedded bundle.
	Dist fs.FS
	// ProxyClient performs upstream proxy requests. Nil selects the SSRF-safe default client.
	ProxyClient *http.Client
	// Sample overrides log sampling (tests).
	Sample func(bots.Class, int) bool
	// DataSource overrides the data API (tests). Nil selects DATA_DIR, else DATA_BASE_URL.
	DataSource data.Source
	// Preload loads the global data in the background at startup so the first crawler hit is warm.
	// Without it the data loads lazily on the first SSR request.
	Preload bool
}

// preloadTimeout bounds the startup load; a failed one is retried lazily by the first request.
const preloadTimeout = data.LoadTimeout

// NewHandler builds the full HTTP handler: middleware around the route mux.
func NewHandler(cfg config.Config, d Deps) (http.Handler, error) {
	logger := d.Logger
	if logger == nil {
		logger = slog.Default()
	}

	dist := d.Dist
	if dist == nil {
		var err error
		if dist, err = spa.Dist(); err != nil {
			return nil, fmt.Errorf("open embedded SPA: %w", err)
		}
	}
	spaHandler, err := spa.New(dist)
	if err != nil {
		return nil, fmt.Errorf("index SPA files: %w", err)
	}
	if !spaHandler.HasIndex() {
		logger.Warn("SPA bundle is empty: run `make build` to embed app/dist; / will answer 404")
	}

	classifier, err := bots.New(nil)
	if err != nil {
		return nil, fmt.Errorf("build bot classifier: %w", err)
	}
	m := metrics.New()

	seo := m.SEO()
	source := d.DataSource
	switch {
	case source != nil:
	case cfg.DataDir != "":
		logger.Warn("DATA_DIR is a development setting: reading a local crawler output directory", slog.String("dir", cfg.DataDir))
		source = data.NewDirSource(cfg.DataDir, seo)
	default:
		source = data.NewHTTPSource(cfg.DataBaseURL, nil, seo)
	}
	store := data.NewStore(data.Options{Source: source, Logger: logger, Observer: seo})
	// config.Load always sets a positive limit; a hand-built Config (tests) falls back to the default.
	maxInflight := cfg.SSRMaxInflight
	if maxInflight <= 0 {
		maxInflight = config.DefaultSSRMaxInflight
	}
	pg, err := pages.New(pages.Options{
		Store: store, Logger: logger, Observer: seo, ReloadToken: cfg.ReloadToken,
		Limiter: httpx.NewLimiter(maxInflight, m),
	})
	if err != nil {
		return nil, fmt.Errorf("build pages: %w", err)
	}
	spaHandler.NotFound = pg.NotFoundHandler()
	slots, err := pg.ChromeSlots()
	if err != nil {
		return nil, fmt.Errorf("render site chrome: %w", err)
	}
	if err := spaHandler.Fill(slots); err != nil {
		return nil, fmt.Errorf("fill SPA shell: %w", err)
	}
	if cfg.ReloadToken == "" {
		logger.Warn("/internal/reload disabled: set RELOAD_TOKEN to enable it")
	}

	mux := http.NewServeMux()
	pg.Register(mux)
	mux.Handle("/proxy", httpx.Named(httpx.HandlerProxy, proxy.New(proxy.Options{
		AllowOrigin: firstOrigin(cfg.TrustedOrigins), // first entry only: see proxy.setCORS
		Client:      d.ProxyClient,
		Observer:    m.ProxyObserver(),
	})))
	mux.Handle("/health", httpx.Named(httpx.HandlerHealth, httpx.ReadOnly(NewHealth(time.Now()))))

	metricsHandler, err := m.Handler(cfg.MetricsUser, cfg.MetricsPassword)
	switch {
	case err == nil:
		mux.Handle("/metrics", httpx.Named(httpx.HandlerMetrics, httpx.ReadOnly(metricsHandler)))
	case errors.Is(err, metrics.ErrMissingCredentials):
		logger.Warn("/metrics disabled: set METRICS_USER and METRICS_PASSWORD to enable it")
	default:
		return nil, fmt.Errorf("build metrics handler: %w", err)
	}

	static := httpx.ReadOnly(spaHandler)
	mux.Handle("/assets/", httpx.Named(httpx.HandlerAsset, static))
	mux.Handle("/{$}", httpx.Named(httpx.HandlerSPA, static))
	// Catch-all: unhashed root files (favicon...) count as spa; every unknown path is renamed
	// not_found by the static handler so scanner noise does not inflate the spa handler.
	mux.Handle("/", httpx.Named(httpx.HandlerSPA, static))

	if d.Preload {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), preloadTimeout)
			defer cancel()
			if _, err := store.Global(ctx); err != nil {
				logger.Warn("preload failed: data loads on the first page request", slog.Any("error", err))
			}
		}()
	}

	instrument := httpx.Instrument(httpx.Config{
		Classifier: classifier, Recorder: m, Logger: logger, Sample: d.Sample,
	})
	return instrument(httpx.Recover(logger)(mux)), nil
}

// firstOrigin returns the first TRUSTED_ORIGINS entry, or "" (no CORS header) for an empty list.
func firstOrigin(origins []string) string {
	if len(origins) == 0 {
		return ""
	}
	return origins[0]
}

// Run serves handler on addr until ctx is cancelled, then drains in-flight requests.
func Run(ctx context.Context, addr string, handler http.Handler, logger *slog.Logger) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	return Serve(ctx, ln, handler, logger)
}

// Serve is Run on an existing listener.
func Serve(ctx context.Context, ln net.Listener, handler http.Handler, logger *slog.Logger) error {
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	logger.Info("server listening", slog.String("addr", ln.Addr().String()))

	select {
	case err := <-serveErr:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}

	logger.Info("shutting down: draining in-flight requests")
	// A fresh context: ctx is already cancelled, and in-flight requests must not inherit that.
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close() // force-close what did not drain in time
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}
