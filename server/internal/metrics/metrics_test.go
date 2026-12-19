package metrics

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/samber/go-mod-graph/server/internal/bots"
	"github.com/samber/go-mod-graph/server/internal/httpx"
	"github.com/samber/go-mod-graph/server/internal/proxy"
)

func scrape(t *testing.T, m *Metrics) string {
	t.Helper()
	h, err := m.Handler("u", "p")
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodGet, "/metrics", http.NoBody)
	req.SetBasicAuth("u", "p")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	return rec.Body.String()
}

func family(t *testing.T, m *Metrics, name string) *dto.MetricFamily {
	t.Helper()
	families, err := m.Registry.Gather()
	require.NoError(t, err)
	for _, f := range families {
		if f.GetName() == name {
			return f
		}
	}
	return nil
}

func seriesCount(t *testing.T, m *Metrics, name string) int {
	t.Helper()
	if f := family(t, m, name); f != nil {
		return len(f.GetMetric())
	}
	return 0
}

func labelsOf(metric *dto.Metric) map[string]string {
	out := map[string]string{}
	for _, l := range metric.GetLabel() {
		out[l.GetName()] = l.GetValue()
	}
	return out
}

func TestHandlerBasicAuth(t *testing.T) {
	m := New()
	h, err := m.Handler("scraper", "s3cret")
	require.NoError(t, err)

	tests := []struct {
		name     string
		user     string
		password string
		noAuth   bool
		want     int
	}{
		{name: "right credentials", user: "scraper", password: "s3cret", want: http.StatusOK},
		{name: "no credentials", noAuth: true, want: http.StatusUnauthorized},
		{name: "wrong password", user: "scraper", password: "nope", want: http.StatusUnauthorized},
		{name: "wrong user", user: "admin", password: "s3cret", want: http.StatusUnauthorized},
		{name: "both wrong", user: "x", password: "y", want: http.StatusUnauthorized},
		{name: "empty credentials", user: "", password: "", want: http.StatusUnauthorized},
		{name: "password is a prefix of the real one", user: "scraper", password: "s3cre", want: http.StatusUnauthorized},
		{name: "password extends the real one", user: "scraper", password: "s3cret!", want: http.StatusUnauthorized},
		{name: "swapped credentials", user: "s3cret", password: "scraper", want: http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/metrics", http.NoBody)
			if !tt.noAuth {
				req.SetBasicAuth(tt.user, tt.password)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			assert.Equal(t, tt.want, rec.Code)
			assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
			if tt.want == http.StatusUnauthorized {
				assert.Contains(t, rec.Header().Get("WWW-Authenticate"), "Basic")
				assert.NotContains(t, rec.Body.String(), "go_goroutines", "nothing leaks before authentication")
			} else {
				assert.Contains(t, rec.Body.String(), "go_goroutines")
			}
		})
	}
}

func TestHandlerRefusesMissingCredentials(t *testing.T) {
	m := New()
	for _, c := range [][2]string{{"", ""}, {"u", ""}, {"", "p"}} {
		h, err := m.Handler(c[0], c[1])
		require.ErrorIs(t, err, ErrMissingCredentials, "%q/%q", c[0], c[1])
		assert.Nil(t, h)
	}
}

func TestObserveIncrementsCountersWithExpectedLabels(t *testing.T) {
	m := New()
	base := httpx.Observation{
		Handler: httpx.HandlerProxy, Method: "GET", Status: 200, Class: bots.ClassSearchEngine,
		Crawler: "googlebot", Verified: bots.VerifiedTrue, Duration: 20 * time.Millisecond, Bytes: 123,
	}
	m.Observe(base)
	second := base
	second.Bytes = 7
	m.Observe(second)
	failure := base
	failure.Handler, failure.Status, failure.Verified, failure.Bytes = httpx.HandlerNotFound, 503, bots.VerifiedFalse, 0
	m.Observe(failure)

	assert.EqualValues(t, 2, testutil.ToFloat64(m.requests.WithLabelValues("proxy", "GET", "2xx", "search_engine")))
	assert.EqualValues(t, 1, testutil.ToFloat64(m.requests.WithLabelValues("not_found", "GET", "5xx", "search_engine")))
	assert.EqualValues(t, 130, testutil.ToFloat64(m.responseBytes.WithLabelValues("proxy", "search_engine")))
	assert.EqualValues(t, 2, testutil.ToFloat64(m.crawlerRequests.WithLabelValues("googlebot", "search_engine", "true", "2xx")))
	assert.EqualValues(t, 1, testutil.ToFloat64(m.crawlerRequests.WithLabelValues("googlebot", "search_engine", "false", "5xx")))

	out := scrape(t, m)
	assert.Contains(t, out, `http_requests_total{class="search_engine",handler="proxy",method="GET",status_class="2xx"} 2`)
	assert.Contains(t, out, `http_request_duration_seconds_count{class="search_engine",handler="proxy",method="GET",status_class="2xx"} 2`)
}

// One histogram sample per handler, with the handler's own label values.
func TestDurationHistogramGetsASamplePerHandler(t *testing.T) {
	for _, handler := range httpx.Handlers {
		t.Run(handler, func(t *testing.T) {
			m := New()
			m.Observe(httpx.Observation{
				Handler: handler, Method: "HEAD", Status: 404, Class: bots.ClassAIAssistant,
				Crawler: "chatgpt-user", Verified: bots.VerifiedUnknown, Duration: 3 * time.Millisecond,
			})
			f := family(t, m, "http_request_duration_seconds")
			require.NotNil(t, f)
			require.Len(t, f.GetMetric(), 1)
			metric := f.GetMetric()[0]
			assert.Equal(t, map[string]string{"handler": handler, "method": "HEAD", "status_class": "4xx", "class": "ai_assistant"}, labelsOf(metric))
			assert.EqualValues(t, 1, metric.GetHistogram().GetSampleCount())
			assert.InDelta(t, 0.003, metric.GetHistogram().GetSampleSum(), 1e-9)
		})
	}
}

func TestDurationBucketsAreTheDocumentedOnes(t *testing.T) {
	m := New()
	m.Observe(httpx.Observation{Handler: httpx.HandlerSPA, Method: "GET", Status: 200, Class: bots.ClassHuman, Duration: time.Millisecond})
	var bounds []float64
	for _, b := range family(t, m, "http_request_duration_seconds").GetMetric()[0].GetHistogram().GetBucket() {
		bounds = append(bounds, b.GetUpperBound())
	}
	assert.Equal(t, []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10}, bounds)
}

func TestStatusClass(t *testing.T) {
	for status, want := range map[int]string{200: "2xx", 204: "2xx", 301: "3xx", 304: "3xx", 404: "4xx", 429: "4xx", 500: "5xx", 503: "5xx", 599: "5xx", 199: "other", 100: "other", 0: "other", 600: "other", -1: "other"} {
		assert.Equal(t, want, statusClass(status), "status %d", status)
	}
}

func TestCrawlerStatusClassSplitsOut429(t *testing.T) {
	for status, want := range map[int]string{200: "2xx", 404: "4xx", 429: "429", 500: "5xx", 503: "5xx"} {
		assert.Equal(t, want, crawlerStatusClass(status), "status %d", status)
	}
	m := New()
	m.Observe(httpx.Observation{Handler: httpx.HandlerSPA, Method: "GET", Status: 429, Class: bots.ClassSearchEngine, Crawler: "googlebot", Verified: bots.VerifiedTrue})
	assert.EqualValues(t, 1, testutil.ToFloat64(m.crawlerRequests.WithLabelValues("googlebot", "search_engine", "true", "429")))
	assert.EqualValues(t, 1, testutil.ToFloat64(m.requests.WithLabelValues("spa", "GET", "4xx", "search_engine")), "http_* keep plain status classes")
}

func TestInFlightGaugeIsPerHandler(t *testing.T) {
	m := New()
	m.InFlight(httpx.HandlerProxy, 1)
	m.InFlight(httpx.HandlerProxy, 1)
	m.InFlight(httpx.HandlerProxy, -1)
	m.InFlight(httpx.HandlerSPA, 1)
	m.InFlight("invented", 1)

	assert.EqualValues(t, 1, testutil.ToFloat64(m.inFlight.WithLabelValues("proxy")))
	assert.EqualValues(t, 1, testutil.ToFloat64(m.inFlight.WithLabelValues("spa")))
	assert.EqualValues(t, 1, testutil.ToFloat64(m.inFlight.WithLabelValues("other")), "unknown handler collapses")
	assert.Contains(t, scrape(t, m), `http_requests_in_flight{handler="proxy"} 1`)
}

func TestShedCounterAndSSRInFlightGauge(t *testing.T) {
	m := New()
	m.Shed(httpx.HandlerTop)
	m.Shed(httpx.HandlerTop)
	m.Shed("invented")
	m.SSRInFlight(2)
	m.SSRInFlight(-1)

	assert.EqualValues(t, 2, testutil.ToFloat64(m.ssrShed.WithLabelValues("top")))
	assert.EqualValues(t, 1, testutil.ToFloat64(m.ssrShed.WithLabelValues("other")), "unknown handler collapses")
	assert.EqualValues(t, 1, testutil.ToFloat64(m.ssrInFlight))
	out := scrape(t, m)
	assert.Contains(t, out, `ssr_shed_total{handler="top"} 2`)
	assert.Contains(t, out, "ssr_inflight 1")
}

func TestHumanPageViewsAndReferrals(t *testing.T) {
	m := New()
	page := httpx.Observation{Handler: "spa", Method: "GET", Status: 200, Class: bots.ClassHuman, Crawler: "none", Verified: bots.VerifiedUnknown, PageType: "spa"}
	a, b := page, page
	a.Source, b.Source = bots.SourceChatGPT, bots.SourceNone
	m.Observe(a)
	m.Observe(b)
	// Not counted: error page, asset (no page type), bot page view.
	bad := page
	bad.Status, bad.Source = 500, bots.SourceGoogle
	m.Observe(bad)
	m.Observe(httpx.Observation{Handler: "asset", Method: "GET", Status: 200, Class: bots.ClassHuman, Crawler: "none", Verified: bots.VerifiedUnknown})
	m.Observe(httpx.Observation{Handler: "spa", Method: "GET", Status: 200, Class: bots.ClassAITraining, Crawler: "gptbot", Verified: bots.VerifiedUnknown, PageType: "spa"})

	assert.EqualValues(t, 2, testutil.ToFloat64(m.humanViews.WithLabelValues("spa")))
	assert.EqualValues(t, 1, testutil.ToFloat64(m.referrals.WithLabelValues("chatgpt", "spa")))
	assert.EqualValues(t, 1, testutil.ToFloat64(m.referrals.WithLabelValues("none", "spa")))
	assert.Equal(t, 2, seriesCount(t, m, "referral_visits_total"), "errors, assets and bots are not referral visits")
}

// Whatever a client sends, the number of series must stay bounded by the fixed label sets.
func TestCardinalityStaysBoundedForUnknownInput(t *testing.T) {
	m := New()
	c, err := bots.New(nil)
	require.NoError(t, err)

	for i := range 300 {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/random/%d/path", i), http.NoBody)
		req.Header.Set("User-Agent", fmt.Sprintf("Mozilla/5.0 unknown-agent-%d", i))
		req.Header.Set("Referer", fmt.Sprintf("https://site-%d.example/", i))
		res := c.Classify(req)
		m.Observe(httpx.Observation{
			Handler: fmt.Sprintf("raw-handler-%d", i), Method: fmt.Sprintf("M%d", i), Status: 100 + i*3,
			Class: res.Class, Crawler: fmt.Sprintf("invented-%d", i), Verified: bots.Verified(fmt.Sprintf("v%d", i)),
			PageType: fmt.Sprintf("page-%d", i), Source: bots.Source(fmt.Sprintf("src-%d", i)),
		})
		m.InFlight(fmt.Sprintf("raw-handler-%d", i), 1)
		m.ProxyObserver().Rejected(fmt.Sprintf("reason-%d", i))
		m.ProxyObserver().Done(fmt.Sprintf("class-%d", i), 200, time.Millisecond, 1)
	}

	assert.LessOrEqual(t, seriesCount(t, m, "http_requests_total"), 5, "status classes only: 4 + other")
	assert.LessOrEqual(t, seriesCount(t, m, "http_request_duration_seconds"), 5)
	assert.Equal(t, 1, seriesCount(t, m, "http_requests_in_flight"))
	assert.LessOrEqual(t, seriesCount(t, m, "referral_visits_total"), 1)
	assert.LessOrEqual(t, seriesCount(t, m, "human_pageviews_total"), 1)
	assert.Equal(t, 1, seriesCount(t, m, "proxy_rejections_total"))
	assert.Equal(t, 1, seriesCount(t, m, "proxy_requests_total"))

	out := scrape(t, m)
	for _, leaked := range []string{"invented-", "raw-handler-", "site-", "agent-", "/random/"} {
		assert.NotContains(t, out, leaked)
	}
}

func TestProxyObserver(t *testing.T) {
	m := New()
	obs := m.ProxyObserver()
	obs.Rejected(proxy.ReasonSSRF)
	obs.Rejected(proxy.ReasonSSRF)
	obs.Rejected(proxy.ReasonMethod)
	obs.Done(proxy.HostClassDefault, 200, 50*time.Millisecond, 1000)
	obs.Done(proxy.HostClassOther, 502, 10*time.Millisecond, 20)
	obs.Done(proxy.HostClassNone, 405, time.Millisecond, 0)

	assert.EqualValues(t, 2, testutil.ToFloat64(m.proxyRejections.WithLabelValues("ssrf")))
	assert.EqualValues(t, 1, testutil.ToFloat64(m.proxyRejections.WithLabelValues("method")))
	assert.EqualValues(t, 1, testutil.ToFloat64(m.proxyRequests.WithLabelValues("default", "200")))
	assert.EqualValues(t, 1, testutil.ToFloat64(m.proxyRequests.WithLabelValues("other", "502")))
	assert.EqualValues(t, 1, testutil.ToFloat64(m.proxyRequests.WithLabelValues("none", "405")))
	assert.EqualValues(t, 1020, testutil.ToFloat64(m.proxyBytes))
	assert.Contains(t, scrape(t, m), "proxy_duration_seconds_count 3")
}

func TestRuntimeCollectorsAreExposed(t *testing.T) {
	out := scrape(t, New())
	for _, name := range []string{"go_goroutines", "go_memstats_heap_alloc_bytes", "go_gc_duration_seconds", "go_gc_gomemlimit_bytes", "go_info"} {
		assert.True(t, strings.Contains(out, name), name)
	}
}

func TestStatusLabel(t *testing.T) {
	assert.Equal(t, "200", statusLabel(200))
	assert.Equal(t, "404", statusLabel(404))
	assert.Equal(t, "0", statusLabel(0))
	assert.Equal(t, "0", statusLabel(99))
	assert.Equal(t, "0", statusLabel(299), "unregistered code")
	assert.Equal(t, "0", statusLabel(600))
}
