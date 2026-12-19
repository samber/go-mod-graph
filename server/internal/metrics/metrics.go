// Package metrics exposes Prometheus metrics for the HTTP layer, the proxy and the Go runtime.
//
// Label cardinality is bounded by construction: handler is a name registered next to each route,
// method and status_class are small enums, class is an enum, crawler comes from a ~50 name
// allowlist. http_request_duration_seconds is the widest family: handlers x methods x status
// classes x classes x 15 histogram series. Theoretical worst case is ~16k series; real traffic
// (2-3 methods, 3-4 status classes, 4-6 classes seen) stays near 2-3k. Crawler identity lives in
// the separate crawler_requests_total, which has no handler or method label, to keep the product small.
package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"

	"github.com/samber/go-mod-graph/server/internal/bots"
	"github.com/samber/go-mod-graph/server/internal/httpx"
	"github.com/samber/go-mod-graph/server/internal/proxy"
)

// Label value used when a value falls outside its bounded set.
const unknownLabel = "other"

// latencyBuckets (seconds) are tuned for this app. Embedded static files and health answer in
// 1-5 ms, SSR renders (~0.5 ms render plus a Cloudflare-cached data read) land in 10-250 ms, and
// proxied GOPROXY calls to a cold upstream take 0.25-5 s; the 10 s top bucket separates slow
// upstreams from the 30 s total timeout, which falls in +Inf.
var latencyBuckets = []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10}

// Metrics owns the registry and every collector.
type Metrics struct {
	Registry *prometheus.Registry

	requests        *prometheus.CounterVec
	duration        *prometheus.HistogramVec
	responseBytes   *prometheus.CounterVec
	inFlight        *prometheus.GaugeVec
	crawlerRequests *prometheus.CounterVec
	humanViews      *prometheus.CounterVec
	referrals       *prometheus.CounterVec
	ssrShed         *prometheus.CounterVec
	ssrInFlight     prometheus.Gauge

	proxyRequests   *prometheus.CounterVec
	proxyRejections *prometheus.CounterVec
	proxyDuration   prometheus.Histogram
	proxyBytes      prometheus.Counter

	handlers   map[string]struct{}
	methods    map[string]struct{}
	classes    map[bots.Class]struct{}
	crawlers   map[string]struct{}
	verifieds  map[bots.Verified]struct{}
	sources    map[bots.Source]struct{}
	hostClass  map[string]struct{}
	rejections map[string]struct{}
}

var requestLabels = []string{"handler", "method", "status_class", "class"}

// New builds Metrics on a private registry, with Go runtime and process collectors.
func New() *Metrics {
	m := &Metrics{
		Registry: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "http_requests_total", Help: "HTTP requests by handler, method, status class and traffic class.",
		}, requestLabels),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "http_request_duration_seconds",
			Help:    "Time from handler entry to last byte handed to the server, by handler, method, status class and traffic class.",
			Buckets: latencyBuckets,
		}, requestLabels),
		responseBytes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "http_response_bytes_total", Help: "HTTP response body bytes by handler and traffic class.",
		}, []string{"handler", "class"}),
		inFlight: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "http_requests_in_flight", Help: "HTTP requests currently being served, by handler.",
		}, []string{"handler"}),
		crawlerRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "crawler_requests_total", Help: "Bot requests by crawler, class, verification and status class (alert on 5xx/429 to search engines).",
		}, []string{"crawler", "class", "verified", "status_class"}),
		humanViews: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "human_pageviews_total", Help: "Successful HTML page views by humans (aggregate, no identifiers).",
		}, []string{"page_type"}),
		referrals: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "referral_visits_total", Help: "Human page views by referral source (fixed set) and page type.",
		}, []string{"source", "page_type"}),
		ssrShed: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ssr_shed_total", Help: "SSR requests refused with a 503 because SSR_MAX_INFLIGHT was reached, by handler.",
		}, []string{"handler"}),
		ssrInFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "ssr_inflight", Help: "SSR requests currently holding a concurrency slot.",
		}),
		proxyRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "proxy_requests_total", Help: "Proxy requests by upstream host class (default|other|none) and status.",
		}, []string{"upstream_host_class", "status"}),
		proxyRejections: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "proxy_rejections_total", Help: "Proxy requests refused by hardening rule (method|path|ssrf|size).",
		}, []string{"reason"}),
		proxyDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "proxy_duration_seconds", Help: "Proxy request duration.", Buckets: latencyBuckets,
		}),
		proxyBytes: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "proxy_bytes_total", Help: "Proxy response body bytes sent to clients.",
		}),
		handlers:   set(httpx.Handlers),
		methods:    set([]string{http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodPost, unknownLabel}),
		classes:    set(bots.Classes),
		crawlers:   set(bots.Crawlers()),
		verifieds:  set([]bots.Verified{bots.VerifiedTrue, bots.VerifiedFalse, bots.VerifiedUnknown}),
		sources:    set(bots.Sources),
		hostClass:  set([]string{proxy.HostClassDefault, proxy.HostClassOther, proxy.HostClassNone}),
		rejections: set([]string{proxy.ReasonMethod, proxy.ReasonPath, proxy.ReasonSSRF, proxy.ReasonSize}),
	}

	m.Registry.MustRegister(
		m.requests, m.duration, m.responseBytes, m.inFlight, m.crawlerRequests, m.humanViews, m.referrals, m.ssrShed, m.ssrInFlight,
		m.proxyRequests, m.proxyRejections, m.proxyDuration, m.proxyBytes,
		// MetricsAll adds runtime/metrics series, including the GC memory-limit gauge
		// (go_gc_gomemlimit_bytes) to compare RSS against GOMEMLIMIT.
		collectors.NewGoCollector(collectors.WithGoCollectorRuntimeMetrics(collectors.MetricsAll)),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	return m
}

func set[T comparable](items []T) map[T]struct{} {
	out := make(map[T]struct{}, len(items))
	for _, it := range items {
		out[it] = struct{}{}
	}
	return out
}

// bound returns v when it belongs to allowed, else unknownLabel, so an unexpected value can never
// create a new series.
func bound[T ~string](v T, allowed map[T]struct{}) string {
	if _, ok := allowed[v]; ok {
		return string(v)
	}
	return unknownLabel
}

// InFlight implements httpx.Recorder.
func (m *Metrics) InFlight(handler string, delta int) {
	m.inFlight.WithLabelValues(bound(handler, m.handlers)).Add(float64(delta))
}

// Shed implements httpx.ShedRecorder.
func (m *Metrics) Shed(handler string) { m.ssrShed.WithLabelValues(bound(handler, m.handlers)).Inc() }

// SSRInFlight implements httpx.ShedRecorder.
func (m *Metrics) SSRInFlight(delta int) { m.ssrInFlight.Add(float64(delta)) }

// Observe implements httpx.Recorder.
func (m *Metrics) Observe(o httpx.Observation) {
	handler := bound(o.Handler, m.handlers)
	class := bound(o.Class, m.classes)
	sc := statusClass(o.Status)

	m.requests.WithLabelValues(handler, bound(o.Method, m.methods), sc, class).Inc()
	m.duration.WithLabelValues(handler, bound(o.Method, m.methods), sc, class).Observe(o.Duration.Seconds())
	m.responseBytes.WithLabelValues(handler, class).Add(float64(o.Bytes))

	if o.Class != bots.ClassHuman {
		m.crawlerRequests.WithLabelValues(bound(o.Crawler, m.crawlers), class, bound(o.Verified, m.verifieds), crawlerStatusClass(o.Status)).Inc()
		return
	}
	if o.PageType != "" && o.Status >= 200 && o.Status < 300 {
		pageType := bound(o.PageType, m.handlers)
		m.humanViews.WithLabelValues(pageType).Inc()
		m.referrals.WithLabelValues(bound(o.Source, m.sources), pageType).Inc()
	}
}

// ProxyObserver returns the proxy.Observer feeding the proxy metrics.
func (m *Metrics) ProxyObserver() proxy.Observer { return proxyObserver{m} }

type proxyObserver struct{ m *Metrics }

func (p proxyObserver) Rejected(reason string) {
	p.m.proxyRejections.WithLabelValues(bound(reason, p.m.rejections)).Inc()
}

func (p proxyObserver) Done(hostClass string, status int, elapsed time.Duration, bytes int64) {
	p.m.proxyRequests.WithLabelValues(bound(hostClass, p.m.hostClass), statusLabel(status)).Inc()
	p.m.proxyDuration.Observe(elapsed.Seconds())
	p.m.proxyBytes.Add(float64(bytes))
}

// crawlerStatusClass is statusClass with 429 split out: a search engine being rate-limited is an
// alert of its own, and 429 would otherwise hide inside 4xx.
func crawlerStatusClass(status int) string {
	if status == http.StatusTooManyRequests {
		return "429"
	}
	return statusClass(status)
}

// statusLabel renders a registered HTTP status code (net/http knows ~60), collapsing anything
// else to "0" so a bug or odd handler cannot mint series.
func statusLabel(status int) string {
	if http.StatusText(status) == "" {
		return "0"
	}
	return strconv.Itoa(status)
}

// statusClass renders 2xx, 3xx, 4xx or 5xx; anything else (1xx, invalid) is "other".
func statusClass(status int) string {
	if status < 200 || status > 599 {
		return unknownLabel
	}
	return strconv.Itoa(status/100) + "xx"
}
