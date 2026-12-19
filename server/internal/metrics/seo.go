package metrics

import (
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/samber/go-mod-graph/server/internal/data"
	"github.com/samber/go-mod-graph/server/internal/httpx"
)

// cfCacheStatuses are the documented CF-Cache-Status values; anything else collapses to "other".
var cfCacheStatuses = []string{"HIT", "MISS", "EXPIRED", "STALE", "REVALIDATED", "UPDATING", "BYPASS", "DYNAMIC"}

// noCFCache labels data reads whose response carried no CF-Cache-Status (direct reads, local files).
const noCFCache = "none"

// Fixed sets of the data layer: they bound every label below.
var (
	fetchKinds = []data.Kind{data.KindVersion, data.KindModuleIndex, data.KindGlobal, data.KindSitemap}
	cacheNames = []string{"version", "module_index"}
)

// SEO collects the data-fetch, cache, render and global-data series of the SSR pages (spec §11).
type SEO struct {
	fetchTotal    *prometheus.CounterVec
	fetchDuration *prometheus.HistogramVec
	fetchRetries  *prometheus.CounterVec
	fetchTimeouts *prometheus.CounterVec

	lruHits      *prometheus.CounterVec
	lruMisses    *prometheus.CounterVec
	lruEvictions *prometheus.CounterVec
	lruBytes     *prometheus.GaugeVec

	renderDuration *prometheus.HistogramVec
	renderErrors   *prometheus.CounterVec

	advisories      prometheus.Gauge
	retractions     prometheus.Gauge
	modules         prometheus.Gauge
	reloadTimestamp prometheus.Gauge
	reloadErrors    prometheus.Counter
	generatedUnix   atomic.Int64

	kinds     map[data.Kind]struct{}
	caches    map[string]struct{}
	cfCache   map[string]struct{}
	pageTypes map[string]struct{}
	now       func() time.Time
}

// SEO returns the SSR collectors, registered on the same registry as the HTTP metrics.
func (m *Metrics) SEO() *SEO {
	s := &SEO{
		fetchTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "data_fetch_total", Help: "Data API reads by kind, HTTP status (0 = transport error) and CF-Cache-Status.",
		}, []string{"kind", "status", "cf_cache"}),
		fetchDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "data_fetch_duration_seconds", Help: "Data API read duration by kind.", Buckets: latencyBuckets,
		}, []string{"kind"}),
		fetchRetries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "data_fetch_retries_total", Help: "Data API reads retried once, by kind.",
		}, []string{"kind"}),
		fetchTimeouts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "data_fetch_timeouts_total", Help: "Data API reads that hit the attempt timeout, by kind.",
		}, []string{"kind"}),
		lruHits:      prometheus.NewCounterVec(prometheus.CounterOpts{Name: "lru_hits_total", Help: "LRU hits by cache."}, []string{"cache"}),
		lruMisses:    prometheus.NewCounterVec(prometheus.CounterOpts{Name: "lru_misses_total", Help: "LRU misses by cache."}, []string{"cache"}),
		lruEvictions: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "lru_evictions_total", Help: "LRU evictions by cache."}, []string{"cache"}),
		lruBytes:     prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "lru_bytes", Help: "Memory budget charged by the entries of each LRU."}, []string{"cache"}),
		renderDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "render_duration_seconds", Help: "Template render duration by page type.", Buckets: latencyBuckets,
		}, []string{"page_type"}),
		renderErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "render_errors_total", Help: "Template render failures by page type.",
		}, []string{"page_type"}),
		advisories:      prometheus.NewGauge(prometheus.GaugeOpts{Name: "advisories_loaded", Help: "Advisories held in memory."}),
		retractions:     prometheus.NewGauge(prometheus.GaugeOpts{Name: "retractions_loaded", Help: "Modules with retractions held in memory."}),
		modules:         prometheus.NewGauge(prometheus.GaugeOpts{Name: "modules_indexed", Help: "Modules in the catalog (computed or discovered)."}),
		reloadTimestamp: prometheus.NewGauge(prometheus.GaugeOpts{Name: "data_reload_timestamp_seconds", Help: "Unix time of the last successful load of the global data."}),
		reloadErrors:    prometheus.NewCounter(prometheus.CounterOpts{Name: "data_reload_errors_total", Help: "Failed loads or reloads of the global data."}),
		kinds:           set(fetchKinds),
		caches:          set(cacheNames),
		cfCache:         set(cfCacheStatuses),
		pageTypes:       set(httpx.Handlers),
		now:             time.Now,
	}
	age := prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "data_age_seconds", Help: "Seconds since the crawler generated the loaded data (0 before the first load).",
	}, func() float64 {
		generated := s.generatedUnix.Load()
		if generated == 0 {
			return 0
		}
		return s.now().Sub(time.Unix(generated, 0)).Seconds()
	})
	m.Registry.MustRegister(
		s.fetchTotal, s.fetchDuration, s.fetchRetries, s.fetchTimeouts,
		s.lruHits, s.lruMisses, s.lruEvictions, s.lruBytes,
		s.renderDuration, s.renderErrors,
		s.advisories, s.retractions, s.modules, s.reloadTimestamp, s.reloadErrors, age,
	)
	return s
}

func (s *SEO) kind(k data.Kind) string { return bound(k, s.kinds) }
func (s *SEO) cache(c string) string   { return bound(c, s.caches) }
func (s *SEO) page(p string) string    { return bound(p, s.pageTypes) }
func (s *SEO) cfStatus(c string) string {
	if c == "" {
		return noCFCache
	}
	return bound(c, s.cfCache)
}

// Fetched implements data.FetchObserver.
func (s *SEO) Fetched(kind data.Kind, status int, cfCache string, elapsed time.Duration) {
	k := s.kind(kind)
	s.fetchTotal.WithLabelValues(k, statusLabel(status), s.cfStatus(cfCache)).Inc()
	s.fetchDuration.WithLabelValues(k).Observe(elapsed.Seconds())
}

// Retried implements data.FetchObserver.
func (s *SEO) Retried(kind data.Kind) { s.fetchRetries.WithLabelValues(s.kind(kind)).Inc() }

// TimedOut implements data.FetchObserver.
func (s *SEO) TimedOut(kind data.Kind) { s.fetchTimeouts.WithLabelValues(s.kind(kind)).Inc() }

// Hit implements lru.Observer.
func (s *SEO) Hit(cache string) { s.lruHits.WithLabelValues(s.cache(cache)).Inc() }

// Miss implements lru.Observer.
func (s *SEO) Miss(cache string) { s.lruMisses.WithLabelValues(s.cache(cache)).Inc() }

// Evict implements lru.Observer.
func (s *SEO) Evict(cache string, entries int) {
	s.lruEvictions.WithLabelValues(s.cache(cache)).Add(float64(entries))
}

// Bytes implements lru.Observer.
func (s *SEO) Bytes(cache string, bytes int64) {
	s.lruBytes.WithLabelValues(s.cache(cache)).Set(float64(bytes))
}

// Loaded implements data.StoreObserver.
func (s *SEO) Loaded(advisories, retractions, modules int, generated, at time.Time) {
	s.advisories.Set(float64(advisories))
	s.retractions.Set(float64(retractions))
	s.modules.Set(float64(modules))
	s.reloadTimestamp.Set(float64(at.Unix()))
	if !generated.IsZero() {
		s.generatedUnix.Store(generated.Unix())
	}
}

// LoadFailed implements data.StoreObserver.
func (s *SEO) LoadFailed() { s.reloadErrors.Inc() }

// Rendered implements pages.RenderObserver.
func (s *SEO) Rendered(pageType string, elapsed time.Duration) {
	s.renderDuration.WithLabelValues(s.page(pageType)).Observe(elapsed.Seconds())
}

// RenderFailed implements pages.RenderObserver.
func (s *SEO) RenderFailed(pageType string) { s.renderErrors.WithLabelValues(s.page(pageType)).Inc() }
