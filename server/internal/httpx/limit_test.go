package httpx

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeShed struct {
	mu       sync.Mutex
	shed     map[string]int
	inflight int
}

func (f *fakeShed) Shed(h string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shed[h]++
}

func (f *fakeShed) SSRInFlight(d int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inflight += d
}

func TestLimiterShedsAboveTheLimitWithNoStoreAndNoCacheTag(t *testing.T) {
	rec := &fakeShed{shed: map[string]int{}}
	l := NewLimiter(1, rec)
	inside, release := make(chan struct{}), make(chan struct{})
	slow := l.Wrap(HandlerTop, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(inside)
		<-release
		w.Header().Set("Cache-Tag", "lists,top")
	}))
	fast := l.Wrap(HandlerFeed, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("a shed request must never reach the handler")
	}))

	done := make(chan struct{})
	go func() {
		slow.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/top/", http.NoBody))
		close(done)
	}()
	<-inside

	resp := httptest.NewRecorder()
	fast.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/feed/", http.NoBody))
	assert.Equal(t, http.StatusServiceUnavailable, resp.Code)
	assert.Equal(t, "30", resp.Header().Get("Retry-After"))
	assert.Equal(t, "no-store", resp.Header().Get("Cache-Control"))
	assert.Empty(t, resp.Header().Get("Cache-Tag"))
	assert.Contains(t, resp.Header().Get("Content-Type"), "text/html")
	assert.Contains(t, resp.Body.String(), "busy")
	assert.Equal(t, 1, rec.shed[HandlerFeed])

	head := httptest.NewRecorder()
	fast.ServeHTTP(head, httptest.NewRequest(http.MethodHead, "/feed/", http.NoBody))
	assert.Equal(t, http.StatusServiceUnavailable, head.Code)
	assert.Empty(t, head.Body.String())

	rec.mu.Lock()
	assert.Equal(t, 1, rec.inflight, "the gauge counts the request holding the slot")
	rec.mu.Unlock()

	close(release)
	<-done
	rec.mu.Lock()
	assert.Zero(t, rec.inflight, "the gauge returns to zero")
	rec.mu.Unlock()

	// The slot is free again.
	ok := httptest.NewRecorder()
	l.Wrap(HandlerTop, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })).
		ServeHTTP(ok, httptest.NewRequest(http.MethodGet, "/top/", http.NoBody))
	assert.Equal(t, http.StatusNoContent, ok.Code)
}

func TestNilLimiterIsTransparent(t *testing.T) {
	var l *Limiter
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	resp := httptest.NewRecorder()
	l.Wrap(HandlerTop, h).ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/", http.NoBody))
	require.Equal(t, http.StatusTeapot, resp.Code)
}
