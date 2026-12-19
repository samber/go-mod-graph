package httpx

import (
	"net/http"
	"strconv"
)

const (
	// ShedRetryAfterSeconds is the Retry-After of a shed request: long enough for a burst to drain,
	// short enough for crawlers to come back within the same crawl session.
	ShedRetryAfterSeconds = 30
	// shedBody is a small plain HTML page: it is the only body a shed request ever costs.
	shedBody = "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Busy</title></head>" +
		"<body><p>The server is busy. Retry shortly.</p></body></html>\n"
)

// ShedRecorder receives the limiter events; metrics implements it. Handler is the registered name.
type ShedRecorder interface {
	// Shed counts one request refused by the limiter.
	Shed(handler string)
	// SSRInFlight adds delta to the gauge of requests holding a slot.
	SSRInFlight(delta int)
}

// Limiter caps the SSR requests in flight. A request that finds no free slot is answered at once
// with a 503, so overload costs a few bytes instead of a render or a data API read.
type Limiter struct {
	slots chan struct{}
	rec   ShedRecorder
}

// NewLimiter allows limit concurrent requests (limit > 0). rec may be nil.
func NewLimiter(limit int, rec ShedRecorder) *Limiter {
	return &Limiter{slots: make(chan struct{}, limit), rec: rec}
}

// Wrap guards h under the handler name. A nil Limiter returns h unchanged.
func (l *Limiter) Wrap(name string, h http.Handler) http.Handler {
	if l == nil {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case l.slots <- struct{}{}:
		default:
			l.shed(w, r, name)
			return
		}
		if l.rec != nil {
			l.rec.SSRInFlight(1)
		}
		defer func() {
			<-l.slots
			if l.rec != nil {
				l.rec.SSRInFlight(-1)
			}
		}()
		h.ServeHTTP(w, r)
	})
}

// shed answers 503 with no Cache-Tag and no-store: the answer must never be cached or purged.
func (l *Limiter) shed(w http.ResponseWriter, r *http.Request, name string) {
	if l.rec != nil {
		l.rec.Shed(name)
	}
	hd := w.Header()
	hd.Set("Content-Type", "text/html; charset=utf-8")
	hd.Set("Cache-Control", "no-store")
	hd.Set("Retry-After", strconv.Itoa(ShedRetryAfterSeconds))
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Length", strconv.Itoa(len(shedBody)))
	w.WriteHeader(http.StatusServiceUnavailable)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(shedBody))
	}
}
