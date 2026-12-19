// Package httpx holds the HTTP middleware shared by every handler: request classification,
// metrics, sampled structured logs, Server-Timing and panic recovery.
package httpx

import (
	"context"
	"net/http"
)

// Handler names are the bounded values of the "handler" metric label. They are registered by name
// next to each route, never derived from a raw path.
const (
	HandlerSPA      = "spa"
	HandlerAsset    = "asset"
	HandlerProxy    = "proxy"
	HandlerHealth   = "health"
	HandlerMetrics  = "metrics"
	HandlerNotFound = "not_found"

	// SSR page handlers (internal/pages).
	HandlerModuleHub     = "module_hub"
	HandlerModuleVersion = "module_version"
	HandlerCompare       = "compare"
	HandlerTop           = "top"
	HandlerFeed          = "feed"
	HandlerFeedWeek      = "feed_week"
	HandlerFeedXML       = "feed_xml"
	HandlerBadge         = "badge"
	HandlerSitemap       = "sitemap"
	HandlerRobots        = "robots"
	HandlerReload        = "reload"
)

// Handlers lists every valid handler label value.
var Handlers = []string{
	HandlerSPA, HandlerAsset, HandlerProxy, HandlerHealth, HandlerMetrics, HandlerNotFound,
	HandlerModuleHub, HandlerModuleVersion, HandlerCompare, HandlerTop, HandlerFeed, HandlerFeedWeek,
	HandlerFeedXML, HandlerBadge, HandlerSitemap, HandlerRobots, HandlerReload,
}

type holderKey struct{}

// holder carries, from Instrument down to the mux handlers, the name the request is attributed to
// and the recorder that tracks in-flight requests per handler.
type holder struct {
	name     string
	recorder Recorder
}

func fromContext(ctx context.Context) *holder {
	h, _ := ctx.Value(holderKey{}).(*holder)
	return h
}

// Named wraps h so the request is attributed to the named handler and counted in
// http_requests_in_flight{handler} while it runs. Requests no Named handler claims keep
// HandlerNotFound.
func Named(name string, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hd := fromContext(r.Context()); hd != nil {
			hd.name = name
			hd.recorder.InFlight(name, 1)
			defer hd.recorder.InFlight(name, -1)
		}
		h.ServeHTTP(w, r)
	})
}

// Rename re-attributes the current request to another handler name. A shared static handler uses
// it to report a missing file as HandlerNotFound instead of HandlerSPA.
func Rename(ctx context.Context, name string) {
	if hd := fromContext(ctx); hd != nil {
		hd.name = name
	}
}

// ReadOnly refuses every method except GET and HEAD with a 405. It guards routes registered
// without a method in the mux pattern: a method-qualified pattern conflicts with the "/"
// catch-all and with the method-less "/proxy" in Go's ServeMux.
func ReadOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func withHolder(r *http.Request, rec Recorder) (*http.Request, *holder) {
	hd := &holder{name: HandlerNotFound, recorder: rec}
	return r.WithContext(context.WithValue(r.Context(), holderKey{}, hd)), hd
}
